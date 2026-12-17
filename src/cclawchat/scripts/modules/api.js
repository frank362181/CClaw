import { randomDelay,getRandomNonce } from '../utils/helper.js';
import {HmacSHA256Hex} from '../utils/hasher.js'
import { CONFIG } from './config.js';
import { http } from './http.js';
import { State } from './state.js';
import { busiError, ensureOk, OK, STATUS } from './codes.js';

/**
 * 会话绑定的 Agent（历史会话选定后由 GetSessions 带回并存入本地会话）。
 * 后端 AgentRouter 的优先级为「显式指定 > 会话绑定 > 关键词 > 默认」，
 * 因此带上它即可让历史会话续用原 Agent；为空时交由后端路由。
 */
function resolveAgentId(convId) {
    const conv = State.conversations.find(c => c.id === convId);
    return String(conv?.agentId || '');
}

const MOCK_REPLIES = {
    greeting: '你好！很高兴见到你 👋 有什么我可以帮你的吗？',
    help: '当然可以！我可以帮你解答问题、提供建议、或者和你闲聊。告诉我你想聊什么吧～',
};

function selectMockReply(content) {
    const lower = content.toLowerCase();
    if (content.includes('你好') || lower.includes('hi') || lower.includes('hello')) return MOCK_REPLIES.greeting;
    if (content.includes('帮助') || lower.includes('help')) return MOCK_REPLIES.help;
    return `我明白了。关于「${content}」，建议先明确目标和约束，再逐步验证可行方案。`;
}

async function runMockStream(content, signal, onChunk, onComplete, onStatus) {
    // 状态码与后端 ChatStatusThinking 保持一致（mock 仅用于演示，码值也不另造）
    onStatus?.({ status: STATUS.THINKING, text: '思考中…' });
    let current = '';
    for (const char of selectMockReply(content)) {
        if (signal.aborted) return;
        await new Promise(resolve => setTimeout(resolve, randomDelay(CONFIG.STREAM_DELAY_MIN, CONFIG.STREAM_DELAY_MAX)));
        if (signal.aborted) return;
        current += char;
        onChunk(current);
    }
    if (!signal.aborted) onComplete(current);
}

/**
 * 真实聊天请求（同步模式）：POST /api/chat。
 * - 与 GetAgents/GetSkills 等受保护接口一致，携带 TIMESTAMP/NONCE/SIGNATURE（防重放），
 *   并附 AUTHORIZATION 令牌，故会经过后端全局 filter 与认证 interceptor。
 * - 请求体字段与后端 model.ChatRequest 的 json 标签（camelCase）对齐。
 * - turnId 由前端生成（一轮一个）：后端用于落库 t_turn.turn_id、应答回显，
 *   并且是中断 API 的唯一凭据，故必须与流式路径使用同一套语义。
 * - 一次性返回 JSON 应答（ChatResponse.reply）；默认走流式（runRealChatStream），
 *   当 CHAT_STREAM_FORMAT 非 'sse' 时作为回退路径使用。
 * @param {string} convId 会话标识（对应后端 sessionId）
 * @param {string} turnId 本轮标识（对应后端 turnId）
 */
async function runRealChat(convId, turnId, content, token, signal, onChunk, onComplete) {
    const body = {
        sessionId: convId,
        turnId,
        requestMsg: content,
        chatType: 0,    // 私聊
        chatChannel: 1, // WEB 端
        agentId: resolveAgentId(convId), // 会话绑定的 Agent（未绑定为空串）
    };
    // 签名基于实际发送的 JSON 字符串计算（与 login 一致）
    const TIMESTAMP = String(Math.floor(Date.now() / 1000));
    const NONCE = getRandomNonce();
    const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);

    const json = await http.post('/chat', body, {
        params: { TIMESTAMP, NONCE, SIGNATURE },
        headers: { AUTHORIZATION: token },
        signal,
    });
    // 后端 CommonResponse 字段为 respCode/respMsg（camelCase）；统一走 ensureOk 保留业务码
    const data = ensureOk(json, '聊天请求失败');
    const reply = data?.reply || '';
    onChunk(reply);
    onComplete(reply);
}

/**
 * 真实流式聊天请求：POST /api/chat/stream（SSE）。
 * - 通过原生 fetch 读取 response.body 流并解析 SSE 事件：
 *     data: {"status":"...","text":"..."} → Agent 阶段状态，回调 onStatus(内容开始前)
 *     data: {"reply":"..."}   → 增量文本，累加后回调 onChunk(累计内容)
 *     data: {"delta":"..."}   → 思考过程增量，回调 onReasoning
 *     data: {phase,seq,name}  → 工具调用进度，回调 onTool
 *     data: {code,msg}        → 收尾提示(truncated/content_filter/incomplete)，回调 onNotice
 *     data: {ts}              → 心跳保活，忽略
 *     data: [DONE]            → 结束标记，触发 onComplete
 *     data: {"msg":"..."}     → 后端错误事件，抛出 Error
 * - 携带 TIMESTAMP/NONCE/SIGNATURE（防重放）与 AUTHORIZATION 令牌，与登录一致。
 * - 支持 signal 取消（AbortController），取消时静默结束不触发完成回调。
 * @param {string} convId 会话标识（对应后端 sessionId）
 * @param {string} turnId 本轮标识（对应后端 turnId）：落库、回显与中断都用它
 */
async function runRealChatStream(convId, turnId, content, token, signal, onChunk, onComplete, onStatus, onReasoning, onTool, onNotice, onUsage, onTiming, onPlanTask) {
    const body = {
        sessionId: convId,
        turnId,
        requestMsg: content,
        chatType: 0,    // 私聊
        chatChannel: 1, // WEB 端
        agentId: resolveAgentId(convId), // 会话绑定的 Agent（未绑定为空串）
    };
    const TIMESTAMP = String(Math.floor(Date.now() / 1000));
    const NONCE = getRandomNonce();
    const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);

    const resp = await fetch(
        `${CONFIG.API_BASE}/chat/stream?TIMESTAMP=${encodeURIComponent(TIMESTAMP)}&NONCE=${encodeURIComponent(NONCE)}&SIGNATURE=${encodeURIComponent(SIGNATURE)}`,
        {
            method: 'POST',
            headers: {
                'Content-Type': 'application/json',
                'Accept': 'text/event-stream',
                'AUTHORIZATION': token || '',
            },
            body: JSON.stringify(body),
            signal,
        }
    );

    if (!resp.ok) {
        // SSE 请求失败时后端同样回 CommonResponse（HTTP 401 → respCode 3004/3005），
        // 必须把业务码带出去，否则调用方无法区分“需重新登录”与“普通错误”。
        let body = null;
        try { body = await resp.json(); } catch (_) { /* 忽略非 JSON 响应 */ }
        const err = busiError(body || {}, `请求失败 (HTTP ${resp.status})`);
        err.httpStatus = resp.status;
        throw err;
    }
    if (!resp.body) throw new Error('当前浏览器不支持流式响应');

    const reader = resp.body.getReader();
    const decoder = new TextDecoder('utf-8');
    let buffer = '';
    let accumulated = '';

    // 处理单个 data 事件；返回 true 表示收到结束标记 [DONE]
    const handleEvent = (data) => {
        if (data === '[DONE]') return true;
        let payload;
        try { payload = JSON.parse(data); } catch (_) { return false; }
        if (payload && payload.usage && typeof payload.usage === 'object') {
            // 本轮 token 用量（后端在收尾时下发，早于 [DONE]）：供「输出」面板展示
            onUsage?.(payload.usage);
            return false;
        }
        if (payload && payload.timing && typeof payload.timing === 'object') {
            // 本轮耗时分解（TurnTiming）：与「输出」面板的 token 一起构成"时间 × 成本"的对照，
            // 也在聊天区显示"总耗时 / 各阶段占比"。用 timing 包装键而非裸 totalMs，
            // 避免与将来的其它事件字段冲突。
            onTiming?.(payload.timing);
            return false;
        }
        if (payload && payload.taskId && payload.status) {
            // 结构化单步事件（后端 plan.task：taskId/kind/status/tries/artifact/gatePass/elapsedMs）。
            // 与 status 事件区分：status 是"人读文案"，这里是"可编程的步骤状态"，用于步骤时间线与审计表。
            onPlanTask?.(payload);
            return false;
        }
        if (payload && payload.status) {
            // Agent 阶段状态（拆解任务/思考等），仅在内容开始前出现
            onStatus?.(payload);
            return false;
        }
        if (payload && typeof payload.delta === 'string' && payload.delta) {
            // 思考过程增量（reasoning_content），独立于正式回复
            onReasoning?.(payload.delta);
            return false;
        }
        if (payload && payload.interrupt !== undefined) {
            // 服务端主动中断（用户点击中断按钮，思考/推理阶段尚无正式回复）：由读取循环统一收尾
            return true;
        }
        if (payload && payload.phase && typeof payload.name === 'string') {
            // 工具调用进度事件（intent/running/done/error），供工具卡片渲染
            onTool?.(payload);
            return false;
        }
        if (payload && typeof payload.code === 'string' && typeof payload.msg === 'string') {
            // 收尾提示/警示：code 取自后端 common.ChatNotice*（truncated/content_filter/
            // incomplete/chat_error/tool_loop_guard/not_recorded…），level 取自 ChatNoticeLevel*
            onNotice?.(payload);
            return false;
        }
        if (payload && typeof payload.reply === 'string' && payload.reply) {
            accumulated += payload.reply;
            onChunk(accumulated);
        } else if (payload && payload.msg) {
            // 后端 SSE error 事件；若后端已下发 code（推荐），busiError 会自动带上业务码
            const err = busiError(payload, '聊天请求失败');
            // notify=true:用户可自行处理的错误(欠费/密钥无效/内容合规等),前端用醒目标注而非普通文字
            err.notify = payload.notify === true;
            throw err;
        }
        return false;
    };

    while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });

        // 按空行切分 SSE 事件块
        let sep;
        while ((sep = buffer.indexOf('\n\n')) !== -1) {
            const block = buffer.slice(0, sep);
            buffer = buffer.slice(sep + 2);
            for (const line of block.split('\n')) {
                if (!line.startsWith('data:')) continue;
                if (handleEvent(line.slice(5).trim())) {
                    onComplete(accumulated);
                    return;
                }
            }
        }
        if (signal.aborted) break;
    }

    // 客户端主动取消：不再触发完成回调
    if (signal.aborted) return;
    onComplete(accumulated);
}

export const API = {
    /**
     * 发送一条聊天消息（默认 SSE 流式）。
     * @param {string} convId 会话标识（对应后端 sessionId）
     * @param {string} turnId 本轮标识（对应后端 turnId，与 interruptChat 共用）
     */
    sendMessageStream(convId, turnId, content, token, onChunk, onComplete, onError, onStatus, onReasoning, onTool, onNotice, onUsage, onTiming, onPlanTask) {
        const controller = new AbortController();
        // SSE 为默认真实路径；ENABLE_MOCK 时走模拟流；CHAT_STREAM_FORMAT 非 'sse' 时回退同步 JSON
        const useStream = CONFIG.CHAT_STREAM_FORMAT === 'sse';
        const task = CONFIG.ENABLE_MOCK
            ? runMockStream(content, controller.signal, onChunk, onComplete, onStatus)
            : useStream
                ? runRealChatStream(convId, turnId, content, token, controller.signal, onChunk, onComplete, onStatus, onReasoning, onTool, onNotice, onUsage, onTiming, onPlanTask)
                : runRealChat(convId, turnId, content, token, controller.signal, onChunk, onComplete);
        task.catch(error => {
            if (error.name !== 'AbortError' && !controller.signal.aborted) onError?.(error);
        });
        return controller;
    },

    /**
     * 中断指定轮次进行中的流式聊天：POST /api/chat/interrupt。
     * - 携带 TIMESTAMP / NONCE / SIGNATURE（防重放）与 AUTHORIZATION 令牌，与聊天一致。
     * - 后端以 <登录名>:<turnId> 定位进行中的流，因此必须以**本轮**的 turnId 调用；
     *   后端仅允许中断自己发起的轮次。
     * - 仅在聊天已开始（流式进行中）时后端支持；该轮次不在聊天中时返回业务错误。
     * - 请求超时缩短（不受全局 120s 影响），保证中断操作尽快返回。
     * @param {string} turnId 本轮标识（对应发送聊天时的 turnId）
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     */
    async interruptChat(turnId, token) {
        if (!turnId) throw new Error('缺少轮次标识，无法中断');
        const body = { turnId };
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);
        const json = await http.post('/chat/interrupt', body, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token || '' },
            timeout: 5000,
        });
        // 后端 CommonResponse 字段为 respCode/respMsg（camelCase）
        ensureOk(json, '中断请求失败');
        return json;
    },

    /**
     * 审批已就绪的计划：POST /api/chat/approve。
     * - 后端在 SSE 下发 status=plan.approval 后阻塞等待本接口（最长 approvalTimeout 秒）；
     * - 必须用**本轮**的 turnId 调用，且只有发起该轮的用户能审批；
     * - approved=true 后，同一个 SSE 连接会继续推送执行事件，**不要在此关闭流**。
     * @param {string} turnId 本轮标识
     * @param {boolean} approved true=执行 false=取消
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     */
    async approveChat(turnId, approved, negId, token) {
        if (!turnId) throw new Error('缺少轮次标识，无法审批');

        // negId 来自 SSE 的 plan.approval 事件，后端用它把人工决策写进同一条协商记录
        const body = { negId: negId || '', turnId, approved: !!approved };
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);

        const json = await http.post('/chat/approve', body, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token || '' },
            timeout: 5000,
        });

        ensureOk(json, '审批请求失败');
        return json;
    },

    /**
     * 分片读取已生成的报告文件（结论卡片「查看报告」）：POST /api/chat/viewReport。
     * - 只允许读取 <workspace>/reports 下的文件（服务端校验，防任意文件读取）；
     * - 报告可能很大，服务端按字节分片返回：offset 为本片起点，next 为下一片起点，
     *   next >= size 即已到文件尾；分片尾部对齐到 UTF-8 字符边界，直接拼接即为完整正文；
     * - 请求体参与签名，因此必须与实际发送的 JSON 完全一致（用同一个 body 对象序列化）。
     * @param {string} path 报告文件绝对路径（来自 plan.result.reportPath）
     * @param {{offset?:number, limit?:number}} [page] 分片参数（字节）
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @returns {Promise<{name:string,path:string,offset:number,next:number,size:number,content:string,cached?:boolean}>}
     */
    async getReportFile(path, page = {}, token) {
        const target = String(path || '').trim();
        if (!target) throw new Error('缺少报告文件路径');

        const body = { path: target, offset: Math.max(0, Number(page?.offset) || 0) };
        const limit = Number(page?.limit) || 0;
        if (limit > 0) body.limit = Math.floor(limit);

        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);

        const json = await http.post('/chat/viewReport', body, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token || '' },
        });

        return ensureOk(json, '读取报告文件失败');
    },

    /**
     * 获取「我的工作台」的债务人不良资产尽职调查执行记录：POST /api/plan/results。
     *
     * 后端从数据库（t_plan / t_plan_task / t_artifact 等）按执行轮次聚合，返回最近执行结果：
     * - 债务人、贷款总额、违约金额、创建日期、状态
     * - DAG（与 SSE `plan.dag` 的 JSON 结构一致：tasks[]/targets/headers/taskCount/...）
     * - 节点运行态 nodeStates（与聊天中 plan.task 事件合并后的结构一致）
     * - 报告文件 reportPath/reportName（与 plan.result 中的字段一致）
     *
     * 请求体参与签名，必须与实际发送的 JSON 完全一致。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @returns {Promise<Array<object>>} 执行记录数组（无数据时返回空数组）
     */
    async getPlanResults(token) {
        const body = { skillId: 'npa-report', limit: 50 };
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);

        const json = await http.post('/plan/results', body, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token || '' },
        });

        const data = ensureOk(json, '获取工作台执行结果失败');
        // 兼容：data 直接是数组 / {items:[]} / {list:[]} / {records:[]}
        if (Array.isArray(data)) return data;
        if (Array.isArray(data?.items)) return data.items;
        if (Array.isArray(data?.list)) return data.list;
        if (Array.isArray(data?.records)) return data.records;
        if (Array.isArray(data?.Items)) return data.Items;
        if (Array.isArray(data?.List)) return data.List;
        return [];
    },

    async login(username, password) {
        try {
            // 请求体：签名基于实际发送的 JSON 字符串计算
            const body = { username: username.trim(), password };
            // TIMESTAMP = 当前秒数；NONCE = 随机数值
            const TIMESTAMP = String(Math.floor(Date.now() / 1000));
            const NONCE = getRandomNonce();
            // SIGNATURE = HmacSHA256Hex(请求body字符串 + TIMESTAMP + NONCE)
            const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, JSON.stringify(body) + TIMESTAMP + NONCE);

            const json = await http.post('/login', body, {
                params: { TIMESTAMP, NONCE, SIGNATURE },
            });
            // 后端 CommonResponse 字段为 respCode/respMsg（camelCase），勿写成 resp_code。
            // 3003=用户名或密码错误（HTTP 200 + 业务码）、3002=登录参数错误，均以 respMsg 为准。
            if (!json || json.respCode !== OK || !json.data) throw busiError(json, '用户名或密码错误');
            // 后端 LoginSession 用户名字段为 loginName（非 userName）、签发时间为 issuedAt（非 genAt）
            const userName = json.data.loginName || username.trim();
            const generatedAt = Number(json.data.issuedAt) || Math.floor(Date.now() / 1000);
            const lifetime = Number(json.data.expiredLength) || 0;
            return {
                success: true,
                user: {
                    id: userName,
                    userName,
                    displayName: json.data.displayName || userName,
                    // 单位编码：会话 ID 前缀以此为准（与后端落库格式保持一致）
                    comCode: json.data.comCode || '',
                },
                token: json.data.token,
                expiresAt: lifetime > 0 ? (generatedAt + lifetime) * 1000 : null,
            };
        } catch (error) {
            throw new Error(error.message || '登录失败，请重试');
        }
    },

    /**
     * 验证已保存的令牌是否仍然有效（页面刷新恢复会话时调用）。
     * 后端没有专门的令牌校验接口，这里复用受保护的只读接口 GetSessions：
     * 校验登录态是否仍然有效（调 getSessions 探测）。
     * 令牌失效时后端回 HTTP 401 + respCode 3004（未携带 Token）/ 3005（Token 无效或过期），
     * http.js 会据此广播 `cclaw:session-expired`，调用方仍应先区分“鉴权失败”与“网络异常”。
     */
    async validateSession(token) {
        if (!token) return false;
        await this.getSessions(token);
        return true;
    },

    async logout(token) {
        await http.post('/logout', null, { headers: { AUTHORIZATION: token } });
        return { success: true };
    },

    /**
     * 获取当前登录用户的 Agents（智能体）列表。
     * - 后端通过 token 识别当前用户（owner），无需前端传用户标识。
     * - 遵循项目安全要求：GET 请求同样携带 TIMESTAMP / NONCE / SIGNATURE（防重放）。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @returns {Promise<Array<object>>} 后端返回的 Agent 原始对象数组
     */
    async getAgents(token) {
        if (!token) throw new Error('未登录，无法获取智能体列表');
        // 签名基于「请求内容 + TIMESTAMP + NONCE」；GET 无请求体，内容为空串
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, '' + TIMESTAMP + NONCE);

        const json = await http.get('/agents', {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        // 后端 CommonResponse 字段为 respCode/respMsg（camelCase）
        const data = ensureOk(json, '获取智能体列表失败');
        return Array.isArray(data) ? data : [];
    },

    /**
     * 获取当前登录用户的 Skills（技能）列表（对应后端 GetSkills）。
     * - 后端通过 token 识别当前用户（owner），无需前端传用户标识。
     * - 遵循项目安全要求：GET 请求同样携带 TIMESTAMP / NONCE / SIGNATURE（防重放）。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @returns {Promise<Array<object>>} 后端返回的 Skill 原始对象数组
     */
    async getSkills(token) {
        if (!token) throw new Error('未登录，无法获取技能列表');
        // 签名基于「请求内容 + TIMESTAMP + NONCE」；GET 无请求体，内容为空串
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, '' + TIMESTAMP + NONCE);

        const json = await http.get('/skills', {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        // 后端 CommonResponse 字段为 respCode/respMsg（camelCase）
        const data = ensureOk(json, '获取技能列表失败');
        return Array.isArray(data) ? data : [];
    },

    /**
     * 获取当前登录用户的会话主题列表（对应后端 ChatController.GetSessions）。
     * - 后端按 beginTimestamp 倒序返回，并限制为最近 15 条。
     * - 该路由在后端注册为 POST（见 service_main.SetupChatController），
     *   请求无请求体，签名内容为空串 + TIMESTAMP + NONCE。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @returns {Promise<Array<object>>} 后端返回的会话（TSession）原始对象数组
     */
    async getSessions(token) {
        if (!token) throw new Error('未登录，无法获取历史会话');
        // 签名基于「请求内容 + TIMESTAMP + NONCE」；无请求体，内容为空串
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, '' + TIMESTAMP + NONCE);

        const json = await http.post(CONFIG.SESSIONS_PATH, undefined, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        // 后端 CommonResponse 字段为 respCode/respMsg（camelCase）
        ensureOk(json, '获取历史会话失败');
        return Array.isArray(json?.data) ? json.data : [];
    },

    /**
     * 获取指定会话最近 N 轮的对话轮次（对应后端 ChatController.GetSessionTurns）。
     * - 后端按轮次序号升序返回最近 SessionLimitPage(=15) 轮。
     * - POST + 签名（签名内容为实际发送的 JSON 字符串 + TIMESTAMP + NONCE）。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @param {string} sessionId 会话标识（后端权威 SessionId）
     * @returns {Promise<Array<object>>} 轮次（TTurn）原始对象数组
     */
    async getSessionTurns(token, sessionId) {
        if (!token) throw new Error('未登录，无法获取会话记录');
        if (!sessionId) throw new Error('缺少会话标识');

        const body = JSON.stringify({ sessionId });
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, body + TIMESTAMP + NONCE);

        const json = await http.post(CONFIG.SESSION_TURNS_PATH, body, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        ensureOk(json, '获取会话记录失败');
        // 兼容三种返回形态：data 直接是数组 / { turns: [] } / { Turns: [] }
        const data = json?.data;
        if (Array.isArray(data)) return data;
        if (Array.isArray(data?.turns)) return data.turns;
        if (Array.isArray(data?.Turns)) return data.Turns;
        return [];
    },

    /**
     * 更新当前登录用户的一个 Agent（后端乐观锁，body 需携带 dVersion）。
     * - 遵循项目安全要求：POST 携带 TIMESTAMP / NONCE / SIGNATURE，认证头 AUTHORIZATION。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @param {object} agent TAgent 对象（含 dVersion 乐观锁）
     * @returns {Promise<object>} 后端 CommonResponse
     */
    async updateAgent(token, agent) {
        if (!token) throw new Error('未登录，无法保存智能体');
        // 签名基于「请求内容 + TIMESTAMP + NONCE」；内容为实际发送的 JSON 字符串
        const body = JSON.stringify(agent);
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, body + TIMESTAMP + NONCE);

        const json = await http.post('/agent/update', agent, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        ensureOk(json, '保存智能体失败');
        return json;
    },

    /**
     * 获取指定 Agent 的启动文件清单（仅元数据，不含文件内容）。
     * - 遵循项目安全要求：POST 携带 TIMESTAMP / NONCE / SIGNATURE，认证头 AUTHORIZATION。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @param {string} agentId 智能体 ID
     * @returns {Promise<Array<object>>} 启动文件列表（AgentDocument 数组）
     */
    async getStartupFiles(token, agentId) {
        if (!token) throw new Error('未登录，无法获取启动文件');
        const body = JSON.stringify({ agentId });
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, body + TIMESTAMP + NONCE);

        const json = await http.post('/agent/startupFiles', { agentId }, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        ensureOk(json, '获取启动文件失败');
        return Array.isArray(json?.data) ? json.data : [];
    },

    /**
     * 获取指定 Agent 指定启动文件的内容（文件名须命中后端启动文件白名单）。
     * - 遵循项目安全要求：POST 携带 TIMESTAMP / NONCE / SIGNATURE，认证头 AUTHORIZATION。
     * @param {string} token 登录令牌（AUTHORIZATION 请求头）
     * @param {string} agentId 智能体 ID
     * @param {string} fileName 启动文件名（如 AGENTS.md）
     * @returns {Promise<object>} 启动文件对象（AgentDocument，含 content）
     */
    async getStartupFile(token, agentId, fileName) {
        if (!token) throw new Error('未登录，无法获取启动文件');
        const body = JSON.stringify({ agentId, fileName });
        const TIMESTAMP = String(Math.floor(Date.now() / 1000));
        const NONCE = getRandomNonce();
        const SIGNATURE = await HmacSHA256Hex(CONFIG.SIGN_KEY, body + TIMESTAMP + NONCE);

        const json = await http.post('/agent/startupFile', { agentId, fileName }, {
            params: { TIMESTAMP, NONCE, SIGNATURE },
            headers: { AUTHORIZATION: token },
        });
        ensureOk(json, '获取启动文件内容失败');
        return json?.data || null;
    },

};
