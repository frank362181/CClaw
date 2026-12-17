/**
 * ============================================================
 * 聊天页组件控制器 (ChatPage)
 * ============================================================
 * 高内聚：仅负责聊天页视图（历史会话抽屉 / 消息 / 输入区）的渲染与交互。
 * 低耦合：不直接依赖 App，通过注入回调与外部协作（会话切换 / 删除由 App 落库）。
 */

import { State } from './state.js';
import { API } from './api.js';
import { NOTICE_LEVEL, STATUS } from './codes.js';
import { getInitials, formatTime, formatDate, truncate, escapeHtml } from '../utils/helper.js';

// 发送/中断按钮图标:使用内联 SVG 而非文本字形(➤/⏹ + 变体选择符),
// 避免 Safari 等系统把字形按 emoji 绘制(带背景的彩色方块/箭头),出现"覆盖一层图标"的观感。
const ICON_SEND = '<svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor" aria-hidden="true"><path d="M2.01 21L23 12 2.01 3 2 10l15 2-15 2z"/></svg>';
const ICON_INTERRUPT = '<svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor" aria-hidden="true"><path d="M6 6h12v12H6z"/></svg>';

// 历史会话抽屉：只展示最近 15 条（与后端 SessionLimitPage 一致）
const HISTORY_LIMIT = 15;

// 会话历史轮次：只展示最近 15 轮（与后端 SessionLimitPage 一致）
const TURNS_LIMIT = 15;

// 轮次状态（与后端 TurnStatus* 对齐）
// 0=正常 1=中断且无产出 2=中断但有部分产出 3=助手记录未落盘
const TURN_INTERRUPTED = new Set([1, 2, 3]);

// 中断来源（与后端 Interrupt* 对齐）
const INTERRUPT_REASON_TEXT = {
    0: '',
    1: '用户中断',
    2: '客户端断开',
    3: '运行超时',
    4: '上游流被取消',
    5: '上游/流错误',
    6: '已中断（来源未知）',
};

// 空状态默认提示语（服务端会话本地无缓存时会被替换为说明文案）
const DEFAULT_EMPTY_HINT = '在下方输入消息，AI 助手将为您提供智能回复';
const REMOTE_SESSION_HINT = '该会话暂无本地消息；继续发送将续写在同一会话中。';

export const ChatPage = {
    comp: null,
    els: {},
    _sessions: null,     // 后端返回的会话主题（null=尚未加载）
    _sessionsError: '',  // 加载失败原因（非空时降级为本地会话）
    _sessionsReqId: 0,   // 请求序号，用于丢弃过期响应

    /**
     * 初始化组件
     * @param {object} comp 组件实例（mountComponent 返回）
     * @param {{ onSend?: Function, onNewChat?: Function, onClearChat?: Function,
     *           onSelectConversation?: Function, onDeleteConversation?: Function }} handlers
     */
    init(comp, handlers = {}) {
        this.comp = comp;
        this.handlers = handlers;
        this.els = {
            chatPage: comp.query('#chatPage'),
            messageList: comp.query('#messageList'),
            emptyState: comp.query('#emptyState'),
            chatInput: comp.query('#chatInput'),
            btnSend: comp.query('#btnSend'),
            btnNewChat: comp.query('#btnNewChat'),
            btnClearChat: comp.query('#btnClearChat'),
            chatTitle: comp.query('#chatTitle'),
            chatAgent: comp.query('#chatAgent'),
            // 历史会话抽屉
            btnHistory: comp.query('#btnHistory'),
            historyDrawer: comp.query('#historyDrawer'),
            historyOverlay: comp.query('#historyOverlay'),
            historyList: comp.query('#historyList'),
            btnHistoryClose: comp.query('#btnHistoryClose'),
        };

        // 输入区自适应高度 + 发送按钮状态
        this.els.chatInput.addEventListener('input', () => {
            this.els.chatInput.style.height = 'auto';
            this.els.chatInput.style.height = Math.min(this.els.chatInput.scrollHeight, 160) + 'px';
            this.updateSendButton();
        });

        // 回车发送（Shift+Enter 换行）
        this.els.chatInput.addEventListener('keydown', (e) => {
            if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                handlers.onSend?.();
            }
            this.updateSendButton();
        });

        // 工具栏按钮：流式中发送按钮变为中断按钮，点击中断；平时点击发送
        this.els.btnSend.addEventListener('click', () => {
            if (State.isStreaming) {
                handlers.onInterrupt?.();
            } else {
                handlers.onSend?.();
            }
        });
        this.els.btnNewChat.addEventListener('click', () => handlers.onNewChat?.());
        this.els.btnClearChat.addEventListener('click', () => handlers.onClearChat?.());

        // 历史会话抽屉：打开 / 关闭 / 新建 / 切换 / 删除
        this.els.btnHistory.addEventListener('click', () => this.toggleHistory());
        this.els.btnHistoryClose.addEventListener('click', () => this.closeHistory());
        this.els.historyOverlay.addEventListener('click', () => this.closeHistory());
        this.els.historyList.addEventListener('click', (e) => {
            const del = e.target.closest('[data-conv-delete]');
            if (del) {
                e.stopPropagation();
                handlers.onDeleteConversation?.(del.dataset.convDelete);
                return;
            }
            const item = e.target.closest('[data-conv-id]');
            if (item) handlers.onSelectConversation?.(item.dataset.convId, item.dataset.convTitle || '', item.dataset.convAgent || '');
        });
        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape' && this.isHistoryOpen()) this.closeHistory();
        });
    },

    show() {
        // 宿主元素（主界面右侧 40% 分栏）与内部页面一起显示
        this.comp.el.style.display = 'flex';
        this.els.chatPage.style.display = 'flex';
        requestAnimationFrame(() => {
            this.els.chatPage.classList.add('active');
        });
    },

    hide() {
        this.closeHistory();
        this.els.chatPage.classList.remove('active');
        this.els.chatPage.style.display = 'none';
        this.comp.el.style.display = 'none';
    },



    renderMessages(conv) {
        const container = this.els.messageList;
        const empty = this.els.emptyState;
        this._clearTurns(); // 实时消息渲染时移除历史轮次视图
        this._stopAllToolTimers(); // 重渲染会重建工具卡片，旧计时器同步失效

        if (!conv || !conv.messages || conv.messages.length === 0) {
            container.querySelectorAll('.message').forEach(el => el.remove());
            empty.style.display = 'flex';
            this.setEmptyStateHint(conv?.placeholder ? REMOTE_SESSION_HINT : '');
            return;
        }

        empty.style.display = 'none';
        container.querySelectorAll('.message').forEach(el => el.remove());

        const fragment = document.createDocumentFragment();
        conv.messages.forEach(msg => {
            const isUser = msg.role === 'user';
            const div = document.createElement('div');
            div.className = `message ${isUser ? 'user' : 'assistant'}`;
            div.dataset.msgId = msg.id;

            const avatar = document.createElement('div');
            avatar.className = 'avatar';
            avatar.textContent = isUser ? (State.user ? getInitials(State.user.username) : 'U') : 'AI';

            const bubbleWrap = document.createElement('div');
            bubbleWrap.style.display = 'flex';
            bubbleWrap.style.flexDirection = 'column';
            bubbleWrap.style.maxWidth = '100%';

            const bubble = document.createElement('div');
            bubble.className = 'bubble';

            if (isUser) {
                bubble.innerHTML = msg.content.replace(/\n/g, '<br/>');
            } else {
                // 计划卡片放在最前：先看"要做什么/要多久"，再看思考、工具与正文
                if (msg.plan && (msg.plan.preview || msg.plan.dag || msg.plan.approval || msg.plan.result)) {
                    const card = this._makePlanCard(msg.plan, msg.id);
                    if (card) {
                        bubble.appendChild(card);
                        this._bindPlanApproval(card, msg.id, msg.plan);
                    }
                }

                // 思考过程块(会话内存中存在时渲染;默认折叠展示)
                if (msg.reasoningText) {
                    const rw = document.createElement('details');
                    rw.className = 'reasoning-wrap';
                    const summary = document.createElement('summary');
                    summary.textContent = `${State.agentEmoji || '🤖'} 思考过程`;
                    const textEl = document.createElement('div');
                    textEl.className = 'reasoning-text';
                    textEl.innerHTML = this._escapeHtml(msg.reasoningText).replace(/\n/g, '<br/>');
                    rw.appendChild(summary);
                    rw.appendChild(textEl);
                    bubble.appendChild(rw);
                }

                // 工具调用记录(会话内存中存在时渲染;重渲染为终态展示)
                if (Array.isArray(msg.toolLog) && msg.toolLog.length) {
                    const tl = document.createElement('div');
                    tl.className = 'tool-list';
                    msg.toolLog.forEach(t => {
                        const phaseClass = t.phase === 'done' ? 'done' : (t.phase === 'error' ? 'error' : 'pending');
                        const statusText = { intent: '⏳ 等待执行', running: '⟳ 执行中…', done: '✓ 完成', error: '✗ 失败' }[t.phase] || '';
                        const it = document.createElement('div');
                        it.className = `tool-item ${phaseClass}`;
                        const header = document.createElement('div');
                        header.className = 'tool-header';
                        header.innerHTML = `<span class="tool-icon">⚙️</span><span class="tool-name">${this._escapeHtml(t.name)}</span><span class="tool-status">${this._escapeHtml(statusText)}</span>`;
                        it.appendChild(header);
                        if (t.detail) {
                            const detail = document.createElement('div');
                            detail.className = 'tool-detail';
                            detail.textContent = t.detail;
                            it.appendChild(detail);
                        }
                        tl.appendChild(it);
                    });
                    bubble.appendChild(tl);
                }

                // 状态槽：仅在"本轮仍在进行且尚无正文"时恢复，且与正文槽物理分离
                const statusEl = document.createElement('div');
                statusEl.className = 'stream-status';
                statusEl.hidden = true;
                if (!msg.content && msg.statusText && State.isStreaming) {
                    // 全量重渲染（切换会话/抽屉开合）时依据暂存的 statusText 恢复 thinking 指示。
                    // 注意：只写状态槽，绝不写 content —— 否则会与正文互相覆盖。
                    statusEl.innerHTML = `<span class="thinking-indicator"></span><span class="thinking-text">${this._escapeHtml(msg.statusText)}</span>`;
                    statusEl.hidden = false;
                    div.classList.add('streaming');
                }
                bubble.appendChild(statusEl);

                const contentEl = document.createElement('span');
                contentEl.className = 'stream-content';
                contentEl.innerHTML = (msg.content || '').replace(/\n/g, '<br/>');
                // 结构化结论卡片已完整呈现结论与问题清单时，正文槽是同一份摘要，隐藏避免重复
                if (msg.plan?.result) contentEl.hidden = true;
                bubble.appendChild(contentEl);
                if (div.classList.contains('streaming')) {
                    bubble.appendChild(this._makeCursor());
                }
                // 收尾提示(truncated/content_filter/incomplete):独立于回答内容的警示行
                if (Array.isArray(msg.notices) && msg.notices.length) {
                    const nl = document.createElement('div');
                    nl.className = 'notice-list';
                    msg.notices.forEach(n => {
                        // level 取自后端 ChatNoticeLevelError（codes.js NOTICE_LEVEL），不猜字面量
                        const alert = n.level === NOTICE_LEVEL.ERROR;
                        const it = document.createElement('div');
                        it.className = alert ? 'stream-notice alert-error' : 'stream-notice';
                        it.textContent = `${alert ? '⛔' : '⚠️'} ${n.msg || ''}`;
                        nl.appendChild(it);
                    });
                    bubble.appendChild(nl);
                }
                if (msg.interrupted) {
                    bubble.appendChild(this._makeInterruptedTag());
                }

                // 本轮耗时：紧贴计划卡片下方；没有卡片时作为气泡页脚（在正文/提示之后）
                if (msg.timing && typeof msg.timing === 'object') {
                    const timingEl = this._makeTimingEl(msg.timing);
                    const cardEl = bubble.querySelector('.plan-card');
                    if (cardEl) cardEl.insertAdjacentElement('afterend', timingEl);
                    else bubble.appendChild(timingEl);
                }
            }

            const time = document.createElement('div');
            time.className = 'timestamp';
            time.textContent = formatTime(msg.timestamp);

            bubbleWrap.appendChild(bubble);
            bubbleWrap.appendChild(time);

            if (isUser) {
                div.appendChild(bubbleWrap);
                div.appendChild(avatar);
            } else {
                div.appendChild(avatar);
                div.appendChild(bubbleWrap);
            }

            fragment.appendChild(div);
        });

        container.appendChild(fragment);
        this.scrollToBottom();
    },

    appendStreamingMessage(convId, msgId) {
        const container = this.els.messageList;
        const empty = this.els.emptyState;
        empty.style.display = 'none';

        const existing = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (existing) existing.remove();

        const div = document.createElement('div');
        div.className = 'message assistant streaming';
        div.dataset.msgId = msgId;

        const avatar = document.createElement('div');
        avatar.className = 'avatar';
        avatar.textContent = 'AI';

        const bubbleWrap = document.createElement('div');
        bubbleWrap.style.display = 'flex';
        bubbleWrap.style.flexDirection = 'column';
        bubbleWrap.style.maxWidth = '100%';

        const bubble = document.createElement('div');
        bubble.className = 'bubble';
        const statusEl = document.createElement('div');
        statusEl.className = 'stream-status';
        statusEl.hidden = true;
        bubble.appendChild(statusEl);
        const contentEl = document.createElement('span');
        contentEl.className = 'stream-content';
        bubble.appendChild(contentEl);
        bubble.appendChild(this._makeCursor());

        const time = document.createElement('div');
        time.className = 'timestamp';
        time.textContent = formatTime(Date.now());

        bubbleWrap.appendChild(bubble);
        bubbleWrap.appendChild(time);

        div.appendChild(avatar);
        div.appendChild(bubbleWrap);

        container.appendChild(div);
        this.scrollToBottom();
        return bubble;
    },

    /* ========== 流式气泡的「状态槽」与「正文槽」 ==========
       两个槽位必须物理分离：
         .stream-status  只承载流程状态（思考中 / 计划预览 / 第 N 步执行中…），会被反复覆盖；
         .stream-content 只承载回答正文，一旦有字节写入就不允许被状态抹掉。
       历史 bug：两者共用 .stream-content 且都用 innerHTML 覆盖，导致
         ① 每来一个状态就把上一条状态冲掉（步骤信息只留最后一条）
         ② 正文开始输出后再来状态，会把已显示的回答整段清空。 */

    /** 取状态槽；不存在则按 DOM 顺序（reasoning / tools 之后、正文之前）就地补建 */
    _ensureStreamStatus(bubble) {
        let slot = bubble.querySelector('.stream-status');
        if (slot) return slot;

        slot = document.createElement('div');
        slot.className = 'stream-status';
        slot.hidden = true;
        const contentEl = bubble.querySelector('.stream-content');
        bubble.insertBefore(slot, contentEl || null);
        return slot;
    },

    /** 写状态槽；正文槽完全不动 */
    _setStreamStatus(bubble, statusText) {
        const slot = this._ensureStreamStatus(bubble);
        const text = String(statusText || '').trim();
        if (!text) {
            this._clearStreamStatus(bubble);
            return;
        }

        const indicator = document.createElement('span');
        indicator.className = 'thinking-indicator';
        const label = document.createElement('span');
        label.className = 'thinking-text';
        label.textContent = text;

        slot.innerHTML = '';
        slot.appendChild(indicator);
        slot.appendChild(label);
        slot.hidden = false;
    },

    /** 清空状态槽（正文到达 / 收尾 / 出错时调用） */
    _clearStreamStatus(bubble) {
        const slot = bubble?.querySelector('.stream-status');
        if (!slot) return;
        slot.innerHTML = '';
        slot.hidden = true;
    },

    /* ========== 计划卡片（Plan Card） ==========
       回答投资人的两个问题：**干什么**（有哪些步骤、依赖什么）、**要多久**（预计耗时 / 关键路径）。
       数据来源（后端 plan_mode_engine.PreviewPlan → 两个 status 事件）：
         plan.preview : 一句话摘要（纯文本，含步骤数/波次/tokens/材料/预计耗时）
         plan.dag     : PlanDAG 的 JSON 字符串（tasks[]/waveCount/estTokens/estLatencyMs/criticalPathMs/...）
       设计要点：
         - 卡片是**常驻节点**，与状态槽/正文槽并列，不参与覆盖；
         - 渲染幂等：每次数据变化整块重建，折叠状态单独记忆，避免闪烁；
         - 只做"看得懂"，不做交互依赖：失败降级时（无 DAG）就只显示摘要一行。 */


    /** 从 State 里按 msgId 反查消息（计划卡片需要完整数据，不只是渲染参数） */
    _findMessageById(msgId) {
        for (const conv of State.conversations) {
            const msg = conv?.messages?.find(item => item.id === msgId);
            if (msg) return msg;
        }
        return null;
    },

    /** 毫秒 → 人读耗时（45s / 2m10s / 1h05m） */
    _formatDuration(ms) {
        const total = Math.max(0, Math.round(Number(ms) || 0) / 1000);
        if (total < 60) return `${Math.round(total)}s`;
        const m = Math.floor(total / 60);
        const s = Math.round(total % 60);
        if (m < 60) return s ? `${m}m${String(s).padStart(2, '0')}s` : `${m}m`;
        const h = Math.floor(m / 60);
        return `${h}h${String(m % 60).padStart(2, '0')}m`;
    },

    /** 纯计时展示（"3m 35s"）：从计划开始执行算起的墙钟时间，不做四舍五入到分钟 */
    _formatElapsed(ms) {
        const secs = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
        return `${Math.floor(secs / 60)}m ${secs % 60}s`;
    },

    _formatTokens(n) {
        const num = Number(n) || 0;
        if (num >= 1000) return `${Math.round(num / 100) / 10}k`;
        return String(num);
    },

    _formatBytes(bytes) {
        const num = Number(bytes) || 0;
        if (num <= 0) return '';
        if (num >= 1024 * 1024) return `${(num / 1024 / 1024).toFixed(1)} MB`;
        if (num >= 1024) return `${Math.round(num / 1024)} KB`;
        return `${num} B`;
    },

    /**
     * 单节点展示名：后端给的 label（Title）> 章节名 > 动作 > id。
     * label 由后端 GetTaskLabel 统一产出（章节标题 > SKILL.md 的 title），
     * 前端不再自己拼，避免把 evaluate/npa_ingest 这类机器名显示给用户。
     */
    _planNodeLabel(task) {
        const label = String(task?.label || '').trim();
        if (label) return label;
        return String(task?.section || task?.title || task?.action || task?.id || '步骤');
    },

    /**
     * 渲染/刷新计划卡片（幂等）。
     * @param {string} msgId 流式消息 id
     */
    renderPlanCard(msgId) {
        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl) {
            // 静默 return 会让"计划卡片整块不出现"变成一个无法定位的现象（历史会话/换会话模式下 msgId 可能对不上）
            console.warn('[Plan] 找不到消息节点，计划卡片未渲染：', msgId);
            return;
        }
        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) {
            console.warn('[Plan] 消息节点缺少 .bubble，计划卡片未渲染：', msgId);
            return;
        }

        const msg = this._findMessageById(msgId);
        if (!msg?.plan || (!msg.plan.preview && !msg.plan.dag && !msg.plan.approval && !msg.plan.result)) return;

        // 首次拿到计划即视为"开始执行"，用于卡片右侧的实时计时。
        // 写完时间戳要重新取一次 plan：State 用的是不可变替换，老引用上拿不到 startedAt。
        this._markPlanStarted(msgId);
        this._markPlanFinished(msgId);
        const plan = this._findMessageById(msgId)?.plan || msg.plan;

        const existing = bubble.querySelector('.plan-card');
        const card = this._makePlanCard(plan, msgId);
        if (!card) return;

        // 卡片固定为气泡的第一块内容（"先看要做什么，再看过程与正文"）。
        // 不依赖 replaceWith 的原地语义：工具卡/思考块可能先于卡片插入，必须在每次重建时归位。
        if (existing) existing.remove();
        bubble.insertBefore(card, bubble.firstChild);

        this._bindPlanApproval(card, msgId, plan);
        if (!this._planFinished(plan)) this._ensurePlanTicker();
        this.scrollToBottom();
    },

    /** 计划是否已跑完（用于冻结计时器） */
    _planFinished(plan) {
        // 已收到执行结论 = 本轮已结束（即使有步骤未派发、进度没跑满）
        if (plan?.result && typeof plan.result === 'object') return true;

        const progress = plan?.progress || {};
        const total = Number(progress.total) || 0;
        return total > 0 && Number(progress.done) >= total;
    },

    /** 记录"开始执行"的时刻（只记一次；刷新/重放历史时不会重置） */
    _markPlanStarted(msgId) {
        const plan = this._findMessageById(msgId)?.plan;
        if (!plan || Number(plan.startedAt)) return;

        // 审批未决时不算"开始执行"：真正的起点是用户点"执行"的那一刻
        const approval = plan.approval;
        if (approval && typeof approval === 'object' && !approval.decided) return;

        State.updateMessagePlan(this._currentConvIdOf(msgId), msgId, { startedAt: Date.now() });
    },

    /** 记录"执行结束"的时刻，让计时器冻结在收尾瞬间 */
    _markPlanFinished(msgId) {
        const plan = this._findMessageById(msgId)?.plan;
        if (!plan || Number(plan.finishedAt)) return;
        if (!this._planFinished(plan)) return;

        State.updateMessagePlan(this._currentConvIdOf(msgId), msgId, { finishedAt: Date.now() });
    },

    /**
     * 秒级计时 ticker：只更新 .plan-elapsed 的文本，不重建卡片（重建会打断用户的展开/视图选择）。
     * 没有卡片在跑时自动停表，避免后台空转。
     */
    _ensurePlanTicker() {
        if (this._planTicker) return;

        this._planTicker = setInterval(() => {
            const nodes = this.els.messageList?.querySelectorAll('.plan-elapsed') || [];
            if (!nodes.length) {
                clearInterval(this._planTicker);
                this._planTicker = null;
                return;
            }

            let live = 0;
            nodes.forEach(node => {
                const plan = this._findMessageById(node.getAttribute('data-plan-elapsed'))?.plan;
                const startedAt = Number(plan?.startedAt) || 0;
                if (!startedAt) return;

                const finishedAt = Number(plan.finishedAt) || 0;
                if (!finishedAt) live++;
                node.textContent = this._formatElapsed((finishedAt || Date.now()) - startedAt);
            });

            // 所有卡片都已收尾：停表（下次有新计划时 renderPlanCard 会重新拉起）
            if (!live) {
                clearInterval(this._planTicker);
                this._planTicker = null;
            }
        }, 1000);
    },

    /**
     * 构建计划卡片元素（纯函数式：只依赖 plan 数据 + 折叠状态）。
     * @param {object} plan {preview, dag, progress}
     * @param {string} [msgId] 提供时启用折叠交互
     * @returns {HTMLElement|null}
     */
    /* ---------- 视图切换：列表 / 依赖图 / 审计表格 ---------- */

    _planViewOf(msgId) {
        if (!this._planViews) this._planViews = new Map();
        return (msgId && this._planViews.get(msgId)) || 'list';
    },

    /** 单节点运行态（来自结构化 plan.task 事件）；缺省表示"未开始" */
    _planNodeStateOf(plan, taskId) {
        const states = plan?.nodeStates;
        return (states && states[taskId]) || null;
    },

    /** 后端 plan task status → 徽标（文案 + 样式类） */
    _planStatusBadge(status) {
        switch (String(status || '')) {
            case 'running': return { cls: 'is-running', text: '执行中' };
            case 'succeeded': return { cls: 'is-done', text: '完成' };
            // 降级：步骤跑完了但内容是占位符（需人工补写），不能显示成"完成"
            case 'degraded': return { cls: 'is-degraded', text: '降级' };
            case 'failed': return { cls: 'is-failed', text: '失败' };
            case 'timeout': return { cls: 'is-failed', text: '超时' };
            case 'skipped': return { cls: 'is-skipped', text: '跳过' };
            case 'blocked': return { cls: 'is-blocked', text: '阻塞' };
            case 'canceled': return { cls: 'is-skipped', text: '取消' };
            default: return { cls: '', text: '' };
        }
    },

    /** 视图一：分层列表（默认，读"第几批、每批几步、卡在哪一步"最直观） */
    /**
     * 列表"状态"列：圆点 + title。
     * 颜色语义：完成=蓝、执行中=绿、失败/超时=红、阻塞=橙、降级=黄、跳过/取消=灰。
     * 降级(成功但内容是占位符)单独用黄色实心圆,与阻塞(橙)区分。
     * 未开始（无状态）返回 "-"。
     */
    _planStateDot(status, badge) {
        const map = {
            succeeded: ['is-done', '完成'],
            running: ['is-running', '执行中'],
            failed: ['is-failed', '失败'],
            timeout: ['is-failed', '超时'],
            blocked: ['is-blocked', '阻塞'],
            degraded: ['is-degraded', '降级'],
            skipped: ['is-skipped', '跳过'],
            canceled: ['is-skipped', '取消'],
        };

        const entry = map[String(status || '')];
        if (!entry) return '-';

        const [cls, text] = entry;
        const title = status === 'failed' || status === 'timeout'
            ? (badge?.text || text)
            : text;

        return `<span class="plan-dot ${cls}" title="${this._escapeHtml(title)}"></span>`;
    },

    /**
     * 视图一：分层列表（默认）。
     * 表格化按列对齐：步骤 / 类型 / 预计 / 实际 / 状态 / 路径。
     * - 「第 N 步」保留为波次分组行（通栏）
     * - 状态列紧邻「路径」列左侧：完成=蓝点、执行中=绿点，其它状态保留文字（失败/阻塞必须可读）
     * - 「路径」列只有 ✓ 表示该步在关键路径上
     * - 修复轮次 / 工具次数属低频信息，作为步骤名后缀的小标记，不单独占列（气泡宽度有限）
     */
    _renderPlanList(tasks, plan) {
        const waves = new Map();
        tasks.forEach(task => {
            const depth = Number(task?.depth) || 0;
            if (!waves.has(depth)) waves.set(depth, []);
            waves.get(depth).push(task);
        });

        const COL = 6; // 列数，波次行用 colspan 通栏

        const body = [...waves.keys()].sort((a, b) => a - b).map((depth, idx) => {
            const rows = waves.get(depth).map(task => {
                const st = this._planNodeStateOf(plan, task.id) || {};
                const badge = this._planStatusBadge(st.status);

                const hint = [
                    Array.isArray(task?.needs) && task.needs.length ? `依赖：${task.needs.join('、')}` : '',
                    task?.produces ? `产物：${task.produces}` : '',
                    st.artifact ? `已产出：${st.artifact}` : '',
                    st.gatePass === true ? '校验：通过' : (st.gatePass === false ? '校验：未通过' : ''),
                    // tries 来自 planState.Round+1，语义是"第几轮修复"，不是"重试了几次"
                    st.tries > 1 ? `第 ${st.tries} 轮修复` : '',
                    st.toolCalls ? `工具调用 ${st.toolCalls} 次` : '',
                    st.error ? `错误：${st.error}` : '',
                ].filter(Boolean).join(' · ');

                // 状态列只用实心圆点（列很窄，气泡宽度有限）：
                // 完成=蓝、执行中=绿；失败/阻塞/跳过按语义给红/橙/灰，文字放在 title 里
                const stateHtml = this._planStateDot(st.status, badge);

                const marks = [];
                if (st.tries > 1) marks.push(`<span class="plan-step__mark" title="第 ${st.tries} 轮修复">${st.tries} 轮</span>`);
                if (st.toolCalls) marks.push(`<span class="plan-step__mark" title="工具调用 ${st.toolCalls} 次">⚙${st.toolCalls}</span>`);
                if (task?.conditional || task?.when) marks.push('<span class="plan-step__cond" title="条件步骤：不满足条件时跳过">条件</span>');

                return `<tr class="plan-step${badge.cls ? ' ' + badge.cls : ''}" title="${this._escapeHtml(hint)}">
                    <td class="plan-step__label">${this._escapeHtml(this._planNodeLabel(task))}${marks.join('')}</td>
                    <td class="plan-step__kind">${task?.kind && task.kind !== 'unknown' ? this._escapeHtml(String(task.kind)) : '-'}</td>
                    <td class="plan-step__num">${task?.estMs ? this._formatDuration(task.estMs) : '-'}</td>
                    <td class="plan-step__num">${st.elapsedMs ? this._formatDuration(st.elapsedMs) : '-'}</td>
                    <td class="plan-step__state">${stateHtml}</td>
                    <td class="plan-step__critical">${task?.critical ? '✓' : ''}</td>
                </tr>`;
            }).join('');

            return `<tr class="plan-wave-row"><td colspan="${COL}">
                    <span class="plan-wave-title">第 ${idx + 1} 步${depth ? `（并行层 ${depth}）` : ''}</span>
                </td></tr>${rows}`;
        }).join('');

        return `<div class="plan-steps-wrap">
            <table class="plan-steps">
                <thead>
                    <tr>
                        <th class="plan-steps__th-label">步骤</th>
                        <th class="plan-steps__th-kind">类型</th>
                        <th class="plan-steps__th-num">预计</th>
                        <th class="plan-steps__th-num">实际</th>
                        <th class="plan-steps__th-state">状态</th>
                        <th class="plan-steps__th-critical">路径</th>
                    </tr>
                </thead>
                <tbody>${body}</tbody>
            </table>
        </div>`;
    },

    /**
     * 视图二：DAG 依赖图（内联 SVG，无第三方库、无构建）。
     * 布局：depth → 列（左→右），同层按声明顺序 → 行；边由 produces → needs 反查得出。
     * 视觉：关键路径描边加重；节点按运行态着色；超过可视高度时容器内滚动。
     */
    _renderPlanGraph(tasks, plan) {
        if (!tasks.length) return '';

        const COL_W = 210, ROW_H = 52, NODE_W = 176, NODE_H = 34, PAD = 10;
        const byDepth = new Map();
        tasks.forEach(task => {
            const depth = Number(task?.depth) || 0;
            if (!byDepth.has(depth)) byDepth.set(depth, []);
            byDepth.get(depth).push(task);
        });

        const pos = new Map(); // taskId -> {x, y}
        let maxRows = 0;
        [...byDepth.keys()].sort((a, b) => a - b).forEach(depth => {
            const col = byDepth.get(depth);
            maxRows = Math.max(maxRows, col.length);
            col.forEach((task, row) => {
                pos.set(task.id, { x: PAD + depth * COL_W, y: PAD + row * ROW_H });
            });
        });
        const maxDepth = Math.max(...[...byDepth.keys()]);
        const width = PAD * 2 + maxDepth * COL_W + NODE_W;
        const height = PAD * 2 + Math.max(1, maxRows) * ROW_H;

        // produces → 生产者，用于把 needs 连成边
        const producer = new Map();
        tasks.forEach(t => { if (t?.produces) producer.set(String(t.produces), t); });

        const edges = [];
        tasks.forEach(task => {
            const to = pos.get(task.id);
            if (!to) return;
            (Array.isArray(task?.needs) ? task.needs : []).forEach(need => {
                const fromTask = producer.get(String(need));
                const from = fromTask && pos.get(fromTask.id);
                if (!from) return;
                const x1 = from.x + NODE_W, y1 = from.y + NODE_H / 2;
                const x2 = to.x, y2 = to.y + NODE_H / 2;
                const mid = (x1 + x2) / 2;
                const critical = Boolean(task.critical && fromTask.critical);
                edges.push(`<path class="plan-graph-edge${critical ? ' is-critical' : ''}"
                    d="M${x1} ${y1} C${mid} ${y1} ${mid} ${y2} ${x2} ${y2}"><title>${this._escapeHtml(String(need))}</title></path>`);
            });
        });

        const nodes = tasks.map(task => {
            const p = pos.get(task.id);
            if (!p) return '';
            const st = this._planNodeStateOf(plan, task.id) || {};
            const badge = this._planStatusBadge(st.status);
            const label = truncate(this._planNodeLabel(task), 20);
            const hint = [
                task.id,
                st.status ? `状态：${st.status}` : '',
                st.elapsedMs ? `实耗 ${this._formatDuration(st.elapsedMs)}` : '',
                st.artifact ? `产物：${st.artifact}` : '',
                st.toolCalls ? `工具 ${st.toolCalls} 次` : '',
            ].filter(Boolean).join(' · ');

            return `<g class="plan-graph-node${badge.cls ? ' ' + badge.cls : ''}${task.critical ? ' is-critical' : ''}">
                <title>${this._escapeHtml(hint)}</title>
                <rect x="${p.x}" y="${p.y}" width="${NODE_W}" height="${NODE_H}" rx="6"></rect>
                <text x="${p.x + 8}" y="${p.y + NODE_H / 2 + 4}">${this._escapeHtml(label)}</text>
            </g>`;
        }).join('');

        return `<div class="plan-graph-wrap">
            <svg class="plan-graph" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="计划依赖图">
                <g class="plan-graph-edges">${edges.join('')}</g>
                <g class="plan-graph-nodes">${nodes}</g>
            </svg>
        </div>`;
    },

    /** 视图三：审计表格（尽调/投委会：字段齐全，可导出 CSV） */
    _renderPlanTable(tasks, plan) {
        if (!tasks.length) return '';

        const rows = tasks.map((task, i) => {
            const st = this._planNodeStateOf(plan, task.id) || {};
            const badge = this._planStatusBadge(st.status);
            return `<tr>
                <td class="plan-table__idx">${i + 1}</td>
                <td>${Number(task?.depth) + 1 || 1}</td>
                <td class="plan-table__mono">${this._escapeHtml(String(task?.id || ''))}</td>
                <td>${this._escapeHtml(task?.kind && task.kind !== 'unknown' ? String(task.kind) : '-')}</td>
                <td>${this._escapeHtml(this._planNodeLabel(task))}</td>
                <td class="plan-table__mono">${this._escapeHtml((task?.needs || []).join('|'))}</td>
                <td class="plan-table__mono">${this._escapeHtml(String(task?.produces || ''))}</td>
                <td>${task?.estMs ? this._formatDuration(task.estMs) : '-'}</td>
                <td>${st.elapsedMs ? this._formatDuration(st.elapsedMs) : '-'}</td>
                <td>${badge.text ? `<span class="plan-node-state ${badge.cls}">${badge.text}</span>` : '-'}</td>
                <td>${st.tries > 1 ? `轮 ${st.tries}` : '-'}</td>
                <td class="plan-table__mono">${this._escapeHtml(String(st.artifact || '-'))}</td>
                <td>${st.gatePass === true ? '✓' : (st.gatePass === false ? '✗' : '-')}</td>
                <td>${st.toolCalls || '-'}</td>
            </tr>`;
        }).join('');

        return `<div class="plan-table-wrap">
            <table class="plan-table">
                <thead>
                    <tr>
                        <th>#</th><th>批</th><th>节点</th><th>类型</th><th>步骤</th>
                        <th>依赖</th><th>产物</th><th>预计</th><th>实耗</th>
                        <th>状态</th><th>修复轮次</th><th>已产出</th><th>校验</th><th>工具</th>
                    </tr>
                </thead>
                <tbody>${rows}</tbody>
            </table>
        </div>`;
    },

    /** 多目标（多资产包）横向对比：只在目标 > 1 时出现 */
    _renderPlanTargets(dag) {
        const targets = Array.isArray(dag?.targets) ? dag.targets.filter(Boolean) : [];
        if (targets.length < 2) return '';

        const rows = targets.map(t => `<tr>
            <td>${t?.primary ? '★ ' : ''}${this._escapeHtml(String(t?.name || '-'))}</td>
            <td class="plan-table__mono">${this._escapeHtml(String(t?.projectDir || '-'))}</td>
            <td>${t?.found === false ? '<span class="plan-node-state is-failed">缺失</span>' : '<span class="plan-node-state is-done">命中</span>'}</td>
            <td>${this._escapeHtml(String(t?.reason || ''))}</td>
        </tr>`).join('');

        return `<div class="plan-targets">
            <div class="plan-wave-title">多目标对比（${targets.length} 个资产包）</div>
            <div class="plan-table-wrap">
                <table class="plan-table">
                    <thead><tr><th>目标</th><th>目录</th><th>材料</th><th>说明</th></tr></thead>
                    <tbody>${rows}</tbody>
                </table>
            </div>
        </div>`;
    },

    /**
     * 卡片头部元信息（业务标识行 + 计划规模行）：
     *   1) 业务标识：由后端 IPlanDisplayPolicy.Headers 提供，前端不认识具体含义
     *      例如 档案号：NPA-xxx，类型：不良资产尽职调查报告
     *      未提供 headers 时不渲染该行（不再输出"档案号：—，类型：—"这类空壳）
     *   2) 计划：13 个步骤/7 个波次，预计 ~112.8k tokens（材料 39 份/ 36.4 MB，其中材料正文约 12k tokens），预计耗时 3m35s
     * 数据全部来自 dag 的结构化字段；缺 dag 时返回空串，由调用方回退到 preview 文案。
     */
    _renderPlanMeta(dag, { total = 0, targetCount = 0 } = {}) {
        if (!dag || typeof dag !== 'object') return '';

        const steps = Number(dag.taskCount) || Number(total) || 0;
        const line1 = this._renderPlanMetaHeaders(dag);
        if (!line1 && !steps) return '';

        let line2 = `计划：${steps} 个步骤/${Number(dag.waveCount) || 0} 个波次`;
        if (dag.estTokens) line2 += `，预计 ~${this._formatTokens(dag.estTokens)} tokens`;
        if (targetCount > 1) line2 += `（共 ${targetCount} 个资产包）`;
        if (dag.materialFiles) {
            const size = this._formatBytes(dag.materialBytes);
            const tokens = dag.materialTokens ? this._formatTokens(dag.materialTokens) : '—';
            line2 += `（材料 ${dag.materialFiles} 份/ ${size || '—'}，其中材料正文约 ${tokens} tokens）`;
        }

        // 耗时给区间而不是点值：估算本身是 P50–P90 的分布，给单值会让人误以为是承诺
        const low = Number(dag.estLatencyLowMs) || Number(dag.estLatencyMs) || 0;
        const high = Number(dag.estLatencyHighMs) || 0;
        const showRange = low > 0 && high > low * 1.1;
        if (low > 0) line2 += `，预计耗时 ${this._formatLatencySpan(low, high)}`;

        const basisTitle = '预计耗时 = 逐波次累加的单步估算（LLM 步按输出 token 预算 ÷ 观测吞吐，'
            + '并对同波并发与修复轮做折算），区间为 P50–P90；不含人工审批等待与实际重试抖动的上界。';
        const basisNote = showRange
            ? `<span class="plan-card__meta-note" title="${this._escapeHtml(basisTitle)}">（P50–P90 估算，不含重试与 OCR 波动）</span>`
            : '';

        // 业务标识行可能为空（技能未提供 headers）：此时不渲染该行，避免出现"—，—"的空壳
        const headerHtml = line1
            ? `<div class="plan-card__meta-row">${this._escapeHtml(line1)}</div>`
            : '';

        return `<div class="plan-card__meta">
            ${headerHtml}
            <div class="plan-card__meta-row" title="${this._escapeHtml(basisTitle)}">${this._escapeHtml(line2)}${basisNote}</div>
        </div>`;
    },

    /**
     * 渲染计划卡片的业务标识行（通用，不认识业务含义）。
     *
     * 主路径：dag.headers = [{key,label,value}]，由后端 IPlanDisplayPolicy.Headers 提供；
     *         只拼接 value 非空的项，故某个技能少给字段时不会出现"类型：—"。
     * 兜底：  旧后端只给 archiveNo/reportKind，按原格式拼一次，保证新旧版本同时可用。
     */
    _renderPlanMetaHeaders(dag) {
        const headers = Array.isArray(dag?.headers) ? dag.headers : [];
        const parts = [];
        for (const h of headers) {
            if (!h || typeof h !== 'object') continue;

            const value = String(h.value ?? '').trim();
            if (!value) continue; // 空值不展示

            const label = String(h.label ?? h.key ?? '').trim();
            parts.push(label ? `${label}：${value}` : value);
        }
        if (parts.length) return parts.join('，');

        // 向后兼容：老后端（无 headers）仍按档案号/类型展示
        const archiveNo = String(dag?.archiveNo ?? '').trim();
        const reportKind = String(dag?.reportKind ?? '').trim();
        if (!archiveNo && !reportKind) return '';
        if (archiveNo && reportKind) return `档案号：${archiveNo}，类型：${reportKind}`;
        return archiveNo ? `档案号：${archiveNo}` : `类型：${reportKind}`;
    },

    /**
     * 耗时展示：低/高界差距明显时给"分钟区间"，否则给单值（"3m35s"）。
     * 分钟粒度是因为估算精度本就在分钟级，秒级数字会显得过于精确。
     */
    _formatLatencySpan(lowMs, highMs) {
        const low = Number(lowMs) || 0;
        const high = Number(highMs) || 0;
        if (low <= 0) return '—';
        if (high <= low * 1.1) return this._formatDuration(low);

        const lowMin = Math.max(1, Math.round(low / 60000));
        const highMin = Math.max(lowMin + 1, Math.ceil(high / 60000));

        return `${lowMin}–${highMin} 分钟`;
    },

    /* ========== 执行结论（后端 plan.result 事件） ==========
       面向业务人员：结论一句话 + 每条问题「标记 / 标题 / 问题描述 / 处理建议」+ 报告文件位置。
       后端字段见 runtime/plan_mode/sop_result_summary.go 的 PlanResultSummary：
         { status, headline, reportName, reportPath, issues[{code,severity,mark,title,description,suggestion}], counts }
       缺字段（老后端）时整块返回空串，UI 退回原正文，不破坏已有行为。 */

    _planIssueSeverityClass(severity) {
        switch (String(severity || '').toLowerCase()) {
            case 'error':
            case 'fail':
                return 'is-error';
            case 'info':
                return 'is-info';
            default:
                return 'is-warning';
        }
    },

    _renderPlanResult(result) {
        if (!result || typeof result !== 'object') return '';

        const issues = Array.isArray(result.issues) ? result.issues.filter(item => item && typeof item === 'object') : [];
        const headline = String(result.headline || '').trim();
        const reportPath = String(result.reportPath || '').trim();
        const status = String(result.status || '').toLowerCase();
        if (!headline && !issues.length && !reportPath) return '';

        const statusClass = ['succeeded', 'degraded', 'failed', 'canceled'].includes(status) ? `is-${status}` : 'is-degraded';
        const icon = status === 'succeeded' ? '✓'
            : (status === 'canceled' ? '•' : (status === 'failed' ? '⛔' : '⚠'));

        const issuesHtml = issues.length
            ? `<ul class="plan-issues">${issues.map((issue, index) => {
                const sevClass = this._planIssueSeverityClass(issue.severity);
                const mark = String(issue.mark || '').trim();
                const title = String(issue.title || '').trim();
                const desc = String(issue.description || '').trim();
                const suggestion = String(issue.suggestion || '').trim();
                return `<li class="plan-issue ${sevClass}">
                    <div class="plan-issue__head">
                        ${mark ? `<span class="plan-issue__mark ${sevClass}">${this._escapeHtml(mark)}</span>` : ''}
                        <span class="plan-issue__title">${this._escapeHtml(title || `问题 ${index + 1}`)}</span>
                    </div>
                    ${desc ? `<div class="plan-issue__row"><span class="plan-issue__label">问题描述</span><span class="plan-issue__text">${this._escapeHtml(desc)}</span></div>` : ''}
                    ${suggestion ? `<div class="plan-issue__row"><span class="plan-issue__label">处理建议</span><span class="plan-issue__text">${this._escapeHtml(suggestion)}</span></div>` : ''}
                </li>`;
            }).join('')}</ul>`
            : '';

        const reportName = String(result.reportName || '').trim() || this._planReportNameOf(reportPath);
        const reportHtml = reportPath
            ? `<div class="plan-result__report">
                <span class="plan-result__label">报告文件</span>
                <span class="plan-result__name">${this._escapeHtml(reportName)}</span>
                <button type="button" class="plan-report-view" data-report-view title="查看报告文件内容">查看报告</button>
            </div>`
            : '';

        return `<div class="plan-result ${statusClass}">
            ${headline ? `<div class="plan-result__head"><span class="plan-result__icon">${icon}</span><span class="plan-result__headline">${this._escapeHtml(headline)}</span></div>` : ''}
            ${issuesHtml}
            ${reportHtml}
        </div>`;
    },

    /** 报告文件显示名：取路径最后一段（后端已给 reportName 时优先用它） */
    _planReportNameOf(path) {
        const text = String(path || '').trim();
        if (!text) return '';
        const parts = text.split(/[\\/]/);
        return parts[parts.length - 1] || text;
    },

    /* ========== 报告文件查看（结论卡片「查看报告」） ==========
       报告正文不在 plan.result 里下发（可能几百 KB），点「查看报告」时按 reportPath
       调后端 /api/chat/viewReport 读取。弹窗只展示文件名与大小，不暴露存放路径；
       读取失败时只提示失败原因。 */

    _ensureReportModal() {
        if (this._reportModal && this._reportModal.isConnected) return this._reportModal;

        const host = this.comp?.root || this.els.messageList?.parentElement || document.body;
        const overlay = document.createElement('div');
        overlay.className = 'modal-overlay report-modal';
        overlay.setAttribute('role', 'dialog');
        overlay.setAttribute('aria-modal', 'true');
        overlay.innerHTML = `
            <div class="modal-box modal-box-report">
                <div class="modal-title report-modal__name"></div>
                <div class="report-modal__meta"></div>
                <div class="report-modal__body">
                    <pre class="report-modal__pre"></pre>
                    <div class="report-modal__hint"></div>
                </div>
                <div class="modal-actions">
                    <button type="button" class="btn-modal-confirm report-modal__close">关闭</button>
                </div>
            </div>`;
        overlay.addEventListener('click', (event) => {
            if (event.target === overlay) this.closeReportViewer();
        });
        overlay.querySelector('.report-modal__close')?.addEventListener('click', () => this.closeReportViewer());
        host.appendChild(overlay);
        this._reportModal = overlay;
        return overlay;
    },

    /** 报告分片大小（字节）：按 next 顺序逐片拉取，避免一次把大文件整段塞进响应体 */
    _REPORT_CHUNK_BYTES: 64 * 1024,

    async openReportViewer(msgId) {
        const result = this._findMessageById(msgId)?.plan?.result || null;
        const reportPath = String(result?.reportPath || '').trim();
        if (!reportPath) return;

        const modal = this._ensureReportModal();
        const name = String(result.reportName || '').trim() || this._planReportNameOf(reportPath);
        const nameEl = modal.querySelector('.report-modal__name');
        const metaEl = modal.querySelector('.report-modal__meta');
        const preEl = modal.querySelector('.report-modal__pre');
        const hintEl = modal.querySelector('.report-modal__hint');

        nameEl.textContent = name;
        metaEl.textContent = '';
        preEl.textContent = '正在读取报告…';
        hintEl.textContent = '';
        modal.classList.add('show');

        // 每次打开递增序号：关闭弹窗/重新打开/点其它报告后，旧的分片循环自动作废
        const seq = (this._reportLoadSeq = (this._reportLoadSeq || 0) + 1);
        const stale = () => seq !== this._reportLoadSeq;

        let offset = 0;
        let text = '';
        try {
            while (true) {
                const data = (await API.getReportFile(reportPath,
                    { offset, limit: this._REPORT_CHUNK_BYTES }, State.user?.token)) || {};
                if (stale()) return;

                text += String(data.content ?? '');
                const size = Number(data.size) || 0;
                const next = Number(data.next ?? size) || 0;
                preEl.textContent = text || (next >= size ? '（报告内容为空）' : preEl.textContent);
                if (size > 0) metaEl.textContent = this._formatBytes(size);

                // 到文件尾（或服务端没再给内容）结束；否则按 next 继续拉下一片
                if (next >= size || !data.content) break;

                offset = next;
                hintEl.textContent = `正在加载报告… ${this._formatBytes(offset)} / ${this._formatBytes(size)}`;
            }
            hintEl.textContent = '';
        } catch (error) {
            if (stale()) return;
            // 已加载的部分保留，只提示失败原因（不暴露报告存放路径）
            preEl.textContent = text;
            hintEl.textContent = `暂时无法查看报告：${error?.message || '读取失败'}`;
        }
    },

    closeReportViewer() {
        this._reportLoadSeq = (this._reportLoadSeq || 0) + 1; // 让进行中的分片循环失效
        this._reportModal?.classList.remove('show');
    },

    _makePlanCard(plan, msgId, options = {}) {
        const dag = plan.dag && typeof plan.dag === 'object' ? plan.dag : null;
        // 聊天内按 msgId 记住用户选的视图；外部页面（工作台）用 options.view 指定默认视图
        const view = ['list', 'graph', 'table'].includes(options?.view) ? options.view : this._planViewOf(msgId);
        const tasks = Array.isArray(dag?.tasks) ? dag.tasks : [];
        const progress = plan.progress || {};
        const done = Number(progress.done) || 0;
        const total = Number(progress.total) || Number(dag?.taskCount) || tasks.length || 0;
        // 防御：任务重跑/重复终态可能让 done > total（例如修复轮再次成功），显示层按 total 截断
        const doneShown = total > 0 ? Math.min(done, total) : done;
        const pct = total > 0 ? Math.min(100, Math.round((doneShown / total) * 100)) : 0;

        const target = (Array.isArray(dag?.targets) ? dag.targets.find(t => t?.primary) : null)
            || (Array.isArray(dag?.targets) ? dag.targets[0] : null);
        const targetCount = Array.isArray(dag?.targets) ? dag.targets.filter(Boolean).length : 0;
        let targetName = target?.name ? String(target.name) : '';
        if (targetCount > 1 && !targetName) targetName = `${targetCount} 个资产包`;

        // 卡片头部两行元信息：第一行业务标识（档案号/类型），第二行规模与预算。
        // 目录属于实现细节，不展示；tokens/材料/耗时全部来自结构化 dag 字段，不解析 preview 文案。
        const metaHtml = this._renderPlanMeta(dag, { total, targetCount });

        const warnings = [];
        if (Array.isArray(dag?.warnings)) warnings.push(...dag.warnings.filter(Boolean));
        const conditional = tasks.filter(t => t?.conditional || t?.when).length;
        if (conditional > 0) warnings.push(`${conditional} 个条件步骤（不满足条件时跳过）`);

        let bodyHtml = '';
        if (tasks.length) {
            if (view === 'graph') bodyHtml = this._renderPlanGraph(tasks, plan);
            else if (view === 'table') bodyHtml = this._renderPlanTable(tasks, plan);
            else bodyHtml = this._renderPlanList(tasks, plan);
        }

        // 执行结论（后端 plan.result）：面向业务人员的"结论 + 问题清单（标记/描述/建议）+ 报告文件"
        const resultHtml = this._renderPlanResult(plan.result);

        // 审批条：只在"待决策"时出现；已决策/已关闭不再复活（decided 由状态记录）
        const approval = plan.approval && typeof plan.approval === 'object' ? plan.approval : null;
        const approvalHtml = (approval && !approval.decided)
            ? `<div class="plan-card__footer">
                <div class="plan-approval">
                    <span class="plan-approval__hint">计划已生成，是否按该 DAG 执行？</span>
                    <button type="button" class="plan-approval__btn plan-approval__btn--ok">执行</button>
                    <button type="button" class="plan-approval__btn plan-approval__btn--cancel">取消</button>
                </div>
            </div>`
            : '<div class="plan-card__footer"></div>';

        // 三个视图以常规链接展示（不用胶囊按钮/不占单独一行右侧空间）
        const tab = (key, label, sep) => `${sep}<a class="plan-link${view === key ? ' is-active' : ''}" href="#" role="tab" data-plan-view="${key}">${label}</a>`;

        // 执行耗时：从计划下发（开始执行）算到当前，右侧常显；终态后冻结在完成时刻。
        // 审批未决时不计时：那时用户在"想是否执行"，不是系统在跑。
        const approvalPending = Boolean(plan.approval && !plan.approval.decided);
        const startedAt = Number(plan.startedAt) || 0;
        const finishedAt = Number(plan.finishedAt) || 0;
        const elapsedHtml = (startedAt && !approvalPending)
            ? `<span class="plan-elapsed" data-plan-elapsed="${this._escapeHtml(String(msgId || ''))}">${this._formatElapsed((finishedAt || Date.now()) - startedAt)}</span>`
            : '';

        const card = document.createElement('div');
        card.className = 'plan-card';
        card.innerHTML = `
            <div class="plan-card__head">
                <span class="plan-card__icon">🧭</span>
                <span class="plan-card__title">执行计划${targetName ? ` · ${this._escapeHtml(targetName)}` : ''}</span>
            </div>
            ${metaHtml || (plan.preview ? `<div class="plan-card__preview">${this._escapeHtml(plan.preview)}</div>` : '')}
            ${total ? `<div class="plan-card__progress">
                <div class="plan-bar"><span class="plan-bar__fill" style="width:${pct}%"></span></div>
                <span class="plan-bar__count">${doneShown} / ${total}</span>
            </div>` : ''}
            ${(progress.current || elapsedHtml) ? `<div class="plan-card__current">
                <span class="plan-card__current-text">${progress.current ? `当前：${this._escapeHtml(progress.current)}${progress.currentNote ? `<span class="plan-card__current-note">${this._escapeHtml(progress.currentNote)}</span>` : ''}` : ''}</span>
                ${elapsedHtml}
            </div>` : ''}
            ${warnings.length ? `<ul class="plan-card__warnings">${warnings.map(w => `<li>⚠ ${this._escapeHtml(String(w))}</li>`).join('')}</ul>` : ''}
            ${this._renderPlanTargets(dag)}
            ${tasks.length ? `<div class="plan-card__toolbar">
                <div class="plan-tabs" role="tablist">
                    ${tab('list', '列表', '')}${tab('graph', '依赖图', '<span class="plan-link-sep">·</span>')}${tab('table', '审计表', '<span class="plan-link-sep">·</span>')}
                </div>
            </div>` : ''}
            ${bodyHtml ? `<div class="plan-card__body">${bodyHtml}</div>` : ''}
            ${resultHtml}
            ${approvalHtml}
        `;

        if (msgId) {
            card.querySelectorAll('.plan-link').forEach(btn => {
                btn.addEventListener('click', (event) => {
                    event.preventDefault();
                    if (!this._planViews) this._planViews = new Map();
                    this._planViews.set(msgId, btn.dataset.planView || 'list');
                    this.renderPlanCard(msgId);
                });
            });
            card.querySelectorAll('[data-report-view]').forEach(btn => {
                btn.addEventListener('click', (event) => {
                    event.preventDefault();
                    this.openReportViewer(msgId);
                });
            });
        }

        return card;
    },

    /**
     * 供其它页面（如「我的工作台」）复用：构建一份独立的计划/DAG 卡片 DOM。
     * 与聊天消息中的计划卡片共用 _makePlanCard 的渲染与样式，保证 DAG 图内容一致；
     * 不依赖消息上下文（msgId 传 null），视图切换由调用方绑定：
     *   card.querySelectorAll('.plan-link').forEach(btn => ...)
     * @param {object} plan {dag, nodeStates, progress, preview}
     * @param {{view?: 'list'|'graph'|'table'}} [options] 默认 graph（依赖图）
     * @returns {HTMLElement|null}
     */
    buildPlanCardElement(plan, options = {}) {
        const view = ['list', 'graph', 'table'].includes(options?.view) ? options.view : 'graph';
        return this._makePlanCard(plan || {}, null, { view });
    },

    /* ========== 本轮耗时统计（后端 timing 事件） ==========
       与计划卡片互补：卡片说"预计多久"，这里说"实际多久、时间花在哪"。
       统计行是独立节点，位置固定在计划卡片正下方（无卡片时放气泡末尾），
       不参与正文覆盖，也不随卡片重建而丢失。 */

    /** 耗时分段定义（顺序即展示顺序；与后端 TurnTimingView 字段一一对应） */
    _timingSegments(timing) {
        const defs = [
            ['queueMs', '排队'],       // Agent 并发闸等待
            ['routeMs', '路由'],       // 会话绑定/关键词/LLM 分类
            ['skillMs', '技能'],       // 技能读盘 + 工具合成
            ['promptMs', '准备'],      // 意图门 + system prompt + 首轮计划
            ['negotiationMs', '协商'], // 协商（含 plan 展开/预算）
            ['approvalMs', '审批'],    // 人工审批等待 —— 这是"人在等"，不是系统慢
            ['llmMs', '模型'],         // 上游调用累计
            ['toolsMs', '工具'],       // 工具执行累计
        ];
        return defs
            .map(([key, label]) => ({ label, ms: Math.max(0, Math.round(Number(timing?.[key]) || 0)) }))
            .filter(seg => seg.ms > 0);
    },

    /** 构建耗时统计元素（纯函数式；供流式更新与重渲染共用） */
    _makeTimingEl(timing) {
        const el = document.createElement('div');
        el.className = 'turn-timing';

        const total = Math.max(0, Math.round(Number(timing?.totalMs) || 0));
        // 亚秒级不做四舍五入成 "0s"（会让人以为该阶段没花时间），统一标成 "<1s"
        const fmt = (ms) => (ms > 0 && ms < 1000 ? '<1s' : this._formatDuration(ms));
        const segs = this._timingSegments(timing);
        const detail = segs.map(seg => `${seg.label} ${fmt(seg.ms)}`).join(' · ');
        const meta = [];
        if (timing?.rounds) meta.push(`模型调用 ${timing.rounds} 次`);
        if (timing?.toolCalls) meta.push(`工具 ${timing.toolCalls} 次`);
        if (timing?.failed) meta.push('本轮失败');

        if (detail || meta.length) el.title = [detail, meta.join(' · ')].filter(Boolean).join('｜');
        if (timing?.failed) el.classList.add('is-failed');

        const totalEl = document.createElement('span');
        totalEl.className = 'turn-timing__total';
        totalEl.textContent = `总耗时 ${fmt(total)}`;
        el.appendChild(totalEl);

        if (detail) {
            const sep = document.createElement('span');
            sep.className = 'turn-timing__sep';
            sep.textContent = '｜';
            const detailEl = document.createElement('span');
            detailEl.className = 'turn-timing__detail';
            detailEl.textContent = detail;
            el.appendChild(sep);
            el.appendChild(detailEl);
        }
        return el;
    },

    /** 流式收尾：写入消息并渲染统计行（幂等，重复事件只替换同一节点） */
    updateMessageTiming(msgId, timing) {
        const convId = this._currentConvIdOf(msgId);
        State.updateMessageTiming(convId, msgId, timing);

        const msgEl = this.els.messageList.querySelector(`.message[data-msg-id="${msgId}"]`);
        const bubble = msgEl?.querySelector('.bubble');
        const msg = this._findMessageById(msgId);
        if (!bubble || !msg?.timing) return;

        const el = this._makeTimingEl(msg.timing);
        const existing = bubble.querySelector('.turn-timing');
        const card = bubble.querySelector('.plan-card');
        if (existing) existing.replaceWith(el);
        else if (card) card.insertAdjacentElement('afterend', el);
        else bubble.appendChild(el);

        this.scrollToBottom();
    },

    /**
     * 把 plan.* 状态事件折叠进消息的计划数据（状态槽仍由 updateStreamingStatus 展示瞬时文案）。
     * @param {string} msgId
     * @param {{status:string, text:string}} status SSE status 事件
     */
    applyPlanStatus(msgId, status) {
        const code = String(status?.status || '');
        const text = String(status?.text || '').trim();

        if (code === STATUS.PLAN_PREVIEW) {
            State.updateMessagePlan(this._currentConvIdOf(msgId), msgId, { preview: text });
            this.renderPlanCard(msgId);
            return;
        }

        if (code === STATUS.PLAN_DAG || code === STATUS.PLAN_TARGETS) {
            let parsed = null;
            try { parsed = JSON.parse(text); } catch (_) { /* 非 JSON 时忽略：不影响其它状态展示 */ }
            if (parsed && typeof parsed === 'object') {
                const patch = code === STATUS.PLAN_DAG ? { dag: parsed } : { targets: parsed };
                State.updateMessagePlan(this._currentConvIdOf(msgId), msgId, patch);
                this.renderPlanCard(msgId);
            }
            return;
        }

        if (code === STATUS.PLAN_RESULT) {
            let parsed = null;
            try { parsed = JSON.parse(text); } catch (_) { /* 非 JSON 时忽略：正文仍会照常展示 */ }
            if (parsed && typeof parsed === 'object') {
                State.updateMessagePlan(this._currentConvIdOf(msgId), msgId, { result: parsed });
                this.renderPlanCard(msgId);
                this._syncPlanResultVisibility(msgId);
            }
            return;
        }

        // 单步进度：done/degraded 的文案形如 "<步骤名> 完成 (3 / 12)"，据此维护进度与当前步骤。
        // degraded 也是终态，必须推进进度，否则进度条会永远停在进行中的那一步
        if (code === STATUS.PLAN_TASK_DONE || code === STATUS.PLAN_TASK_DEGRADED
            || code === STATUS.PLAN_TASK_RUNNING || code === STATUS.PLAN_TASK_SKIPPED) {
            const convId = this._currentConvIdOf(msgId);
            const msg = this._findMessageById(msgId);
            const prev = msg?.plan?.progress || {};
            const patch = {};

            if (code === STATUS.PLAN_TASK_DONE || code === STATUS.PLAN_TASK_DEGRADED) {
                const m = text.match(/\((\d+)\s*\/\s*(\d+)\)/);
                if (m) patch.progress = { ...prev, done: Number(m[1]), total: Number(m[2]), current: '' };
            } else if (code === STATUS.PLAN_TASK_RUNNING) {
                // 后端文案是 "<步骤名>执行中..."，而卡片已经在标题处渲染"当前："前缀，
                // 这里只留步骤名（Title），别把"执行中"重复一遍
                const name = String(text || '').replace(/执行中\.{0,3}\s*$/, '').trim();
                patch.progress = { ...prev, current: name || String(text || '') };
            }

            if (Object.keys(patch).length) {
                State.updateMessagePlan(convId, msgId, patch);
                this.renderPlanCard(msgId);
            }
        }
    },

    /**
     * 消费**结构化**的单步事件（后端 plan.task：taskId/kind/status/tries/artifact/gatePass/elapsedMs）。
     * 与 applyPlanStatus 的文本兜底并行：结构化事件优先，文本解析只在老后端下生效。
     * @param {string} msgId
     * @param {object} evt 见 common.PlanTaskEvent
     */
    applyPlanTask(msgId, evt) {
        const taskId = String(evt?.taskId || '').trim();
        if (!taskId) return;

        const convId = this._currentConvIdOf(msgId);
        const msg = this._findMessageById(msgId);
        const prevStates = (msg?.plan?.nodeStates && typeof msg.plan.nodeStates === 'object') ? msg.plan.nodeStates : {};
        const prev = prevStates[taskId] || {};

        const merged = {
            ...prev,
            status: String(evt.status || prev.status || ''),
            tries: Number(evt.tries) || prev.tries || 0,
            artifact: evt.artifact !== undefined ? String(evt.artifact || '') : (prev.artifact || ''),
            // gatePass 是"三态"：true/false/未校验(undefined) —— 不能用 || 盖掉 false
            gatePass: evt.gatePass !== undefined ? Boolean(evt.gatePass) : prev.gatePass,
            elapsedMs: Number(evt.elapsedMs) || prev.elapsedMs || 0,
            toolCalls: prev.toolCalls || 0,
            error: evt.error ? String(evt.error) : (prev.error || ''),
            section: evt.section ? String(evt.section) : (prev.section || ''),
            kind: evt.kind ? String(evt.kind) : (prev.kind || ''),
        };

        const patch = { nodeStates: { ...prevStates, [taskId]: merged } };
        if (evt.total) {
            patch.progress = { ...(msg?.plan?.progress || {}), done: Number(evt.done) || 0, total: Number(evt.total) || 0 };
        }
        if (merged.status === 'succeeded' || merged.status === 'degraded' || merged.status === 'failed'
            || merged.status === 'skipped' || merged.status === 'blocked'
            || merged.status === 'canceled' || merged.status === 'timeout') {
            patch.progress = { ...(patch.progress || msg?.plan?.progress || {}), current: '', currentNote: '' };
        } else if (merged.status === 'running') {
            // 当前步骤只放 Title（evt.label），心跳备注另存为 currentNote，
            // 不把"质控评审 生成中… (120s)"整句塞进"当前："后面
            const label = this._planTaskLabelOf(msg, taskId, evt.label);
            const note = String(evt.note || '').trim();
            const rest = label && note.startsWith(label) ? note.slice(label.length).trim() : note;

            patch.progress = { ...(patch.progress || msg?.plan?.progress || {}), current: label, currentNote: rest };
        }

        State.updateMessagePlan(convId, msgId, patch);
        this.renderPlanCard(msgId);
    },

    /** 取某步骤的展示名：后端 label > DAG节点label > 章节 > 动作 > id */
    _planTaskLabelOf(msg, taskId, label) {
        const given = String(label || '').trim();
        if (given) return given;

        const tasks = msg?.plan?.dag?.tasks;
        if (Array.isArray(tasks)) {
            const node = tasks.find(t => String(t?.id || '') === taskId);
            if (node) return this._planNodeLabel(node);
        }

        return this._planNodeLabel({ id: taskId, section: msg?.plan?.nodeStates?.[taskId]?.section });
    },

    /**
     * 工具事件（tool.*）若带 taskId，则累加到对应步骤的"工具 N 次"。
     * 只有 running 才计数（intent/done/error 是同一调用的不同阶段），避免重复计数。
     */
    _applyToolToPlanTask(msgId, tool) {
        const taskId = String(tool?.taskId || '').trim();
        if (!taskId || tool?.phase !== 'running') return;

        const convId = this._currentConvIdOf(msgId);
        const msg = this._findMessageById(msgId);
        if (!msg?.plan?.dag) return;

        const prevStates = msg.plan.nodeStates || {};
        const prev = prevStates[taskId] || {};
        State.updateMessagePlan(convId, msgId, {
            nodeStates: { ...prevStates, [taskId]: { ...prev, toolCalls: (Number(prev.toolCalls) || 0) + 1 } },
        });
        this.renderPlanCard(msgId);
    },

    /**
     * 结构化结论卡片已完整呈现结论/问题/报告文件时，隐藏正文槽里的同一份纯文本摘要。
     * 后端没下发 plan.result（老版本/解析失败）时保持正文可见，不做任何隐藏。
     */
    _syncPlanResultVisibility(msgId) {
        const msgEl = this.els.messageList?.querySelector(`.message[data-msg-id="${msgId}"]`);
        const contentEl = msgEl?.querySelector('.stream-content');
        if (!contentEl) return;
        contentEl.hidden = Boolean(this._findMessageById(msgId)?.plan?.result);
    },

    /** 反查消息所属会话（计划数据按 convId+msgId 定位） */
    _currentConvIdOf(msgId) {
        for (const conv of State.conversations) {
            if (conv?.messages?.some(item => item.id === msgId)) return conv.id;
        }
        return State.currentConvId;
    },

    updateStreamingMessage(msgId, content, isComplete = false) {
        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl) return;

        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) return;

        const contentEl = bubble.querySelector('.stream-content');
        if (!contentEl) return;

        contentEl.innerHTML = this._escapeHtml(content).replace(/\n/g, '<br/>');
        // 若已收到结构化结论卡片，正文摘要与卡片重复：保持隐藏
        this._syncPlanResultVisibility(msgId);
        // 正文已接管展示：状态槽让位，避免"思考中…"与正文并存造成信息冲突
        this._clearStreamStatus(bubble);

        if (isComplete) {
            bubble.querySelectorAll('.cursor-blink').forEach(el => el.remove());
            msgEl.classList.remove('streaming');
            const timeEl = msgEl.querySelector('.timestamp');
            if (timeEl) timeEl.textContent = formatTime(Date.now());
        } else if (!bubble.querySelector('.cursor-blink')) {
            bubble.appendChild(this._makeCursor());
        }
        this.scrollToBottom();
    },

    // 内容开始前展示 Agent 当前阶段状态(拆解任务/思考/推理等)
    // 流程状态只写状态槽（.stream-status），永不触碰正文槽（.stream-content）
    updateStreamingStatus(msgId, statusText) {
        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl) return;

        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) return;

        this._setStreamStatus(bubble, statusText || '思考中…');
        if (!bubble.querySelector('.cursor-blink')) {
            bubble.appendChild(this._makeCursor());
        }
        this.scrollToBottom();
    },

    // 计划待审批：记录审批凭据并重渲染计划卡片（按钮归位到卡片底部）。
    // negId 是客户端回传审批决策时必须带上的凭据：它把这次人工决策写进与本次协商同一条记录，
    // 便于"协商 -> 审批 -> 执行"串联审计。
    // 只存数据不直接建 DOM —— 卡片会随 plan.task.* 刷新重建，DOM 交给渲染函数统一产出。
    showPlanApproval(msgId, turnId, negId) {
        const convId = this._currentConvIdOf(msgId);
        State.updateMessagePlan(convId, msgId, {
            approval: { negId: String(negId || ''), turnId: String(turnId || '') },
        });
        this.renderPlanCard(msgId);
    },

    /** 给卡片内的审批条绑定交互（每次重建后重新绑定，避免监听器随旧节点丢失） */
    _bindPlanApproval(card, msgId, plan) {
        const bar = card?.querySelector('.plan-approval');
        if (!bar) return;

        const decide = async (approved) => {
            // 先禁用按钮：避免连点导致第二次 approve 命中"无待审批轮次"
            bar.querySelectorAll('button').forEach(btn => { btn.disabled = true; });

            const convId = this._currentConvIdOf(msgId);
            try {
                await API.approveChat(plan.approval.turnId, approved, plan.approval.negId, State.user?.token);
                // 记下决策：卡片重建后不再重复出现审批按钮
                // 计时起点也在此刻重置 —— "开始执行"是用户点确认的那一秒，之前是等审批，不该计入执行耗时
                State.updateMessagePlan(convId, msgId, {
                    approval: { ...plan.approval, decided: approved ? 'ok' : 'cancel' },
                    ...(approved ? { startedAt: Date.now(), finishedAt: 0 } : {}),
                });
                this.renderPlanCard(msgId);
                this.updateStreamingStatus(msgId, approved ? '已确认，开始执行…' : '已取消执行');
            } catch (err) {
                // 典型原因：审批已超时 / 已被中断 —— 后端没有待审批的轮次
                State.updateMessagePlan(convId, msgId, {
                    approval: { ...plan.approval, decided: 'failed' },
                });
                this.renderPlanCard(msgId);
                this.updateStreamingStatus(msgId, `审批未生效：${err.message}`);
            }
        };

        bar.querySelector('.plan-approval__btn--ok')
            ?.addEventListener('click', () => decide(true));
        bar.querySelector('.plan-approval__btn--cancel')
            ?.addEventListener('click', () => decide(false));
    },

    // 流结束/出错/中断时清理残留的审批条
    clearPlanApproval(msgId) {
        const msg = this._findMessageById(msgId);
        if (msg?.plan?.approval && !msg.plan.approval.decided) {
            // 标记已关闭：卡片重渲染时不再复活按钮（例如收尾后切会话再切回来）
            State.updateMessagePlan(this._currentConvIdOf(msgId), msgId, {
                approval: { ...msg.plan.approval, decided: 'closed' },
            });
        }

        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        const bar = msgEl?.querySelector('.bubble .plan-approval');
        if (bar) bar.remove();
    },

    // 内容开始前,实时展示模型思考过程(reasoning_content)增量文本。
    // 首次收到增量时创建可折叠块(展开状态实时可见);后续只更新文本,不打断用户手动折叠。
    updateStreamingReasoning(msgId, reasoningText) {
        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl) return;

        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) return;

        let rw = bubble.querySelector('.reasoning-wrap');
        if (!rw) {
            rw = document.createElement('details');
            rw.className = 'reasoning-wrap';
            rw.open = true; // 实时思考过程默认展开
            const summary = document.createElement('summary');
            summary.textContent = `${State.agentEmoji || '🤖'} 思考过程`;
            const textEl = document.createElement('div');
            textEl.className = 'reasoning-text';
            rw.appendChild(summary);
            rw.appendChild(textEl);
            const anchor = bubble.querySelector('.tool-list')
                || bubble.querySelector('.stream-status')
                || bubble.querySelector('.stream-content');
            bubble.insertBefore(rw, anchor || null);
            // 思考过程已可见：只清状态槽占位，正文槽一律不动（避免误清已输出的回答）
            this._clearStreamStatus(bubble);
        }

        const textEl = rw.querySelector('.reasoning-text');
        textEl.innerHTML = this._escapeHtml(reasoningText).replace(/\n/g, '<br/>');
        this.scrollToBottom();
    },

    // 流式工具调用进度:渲染/更新工具卡片(intent 创建行,progress 执行日志追加,running/done/error 更新状态)
    updateStreamingTool(msgId, tool) {
        // 计划模式下工具事件带 taskId：先记到步骤上（卡片里显示 ⚙N），再渲染工具卡片
        if (tool?.taskId) this._applyToolToPlanTask(msgId, tool);

        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl) return;
        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) return;

        // 惰性创建工具区(reasoning 之后、正式内容之前)
        let list = bubble.querySelector('.tool-list');
        if (!list) {
            list = document.createElement('div');
            list.className = 'tool-list';
            // 插到状态槽之前：气泡内固定顺序 = 计划卡片 → 工具/思考 → 状态 → 正文
            const anchor = bubble.querySelector('.stream-status') || bubble.querySelector('.stream-content');
            bubble.insertBefore(list, anchor || null);
        }

        let item = list.querySelector(`.tool-item[data-seq="${tool.seq}"]`);
        if (!item) {
            item = document.createElement('div');
            item.className = 'tool-item pending';
            item.dataset.seq = tool.seq;
            const header = document.createElement('div');
            header.className = 'tool-header';
            header.innerHTML = '<span class="tool-icon">⚙️</span><span class="tool-name"></span><span class="tool-status"></span>';
            item.appendChild(header);
            const detail = document.createElement('div');
            detail.className = 'tool-detail';
            item.appendChild(detail);
            list.appendChild(item);
        }

        const nameEl = item.querySelector('.tool-name');
        const statusEl = item.querySelector('.tool-status');
        const detailEl = item.querySelector('.tool-detail');
        if (tool.name) nameEl.textContent = tool.name;

        const timerKey = `${msgId}:${tool.seq}`;

        if (tool.phase === 'progress') {
            // 工具执行过程输出:逐行追加到 detail(作为执行日志),状态保持"执行中"
            item.classList.remove('pending', 'done', 'error');
            item.classList.add('running');
            statusEl.textContent = '⟳ 执行中…';
            this._startToolTimer(timerKey, statusEl, '⟳ 执行中…');
            if (tool.detail) {
                detailEl.textContent = detailEl.textContent
                    ? detailEl.textContent + '\n' + tool.detail
                    : tool.detail;
            }
            this.scrollToBottom();
            return;
        }

        const phases = {
            intent: { cls: 'pending', text: '⏳ 等待执行' },
            running: { cls: 'running', text: '⟳ 执行中…' },
            done: { cls: 'done', text: '✓ 完成' },
            error: { cls: 'error', text: '✗ 失败' },
        };
        const p = phases[tool.phase] || phases.intent;
        item.className = `tool-item ${p.cls}`;
        statusEl.textContent = p.text;

        // 等待/执行中：启动（或刷新）"已运行 Ns"计时；终态：停表并回到静态文案
        if (p.cls === 'pending' || p.cls === 'running') {
            this._startToolTimer(timerKey, statusEl, p.text);
        } else {
            this._stopToolTimer(timerKey);
        }

        // done/error:仅在无执行日志累积(detail 为空)时写入结果,避免覆盖 progress 已展示的过程输出
        if (tool.detail && !detailEl.textContent.trim()) detailEl.textContent = tool.detail;
        this.scrollToBottom();
    },

    /* ========== 工具卡片计时（长步骤可见耗时，避免"看起来卡死"） ==========
       - key = `${msgId}:${seq}`：同一轮内按 seq 区分不同工具调用；
       - 只更新已存在的 .tool-status 文本，不触碰任何业务状态；
       - 节点脱离文档（切换会话/重渲染）时自停，避免无效刷新与内存泄漏。 */
    _toolTimers: null,

    _startToolTimer(key, statusEl, baseText) {
        if (!this._toolTimers) this._toolTimers = new Map();

        const existing = this._toolTimers.get(key);
        if (existing) {
            // 重渲染后 DOM 节点被替换：刷新引用，保留原始开始时间
            existing.statusEl = statusEl;
            existing.baseText = baseText;
            return;
        }

        const entry = { statusEl, baseText, startedAt: Date.now(), timer: null };
        entry.timer = setInterval(() => {
            if (!entry.statusEl || !entry.statusEl.isConnected) {
                this._stopToolTimer(key);
                return;
            }
            const sec = Math.floor((Date.now() - entry.startedAt) / 1000);
            const mmss = sec >= 60
                ? `${Math.floor(sec / 60)}m${String(sec % 60).padStart(2, '0')}s`
                : `${sec}s`;
            entry.statusEl.textContent = `${entry.baseText} ${mmss}`;
        }, 1000);

        this._toolTimers.set(key, entry);
    },

    _stopToolTimer(key) {
        const entry = this._toolTimers?.get(key);
        if (!entry) return;
        clearInterval(entry.timer);
        this._toolTimers.delete(key);
    },

    _stopAllToolTimers() {
        if (!this._toolTimers) return;
        for (const entry of this._toolTimers.values()) clearInterval(entry.timer);
        this._toolTimers.clear();
    },

    // 流式收尾提示(truncated/content_filter/incomplete):在气泡内独立渲染,不覆盖回答内容。
    // 同一 code 只保留一条。
    updateStreamingNotice(msgId, notice) {
        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl || !notice || !notice.code) return;
        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) return;

        let list = bubble.querySelector('.notice-list');
        if (!list) {
            list = document.createElement('div');
            list.className = 'notice-list';
            bubble.appendChild(list);
        }
        let item = list.querySelector(`.stream-notice[data-code="${notice.code}"]`);
        const isAlert = notice.level === NOTICE_LEVEL.ERROR; // 错误级告警:用户可自行处理的错误(欠费/密钥/内容合规等)
        if (!item) {
            item = document.createElement('div');
            item.dataset.code = notice.code;
            list.appendChild(item);
        }
        item.className = isAlert ? 'stream-notice alert-error' : 'stream-notice';
        item.textContent = `${isAlert ? '⛔' : '⚠️'} ${notice.msg || ''}`;
        this.scrollToBottom();
    },

    /* ========== 历史会话抽屉 ========== */

    isHistoryOpen() {
        return this.els.historyDrawer.classList.contains('open');
    },

    toggleHistory() {
        if (this.isHistoryOpen()) this.closeHistory();
        else this.openHistory();
    },

    /** 打开抽屉：立即展开，并向后端拉取当前用户的会话主题（最近 15 条，倒序） */
    openHistory() {
        this.els.historyDrawer.classList.add('open');
        this.els.historyDrawer.setAttribute('aria-hidden', 'false');
        this.els.historyOverlay.classList.add('active');
        this.els.btnHistory.classList.add('active');
        this._loadSessions();
    },

    closeHistory() {
        this.els.historyDrawer.classList.remove('open');
        this.els.historyDrawer.setAttribute('aria-hidden', 'true');
        this.els.historyOverlay.classList.remove('active');
        this.els.btnHistory.classList.remove('active');
        this._sessionsReqId += 1; // 关闭后丢弃在途请求结果
    },

    /** 拉取会话主题列表；失败时降级展示本地会话，避免抽屉空白 */
    async _loadSessions() {
        const reqId = ++this._sessionsReqId;
        this._sessions = null;
        this._sessionsError = '';
        this.renderHistory(true);

        try {
            const list = await this.handlers.onLoadSessions?.();
            if (reqId !== this._sessionsReqId) return;
            this._sessions = this._normalizeSessions(list);
        } catch (err) {
            if (reqId !== this._sessionsReqId) return;
            this._sessionsError = err?.message || '加载历史会话失败';
            console.warn('[Sessions] 获取会话列表失败，使用本地会话数据：', err);
        }
        this.renderHistory();
    },

    /**
     * 渲染历史会话列表。
     * - 数据源为后端 GetSessions 返回的会话主题（TSession），按 BeginTimestamp 倒序取前 HISTORY_LIMIT 条；
     * - 后端不可用时降级为本地会话（localStorage），并给出提示。
     * @param {boolean} [loading] true 时渲染加载占位
     */
    renderHistory(loading = false) {
        const list = this.els.historyList;
        if (!list) return;

        if (loading) {
            list.innerHTML = '<div class="history-empty">正在加载历史会话…</div>';
            return;
        }

        const sessions = this._sessions !== null
            ? this._sessions
            : this._localSessionsFallback();

        const items = sessions
            .slice()
            .sort((a, b) => (b.time || 0) - (a.time || 0))
            .slice(0, HISTORY_LIMIT);

        const notice = this._sessionsError
            ? `<div class="history-notice">⚠️ ${escapeHtml(this._sessionsError)}，已显示本地记录</div>`
            : '';

        if (items.length === 0) {
            list.innerHTML = `${notice}<div class="history-empty">暂无历史会话</div>`;
            return;
        }

        list.innerHTML = notice + items.map(item => {
            const active = item.id === State.currentConvId;
            const local = State.conversations.some(c => c.id === item.id);
            return `
                <div class="history-item${active ? ' active' : ''}">
                    <button type="button" class="history-item-main" data-conv-id="${escapeHtml(item.id)}" data-conv-title="${escapeHtml(item.title)}" data-conv-agent="${escapeHtml(item.agentId || '')}">
                        <span class="history-item-title">${escapeHtml(truncate(item.title || '新对话', 24))}</span>
                        <span class="history-item-meta">${escapeHtml(item.metaText)}</span>
                    </button>
                    ${local ? `<button type="button" class="history-item-del" data-conv-delete="${escapeHtml(item.id)}" title="移除本地记录">🗑</button>` : ''}
                </div>
            `;
        }).join('');
    },

    /** 后端 TSession → 抽屉视图项 { id, title, time, metaText } */
    _normalizeSessions(list) {
        return (Array.isArray(list) ? list : []).map(session => {
            const id = String(session?.SessionId ?? session?.sessionId ?? '');
            const beginTs = Number(session?.BeginTimestamp ?? session?.beginTimestamp ?? 0);
            const time = beginTs > 0 ? beginTs * 1000 : (Number(session?.updatedAt) || 0);
            const ended = Boolean(session?.Ended ?? session?.ended);
            const dateText = time ? formatDate(time) : '未知时间';
            const metaText = ended ? `${dateText} · 已结束` : dateText;
            return {
                id,
                title: String(session?.SessionName ?? session?.sessionName ?? '新对话'),
                // 会话绑定的智能体：选定该会话后，后续消息沿用同一 Agent
                agentId: String(session?.AgentId ?? session?.agentId ?? ''),
                time,
                metaText,
            };
        }).filter(item => item.id);
    },

    /** 从抽屉列表中移除一条会话（仅影响当前展示，后端记录仍在） */
    removeSessionFromList(convId) {
        if (!Array.isArray(this._sessions)) return;
        this._sessions = this._sessions.filter(item => item.id !== convId);
        this.renderHistory();
    },

    /** 后端不可用时的本地会话（localStorage）映射，字段与后端会话视图一致 */
    _localSessionsFallback() {
        return State.conversations.map(conv => {
            const count = Array.isArray(conv.messages) ? conv.messages.length : 0;
            return {
                id: conv.id,
                title: conv.title || '新对话',
                agentId: conv.agentId || '',
                time: conv.updatedAt || conv.createdAt || 0,
                metaText: `${formatDate(conv.updatedAt || conv.createdAt || Date.now())} · ${count} 条消息`,
            };
        });
    },

    scrollToBottom() {
        const container = this.els.messageList;
        requestAnimationFrame(() => {
            container.scrollTop = container.scrollHeight;
        });
    },

    scrollToTop() {
        const container = this.els.messageList;
        requestAnimationFrame(() => {
            container.scrollTop = 0;
        });
    },

    // HTML 转义(与各流式更新方法保持一致的转义规则)
    _escapeHtml(str) {
        return String(str ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
    },

    // 创建流式光标元素
    _makeCursor() {
        const c = document.createElement('span');
        c.className = 'cursor-blink';
        return c;
    },

    // 创建“已中断”标记元素
    _makeInterruptedTag() {
        const tag = document.createElement('span');
        tag.className = 'interrupted-tag';
        tag.textContent = '\u23F9\uFE0E 已中断'; // ⏹ 文本呈现,避免 emoji 背景图样
        return tag;
    },

    // 在流式消息上追加“已中断”标记（用户点击中断按钮后）。
    markStreamingInterrupted(msgId) {
        const container = this.els.messageList;
        const msgEl = container.querySelector(`.message[data-msg-id="${msgId}"]`);
        if (!msgEl) return;
        const bubble = msgEl.querySelector('.bubble');
        if (!bubble) return;
        if (bubble.querySelector('.interrupted-tag')) return; // 防重复
        bubble.appendChild(this._makeInterruptedTag());
        this.scrollToBottom();
    },

    // 输入框与发送按钮是否可用。
    // 以 State.isStreaming 为最终约束:流式输出未结束前输入框始终灰化,直到流式结束才恢复可用,
    // 避免抽屉开关等其它调用方在流式期间误把输入区重新启用。
    // 发送按钮在流式中由 updateSendButton 切换为中断按钮(始终可点)。
    setInputEnabled(enabled) {
        const input = this.els.chatInput;
        input.disabled = !enabled || State.isStreaming;
        if (enabled && !State.isStreaming) {
            input.focus();
        }
        this.updateSendButton();
    },

    clearInput() {
        this.els.chatInput.value = '';
        this.els.chatInput.style.height = 'auto';
        this.els.chatInput.focus();
        this.updateSendButton();
    },

    updateSendButton() {
        const btn = this.els.btnSend;
        const icon = btn.querySelector('.send-icon');
        if (State.isStreaming) {
            // 流式/思考中:发送按钮变为中断按钮,始终可点(点击即中断)。
            btn.disabled = false;
            btn.classList.add('interrupt');
            btn.title = '中断生成';
            this._setSendIcon(icon, ICON_INTERRUPT);
            return;
        }
        btn.classList.remove('interrupt');
        btn.title = '发送';
        this._setSendIcon(icon, ICON_SEND);
        const val = this.els.chatInput.value.trim();
        btn.disabled = !val || this.els.chatInput.disabled;
    },

    // 原子替换发送按钮图标:先清空再插入,避免部分浏览器(Safari)对 SVG 的
    // innerHTML 替换不彻底,导致旧的发送/中断图标残留叠加(表现为按钮上覆盖一层方块)。
    _setSendIcon(icon, svgHtml) {
        if (!icon) return;
        icon.textContent = '';
        icon.insertAdjacentHTML('beforeend', svgHtml);
    },

    updateUserInfo(username) {
        // 用户信息展示由主页(HomePage)负责，聊天面板内无需操作。
    },

    updateChatTitle(title, agentId) {
        // 防护：视图缺失 #chatTitle 时不抛错（避免拖垮登录/会话流程）
        if (this.els.chatTitle) {
            this.els.chatTitle.textContent = title || '新对话';
        }
        this.updateChatAgent(agentId);
    },

    /** 会话绑定的智能体徽标：有 agentId 才显示，便于确认历史会话将继续由哪个 Agent 处理 */
    updateChatAgent(agentId) {
        const badge = this.els.chatAgent;
        if (!badge) return;
        const id = String(agentId || '').trim();
        badge.textContent = id ? `🧩 ${id}` : '';
        badge.hidden = !id;
    },

    getInputValue() {
        return this.els.chatInput.value.trim();
    },

    isInputDisabled() {
        return this.els.chatInput.disabled;
    },

    focusInput() {
        this.els.chatInput.focus();
    },

    /* ========== 历史轮次（选中历史会话时展示） ========== */

    /** 轮次加载中占位 */
    showTurnLoading() {
        this._clearTurns();
        this.els.emptyState.style.display = 'none';
        const box = document.createElement('div');
        box.className = 'turn-loading';
        box.textContent = '正在加载历史对话…';
        this.els.messageList.appendChild(box);
    },

    /** 轮次加载失败提示 */
    showTurnError(message) {
        this._clearTurns();
        this.els.emptyState.style.display = 'none';
        const box = document.createElement('div');
        box.className = 'turn-error';
        box.textContent = `⚠️ ${message || '加载历史对话失败'}`;
        this.els.messageList.appendChild(box);
    },

    /**
     * 渲染某会话的历史对话（最近 TURNS_LIMIT 轮，按时间倒序：最新一轮在最上方）。
     *
     * 期望后端返回的单个轮次结构（字段大小写不敏感，前端同时兼容常见别名）：
     * {
     *   Seq: number,            // 轮次序号（从 1 开始）
     *   ChatTime: number,       // 提问时间，Unix 秒（毫秒亦可）
     *   RespTime: number,       // 回答时间，Unix 秒（毫秒亦可）
     *   Status: 0 | 1 | 2,      // 0=正常 1=中断无产出 2=中断有部分产出
     *   Question: string,       // 用户提问正文
     *   Answer: string,         // 助手回复正文
     *   Reasoning?: string,     // 可选：思考过程（reasoning_content）
     *   Tools?: Array<{         // 可选：本轮工具调用
     *     ToolName: string, ToolResp: string, CallTime: number, RespTime: number
     *   }>
     * }
     * @param {Array<object>} turns 后端轮次原始对象数组
     */
    renderTurns(turns) {
        this._clearTurns();
        const items = this._normalizeTurns(turns)
            .sort((a, b) => (b.time - a.time) || (b.seq - a.seq))
            .slice(0, TURNS_LIMIT);

        if (!items.length) {
            this.els.emptyState.style.display = 'flex';
            return;
        }
        // 中断轮即使没有正文也承载信息（"回答已中断：原因"），不能因此被当作"空卡片"过滤掉
        const hasContent = (turn) => Boolean(turn.question || turn.answer || turn.reasoning || turn.tools.length || turn.interrupted);
        if (!items.some(hasContent)) {
            // 后端只返回轮次元数据（没有 Question/Answer 正文），一次性说清楚，避免一排空卡片
            this.els.emptyState.style.display = 'none';
            const box = document.createElement('div');
            box.className = 'turn-empty-state';
            box.textContent = `服务端返回了 ${items.length} 轮记录，但没有对话正文（Question/Answer 字段为空），暂无法展示聊天内容。`;
            this.els.messageList.appendChild(box);
            return;
        }

        this.els.emptyState.style.display = 'none';
        const fragment = document.createDocumentFragment();
        items.forEach(turn => fragment.appendChild(this._makeTurnNode(turn)));
        this.els.messageList.appendChild(fragment);
        this.scrollToTop(); // 倒序展示：最新一轮在顶部
    },

    /**
     * TTurn → 视图项。
     * 时间统一转成毫秒；正文从多个候选字段里取第一个非空值，便于后端循序补充字段。
     */
    _normalizeTurns(list) {
        const STATUS_TEXT = { 0: '正常', 1: '已中断', 2: '部分中断' };
        const pick = (obj, keys) => {
            for (const key of keys) {
                const value = obj?.[key];
                if (typeof value === 'string' && value.trim()) return value;
            }
            return '';
        };

        return (Array.isArray(list) ? list : []).map(turn => {
            const chatTime = this._toMs(turn?.ChatTime ?? turn?.chatTime);
            const respTime = this._toMs(turn?.RespTime ?? turn?.respTime);
            const status = Number(turn?.Status ?? turn?.status ?? 0);
            const reason = Number(turn?.InterruptReason ?? turn?.interruptReason ?? 0);
            // 后端 SessionTurnView.TurnTools → json:"turnTools"；同时兼容 Tools/tools/ToolList 旧命名
            const tools = Array.isArray(turn?.turnTools) ? turn.turnTools
                : Array.isArray(turn?.Tools) ? turn.Tools
                : Array.isArray(turn?.tools) ? turn.tools
                : Array.isArray(turn?.ToolList) ? turn.ToolList
                : [];

            // 兼容后端把一轮拆成 messages 数组返回：取最后一条 user / assistant
            const messages = Array.isArray(turn?.Messages) ? turn.Messages
                : Array.isArray(turn?.messages) ? turn.messages
                : [];
            const roleOf = (m) => String(m?.Role ?? m?.role ?? '').toLowerCase();
            const textOf = (m) => String(m?.Content ?? m?.content ?? m?.Text ?? m?.text ?? '');
            const lastUser = [...messages].reverse().find(m => roleOf(m) === 'user');
            const lastAssistant = [...messages].reverse().find(m => roleOf(m) === 'assistant');

            // 后端 AnswerInterrupted=助手记录是 assistant:interrupted（只产出了部分回复）。
            // 以它为准补充中断判定，并回落到「部分中断」，避免正文被截断却看不出原因。
            const answerInterrupted = turn?.AnswerInterrupted === true || turn?.answerInterrupted === true;
            const interrupted = TURN_INTERRUPTED.has(status) || answerInterrupted;
            const effStatus = TURN_INTERRUPTED.has(status) ? status : (answerInterrupted ? 2 : status);

            // 一轮的实际耗时：优先用后端算好的 durationMs；老后端退回 (respTime-chatTime)。
            // 注意 t_turn 只有秒级时间戳：同一秒内完成时差值就是 0，不能当成"没有回复"。
            const explicitDuration = Number(turn?.DurationMs ?? turn?.durationMs ?? 0);
            const derivedDuration = (chatTime && respTime && respTime > chatTime) ? (respTime - chatTime) : 0;
            const durationMs = explicitDuration > 0 ? explicitDuration : derivedDuration;
            // hasReplyTime=true 表示这一轮确实有回复时点（可用 <1s 表达亚秒级耗时）
            const hasReplyTime = chatTime > 0 && respTime >= chatTime;

            return {
                seq: Number(turn?.Seq ?? turn?.seq ?? 0),
                time: chatTime || respTime || 0,
                respTime,
                chatTime,
                durationMs,
                hasReplyTime,
                status,
                interrupted,
                statusText: STATUS_TEXT[status] || '',
                interruptText: this._interruptText(effStatus, reason),
                question: pick(turn, ['Question', 'question', 'ReqMsg', 'reqMsg', 'UserMsg', 'userMsg', 'Prompt', 'prompt']) || (lastUser ? textOf(lastUser) : ''),
                answer: pick(turn, ['Answer', 'answer', 'Reply', 'reply', 'RespMsg', 'respMsg', 'AssistantMsg', 'assistantMsg', 'Content', 'content']) || (lastAssistant ? textOf(lastAssistant) : ''),
                reasoning: pick(turn, ['Reasoning', 'reasoning', 'ReasoningText', 'reasoningText', 'ReasoningContent', 'reasoningContent']),
                tools: tools.map(tool => ({
                    name: String(tool?.ToolName ?? tool?.toolName ?? tool?.name ?? '工具'),
                    detail: String(tool?.ToolResp ?? tool?.toolResp ?? tool?.detail ?? tool?.ToolResp ?? ''),
                    time: this._toMs(tool?.CallTime ?? tool?.callTime) || this._toMs(tool?.RespTime ?? tool?.respTime),
                })),
            };
        }).filter(item => item.seq > 0 || item.time > 0);
    },

    /** 中断文案：结合 status（有没有产出）和 reason（谁打断的）生成一句人读说明 */
    _interruptText(status, reason) {
        if (!TURN_INTERRUPTED.has(status)) return '';
        // reason=0 表示源头没记录中断来源（例如只靠 AnswerInterrupted 判定出来），此时不加原因后缀
        const reasonText = reason in INTERRUPT_REASON_TEXT ? INTERRUPT_REASON_TEXT[reason] : '原因未知';
        const suffix = reasonText ? `：${reasonText}` : '';
        if (status === 1) return `\u23F9\uFE0E 回答已中断${suffix}（本轮未产生回复）`;
        if (status === 3) return `\u26A0\uFE0E 回复未保存${suffix}`;
        return `\u23F9\uFE0E 回答已中断${suffix}`;
    },

    /** 时间戳统一转为毫秒（后端可能给秒或毫秒） */
    _toMs(value) {
        const num = Number(value) || 0;
        if (num <= 0) return 0;
        return num > 1e12 ? num : num * 1000;
    },

    /** 单轮节点：提问气泡 + 回答气泡（不显示"第 N 轮"） */
    _makeTurnNode(turn) {
        const wrap = document.createElement('div');
        wrap.className = 'turn-item';

        const body = document.createElement('div');
        body.className = 'turn-body';
        if (turn.question) {
            body.appendChild(this._makeTurnMessage('user', turn.question));
        }
        body.appendChild(this._makeAssistantTurn(turn));

        if (turn.time) {
            const meta = document.createElement('div');
            meta.className = 'turn-meta';

            const when = document.createElement('span');
            when.className = 'turn-meta__when';
            when.textContent = `${formatDate(turn.time)} ${formatTime(turn.time)}`;
            meta.appendChild(when);

            // 实际耗时：审计时最常被问的一句"这一轮跑了多久"。
            // 秒级时间戳下同一秒完成的轮次差值为 0，此时显示 "<1s" 而不是隐藏或显示 0s。
            if (turn.durationMs > 0) {
                const dur = document.createElement('span');
                dur.className = 'turn-meta__duration';
                dur.textContent = `耗时 ${this._formatDuration(turn.durationMs)}`;
                meta.appendChild(dur);
            } else if (turn.hasReplyTime) {
                const dur = document.createElement('span');
                dur.className = 'turn-meta__duration';
                dur.textContent = '耗时 <1s';
                dur.title = 't_turn 只记录到秒，同一秒内完成';
                meta.appendChild(dur);
            }

            if (Array.isArray(turn.tools) && turn.tools.length) {
                const toolCount = document.createElement('span');
                toolCount.className = 'turn-meta__tools';
                toolCount.textContent = `工具 ${turn.tools.length} 次`;
                meta.appendChild(toolCount);
            }

            body.appendChild(meta);
        }

        wrap.appendChild(body);
        return wrap;
    },

    /** 气泡行（用户提问右对齐 / 助手回答左对齐） */
    _makeTurnMessage(role, text) {
        const row = document.createElement('div');
        row.className = `turn-msg ${role}`;

        const avatar = document.createElement('div');
        avatar.className = 'turn-avatar';
        avatar.textContent = role === 'user'
            ? (State.user ? getInitials(State.user.username) : 'U')
            : 'AI';

        const bubble = document.createElement('div');
        bubble.className = 'turn-bubble';
        bubble.innerHTML = this._escapeHtml(text).replace(/\n/g, '<br/>');

        if (role === 'user') {
            row.appendChild(bubble);
            row.appendChild(avatar);
        } else {
            row.appendChild(avatar);
            row.appendChild(bubble);
        }
        return row;
    },

    /**
     * 助手回答：
     * - 正常结束：展示思考过程（可选）、工具卡片（可选）与回答正文；
     * - 被中断：展示已产出的部分回答（若有），并明确标注中断原因；
     * - 完全无产出：仅展示中断说明。
     */
    _makeAssistantTurn(turn) {
        const row = this._makeTurnMessage('assistant', '');
        const bubble = row.querySelector('.turn-bubble');

        if (turn.reasoning) {
            const details = document.createElement('details');
            details.className = 'reasoning-wrap';
            const summary = document.createElement('summary');
            summary.textContent = `${State.agentEmoji || '🤖'} 思考过程`;
            const text = document.createElement('div');
            text.className = 'reasoning-text';
            text.innerHTML = this._escapeHtml(turn.reasoning).replace(/\n/g, '<br/>');
            details.appendChild(summary);
            details.appendChild(text);
            bubble.appendChild(details);
        }

        if (turn.tools.length) {
            const list = document.createElement('div');
            list.className = 'tool-list';
            turn.tools.forEach(tool => {
                const item = document.createElement('div');
                item.className = 'tool-item done';
                const header = document.createElement('div');
                header.className = 'tool-header';
                header.innerHTML = `<span class="tool-icon">⚙️</span><span class="tool-name">${this._escapeHtml(tool.name)}</span>`;
                if (tool.time) {
                    const time = document.createElement('span');
                    time.className = 'tool-status';
                    time.textContent = formatTime(tool.time);
                    header.appendChild(time);
                }
                item.appendChild(header);
                if (tool.detail) {
                    const detail = document.createElement('div');
                    detail.className = 'tool-detail';
                    detail.textContent = tool.detail;
                    item.appendChild(detail);
                }
                list.appendChild(item);
            });
            bubble.appendChild(list);
        }

        if (turn.answer) {
            const content = document.createElement('div');
            content.className = 'turn-answer';
            content.innerHTML = this._escapeHtml(turn.answer).replace(/\n/g, '<br/>');
            bubble.appendChild(content);
        }

        if (turn.interrupted) {
            // 中断：以醒目标记替代"完整回答"，并给出中断来源
            const tag = document.createElement('div');
            tag.className = 'interrupted-tag turn-interrupt';
            tag.textContent = turn.interruptText;
            bubble.appendChild(tag);
        } else if (!turn.answer) {
            const empty = document.createElement('div');
            empty.className = 'turn-empty';
            empty.textContent = '该轮暂无回复内容';
            bubble.appendChild(empty);
        }
        return row;
    },

    _clearTurns() {
        this.els.messageList.querySelectorAll('.turn-item, .turn-loading, .turn-error, .turn-empty-state').forEach(el => el.remove());
    },

    /** 设置空状态提示语；不传则恢复默认文案 */
    setEmptyStateHint(text) {
        const p = this.els.emptyState?.querySelector('p');
        if (p) p.textContent = text || DEFAULT_EMPTY_HINT;
    },

    reset() {
        this.closeHistory();
        this.setEmptyStateHint();
        this._stopAllToolTimers();  // 消息清空后计时器必须停掉，否则会刷新已移除的节点
        this._sessions = null;      // 切换登录用户后按新用户重新拉取
        this._sessionsError = '';
        if (this.els.chatTitle) {
            this.els.chatTitle.textContent = '新对话';
        }
        this.els.historyList.innerHTML = '';
        this._clearTurns();
        this.els.messageList.querySelectorAll('.message').forEach(el => el.remove());
        this.els.emptyState.style.display = 'flex';
    },
};
