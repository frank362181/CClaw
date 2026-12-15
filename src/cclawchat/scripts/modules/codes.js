/**
 * ============================================================
 * 前端业务码表（Frontend Business Codes）— 后端为唯一事实来源
 * ============================================================
 * 原则（务必遵守）：
 *  1. 前端**不猜码**：所有分支判断一律用本文件的常量，禁止在业务模块里写字面量
 *     （如 `code === 3005`、`status === 'plan.approval'`）。
 *  2. 前端**不编文案**：用户可见提示优先用后端 `respMsg` / SSE 的 `msg`；
 *     本文件的 `LOGIN_MSG` 等仅作网络异常、响应缺字段时的兜底。
 *  3. 码值来源：cclawservice/exception/*.go 的 `apperr.Kind.Code`，
 *     由 `exception/error_codes_test.go` + `error_codes_band_test.go` 锁定。
 *     后端码值一旦变更，测试会先失败，届时同步修改本文件。
 *
 * 域划分（基线 basic.ConstErrorMax = 2000）：
 *   3001..3005  用户/登录域   error_login.go
 *   3401        数据库域      error_database.go
 *   4001..4005  Agent 域      error_agent.go
 *   4501..4502  Harness 调用域 error_harness.go
 *   4601..4626  聊天域        error_harness.go（codeErrorHarnessChatBase = 4600）
 */

/* 成功码（CommonResponse.respCode） */
export const OK = 0;

/* ---------- 3001..3005 用户/登录域（error_login.go） ---------- */
export const LOGIN = {
    UN_AUTHORIZED: 3001,          // login.un_authorized       用户未认证
    PARAMETER: 3002,              // login.parameter           登录参数错误
    USER_PASSWORD_UNMATCH: 3003,  // login.user_password_unmatch 用户名或密码错误
    NON_TOKEN: 3004,              // login.non_token           未携带 Token
    INVALID_TOKEN: 3005,          // login.invalid_token       Token 无效/过期
};

/* ---------- 3401 数据库域（error_database.go） ---------- */
export const DATABASE = {
    QUERY: 3401,                  // database.query
};

/* ---------- 4001..4005 Agent 域（error_agent.go） ---------- */
export const AGENT = {
    PARAMETER: 4001,              // agent.parameter
    NOT_FOUND: 4002,              // agent.not_found
    CONFLICT: 4003,               // agent.conflict
    WORKSPACE: 4004,              // agent.workspace
    INTERNAL: 4005,               // agent.internal
};

/* ---------- 4501..4502 Harness 调用域（error_harness.go） ---------- */
export const HARNESS = {
    RUNTIME_CLIENT: 4501,         // harness.runtime_client
    PERMISSION_DENIED: 4502,      // harness.permission_denied
};

/* ---------- 4601..4626 聊天域（error_harness.go，基址 4600） ---------- */
export const CHAT = {
    PARAMETER: 4601,                    // chat.parameter
    AGENT_NOT_FOUND: 4602,              // chat.agent_not_found
    LLM: 4603,                          // chat.llm
    CANCELED: 4604,                     // chat.canceled
    NOT_ACTIVE: 4605,                   // chat.not_active
    BUSY: 4606,                         // chat.busy            同一会话已有进行中的轮次
    SERVER_BUSY: 4607,                  // chat.server_busy     服务端整体繁忙/达到并发上限
    TOOL_LOOP: 4608,                    // chat.tool_loop
    LLM_QUOTA: 4609,                    // chat.llm.quota
    RUN_TIMEOUT: 4610,                  // chat.run_timeout
    LLM_AUTH: 4611,                     // chat.llm.auth
    LLM_FORBIDDEN: 4612,                // chat.llm.forbidden
    LLM_NOT_FOUND: 4613,                // chat.llm.not_found
    LLM_INVALID_REQUEST: 4614,          // chat.llm.invalid_request
    LLM_RATE_LIMIT: 4615,               // chat.llm.rate_limit
    LLM_CONTENT_FILTER: 4616,           // chat.llm.content_filter
    AGENT_FILE_UNAVAILABLE: 4617,       // chat.agent_file_unavailable
    TOOL_EXECUTION_CONFIG: 4618,        // chat.tool_execution_config
    TOOL_ARG_INVALID: 4619,             // chat.tool_arg_invalid
    SANDBOX_EXECUTOR: 4620,             // chat.sandbox_executor
    TOOL_LOOP_GUARD: 4621,              // chat.tool_loop_guard
    TOOL_LOOP_EXCEEDED: 4622,           // chat.tool_loop_exceeded
    TOOL_EXECUTION_MIS_MATCHED: 4623,   // chat.tool_execution_mis_matched
    TOOL_EXECUTION_NO_RESULT: 4624,     // chat.tool_execution_no_result
    RESPONSE_TOO_LARGE: 4625,           // chat.response_too_large
    SESSION_OWNERSHIP: 4626,            // session.ownership
};

/* ---------- SSE status 事件的状态码（common/constant.go + plan_mode 下发点） ----------
   注意：后端 negotiation_event_sink.go 里还存在 `"plan.running:"`（带冒号）、
   `"plan done"` / `"plan skipped"`（带空格）这类非规范字面量，属后端待收敛项；
   前端只对**有语义分支**的状态用常量判断，其余仅原样展示 text。 */
export const STATUS = {
    PREPARING: 'preparing',            // ChatStatusPreparing 解析任务/准备上下文
    THINKING: 'thinking',              // ChatStatusThinking  思考中（等首 token）
    PLAN_PREVIEW: 'plan.preview',      // plan_mode_engine.go   计划摘要（人读）
    PLAN_DAG: 'plan.dag',              // plan_mode_engine.go   DAG（JSON 字符串）
    PLAN_TARGETS: 'plan.targets',      // plan_mode_engine.go   执行目标（JSON 字符串）
    PLAN_RESULT: 'plan.result',        // plan_mode_engine.go   执行结论（JSON 字符串：结论 + 问题清单）
    PLAN_NEGOTIATING: 'plan.negotiating', // plan_mode_engine.go
    PLAN_APPROVAL: 'plan.approval',    // chatting_service.go → OnPlanApproval
    // 单步执行进度：negotiation_event_sink.go → OnTask
    PLAN_TASK_RUNNING: 'plan.task.running',   // text = "<步骤名> 执行中..." 或心跳备注
    PLAN_TASK_DONE: 'plan.task.done',         // text = "<步骤名> 完成 (3 / 12)"
    // 完成但内容是占位符（生成失败已降级）：进度算完成，状态与文案必须与 done 区分，
    // 否则用户看到"完成 + 校验：通过"却拿到缺章节的报告
    PLAN_TASK_DEGRADED: 'plan.task.degraded', // text = "<步骤名> 降级 (3 / 12)"
    PLAN_TASK_SKIPPED: 'plan.task.skipped',   // text = "<步骤名> 跳过"
};

/* ---------- SSE notice 事件的 code / level（common/constant.go） ---------- */
export const NOTICE = {
    TRUNCATED: 'truncated',                       // ChatNoticeTruncated    达到输出长度上限
    CONTENT_FILTER: 'content_filter',             // ChatNoticeContentFilter 内容安全拦截
    INCOMPLETE: 'incomplete',                     // ChatNoticeIncomplete   流中途中断
    // 用户主动取消（拒绝审批/主动中断）/ 审批等待超时：都是正常流程，
    // 与 incomplete（回答可能不完整）分开，避免把取消算成异常
    CANCELED: 'canceled',                         // ChatNoticeCanceled     用户主动取消
    APPROVAL_TIMEOUT: 'approval_timeout',         // ChatNoticeApprovalTimeout 审批超时自动取消
    NEGOTIATION_DEGRADE: 'negotiation_degrade',   // ChatNoticeNegotiationDegrade plan → simple
    CHAT_ERROR: 'chat_error',                     // ChatNoticeError        附加错误说明
    THINKING_TIMEOUT: 'thinking_timeout',         // ChatNoticeThinkingTimeout
    TOOL_LOOP_GUARD: 'tool_loop_guard',           // ChatNoticeToolLoopGuard
    NOT_RECORDED: 'not_recorded',                 // ChatNoticeNotRecorded  会话归属校验失败
};

export const NOTICE_LEVEL = {
    ERROR: 'error',   // ChatNoticeLevelError：用户可自行处理的错误（欠费/密钥/合规）
};

/* ---------- 分类判定（供统一错误处理复用） ---------- */

/* 需要重新登录的码：未认证 / 未携带 Token / Token 无效（后端均以 HTTP 401 应答） */
const REAUTH_CODES = new Set([LOGIN.UN_AUTHORIZED, LOGIN.NON_TOKEN, LOGIN.INVALID_TOKEN]);

/* 可重试的码：同会话忙、服务端忙、LLM 限流 —— 稍后重试即可，不必登出也不必清空输入 */
const RETRYABLE_CODES = new Set([
    CHAT.BUSY,
    CHAT.SERVER_BUSY,
    CHAT.LLM_RATE_LIMIT,
    CHAT.RUN_TIMEOUT,
    DATABASE.QUERY,
]);

/* 用户主动中断（不是错误，UI 不应标红） */
const CANCELED_CODES = new Set([CHAT.CANCELED]);

export function isReauthCode(code) {
    return REAUTH_CODES.has(Number(code));
}

export function isRetryableCode(code) {
    return RETRYABLE_CODES.has(Number(code));
}

export function isCanceledCode(code) {
    return CANCELED_CODES.has(Number(code));
}

/* ---------- 兜底文案（仅在响应缺 respMsg / 网络异常时使用） ---------- */
const FALLBACK_MSG = {
    [LOGIN.UN_AUTHORIZED]: '用户未认证，请登录',
    [LOGIN.PARAMETER]: '登录参数错误',
    [LOGIN.USER_PASSWORD_UNMATCH]: '用户名或密码错误',
    [LOGIN.NON_TOKEN]: '登录状态缺失，请重新登录',
    [LOGIN.INVALID_TOKEN]: '登录已过期，请重新登录',
    [CHAT.BUSY]: '上一条消息仍在处理中，请稍候再试',
    [CHAT.SERVER_BUSY]: '服务繁忙，请稍后重试',
    [CHAT.CANCELED]: '已取消本轮回答',
    [CHAT.SESSION_OWNERSHIP]: '该会话不属于当前用户',
};

/**
 * 由后端 CommonResponse / SSE error 载荷构造带业务码的 Error。
 * @param {object} payload 后端载荷（需含 respCode/respMsg 或 code/msg）
 * @param {string} [fallbackMsg] 载荷无文案时的兜底
 * @returns {Error} err.code=业务码（缺失为 null）、err.retryable / err.reauth / err.canceled
 */
export function busiError(payload, fallbackMsg) {
    const raw = payload && typeof payload === 'object' ? payload : {};
    const code = typeof raw.respCode === 'number' ? raw.respCode
        : (typeof raw.code === 'number' ? raw.code : null);
    const msg = raw.respMsg || raw.msg || FALLBACK_MSG[code] || fallbackMsg || '请求失败';
    const err = new Error(msg);
    err.code = code;
    err.reauth = isReauthCode(code);
    err.retryable = isRetryableCode(code);
    err.canceled = isCanceledCode(code);
    err.notify = raw.notify === true;
    return err;
}

/**
 * 统一校验 CommonResponse：非 0 直接抛出带码的 Error，成功则原样返回 data。
 * 这是「以后端码值为准」的唯一判断入口，勿再手写 `respCode !== 0`。
 * @param {object} json 后端响应
 * @param {string} [fallbackMsg] 缺文案时的兜底
 * @returns {*} json.data（可能为 undefined）
 */
export function ensureOk(json, fallbackMsg) {
    const code = json && typeof json.respCode === 'number' ? json.respCode : null;
    if (code !== null && code !== OK) throw busiError(json, fallbackMsg);
    return json?.data;
}
