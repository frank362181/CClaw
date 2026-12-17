/**
 * ============================================================
 * 主页组件控制器 (HomePage)
 * ============================================================
 * 登录成功后显示的主页面：
 *   - 顶部内容头：品牌标识 + 面包屑 + 用户菜单（系统设置 / 修改密码 / 修改个人信息）+ 退出登录
 *   - 核心内容显示区域（按菜单动态渲染，登录后直接进入「我的项目」）
 *   - 右上角聊天气泡：点击后由外部以抽屉方式打开 chat.html
 *
 * 高内聚：仅负责主页视图的渲染与交互。
 * 低耦合：不直接依赖 App，通过注入回调与外部协作；
 * 「我的工作台」的 DAG 查看复用 ChatPage 的计划卡片渲染（保证与聊天 UI 一致）；
 *         打开聊天抽屉、退出登录等跨组件动作交由外部处理。
 */

import { getInitials, genId, escapeHtml, formatBytes, normalizeSessionId } from '../utils/helper.js';
import { State } from './state.js';
import { API } from './api.js';
import { CONFIG, estimateCost } from './config.js';
import { ChatPage } from './chat.js?v=20261216e';

/* ---------- 内容页定义 ----------
   npa：默认落地页（左内容 + 右聊天左右分栏）；
   settings：右上角用户菜单入口，fullscreen=true → 打开时占满整个页面
   （隐藏右侧聊天面板），返回工作台时恢复分栏与聊天。 */
const MENUS = {
    npa: { id: 'npa', label: '我的工作台', title: '我的工作台', fullscreen: false },
    settings: { id: 'settings', label: '系统设置', title: '系统设置', fullscreen: true },
};

/* 登录后的默认落地页：我的项目 */
const DEFAULT_MENU = 'npa';

/* ---------- 系统设置：Agents / Skills 展示数据（MCP / Storages / Knowledge 暂无后端数据） ---------- */
/*
 * 纯演示数据（仅 CONFIG.ENABLE_MOCK=true 时使用）。
 * 重要：这里的 id / 模型名**故意**带 mock- 前缀，不伪装成后端编码值
 * （真实 AgentId 形如 agent_001，模型名来自 agent 配置如 deepseek-v4-pro）。
 * 旧版把「assistant / npa-manager / cclaw-gpt-4o」当作真实 id 展示，
 * 一旦后端拉取失败降级到这份数据，详情页保存就会拿假 id 去提交（4001/4002）。
 */
const MOCK_AGENTS = [
    { id: 'mock-agent-1', name: '通用助手（示例）', icon: '🤖', desc: '日常问答与通用任务处理', model: 'mock-model', disabled: false, status: '运行中', default: true },
    { id: 'mock-agent-2', name: '数据分析（示例）', icon: '📊', desc: '数据统计、洞察与可视化', model: 'mock-model', disabled: false, status: '运行中', default: false },
];

/* 智能体详情 Tab 页签定义 */
const AGENT_TABS = [
    { id: 'basic', label: '基本信息' },
    { id: 'workspace', label: '工作空间' },
];

/* 智能体详情编辑表单字段（显式排除 owner_id / agent_id / d_version 等只读或后端维护字段）
   tab: basic=基本信息页签（身份/模型/形象 + 运行配置）；workspace=工作空间页签（启动文件 + 技能，见 _renderWorkspaceFiles） */
const AGENT_FORM_FIELDS = [
    // 基本信息页签
    { key: 'AgentName', label: '名称', type: 'text', required: true, maxlength: 64, tab: 'basic', section: '基本信息' },
    { key: 'Description', label: '描述', type: 'text', maxlength: 128, tab: 'basic', section: '基本信息' },
    { key: 'IsDefault', label: '默认 Agent', type: 'switch', tab: 'basic', section: '基本信息' },
    { key: 'Disabled', label: '已禁用', type: 'switch', tab: 'basic', section: '基本信息' },
    { key: 'PrimaryModel', label: '主模型', type: 'text', required: true, maxlength: 32, tab: 'basic', section: '模型配置' },
    { key: 'Fallbacks', label: '兜底模型', type: 'text', maxlength: 128, tab: 'basic', section: '模型配置' },
    { key: 'ImageName', label: '形象名称', type: 'text', maxlength: 32, tab: 'basic', section: '形象配置' },
    { key: 'ImageEmoji', label: '形象表情', type: 'emoji', tab: 'basic', section: '形象配置' },
    { key: 'ImageTheme', label: '形象主题', type: 'text', maxlength: 64, tab: 'basic', section: '形象配置' },
    { key: 'CompactionMode', label: '压缩模式', type: 'select', options: [{ value: 0, label: '整体摘要' }, { value: 1, label: '分块摘要' }], tab: 'basic', section: '上下文与压缩' },
    // reverse_token_floor 是**系统提示预留**（启动文档 + 折叠进 system 的历史摘要的额度），
    // 约束的是"历史可以占多少"，不是"历史至少要保留多少" —— 旧标签把方向写反了（当成历史下限）。
    { key: 'ReverseTokenFloor', label: '系统提示预留 Token', type: 'number', min: 1, tab: 'basic', section: '上下文与压缩' },
    { key: 'MaxConcurrents', label: '最大并发数', type: 'number', min: 1, max: 10, tab: 'basic', section: '并发与限制' },
    { key: 'SubAgents', label: '子 Agent 上限', type: 'number', min: 1, max: 8, step: 1, tab: 'basic', section: '并发与限制' },
    { key: 'ReasoningMode', label: '推理展示方式', type: 'select', options: [{ value: 0, label: '不展示' }, { value: 1, label: '生成后附带' }, { value: 2, label: '实时流' }], tab: 'basic', section: '推理与工具' },
    { key: 'ToolProgress', label: '工具执行进度', type: 'select', options: [{ value: 0, label: '简洁' }, { value: 1, label: '附具体命令' }], tab: 'basic', section: '推理与工具' },
];

/* 形象表情选择列表（表情选择器） */
const EMOJI_PICKER_OPTIONS = [
    '😀', '😃', '😄', '😁', '😆', '😅', '😂', '🤣', '😊', '😇', '🙂', '😉',
    '😍', '🥰', '😘', '😜', '🤪', '😎', '🤓', '🥳', '😏', '😌', '😴', '🤔',
    '🤗', '🤩', '😭', '😢', '😡', '😱', '😷', '🤒', '🥺', '😳', '🤯', '😇',
    '🤖', '👾', '👽', '🤝', '👍', '👎', '👏', '🙌', '👌', '🤙', '💪', '✌️',
    '🐱', '🐶', '🦊', '🐼', '🐨', '🐯', '🦁', '🐮', '🐷', '🐸', '🐵', '🦄',
    '🌈', '⭐', '🔥', '💡', '💎', '💰', '🏆', '🎯', '🎨', '🚀', '🏦', '⚖️',
];

/* 详情表单必填校验提示 */
const AGENT_FORM_REQUIRED = {
    AgentName: '名称',
    PrimaryModel: '主模型',
};

const MOCK_SKILLS = [
    { id: 'mock-skill-1', name: '代码搜索（示例）', icon: '🔍', desc: '在工作区中检索代码与文档', enabled: true },
    { id: 'mock-skill-2', name: '网页抓取（示例）', icon: '🌐', desc: '抓取并解析网页内容', enabled: true },
    { id: 'mock-skill-3', name: '定时任务（示例）', icon: '⏰', desc: '按计划自动执行任务', enabled: false },
];

/* ========== 我的工作台（NPA）：执行结果（数据来自后端数据库） ========== */

/* 「输出」面板：每轮对话的 token 用量最多保留多少行（超出丢弃最旧的） */
const TOKEN_USAGE_MAX_ROWS = 50;

/* 执行记录状态 → 展示文案与样式（复用聊天计划卡片的 .plan-node-state 配色类） */
const WB_STATUS = {
    succeeded: { text: '已完成', cls: 'is-done' },
    success: { text: '已完成', cls: 'is-done' },
    done: { text: '已完成', cls: 'is-done' },
    completed: { text: '已完成', cls: 'is-done' },
    degraded: { text: '降级', cls: 'is-degraded' },
    running: { text: '执行中', cls: 'is-running' },
    pending: { text: '等待中', cls: 'is-running' },
    executing: { text: '执行中', cls: 'is-running' },
    in_progress: { text: '执行中', cls: 'is-running' },
    failed: { text: '失败', cls: 'is-failed' },
    error: { text: '失败', cls: 'is-failed' },
    timeout: { text: '超时', cls: 'is-failed' },
    blocked: { text: '阻塞', cls: 'is-blocked' },
    skipped: { text: '跳过', cls: 'is-skipped' },
    canceled: { text: '已取消', cls: 'is-skipped' },
    cancelled: { text: '已取消', cls: 'is-skipped' },
};

/* 节点终态集合：用于计算工作台 DAG 卡片上的完成进度 */
const WB_TERMINAL_STATUS = new Set([
    'succeeded', 'success', 'done', 'completed', 'degraded',
    'failed', 'error', 'timeout', 'blocked', 'skipped', 'canceled', 'cancelled',
]);

/* 兼容后端 camelCase / snake_case 字段 */
function wbPick(obj, ...keys) {
    for (const key of keys) {
        if (obj && obj[key] !== undefined && obj[key] !== null) return obj[key];
    }
    return undefined;
}

function wbParseJson(value) {
    if (typeof value === 'string') {
        const text = value.trim();
        if (!text) return null;
        try { return JSON.parse(text); } catch { return null; }
    }
    return value && typeof value === 'object' ? value : null;
}

function wbToBool(value) {
    if (typeof value === 'boolean') return value;
    if (typeof value === 'number') return value !== 0;
    if (typeof value === 'string') return ['1', 'true', 'yes'].includes(value.trim().toLowerCase());
    return false;
}

/* 单步运行态归一化：字段与聊天中 applyPlanTask 合并后的结构保持一致 */
function wbNormalizeNodeState(raw) {
    if (!raw || typeof raw !== 'object') return null;
    const gate = wbPick(raw, 'gatePass', 'gate_pass');
    return {
        status: String(wbPick(raw, 'status') || ''),
        tries: Number(wbPick(raw, 'tries')) || 0,
        artifact: String(wbPick(raw, 'artifact', 'outputName', 'output_name') || ''),
        gatePass: gate === undefined ? undefined : wbToBool(gate),
        elapsedMs: Number(wbPick(raw, 'elapsedMs', 'elapsed_ms')) || 0,
        toolCalls: Number(wbPick(raw, 'toolCalls', 'tool_calls')) || 0,
        error: String(wbPick(raw, 'error', 'err') || ''),
        section: String(wbPick(raw, 'section') || ''),
        kind: String(wbPick(raw, 'kind') || ''),
    };
}

/* 单条执行记录归一化（后端返回字段宽松兼容 camelCase / snake_case） */
function wbNormalizeRecord(raw, index) {
    if (!raw || typeof raw !== 'object') return null;

    const dag = wbParseJson(wbPick(raw, 'dag', 'DAG', 'planDag', 'plan_dag'));
    const result = wbParseJson(wbPick(raw, 'result', 'planResult', 'plan_result')) || null;

    // 节点运行态：兼容 {taskId: state} 对象，或随 tasks 数组直接返回
    const statesRaw = wbParseJson(wbPick(raw, 'nodeStates', 'node_states', 'states'));
    const nodeStates = {};
    if (statesRaw && typeof statesRaw === 'object' && !Array.isArray(statesRaw)) {
        Object.entries(statesRaw).forEach(([taskId, st]) => {
            const normalized = wbNormalizeNodeState(st);
            if (taskId && normalized) nodeStates[String(taskId)] = normalized;
        });
    }
    const rawTasks = wbPick(raw, 'tasks');
    if (Array.isArray(rawTasks)) {
        rawTasks.forEach((task) => {
            const taskId = String(wbPick(task, 'taskId', 'task_id', 'id') || '');
            if (!taskId || nodeStates[taskId]) return;
            const normalized = wbNormalizeNodeState(task);
            if (normalized) nodeStates[taskId] = normalized;
        });
    }
    // dag.tasks 自带 status（后端一次性聚合）时也合并进 nodeStates
    if (dag && Array.isArray(dag.tasks)) {
        dag.tasks.forEach((task) => {
            if (!task || !task.status) return;
            const taskId = String(task.id || '');
            if (!taskId || nodeStates[taskId]) return;
            const normalized = wbNormalizeNodeState(task);
            if (normalized) nodeStates[taskId] = normalized;
        });
    }

    const reportPath = String(wbPick(raw, 'reportPath', 'report_path')
        || wbPick(result || {}, 'reportPath', 'report_path') || '').trim();
    const reportName = String(wbPick(raw, 'reportName', 'report_name')
        || wbPick(result || {}, 'reportName', 'report_name') || '').trim()
        || (reportPath ? reportPath.split(/[\\/]/).pop() : '');

    const statusRaw = String(wbPick(raw, 'status', 'planStatus', 'plan_status')
        || wbPick(result || {}, 'status') || '').trim();

    return {
        key: String(wbPick(raw, 'turnId', 'turn_id', 'id') || index),
        debtor: String(wbPick(raw, 'debtor', 'debtorName', 'debtor_name') || '—').trim() || '—',
        loanAmount: wbPick(raw, 'loanAmount', 'loan_amount', 'totalAmount', 'total_amount'),
        defaultAmount: wbPick(raw, 'defaultAmount', 'default_amount', 'overdueAmount', 'overdue_amount', 'debtAmount', 'debt_amount'),
        createdAt: wbPick(raw, 'createdAt', 'created_at', 'createTime', 'create_time', 'createdDate', 'created_date'),
        status: statusRaw,
        archiveNo: String(wbPick(raw, 'archiveNo', 'archive_no') || '').trim(),
        dag,
        nodeStates,
        result,
        reportPath,
        reportName,
    };
}

/* 金额展示：数字按千分位 + 元；后端若已返回带单位/格式化字符串则原样展示 */
function wbFormatMoney(value) {
    if (value === null || value === undefined || value === '') return '—';
    if (typeof value === 'string') {
        const text = value.trim();
        if (!text) return '—';
        if (!/^-?\d+(\.\d+)?$/.test(text)) return text;
        value = Number(text);
    }
    const num = Number(value);
    if (!Number.isFinite(num)) return '—';
    return `${num.toLocaleString('zh-CN', { minimumFractionDigits: 0, maximumFractionDigits: 2 })} 元`;
}

/* 创建日期：兼容 unix 秒 / 毫秒 / ISO 字符串 */
function wbParseDate(value) {
    if (value === null || value === undefined || value === '') return null;
    if (typeof value === 'number' || /^\d+$/.test(String(value).trim())) {
        let n = Number(value);
        if (n > 0 && n < 1e12) n *= 1000; // 秒 → 毫秒
        const d = new Date(n);
        return Number.isNaN(d.getTime()) ? null : d;
    }
    const d = new Date(String(value));
    return Number.isNaN(d.getTime()) ? null : d;
}

function wbFormatDate(value) {
    const d = wbParseDate(value);
    if (!d) return (value === null || value === undefined || value === '') ? '—' : String(value);
    const p = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

function wbFormatDateTime(value) {
    const d = wbParseDate(value);
    if (!d) return '';
    const p = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

function wbStatusBadge(status) {
    const key = String(status || '').trim().toLowerCase();
    const entry = WB_STATUS[key];
    if (entry) return entry;
    if (!key) return { text: '—', cls: '' };
    return { text: String(status), cls: '' };
}

/* 异常状态：状态列在圆点旁显示 i 提示（降级 / 失败 / 阻塞 / 跳过 / 取消等） */
const WB_ABNORMAL_STATUS = new Set([
    'degraded', 'failed', 'error', 'timeout', 'blocked', 'skipped', 'canceled', 'cancelled',
]);

function wbStatusDot(status) {
    const badge = wbStatusBadge(status);
    if (!badge.cls) return '';
    return `<span class="wb-status-dot plan-dot ${badge.cls}" title="${escapeHtml(badge.text)}" aria-label="${escapeHtml(badge.text)}"></span>`;
}

function wbStatusInfo(rec) {
    const key = String(rec?.status || '').trim().toLowerCase();
    if (!WB_ABNORMAL_STATUS.has(key)) return null;

    const badge = wbStatusBadge(rec.status);
    const states = rec?.nodeStates && typeof rec.nodeStates === 'object' ? rec.nodeStates : {};
    const tasks = Array.isArray(rec?.dag?.tasks) ? rec.dag.tasks : [];
    const labelOf = (taskId) => {
        const task = tasks.find(t => String(t?.id || '') === String(taskId));
        return String(task?.label || task?.section || task?.title || taskId || '').trim() || '某一步骤';
    };
    const entries = Object.entries(states);
    const degraded = entries.filter(([, st]) => String(st?.status || '').toLowerCase() === 'degraded');
    const failed = entries.filter(([, st]) => ['failed', 'error', 'timeout', 'blocked'].includes(String(st?.status || '').toLowerCase()));

    let detail = '';
    if (key === 'degraded' || degraded.length) {
        const names = degraded.slice(0, 3).map(([taskId]) => labelOf(taskId));
        detail = names.length
            ? `该次执行有 ${degraded.length} 个步骤降级（${names.join('、')}），部分内容可能为占位，需人工复核后交付。`
            : '该次执行存在降级步骤：部分内容可能为占位，需人工复核后交付。';
    } else if (failed.length) {
        const [taskId, st] = failed[0];
        detail = `${labelOf(taskId)} 执行异常${st?.error ? `：${st.error}` : ''}`;
        if (failed.length > 1) detail += `；另有 ${failed.length - 1} 个步骤异常`;
    } else {
        switch (key) {
            case 'failed':
            case 'error': detail = '该次执行失败，报告可能未生成或不完整。'; break;
            case 'timeout': detail = '该次执行超时，部分步骤可能未完成。'; break;
            case 'blocked': detail = '该次执行存在被阻塞的步骤，后续步骤可能未执行。'; break;
            case 'canceled':
            case 'cancelled': detail = '该次执行已取消，部分步骤未执行。'; break;
            case 'skipped': detail = '该次执行有步骤被跳过。'; break;
            default: detail = '该次执行状态异常，请注意核查。';
        }
    }

    return { cls: badge.cls, detail };
}

/* 宽松布尔转换：兼容 true/false、1/0、'1'/'true' 等后端常见取值 */
function toBool(value) {
    if (typeof value === 'boolean') return value;
    if (typeof value === 'number') return value !== 0;
    if (typeof value === 'string') {
        const t = value.trim().toLowerCase();
        return t === '1' || t === 'true' || t === 'yes';
    }
    return false;
}

/* 后端 TAgent → 前端展示卡片模型（防御性归一化，兼容大小写字段） */
function normalizeAgent(agent) {
    if (!agent || typeof agent !== 'object') return null;
    const id = String(agent.AgentId || agent.agentId || genId());
    const disabled = Boolean(agent.Disabled ?? agent.disabled);
    return {
        id,
        name: String(agent.AgentName || agent.ImageName || agent.agentName || '未命名智能体'),
        icon: String(agent.ImageEmoji || agent.imageEmoji || '🤖'),
        desc: String(agent.Description || agent.description || agent.Workspace || agent.workspace || ''),
        model: String(agent.PrimaryModel || agent.primaryModel || '—'),
        // disabled 是唯一事实（对应后端 TAgent.Disabled）；status 只是**展示文案**，
        // 不参与任何业务判断 —— 旧代码用 status === '已暂停' 反推 Disabled 提交后端，
        // 中文文案一变就会把启用/禁用写反。
        disabled,
        status: disabled ? '已暂停' : '运行中',
        // 默认 Agent 标记：兼容后端字段 is_default / IsDefault
        default: toBool(agent.is_default ?? agent.IsDefault),
        // 保留后端原始对象，供详情页展示完整字段
        raw: agent,
    };
}

/* SKILL 作用域文案：与后端 SkillScope 常量一致（0 系统 / 1 个人 / 2 项目 / 3 插件） */
const SKILL_SCOPE_LABELS = ['系统', '个人', '项目', '插件'];

function skillScopeLabel(scope) {
    return SKILL_SCOPE_LABELS[Number(scope)] || '未知';
}

/* 后端 Skill 作用域 → 卡片图标（后端无图标字段，按作用域映射兜底，保持 Mock 卡片图标位风格） */
const SKILL_SCOPE_ICONS = ['🛠️', '👤', '📁', '🧩'];

function skillScopeIcon(scope) {
    return SKILL_SCOPE_ICONS[Number(scope)] || '🧩';
}

/* 后端 TSkill → 前端展示模型（防御性归一化，兼容大小写字段与本地示例字段） */
function normalizeSkill(skill) {
    if (!skill || typeof skill !== 'object') return null;
    const scope = Number(skill.skillScope ?? skill.SkillScope ?? 0);
    // 兼容后端字段 Disabled/disabled 与本地示例字段 enabled
    const disabled = Boolean(skill.Disabled ?? skill.disabled ?? (skill.enabled !== undefined && !skill.enabled));
    const dir = String(skill.skillDir || skill.SkillDir || '');
    return {
        id: String(skill.skillId || skill.SkillId || skill.id || genId()),
        name: String(skill.skillName || skill.SkillName || skill.name || '未命名技能'),
        // 卡片展示字段：优先取显式提供（Mock 示例），否则按作用域映射图标、用目录/作用域作描述兜底
        icon: String(skill.icon || skillScopeIcon(scope)),
        desc: String(skill.desc || dir || `${skillScopeLabel(scope)}技能`),
        dir,
        version: Number(skill.dVersion ?? skill.DVersion ?? 0) || 0,
        scope,
        scopeLabel: skillScopeLabel(scope),
        enabled: !disabled,
        status: disabled ? '未启用' : '已启用',
        raw: skill,
    };
}

export const HomePage = {
    comp: null,
    els: {},
    handlers: {},
    username: '',
    currentMenu: DEFAULT_MENU,
    menuHistory: [],       // 页面来源栈（仅记录当前页的上一个页面，用于「返回」）
    skillsFilter: 'all',
    agents: null,          // 智能体列表（null=尚未加载，由后端接口填充）
    agentsLoading: false,  // 防止重复并发加载
    agentsError: '',       // 智能体列表加载失败原因（非空时展示错误空状态，不降级伪造数据）
    currentAgentDetail: null, // 当前智能体详情（null=不在详情页）
    currentAgentTab: 'basic', // 详情页当前激活页签（basic / workspace）
    startupFilesCache: null,  // 当前智能体启动文件清单缓存 { agentId, list }（离开详情页/切换 agent 时失效）
    skills: null,             // 技能列表（null=尚未加载，由后端 GetSkills 填充；公司级，非按 agent）
    skillsError: '',          // 技能列表加载失败原因（同上）
    _skillsLoadPromise: null, // 进行中的技能列表加载 Promise（去重 + 供等待）
    // 我的工作台：债务人不良资产尽职调查执行结果（来自后端数据库）
    workbenchRecords: [],
    workbenchLoading: false,
    workbenchError: '',
    _workbenchReqSeq: 0,
    _wbSyncSeq: 0,
    _wbSyncRetryTimer: null,
    _dagRecord: null,
    _wbReportSeq: 0,
    _layoutFullscreen: false, // 当前是否处于全屏沉浸页（系统设置）；用于只在真正切换时通知外部

    // 「输出」面板：每轮聊天的 token 用量（最新在前，最多保留 TOKEN_USAGE_MAX_ROWS 条）
    tokenUsageRows: [],
    _onTokenUsage: null,

    /**
     * 初始化组件
     * @param {object} comp 组件实例（mountComponent 返回）
     * @param {{ onConfirmLogout?: Function }} handlers
     */
    init(comp, handlers = {}) {
        this.comp = comp;
        this.handlers = handlers;
        this.els = {
            homePage: comp.query('#homePage'),
            homeBrand: comp.query('#homeBrand'),
            contentTitle: comp.query('#contentTitle'),
            contentBreadcrumb: comp.query('.content-breadcrumb'),
            crumbHome: comp.query('#crumbHome'),
            contentView: comp.query('#contentView'),
            btnHomeLogout: comp.query('#btnHomeLogout'),
            homeAvatar: comp.query('#homeAvatar'),
            homeUserName: comp.query('#homeUserName'),
            // 退出确认弹窗
            logoutConfirm: comp.query('#homeLogoutConfirm'),
            btnCancelLogout: comp.query('#btnCancelLogout'),
            btnConfirmLogout: comp.query('#btnConfirmLogout'),
            // 我的工作台：DAG 查看弹窗
            wbDagModal: comp.query('#wbDagModal'),
            wbDagTitle: comp.query('#wbDagTitle'),
            wbDagBody: comp.query('#wbDagBody'),
            btnWbDagClose: comp.query('#btnWbDagClose'),
            // 我的工作台：报告查看弹窗
            wbReportModal: comp.query('#wbReportModal'),
            wbReportName: comp.query('#wbReportName'),
            wbReportMeta: comp.query('#wbReportMeta'),
            wbReportPre: comp.query('#wbReportPre'),
            wbReportHint: comp.query('#wbReportHint'),
            btnWbReportClose: comp.query('#btnWbReportClose'),
            // 用户菜单（点击登录名弹出）
            homeUserInfo: comp.query('#homeUserInfo'),
            userMenu: comp.query('#userMenu'),
            btnSystemSettings: comp.query('#btnSystemSettings'),
            btnChangePassword: comp.query('#btnChangePassword'),
            btnEditProfile: comp.query('#btnEditProfile'),
            // 修改密码弹窗
            changePwdModal: comp.query('#changePwdModal'),
            btnChangePwdCancel: comp.query('#btnChangePwdCancel'),
            btnChangePwdConfirm: comp.query('#btnChangePwdConfirm'),
            oldPassword: comp.query('#oldPassword'),
            newPassword: comp.query('#newPassword'),
            confirmPassword: comp.query('#confirmPassword'),
            changePwdError: comp.query('#changePwdError'),
            // 修改个人信息弹窗
            editProfileModal: comp.query('#editProfileModal'),
            btnEditProfileCancel: comp.query('#btnEditProfileCancel'),
            btnEditProfileConfirm: comp.query('#btnEditProfileConfirm'),
            profileDisplayName: comp.query('#profileDisplayName'),
            profileEmail: comp.query('#profileEmail'),
            editProfileError: comp.query('#editProfileError'),
        };

        // 品牌标识 / 面包屑：品牌与「首页」一键回到我的项目；详情页点当前页签返回系统设置
        this.els.homeBrand.addEventListener('click', (e) => {
            e.preventDefault();
            this.backToDefaultMenu();
        });
        this.els.contentBreadcrumb.addEventListener('click', (e) => {
            if (e.target.closest('#crumbHome')) { this.backToDefaultMenu(); return; }
            if (this.currentAgentDetail) { this.closeAgentDetail(); return; }
            this.backToDefaultMenu();
        });

        // 退出登录：先弹出二次确认（是否真正退出由外部决定）
        this.els.btnHomeLogout.addEventListener('click', () => this.openLogoutConfirm());
        this.els.btnCancelLogout.addEventListener('click', () => this.closeLogoutConfirm());
        this.els.btnConfirmLogout.addEventListener('click', () => this.handlers.onConfirmLogout?.());
        this.els.logoutConfirm.addEventListener('click', (e) => {
            if (e.target === this.els.logoutConfirm) this.closeLogoutConfirm();
        });

        // 动态内容通过事件委托绑定（内容随菜单切换重建，避免重复绑定）
        this.els.contentView.addEventListener('click', (e) => {
            // 表情选择：点击弹层与打开按钮之外先关闭所有表情弹层
            const emojiPopup = e.target.closest('[data-emoji-popup]');
            const emojiPicker = e.target.closest('[data-emoji-picker]');
            if (!emojiPopup && !emojiPicker) this._closeEmojiPopups();
            if (emojiPicker) { this.toggleEmojiPicker(emojiPicker.dataset.emojiPicker); return; }
            const emojiItem = e.target.closest('[data-emoji-item]');
            if (emojiItem) { this.pickEmoji(emojiItem.dataset.emojiItem); return; }

            // 系统设置：智能体卡片 → 详情二级页；详情页返回/保存按钮
            const agentCard = e.target.closest('[data-agent]');
            if (agentCard) { this.openAgentDetail(agentCard.dataset.agent); return; }
            if (e.target.closest('#btnBackToSettings')) { this.closeAgentDetail(); return; }
            // 智能体详情：一键返回我的项目
            if (e.target.closest('#btnBackToHomeFromDetail')) { this.backToDefaultMenu(); return; }
            // 系统设置工具栏：返回进入设置前的页面
            if (e.target.closest('#btnBackFromSettings')) { this.goBack(); return; }
            if (e.target.closest('#btnSaveAgent')) { this.submitAgentEdit(); return; }
            const agentTab = e.target.closest('[data-agent-tab]');
            if (agentTab) { this.switchAgentTab(agentTab.dataset.agentTab); return; }
            const agentCollapse = e.target.closest('[data-agent-collapse]');
            if (agentCollapse) { this.toggleAgentSection(agentCollapse.dataset.agentCollapse, agentCollapse); return; }
            const startupFileBtn = e.target.closest('[data-startup-file]');
            if (startupFileBtn) { this.openStartupFile(startupFileBtn.dataset.startupFile); return; }

            if (e.target.closest('#btnWorkbenchRefresh')) { this._refreshWorkbench(); return; }
            const dagBtn = e.target.closest('[data-wb-dag]');
            if (dagBtn) { e.preventDefault(); this.openWorkbenchDag(Number(dagBtn.dataset.wbDag)); return; }
            const reportBtn = e.target.closest('[data-wb-report]');
            if (reportBtn) { e.preventDefault(); this.openWorkbenchReport(Number(reportBtn.dataset.wbReport)); return; }
            const skillFilterBtn = e.target.closest('[data-skills-filter]');
            if (skillFilterBtn) { this.setSkillsFilter(skillFilterBtn.dataset.skillsFilter); return; }
        });
        // 系统设置：Skills 搜索框输入过滤
        this.els.contentView.addEventListener('input', (e) => {
            if (e.target.id === 'skillsSearch') this._applySkillFilters();
        });
        // 我的工作台：DAG / 报告查看弹窗
        this.els.btnWbDagClose.addEventListener('click', () => this.closeWorkbenchDag());
        this.els.wbDagModal.addEventListener('click', (e) => {
            if (e.target === this.els.wbDagModal) this.closeWorkbenchDag();
        });
        this.els.btnWbReportClose.addEventListener('click', () => this.closeWorkbenchReport());
        this.els.wbReportModal.addEventListener('click', (e) => {
            if (e.target === this.els.wbReportModal) this.closeWorkbenchReport();
        });

        // 用户菜单：点击登录名弹出 系统设置 / 修改密码 / 修改个人信息
        this.els.homeUserInfo.addEventListener('click', (e) => {
            e.stopPropagation();
            this.toggleUserMenu();
        });
        this.els.btnSystemSettings.addEventListener('click', () => {
            this.closeUserMenu();
            this.selectMenu('settings');
        });
        this.els.btnChangePassword.addEventListener('click', () => {
            this.closeUserMenu();
            this.openChangePwdModal();
        });
        this.els.btnEditProfile.addEventListener('click', () => {
            this.closeUserMenu();
            this.openEditProfileModal();
        });
        this.els.homePage.addEventListener('click', (e) => {
            if (!e.target.closest('.home-user-wrap')) this.closeUserMenu();
        });

        // 修改密码弹窗
        this.els.btnChangePwdCancel.addEventListener('click', () => this.closeChangePwdModal());
        this.els.btnChangePwdConfirm.addEventListener('click', () => this.submitChangePwd());
        this.els.changePwdModal.addEventListener('click', (e) => {
            if (e.target === this.els.changePwdModal) this.closeChangePwdModal();
        });

        // 修改个人信息弹窗
        this.els.btnEditProfileCancel.addEventListener('click', () => this.closeEditProfileModal());
        this.els.btnEditProfileConfirm.addEventListener('click', () => this.submitEditProfile());
        this.els.editProfileModal.addEventListener('click', (e) => {
            if (e.target === this.els.editProfileModal) this.closeEditProfileModal();
        });

        // 下框「输出」面板：接收聊天链路广播的本轮 token 用量。
        // 数据由 stream.js 在收到后端 usage 事件后 dispatch（window 级事件，跨组件解耦）。
        this._onTokenUsage = (e) => this.appendTokenUsage(e.detail);
        window.addEventListener('cclaw:token-usage', this._onTokenUsage);

        // 耗时分解与 token 用量同一个 turnId：合并到「输出」面板同一行，形成"时间 × 成本"对照
        this._onTurnTiming = (e) => this.attachTurnTiming(e.detail);
        window.addEventListener('cclaw:turn-timing', this._onTurnTiming);

        // 聊天端报告生成后自动加入工作台列表（已存在则忽略）
        this._onPlanResult = (e) => this._addWorkbenchRecordFromPlanResult(e.detail);
        window.addEventListener('cclaw:plan-result', this._onPlanResult);

        // 默认展示首个菜单（我的工作台）
        this.selectMenu(DEFAULT_MENU);
    },

    show() {
        this.closeLogoutConfirm();
        this.closeWorkbenchDag();
        this.closeWorkbenchReport();
        this.closeUserMenu();
        this.closeChangePwdModal();
        this.closeEditProfileModal();
        // 与 LoginPage 一样，同时显示组件宿主，避免视图虽显示但宿主被隐藏。
        this.comp.el.style.display = 'block';
        this.els.homePage.style.display = 'flex';
        requestAnimationFrame(() => {
            this.els.homePage.classList.add('active');
        });
    },

    hide() {
        this.els.homePage.classList.remove('active');
        this.els.homePage.style.display = 'none';
        // 仅隐藏 Shadow DOM 内部元素不会释放 <home-page> 宿主占据的整屏高度。
        this.comp.el.style.display = 'none';
    },

    /**
     * 选择菜单并渲染对应内容
     * @param {string} menuId
     * @param {{ trackHistory?: boolean }} [options] trackHistory=false 时不记录来源（供「返回」自身使用）
     */
    selectMenu(menuId, options = {}) {
        const menu = MENUS[menuId] || MENUS[DEFAULT_MENU];
        const previous = this.currentMenu;
        this.currentMenu = menu.id;
        // 记录来源页：进入非默认页时记录上一页；回到默认页时清空，避免来回切换堆积无效历史
        if (options.trackHistory !== false && menu.id !== previous) {
            this.menuHistory = menu.id === DEFAULT_MENU ? [] : [previous];
        }
        // 切换菜单时退出智能体详情二级页
        this.currentAgentDetail = null;
        this.startupFilesCache = null; // 离开详情页释放启动文件缓存（防跨 agent 残留）
        // 面包屑：不在默认页时「首页」可点击一键返回我的项目
        this._syncBreadcrumb();

        // 布局模式：系统设置等沉浸式页面占满整个页面（并通知外部隐藏聊天面板）
        this._applyLayoutMode(menu);

        // 高亮用户菜单中的系统设置入口
        this.els.btnSystemSettings.classList.toggle('active', menu.id === 'settings');

        // 更新面包屑标题
        this.els.contentTitle.textContent = menu.label;

        // 渲染核心内容区
        if (menu.id === 'settings') {
            // 系统设置是单列滚动页:取消上下分栏
            this.els.contentView.classList.remove('content-view--split');
            this.els.contentView.innerHTML = this.renderSettings();
            // 智能体列表来自后端，异步加载完成后原地刷新该区块
            this._loadSettingsAgents();
            // 技能列表来自后端 GetSkills（agent 详情页工作空间页签使用），异步加载一次并缓存
            this._loadSettingsSkills();
        } else {
            // 我的工作台:上下分栏(上 70% / 下 30%),两框各自滚动；
            // 每次进入都从后端刷新执行结果（数据库为准）
            this.els.contentView.classList.add('content-view--split');
            this.workbenchLoading = true;
            this.workbenchError = '';
            this.els.contentView.innerHTML = this.renderNpa();
            this._refreshWorkbench({ skipRender: true });
        }
    },

    /* 返回默认页（我的项目）；已在默认页时不做无谓重渲染 */
    backToDefaultMenu() {
        if (this.currentMenu === DEFAULT_MENU && !this.currentAgentDetail) return;
        this.selectMenu(DEFAULT_MENU);
    },

    /**
     * 应用布局模式（分栏 / 全屏）。
     * - fullscreen=true：home-page 宿主占满 #app，并通过 onLayoutModeChange 通知
     *   main.js 隐藏右侧聊天面板（HomePage 不直接依赖 ChatPage，保持低耦合）。
     * - fullscreen=false：恢复样式表里的分栏宽度，并重新显示聊天面板（消息/滚动
     *   位置都在 State / 组件里，不会被销毁）。
     * @param {{fullscreen?: boolean}} menu
     */
    _applyLayoutMode(menu) {
        const fullscreen = Boolean(menu?.fullscreen);
        if (this._layoutFullscreen === fullscreen) return;
        this._layoutFullscreen = fullscreen;

        // 宿主 class：index.html 里 `#app > home-page.home-page--fullscreen` 占满整行
        this.comp.el.classList.toggle('home-page--fullscreen', fullscreen);

        try {
            this.handlers.onLayoutModeChange?.(fullscreen);
        } catch (err) {
            console.warn('[Layout] 切换全屏/分栏失败：', err);
        }
    },

    /* 返回进入当前页之前的页面；无来源记录时回到默认页（我的项目） */
    goBack() {
        const target = this.menuHistory.pop() || DEFAULT_MENU;
        this.selectMenu(target, { trackHistory: false });
    },

    /* 同步面包屑可点击态：非默认页时「首页」可回我的项目；详情页内当前页签可回系统设置 */
    _syncBreadcrumb() {
        this.els.crumbHome.classList.toggle('crumb-link', this.currentMenu !== DEFAULT_MENU);
        this.els.contentTitle.classList.toggle('crumb-link', !!this.currentAgentDetail);
    },

    /* ========== 系统设置内容：Agents / Skills / MCP / Storages / Knowledge 设置区块 ========== */
    renderSettings() {
        // 智能体列表：后端优先，this.agents 由 _loadSettingsAgents() 填充
        const agentsHtml = this._renderAgentCards();

        // 技能列表：后端优先（GetSkills，按当前登录用户 owner 过滤），this.skills 由 _loadSettingsSkills() 填充
        const skillsHtml = this._renderSkillCards();

        return `
            <div class="content-toolbar">
                <div class="content-title-block">
                    <h2>系统设置</h2>
                </div>
                <div class="toolbar-actions">
                    <button type="button" class="btn-modal-cancel btn-back-page" id="btnBackFromSettings" title="返回上一页">← 返回</button>
                </div>
            </div>

            <div class="settings-section">
                <div class="settings-section-head">
                    <div class="settings-section-title">Agents（智能体）<span class="settings-section-count" id="agentCount">${this.agents === null ? '' : `共 ${this.agents.length} 个`}</span></div>
                </div>
                <div class="agent-grid" id="agentGrid">
                    ${agentsHtml}
                </div>
            </div>

            <div class="settings-section">
                <div class="settings-section-head">
                    <div class="settings-section-title">Skills（技能）<span class="settings-section-count" id="skillCount">${this.skills === null ? '' : `共 ${this.skills.length} 个`}</span><span class="skills-filter" role="tablist">
                        <button type="button" class="skills-filter-btn active" data-skills-filter="all">全部</button>
                        <button type="button" class="skills-filter-btn" data-skills-filter="enabled">已启用</button>
                        <button type="button" class="skills-filter-btn" data-skills-filter="disabled">未启用</button>
                    </span><input type="text" id="skillsSearch" class="setting-input skills-search" placeholder="搜索技能" /></div>
                </div>
                <div class="skill-grid" id="skillGrid">
                    ${skillsHtml}
                </div>
            </div>

            <div class="settings-section">
                <div class="settings-section-head">
                    <div class="settings-section-title">MCP Servers（MCP 服务器）<span class="settings-section-count">共 0 个</span></div>
                </div>
                <div class="mini-grid">
                    <div class="settings-state">无对应内容</div>
                </div>
            </div>

            <div class="settings-section">
                <div class="settings-section-head">
                    <div class="settings-section-title">Storages（存储）<span class="settings-section-count">共 0 个</span></div>
                </div>
                <div class="mini-grid">
                    <div class="settings-state">无对应内容</div>
                </div>
            </div>

            <div class="settings-section">
                <div class="settings-section-head">
                    <div class="settings-section-title">Knowledge（知识库）<span class="settings-section-count">共 0 个</span></div>
                </div>
                <div class="mini-grid">
                    <div class="settings-state">无对应内容</div>
                </div>
            </div>
        `;
    },

    /* ========== 系统设置：Agents 数据加载（后端优先） ========== */

    /* 渲染智能体卡片区（含加载 / 空状态 / 错误状态） */
    _renderAgentCards() {
        if (this.agents === null) {
            return '<div class="settings-state">正在加载智能体列表…</div>';
        }
        if (this.agentsError) {
            // 后端不可用时不再展示伪造的示例 Agent（假 id 会被带到详情页保存请求）
            return `<div class="settings-state">无法获取智能体列表：${escapeHtml(this.agentsError)}</div>`;
        }
        if (this.agents.length === 0) {
            return '<div class="settings-state">暂无智能体</div>';
        }
        return this.agents.map(a => this._agentCardHtml(a)).join('');
    },

    /* 单个智能体卡片 HTML（对后端字段做 HTML 转义，防 XSS） */
    _agentCardHtml(a) {
        return `
            <div class="agent-card" data-agent="${escapeHtml(a.id)}">
                <span class="card-check">✓</span>
                <div class="card-icon">${escapeHtml(a.icon)}</div>
                <div class="card-name">${escapeHtml(a.name)}${a.default ? '<span class="card-badge">默认</span>' : ''}</div>
                <div class="card-desc">${escapeHtml(a.desc)}</div>
                <div class="card-meta">模型：${escapeHtml(a.model)}</div>
                <div class="card-status">
                    <span class="card-status-dot ${a.disabled ? 'off' : 'on'}"></span>${escapeHtml(a.status)}
                </div>
            </div>
        `;
    },

    /* 渲染技能卡片区（含加载 / 空状态 / 错误状态；数据来自后端 GetSkills，按当前登录用户 owner 过滤） */
    _renderSkillCards() {
        if (this.skills === null) {
            return '<div class="settings-state">正在加载技能列表…</div>';
        }
        if (this.skillsError) {
            return `<div class="settings-state">无法获取技能列表：${escapeHtml(this.skillsError)}</div>`;
        }
        if (this.skills.length === 0) {
            return '<div class="settings-state">暂无技能</div>';
        }
        return this.skills.map(s => this._skillCardHtml(s)).join('');
    },

    /* 单个技能卡片 HTML（对后端字段做 HTML 转义，防 XSS；结构与 Mock 示例卡片保持一致） */
    _skillCardHtml(s) {
        return `
            <div class="skill-card" data-skill="${escapeHtml(s.id)}" data-skill-name="${escapeHtml(s.name.toLowerCase())}" data-skill-status="${s.enabled ? 'enabled' : 'disabled'}">
                <span class="card-check">✓</span>
                <div class="card-icon">${escapeHtml(s.icon)}</div>
                <div class="card-name">${escapeHtml(s.name)}</div>
                <div class="card-desc">${escapeHtml(s.desc)}</div>
                <div class="card-status">
                    <span class="card-status-dot ${s.enabled ? 'on' : 'off'}"></span>${escapeHtml(s.status)}
                </div>
            </div>
        `;
    },

    /**
     * 加载当前登录用户的智能体列表（后端 GET /api/agents）。
     * - 以当前登录用户 token 调后端，后端据此识别 owner，前端无需传用户标识。
     * - Mock 模式直接使用本地示例数据；后端异常时降级示例数据保证页面可用。
     * - 结果缓存在 this.agents，仅首次进入设置页触发，避免重复请求。
     */
    async _loadSettingsAgents() {
        if (this.agents !== null || this.agentsLoading) return;
        this.agentsLoading = true;
        try {
            if (CONFIG.ENABLE_MOCK) {
                // mock 数据已是卡片模型结构（不做 normalizeAgent：那是后端字段归一化）
                this.agents = MOCK_AGENTS.map(a => ({ ...a }));
            } else {
                try {
                    const list = await API.getAgents(State.user?.token);
                    // 后端返回空列表时展示空状态（不混入示例数据）
                    this.agents = (Array.isArray(list) ? list : []).map(normalizeAgent).filter(Boolean);
                    this.agentsError = '';
                } catch (error) {
                    // 失败时保持空列表 + 错误提示：宁可显示“拉不到”，也不展示不存在的 AgentId
                    console.warn('[Agents] 获取智能体列表失败：', error);
                    this.agents = [];
                    this.agentsError = error?.message || '后端不可用';
                }
            }
        } finally {
            this.agentsLoading = false;
            this._syncAgentEmoji(); // 加载完成后同步默认 Agent 表情到 State
        }
        this._refreshAgentsSection();
    },

    /**
     * 依据当前智能体列表,将"默认 Agent 的表情"同步到 State.agentEmoji,
     * 供聊天 UI(如思考过程图标)展示与 Agent 对应的表情。
     * 优先取"默认且运行中"的 Agent;无默认时取第一个运行中;列表为空时保持原值。
     */
    _syncAgentEmoji() {
        const list = Array.isArray(this.agents) ? this.agents : [];
        const running = list.filter(a => !a.disabled);
        const def = running.find(a => a.default) || running[0] || list[0];
        if (def && def.icon) {
            State.agentEmoji = def.icon;
        }
    },

    /* 智能体加载完成后，原地刷新已渲染的设置页区块（未在设置页则跳过） */
    _refreshAgentsSection() {
        const grid = this.els.contentView?.querySelector('#agentGrid');
        const count = this.els.contentView?.querySelector('#agentCount');
        if (grid) {
            grid.innerHTML = this._renderAgentCards();
            if (count) count.textContent = `共 ${this.agents.length} 个`;
        }
    },

    /* 技能加载完成后，原地刷新已渲染的设置页区块（未在设置页则跳过），并保留筛选/搜索状态 */
    _refreshSkillsSection() {
        const grid = this.els.contentView?.querySelector('#skillGrid');
        const count = this.els.contentView?.querySelector('#skillCount');
        if (grid) {
            grid.innerHTML = this._renderSkillCards();
            if (count) count.textContent = `共 ${this.skills.length} 个`;
            // 重渲染后重新应用筛选/搜索（若用户已设置）
            this._applySkillFilters();
        }
    },

    /**
     * 加载当前登录用户的技能列表（后端 GET /api/skills，即 GetSkills）。
     * - 以当前登录用户 token 调后端，后端据此识别 owner（comCode），前端无需传用户标识。
     * - 与 _loadSettingsAgents 策略一致：Mock 用本地示例数据、后端异常时降级、结果缓存在 this.skills。
     * - 技能为「公司级」数据（非按 agent），故全局缓存一次，agent 详情页工作空间页签复用，避免重复请求。
     * @returns {Promise<Array<object>>} 归一化后的技能列表
     */
    async _loadSettingsSkills() {
        if (this.skills !== null) return this.skills;
        // 已有进行中的加载则复用其 Promise，避免重复请求
        if (this._skillsLoadPromise) return this._skillsLoadPromise;
        this._skillsLoadPromise = (async () => {
            try {
                if (CONFIG.ENABLE_MOCK) {
                    this.skills = MOCK_SKILLS.map(normalizeSkill);
                } else {
                    try {
                        const list = await API.getSkills(State.user?.token);
                        this.skills = (Array.isArray(list) ? list : []).map(normalizeSkill).filter(Boolean);
                        this.skillsError = '';
                    } catch (error) {
                        console.warn('[Skills] 获取技能列表失败：', error);
                        this.skills = [];
                        this.skillsError = error?.message || '后端不可用';
                    }
                }
            } finally {
                this._skillsLoadPromise = null;
            }
            // 数据就绪后原地刷新已渲染的设置页技能区块（未在设置页则跳过）
            this._refreshSkillsSection();
            return this.skills;
        })();
        return this._skillsLoadPromise;
    },

    /* ========== 系统设置：智能体详情二级页 ========== */

    /* 打开智能体详情（替换当前内容区，可从详情页返回系统设置） */
    openAgentDetail(agentId) {
        const agent = (this.agents || []).find(a => String(a.id) === String(agentId));
        if (!agent) return;
        this.currentAgentDetail = agent;
        this.currentAgentTab = 'basic'; // 每次进入详情默认展示第一个页签
        // 面包屑：详情页内「首页」回我的项目、当前页签回系统设置
        this._syncBreadcrumb();
        this.els.contentView.innerHTML = this.renderAgentDetail(agent);
    },

    /* 关闭详情页：返回系统设置（列表已缓存，直接重渲染，无需重新请求） */
    closeAgentDetail() {
        this.currentAgentDetail = null;
        this.selectMenu('settings');
    },

    /* 渲染智能体详情页：顶部概览 + 可编辑分组表单（除 owner_id 外字段均可改） */
    renderAgentDetail(agent) {
        const raw = (agent && typeof agent.raw === 'object') ? agent.raw : this._agentCardAsRaw(agent);
        // 形象表情用该 agent 实际展示的 emoji：raw 为空时回退到卡片默认（避免字段留空）
        const formRaw = { ...raw, ImageEmoji: String(raw.ImageEmoji || agent.icon) };

        return `
            <div class="agent-detail">
                <!-- 操作状态提示（顶部醒目横幅，成功自动消失） -->
                <div class="agent-form-status" id="agentFormStatus"></div>

                <!-- 合并后的概览 banner：名称 + 描述(版本号徽标) + 返回/保存 按钮 -->
                <div class="agent-detail-head">
                    <span class="agent-detail-icon">${escapeHtml(agent.icon)}</span>
                    <div class="agent-detail-brief">
                        <div class="agent-detail-name">
                            ${escapeHtml(agent.name)}${agent.default ? '<span class="card-badge">默认</span>' : ''}
                            <span class="agent-status-dot ${agent.disabled ? 'off' : 'on'}" title="${escapeHtml(agent.status)}"></span>
                        </div>
                        <div class="agent-detail-desc">
                            ${escapeHtml(agent.desc)}
                            <span class="agent-detail-version" title="版本号">版本 ${escapeHtml(this._agentFieldText(raw.dVersion))}</span>
                        </div>
                    </div>
                    <div class="agent-detail-actions">
                        <button type="button" class="btn-modal-cancel" id="btnBackToHomeFromDetail" title="返回我的项目">← 返回我的项目</button>
                        <button type="button" class="btn-modal-cancel" id="btnBackToSettings">← 返回系统设置</button>
                        <button type="button" class="btn-primary-add" id="btnSaveAgent">保存修改</button>
                    </div>
                </div>

                <div class="agent-form-card">
                    <div class="agent-tabs" role="tablist">
                        ${AGENT_TABS.map(t => `
                            <button type="button" class="agent-tab ${t.id === 'basic' ? 'active' : ''}" role="tab" data-agent-tab="${t.id}">${t.label}</button>
                        `).join('')}
                    </div>
                    ${AGENT_TABS.map(t => `
                        <div class="agent-tab-panel" role="tabpanel" data-agent-panel="${t.id}" ${t.id === 'basic' ? '' : 'hidden'}>
                            ${t.id === 'workspace'
                                ? this._renderWorkspaceFiles(formRaw.AgentId)
                                : this._agentFormSections(formRaw, t.id)}
                        </div>
                    `).join('')}
                </div>
            </div>
        `;
    },

    /* 分组生成表单区块（AGENT_FORM_FIELDS 按 tab 过滤、再按 section 聚合） */
    _agentFormSections(raw, tabId) {
        const groups = [];
        AGENT_FORM_FIELDS
            .filter(field => field.tab === tabId)
            .forEach(field => {
                const group = groups.find(g => g.title === field.section);
                const item = this._agentFormItemHtml(field, raw);
                if (group) group.items.push(item);
                else groups.push({ title: field.section, items: [item] });
            });
        return groups.map(group => `
            <div class="agent-form-section">
                <div class="agent-form-section-title">${group.title}</div>
                <div class="agent-form-grid">
                    ${group.items.join('')}
                </div>
            </div>
        `).join('');
    },

    /* 工作空间页签：启动文件 + 技能 可收缩区块（数据经后端 API 异步加载，仅元数据不含正文） */
    _renderWorkspaceFiles(agentId) {
        return `
            <div class="agent-form-section">
                ${this._agentSectionHead('启动文件', 'startupFilesPanel')}
                ${agentId
                    ? `<div class="startup-files-panel" id="startupFilesPanel" data-agent-id="${escapeHtml(agentId)}">
                        <div class="startup-files-loading">加载中…</div>
                    </div>`
                    : '<div class="startup-files-error">暂无可用的智能体，无法加载启动文件</div>'}
            </div>
            <div class="agent-form-section">
                ${this._agentSectionHead('技能', 'skillsPanel')}
                ${this._renderSkillsPanel(agentId)}
            </div>`;
    },

    /* 可收缩区块头：标题 + 右侧展开/收缩图标按钮（bodyId 为被折叠的内容区元素 id） */
    _agentSectionHead(title, bodyId) {
        return `
            <div class="agent-form-section-title">
                ${title}
                <button type="button" class="agent-section-toggle"
                        data-agent-collapse="${bodyId}"
                        aria-expanded="true" title="收缩">
                    <svg class="agent-section-toggle-icon" viewBox="0 0 24 24" width="16" height="16" aria-hidden="true" focusable="false">
                        <path d="M6 9l6 6 6-6" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>
                    </svg>
                </button>
            </div>`;
    },

    /* 工作空间页签：技能列表面板（数据经后端 GetSkills 异步加载，仅元数据不含正文） */
    _renderSkillsPanel(agentId) {
        return agentId
            ? `<div class="skill-files-panel" id="skillsPanel">
                <div class="skill-files-loading">加载中…</div>
            </div>`
            : '<div class="skill-files-error">暂无可用的智能体，无法加载技能列表</div>';
    },

    /* 渲染启动文件清单（文件名 + 必需/可选 + 缺失/大小；值经 HTML 转义防 XSS） */
    _renderStartupFilesList(list) {
        if (!Array.isArray(list) || list.length === 0) {
            return '<div class="startup-files-empty">暂无启动文件</div>';
        }
        return `
            <div class="startup-files-list">
                ${list.map(doc => {
                    const meta = doc.required
                        ? '<span class="tag-required">必需</span>'
                        : '<span class="tag-optional">可选</span>';
                    const extra = doc.missing
                        ? '<span class="tag-missing">缺失</span>'
                        : `<span class="tag-size">${formatBytes(doc.byteSize)}</span>`;
                    const title = doc.missing ? '文件缺失' : `查看 ${doc.fileName}`;
                    return `
                        <button type="button" class="startup-file-item${doc.missing ? ' missing' : ''}"
                                data-startup-file="${escapeHtml(doc.fileName)}"
                                title="${escapeHtml(title)}">
                            <span class="startup-file-item-name">${escapeHtml(doc.fileName)}</span>
                            <span class="startup-file-item-meta">${meta}${extra}</span>
                        </button>`;
                }).join('')}
            </div>`;
    },

    /* 加载当前智能体启动文件清单：有缓存直接渲染，否则请求一次并缓存（避免重复请求） */
    async loadStartupFiles() {
        const panel = this.els.contentView?.querySelector('#startupFilesPanel');
        const agentId = panel?.dataset.agentId;
        if (!panel || !agentId) return;

        if (this.startupFilesCache && this.startupFilesCache.agentId === agentId) {
            panel.innerHTML = this._renderStartupFilesList(this.startupFilesCache.list);
            return;
        }

        panel.innerHTML = '<div class="startup-files-loading">加载中…</div>';
        try {
            const list = await API.getStartupFiles(State.user?.token, agentId);
            this.startupFilesCache = { agentId, list };
            panel.innerHTML = this._renderStartupFilesList(list);
        } catch (error) {
            panel.innerHTML = `<div class="startup-files-error">${escapeHtml(error.message || '加载启动文件失败')}</div>`;
        }
    },

    /* 点击启动文件：加载并展示其内容（仅点击时请求正文，列表本身不含正文，节省带宽） */
    async openStartupFile(fileName) {
        const panel = this.els.contentView?.querySelector('#startupFilesPanel');
        if (!panel || !fileName) return;
        const agentId = panel.dataset.agentId;

        // 高亮选中项
        panel.querySelectorAll('[data-startup-file]').forEach(el => {
            el.classList.toggle('active', el.dataset.startupFile === fileName);
        });

        // 复用 / 创建内容预览区（位于列表下方）
        let viewer = panel.querySelector('#startupFileViewer');
        if (!viewer) {
            viewer = document.createElement('div');
            viewer.id = 'startupFileViewer';
            viewer.className = 'startup-file-viewer';
            panel.appendChild(viewer);
        }
        viewer.innerHTML = '<div class="startup-files-loading">加载中…</div>';

        try {
            const file = await API.getStartupFile(State.user?.token, agentId, fileName);
            viewer.innerHTML = this._renderStartupFileContent(file);
        } catch (error) {
            viewer.innerHTML = `<div class="startup-files-error">${escapeHtml(error.message || '加载文件内容失败')}</div>`;
        }
    },

    /* 渲染单个启动文件内容（正文经 HTML 转义放入只读文本框，防 XSS） */
    _renderStartupFileContent(file) {
        if (!file) return '<div class="startup-files-error">文件不存在</div>';
        const missing = file.missing;
        return `
            <div class="startup-file-viewer-head">
                <span class="startup-file-viewer-name">${escapeHtml(file.fileName)}</span>
                <span class="startup-file-viewer-meta">
                    ${file.required ? '必需' : '可选'}
                    ${missing ? ' · 缺失' : ` · ${formatBytes(file.byteSize)}`}
                </span>
            </div>
            ${missing
                ? '<div class="startup-files-error">该文件尚未创建</div>'
                : `<textarea class="startup-file-viewer-body" readonly spellcheck="false">${escapeHtml(file.content)}</textarea>`}
        `;
    },

    /* 渲染技能清单（技能名 + 版本/作用域/启用状态；值经 HTML 转义防 XSS） */
    _renderSkillsList(list) {
        if (!Array.isArray(list) || list.length === 0) {
            return '<div class="skill-files-empty">暂无技能</div>';
        }
        return `
            <div class="skill-files-list">
                ${list.map(s => `
                    <div class="skill-file-item" title="${escapeHtml(s.name)}${s.dir ? `（${escapeHtml(s.dir)}）` : ''}">
                        <span class="skill-file-item-name">${escapeHtml(s.name)}</span>
                        <span class="skill-file-item-meta">
                            <span class="tag-version">版本 ${escapeHtml(s.version)}</span>
                            <span class="tag-optional">${escapeHtml(s.scopeLabel)}</span>
                            <span class="${s.enabled ? 'tag-required' : 'tag-missing'}">${s.enabled ? '已启用' : '未启用'}</span>
                        </span>
                    </div>`).join('')}
            </div>`;
    },

    /* 加载技能清单：复用全局技能缓存 this.skills（公司级，非按 agent），避免重复请求 */
    async loadSkills() {
        const panel = this.els.contentView?.querySelector('#skillsPanel');
        if (!panel) return;

        if (this.skills === null) {
            panel.innerHTML = '<div class="skill-files-loading">加载中…</div>';
            await this._loadSettingsSkills();
        }
        panel.innerHTML = this._renderSkillsList(this.skills || []);
    },

    /* 切换工作空间页签下文件区块的展开/收缩（启动文件 / 技能） */
    toggleAgentSection(bodyId, btn) {
        const body = this.els.contentView?.querySelector(`#${bodyId}`);
        if (!body || !btn) return;
        const collapsed = !body.hidden; // 当前展开 → 收缩
        body.hidden = collapsed;
        btn.classList.toggle('collapsed', collapsed);
        btn.setAttribute('aria-expanded', String(!collapsed));
        btn.title = collapsed ? '展开' : '收缩';
    },

    /* 切换详情页签（基本信息 / 工作空间） */
    switchAgentTab(tabId) {
        this.currentAgentTab = tabId;
        this.els.contentView.querySelectorAll('.agent-tab').forEach(btn => {
            btn.classList.toggle('active', btn.dataset.agentTab === tabId);
        });
        this.els.contentView.querySelectorAll('.agent-tab-panel').forEach(panel => {
            panel.hidden = panel.dataset.agentPanel !== tabId;
        });
        // 工作空间页签：懒加载启动文件 / 技能清单（有缓存则直接渲染，不重复请求）
        if (tabId === 'workspace') {
            this.loadStartupFiles();
            this.loadSkills();
        }
    },

    /* 单个表单项 HTML（text / number / select / switch / emoji，值经 HTML 转义防 XSS） */
    _agentFormItemHtml(field, raw) {
        const value = raw?.[field.key];
        const id = 'f_' + field.key;
        const required = field.required ? ' <span class="req">*</span>' : '';

        let control;
        if (field.type === 'switch') {
            control = `
                <label class="switch">
                    <input type="checkbox" id="${id}" data-key="${field.key}" ${toBool(value) ? 'checked' : ''} />
                    <span class="switch-slider"></span>
                </label>`;
        } else if (field.type === 'emoji') {
            // 高亮该 agent 原本的形象表情（当前输入框的值）
            const currentEmoji = String(value ?? '');
            const emojiItems = EMOJI_PICKER_OPTIONS.map((e, i) =>
                `<button type="button" class="agent-emoji-item${currentEmoji === e ? ' selected' : ''}" data-emoji-item="${i}" title="${e}">${e}</button>`
            ).join('');
            control = `
                <div class="agent-emoji-control">
                    <input type="text" id="${id}" class="setting-input agent-form-input" data-key="${field.key}" value="${escapeHtml(String(value ?? ''))}" maxlength="32" placeholder="点击 ⋯ 选择表情" />
                    <button type="button" class="btn-emoji-picker" data-emoji-picker="${field.key}" title="选择表情">⋯</button>
                    <div class="agent-emoji-popup" data-emoji-popup="${field.key}" hidden>
                        ${emojiItems}
                    </div>
                </div>`;
        } else if (field.type === 'select') {
            const options = (field.options || []).map(o =>
                `<option value="${Number(o.value)}"${Number(value) === Number(o.value) ? ' selected' : ''}>${escapeHtml(o.label)}</option>`
            ).join('');
            control = `<select id="${id}" class="setting-input agent-form-input" data-key="${field.key}">${options}</select>`;
        } else if (field.type === 'number') {
            const attrs = [
                field.min !== undefined ? `min="${field.min}"` : '',
                field.max !== undefined ? `max="${field.max}"` : '',
                field.step ? `step="${field.step}"` : '',
            ].filter(Boolean).join(' ');
            control = `<input type="number" id="${id}" class="setting-input agent-form-input" data-key="${field.key}" value="${Number(value) || 0}" ${attrs} />`;
        } else {
            control = `<input type="text" id="${id}" class="setting-input agent-form-input" data-key="${field.key}" value="${escapeHtml(String(value ?? ''))}" maxlength="${field.maxlength || ''}" />`;
        }

        return `
            <div class="agent-form-item ${field.type === 'switch' ? 'agent-form-item-switch' : ''}">
                <label class="agent-form-label" for="${id}">${field.label}${required}</label>
                ${control}
            </div>`;
    },

    /* 收集表单值：select/number 转数字、switch 转布尔、文本去首尾空格 */
    _collectAgentForm() {
        const values = {};
        this.els.contentView.querySelectorAll('[data-key]').forEach(el => {
            const key = el.dataset.key;
            if (el.type === 'checkbox') values[key] = el.checked;
            else if (el.type === 'select-one' || el.type === 'number') values[key] = Number(el.value) || 0;
            else values[key] = el.value.trim();
        });
        return values;
    },

    /* 保存修改：校验必填 → 调后端更新接口 → 成功后更新本地缓存并刷新详情页 */
    async submitAgentEdit() {
        const raw = this.currentAgentDetail?.raw;
        if (!raw) return;

        const values = this._collectAgentForm();
        for (const [key, label] of Object.entries(AGENT_FORM_REQUIRED)) {
            if (!String(values[key] ?? '').trim()) {
                this._setAgentFormStatus('error', `「${label}」不能为空`);
                // 若必填字段位于未激活页签，自动切到该页签方便定位
                const field = AGENT_FORM_FIELDS.find(f => f.key === key);
                if (field && field.tab !== this.currentAgentTab) this.switchAgentTab(field.tab);
                return;
            }
        }

        // 数值范围校验（min / max）
        for (const field of AGENT_FORM_FIELDS) {
            if (field.type !== 'number' || (field.min === undefined && field.max === undefined)) continue;
            const num = Number(values[field.key]);
            if (!Number.isFinite(num)) continue;
            const tooLow = field.min !== undefined && num < field.min;
            const tooHigh = field.max !== undefined && num > field.max;
            if (!tooLow && !tooHigh) continue;
            const range = field.min !== undefined && field.max !== undefined
                ? `须在 ${field.min}~${field.max} 之间`
                : field.min !== undefined
                    ? `不能小于 ${field.min}`
                    : `不能大于 ${field.max}`;
            this._setAgentFormStatus('error', `「${field.label}」${range}`);
            if (field.tab !== this.currentAgentTab) this.switchAgentTab(field.tab);
            return;
        }

        // 乐观锁：提交「当前服务端版本号」（后端校验相等后自增），不能 +1
        const baseVersion = Number(raw.dVersion || 0);
        const updatedRaw = { ...raw, ...values, dVersion: baseVersion };
        this._setAgentFormStatus('saving', '保存中…');
        try {
            await API.updateAgent(State.user?.token, updatedRaw);
        } catch (error) {
            this._setAgentFormStatus('error', error.message || '保存失败，请重试');
            return;
        }

        // 保存成功后服务端版本号 +1，本地同步，供下次编辑使用
        const card = normalizeAgent({ ...updatedRaw, dVersion: baseVersion + 1 });
        const idx = (this.agents || []).findIndex(a => String(a.id) === String(card.id));
        if (idx >= 0) this.agents[idx] = card;
        this.currentAgentDetail = card;
        this.els.contentView.innerHTML = this.renderAgentDetail(card);
        // 保持当前所在页签，再提示成功
        this.switchAgentTab(this.currentAgentTab);
        this._setAgentFormStatus('success', '保存成功');
    },

    /* ========== 系统设置：形象表情选择 ========== */

    /* 切换表情选择弹层（打开/关闭） */
    toggleEmojiPicker(fieldKey) {
        const popup = this.els.contentView?.querySelector(`[data-emoji-popup="${fieldKey}"]`);
        if (!popup) return;
        const willOpen = popup.hidden;
        this._closeEmojiPopups();
        if (willOpen) popup.hidden = false;
    },

    /* 选中表情：写入对应输入框并关闭弹层 */
    pickEmoji(index) {
        const emoji = EMOJI_PICKER_OPTIONS[Number(index)];
        if (!emoji) return;
        const popup = this.els.contentView?.querySelector('[data-emoji-popup]:not([hidden])');
        if (!popup) return;
        const input = popup.closest('.agent-emoji-control')?.querySelector('input[data-key]');
        if (input) input.value = emoji;
        popup.hidden = true;
    },

    /* 关闭所有表情弹层 */
    _closeEmojiPopups() {
        this.els.contentView?.querySelectorAll('[data-emoji-popup]:not([hidden])').forEach(p => {
            p.hidden = true;
        });
    },

    /* 表单操作状态提示（顶部醒目横幅：success/error/saving；成功自动消失） */
    _setAgentFormStatus(type, msg) {
        const el = this.els.contentView?.querySelector('#agentFormStatus');
        if (!el) return;
        const icon = type === 'success' ? '✓' : type === 'error' ? '⚠' : '…';
        el.textContent = (icon ? `${icon} ` : '') + msg;
        el.className = 'agent-form-status' + (type ? ` ${type}` : '');
        clearTimeout(this._agentStatusTimer);
        if (type === 'success') {
            this._agentStatusTimer = setTimeout(() => {
                el.textContent = '';
                el.className = 'agent-form-status';
            }, 2500);
        }
    },

    /* 详情字段值格式化：空值占位、布尔转中文 */
    _agentFieldText(value) {
        if (value === null || value === undefined || value === '') return '—';
        if (typeof value === 'boolean') return value ? '是' : '否';
        return String(value);
    },

    /* 无后端原始对象时（如本地示例数据）由卡片模型派生展示字段 */
    _agentCardAsRaw(agent) {
        return {
            AgentId: agent.id,
            AgentName: agent.name,
            Description: agent.desc,
            PrimaryModel: agent.model,
            ImageEmoji: agent.icon,
            IsDefault: agent.default,
            // 直接取布尔事实，不再从中文展示文案反推
            Disabled: Boolean(agent.disabled),
        };
    },

    /* ========== 我的工作台（NPA）：执行结果列表（数据来自后端数据库） ========== */

    /** 把执行记录渲染进内容区（只重建工作台主区域，不丢失「输出」面板状态） */
    _renderWorkbenchIntoView() {
        if (this.currentMenu !== DEFAULT_MENU || !this.els.contentView) return;
        this.els.contentView.innerHTML = this.renderNpa();
    },

    /**
     * 聊天端报告生成后（cclaw:plan-result），自动把本次执行加入工作台列表：
     * - 已存在同 turnId / 同 reportPath 的记录则忽略；
     * - 否则从后端拉取权威记录（金额/DAG/节点态以 /api/plan/results 为准）并插入到列表顶部；
     * - 后端事务尚未可见时短暂重试，避免漏加。
     * @param {{turnId?: string, convId?: string, result?: object}} detail
     */
    _addWorkbenchRecordFromPlanResult(detail) {
        const result = detail?.result && typeof detail.result === 'object' ? detail.result : null;
        if (!result) return;

        const reportPath = String(result.reportPath || '').trim();
        const reportName = String(result.reportName || '').trim();
        if (!reportPath && !reportName) return; // 报告未生成（失败/取消），不进工作台

        const turnId = normalizeSessionId(detail?.turnId);
        const hasRecord = () => (this.workbenchRecords || []).some((rec) => {
            if (!rec) return false;
            if (turnId && normalizeSessionId(rec.key) === turnId) return true;
            return Boolean(reportPath && rec.reportPath === reportPath);
        });
        if (hasRecord()) return; // 已存在：忽略

        const token = State.user?.token;
        if (!token) return;

        const seq = (this._wbSyncSeq = (this._wbSyncSeq || 0) + 1);
        const attempt = (retriesLeft) => {
            Promise.resolve()
                .then(() => API.getPlanResults(token))
                .then((items) => {
                    if (seq !== this._wbSyncSeq) return; // 已登出/切用户/新事件覆盖
                    if (hasRecord()) return;
                    const records = (Array.isArray(items) ? items : [])
                        .map((raw, index) => wbNormalizeRecord(raw, index))
                        .filter(Boolean);
                    const hit = records.find((rec) => {
                        if (turnId && normalizeSessionId(rec.key) === turnId) return true;
                        return Boolean(reportPath && rec.reportPath === reportPath);
                    });
                    if (!hit) {
                        if (retriesLeft > 0) {
                            this._wbSyncRetryTimer = setTimeout(() => attempt(retriesLeft - 1), 800);
                        }
                        return;
                    }
                    this.workbenchRecords = [hit, ...(this.workbenchRecords || [])];
                    this.workbenchLoading = false;
                    this.workbenchError = '';
                    this._renderWorkbenchIntoView();
                })
                .catch(() => { /* 自动更新是旁路：失败不影响聊天，用户可点刷新 */ });
        };
        attempt(3);
    },

    /** 从后端拉取执行记录（每次进入工作台 / 点击刷新） */
    _refreshWorkbench(options = {}) {
        const token = State.user?.token;
        if (!token) {
            this.workbenchLoading = false;
            this.workbenchRecords = [];
            this._renderWorkbenchIntoView();
            return;
        }
        const seq = (this._workbenchReqSeq = (this._workbenchReqSeq || 0) + 1);
        this.workbenchLoading = true;
        this.workbenchError = '';
        if (!options.skipRender) this._renderWorkbenchIntoView();

        Promise.resolve()
            .then(() => API.getPlanResults(State.user?.token))
            .then((items) => {
                if (seq !== this._workbenchReqSeq) return; // 过期响应：用户已切菜单/刷新/登出
                this.workbenchRecords = (Array.isArray(items) ? items : [])
                    .map((raw, index) => wbNormalizeRecord(raw, index))
                    .filter(Boolean);
                this.workbenchLoading = false;
                this.workbenchError = '';
                this._renderWorkbenchIntoView();
            })
            .catch((error) => {
                if (seq !== this._workbenchReqSeq) return;
                this.workbenchLoading = false;
                this.workbenchRecords = [];
                this.workbenchError = error?.message || '加载执行结果失败';
                this._renderWorkbenchIntoView();
            });
    },

    renderNpa() {
        const records = Array.isArray(this.workbenchRecords) ? this.workbenchRecords : [];
        const loading = Boolean(this.workbenchLoading);
        const error = String(this.workbenchError || '');

        const rowsHtml = (() => {
            if (loading && !records.length) {
                return `<tr><td colspan="7" class="wb-empty">正在加载执行结果…</td></tr>`;
            }
            if (error) {
                return `<tr><td colspan="7" class="wb-empty wb-error">加载执行结果失败：${escapeHtml(error)}</td></tr>`;
            }
            if (!records.length) {
                return `<tr><td colspan="7" class="wb-empty">暂无执行记录</td></tr>`;
            }

            return records.map((rec, idx) => {
                const badge = wbStatusBadge(rec.status);
                const dotHtml = wbStatusDot(rec.status);
                const statusInfo = wbStatusInfo(rec);
                const statusCell = dotHtml
                    ? `<span class="wb-status-cell">${dotHtml}${statusInfo ? `<span class="wb-status-info${statusInfo.cls ? ` ${statusInfo.cls}` : ''}" title="${escapeHtml(statusInfo.detail)}" aria-label="${escapeHtml(statusInfo.detail)}">i</span>` : ''}</span>`
                    : (rec.status ? `<span class="wb-muted">${escapeHtml(badge.text || rec.status)}</span>` : '<span class="wb-muted">—</span>');
                const hasDag = Boolean(rec.dag && Array.isArray(rec.dag.tasks) && rec.dag.tasks.length);
                const dateText = wbFormatDate(rec.createdAt);
                const dateTitle = wbFormatDateTime(rec.createdAt);

                const dagCell = hasDag
                    ? `<a href="#" class="plan-link wb-link" data-wb-dag="${idx}" title="查看执行 DAG（依赖图）">DAG</a>`
                    : '<span class="wb-muted">—</span>';

                const reportLabel = String(rec.reportName || '').trim()
                    || (rec.reportPath ? String(rec.reportPath).split(/[\\/]/).pop() : '') || '报告文件';
                let reportCell = '<span class="wb-muted">—</span>';
                if (rec.reportPath) {
                    reportCell = `<a href="#" class="plan-link wb-report-link" data-wb-report="${idx}" title="${escapeHtml(`查看报告：${reportLabel}`)}">${escapeHtml(reportLabel)}</a>`;
                } else if (rec.reportName) {
                    reportCell = `<span class="wb-report-name" title="${escapeHtml(rec.reportName)}">${escapeHtml(rec.reportName)}</span>`;
                }

                return `<tr>
                    <td class="wb-debtor">${escapeHtml(rec.debtor || '—')}</td>
                    <td class="wb-money">${escapeHtml(wbFormatMoney(rec.loanAmount))}</td>
                    <td class="wb-money">${escapeHtml(wbFormatMoney(rec.defaultAmount))}</td>
                    <td class="wb-date" title="${escapeHtml(dateTitle)}">${escapeHtml(dateText)}</td>
                    <td>${statusCell}</td>
                    <td class="wb-action-cell">${dagCell}</td>
                    <td class="wb-action-cell">${reportCell}</td>
                </tr>`;
            }).join('');
        })();

        return `
            <div class="npa-split">
            <div class="npa-pane npa-pane-top">
            <div class="content-toolbar">
                <div class="content-title-block">
                    <h2>我的工作台</h2>
                    <p>每次债务人不良资产尽职调查的执行结果（DAG 与报告可点击查看）。</p>
                </div>
                <div class="toolbar-actions">
                    <span class="toolbar-count">共 ${records.length} 条</span>
                    <button type="button" class="btn-npa-file" id="btnWorkbenchRefresh" title="从后端刷新执行结果">↻ 刷新</button>
                </div>
            </div>

            <div class="table-wrap">
                <table class="data-table npa-table workbench-table">
                    <thead>
                        <tr>
                            <th>债务人</th>
                            <th>贷款总额</th>
                            <th>违约金额</th>
                            <th>创建日期</th>
                            <th>状态</th>
                            <th>DAG</th>
                            <th>报告</th>
                        </tr>
                    </thead>
                    <tbody>
                        ${rowsHtml}
                    </tbody>
                </table>
            </div>
            </div>

            <!-- 下框:占整体高度 30% 的「输出」面板。
                 内容为每轮聊天的 token 用量(agent/model/prompt/completion/cache/miss/命中率),
                 由 stream.js 广播的 cclaw:token-usage 事件驱动渲染。 -->
            <section class="npa-pane npa-pane-bottom" id="npaBottomFrame" aria-label="输出">
                <div class="npa-pane-bottom-head">
                    <span>输出</span>
                    <span class="npa-pane-bottom-hint">最近 ${this.tokenUsageRows.length} 次对话 · 输入=Prompt，输出=Completion，命中率=缓存/输入</span>
                </div>
                <div class="npa-pane-bottom-body" id="npaBottomFrameBody">
                    ${this._renderTokenUsageHtml()}
                </div>
            </section>
            </div>
        `;
    },

    /* ---------- DAG 查看弹窗：复用聊天页同一套计划卡片 / DAG 渲染 ---------- */

    openWorkbenchDag(index) {
        const rec = (this.workbenchRecords || [])[Number(index)];
        if (!rec) return;
        this._dagRecord = rec;
        this.els.wbDagTitle.textContent = `执行 DAG${rec.debtor && rec.debtor !== '—' ? ` · ${rec.debtor}` : ''}`;
        this.els.wbDagModal.classList.add('show');
        this._renderWorkbenchDag('graph');
    },

    _renderWorkbenchDag(view = 'graph') {
        const rec = this._dagRecord;
        const body = this.els.wbDagBody;
        if (!rec || !body) return;

        const dag = rec.dag;
        if (!dag || !Array.isArray(dag.tasks) || !dag.tasks.length) {
            body.innerHTML = '<div class="wb-empty">该记录没有可展示的 DAG 信息。</div>';
            return;
        }

        // 与聊天计划卡片同构：dag + nodeStates + progress
        const plan = { dag, nodeStates: rec.nodeStates || {} };
        const total = Number(dag.taskCount) || dag.tasks.length;
        if (total > 0) {
            const done = Object.values(plan.nodeStates)
                .filter((st) => st && WB_TERMINAL_STATUS.has(String(st.status || '').toLowerCase()))
                .length;
            plan.progress = { done, total };
        }

        const card = ChatPage.buildPlanCardElement(plan, { view });
        if (!card) {
            body.innerHTML = '<div class="wb-empty">该记录没有可展示的 DAG 信息。</div>';
            return;
        }
        body.innerHTML = '';
        body.appendChild(card);
        card.querySelectorAll('.plan-link').forEach(btn => {
            btn.addEventListener('click', (event) => {
                event.preventDefault();
                this._renderWorkbenchDag(btn.dataset.planView || 'list');
            });
        });
    },

    closeWorkbenchDag() {
        this._dagRecord = null;
        this.els.wbDagModal?.classList.remove('show');
        if (this.els.wbDagBody) this.els.wbDagBody.innerHTML = '';
    },

    /* ---------- 报告查看弹窗：与聊天 UI「查看报告」同一套分片读取与展示 ---------- */

    _WB_REPORT_CHUNK_BYTES: 64 * 1024,

    async openWorkbenchReport(index) {
        const rec = (this.workbenchRecords || [])[Number(index)];
        const reportPath = String(rec?.reportPath || '').trim();
        if (!reportPath) return;

        const nameEl = this.els.wbReportName;
        const metaEl = this.els.wbReportMeta;
        const preEl = this.els.wbReportPre;
        const hintEl = this.els.wbReportHint;

        nameEl.textContent = String(rec.reportName || '').trim() || reportPath.split(/[\\/]/).pop() || '';
        metaEl.textContent = '';
        preEl.textContent = '正在读取报告…';
        hintEl.textContent = '';
        this.els.wbReportModal.classList.add('show');

        // 每次打开递增序号：关闭弹窗/重新打开/切换其它报告后，旧的分片循环自动作废
        const seq = (this._wbReportSeq = (this._wbReportSeq || 0) + 1);
        const stale = () => seq !== this._wbReportSeq;

        let offset = 0;
        let text = '';
        try {
            while (true) {
                const data = (await API.getReportFile(reportPath,
                    { offset, limit: this._WB_REPORT_CHUNK_BYTES }, State.user?.token)) || {};
                if (stale()) return;

                text += String(data.content ?? '');
                const size = Number(data.size) || 0;
                const next = Number(data.next ?? size) || 0;
                preEl.textContent = text || (next >= size ? '（报告内容为空）' : preEl.textContent);
                if (size > 0) metaEl.textContent = ChatPage._formatBytes(size);

                if (next >= size || !data.content) break;

                offset = next;
                hintEl.textContent = `正在加载报告… ${ChatPage._formatBytes(offset)} / ${ChatPage._formatBytes(size)}`;
            }
            hintEl.textContent = '';
        } catch (error) {
            if (stale()) return;
            // 已加载的部分保留，只提示失败原因（不暴露报告存放路径）
            preEl.textContent = text;
            hintEl.textContent = `暂时无法查看报告：${error?.message || '读取失败'}`;
        }
    },

    closeWorkbenchReport() {
        this._wbReportSeq = (this._wbReportSeq || 0) + 1; // 让进行中的分片循环失效
        this.els.wbReportModal?.classList.remove('show');
    },

    /* ========== 「输出」面板：每轮聊天的 token 用量 ========== */

    /**
     * 时间格式：YYYY-MM-DD HH:mm:ss。
     * 「输出」面板可能跨天使用，只给 HH:mm:ss 无法判断是哪天，故带上日期；
     * 固定宽度 + tabular-nums，保证列内数字对齐。
     */
    _formatUsageTime(sec) {
        const d = new Date((Number(sec) || Math.floor(Date.now() / 1000)) * 1000);
        const p = (n) => String(n).padStart(2, '0');
        return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
    },

    /** 毫秒 → 人读耗时（45s / 7m42s / 1h05m） */
    _fmtDuration(ms) {
        const total = Math.max(0, Math.round(Number(ms) || 0) / 1000);
        if (total < 60) return `${Math.round(total)}s`;
        const m = Math.floor(total / 60);
        const sec = Math.round(total % 60);
        if (m < 60) return sec ? `${m}m${String(sec).padStart(2, '0')}s` : `${m}m`;
        return `${Math.floor(m / 60)}h${String(m % 60).padStart(2, '0')}m`;
    },

    /** 转义：agent/model 来自后端，仍然按文本渲染，避免注入 */
    _esc(text) {
        return String(text == null ? '' : text)
            .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
    },

    /**
     * 渲染「输出」面板内容。
     * 始终输出表头（列名/列宽一开始就固定下来），只把 tbody 换成占位行 ——
     * 这样启动时就能看到本轮会输出哪些列，且首条数据到达时不会发生列宽跳变。
     */
    _renderTokenUsageHtml() {
        const rows = this.tokenUsageRows || [];

        const body = rows.length
            ? rows.map((r) => {
                const rateClass = r.rate >= 60 ? 'is-good' : (r.rate >= 20 ? 'is-mid' : 'is-low');
                const durText = r.durationMs > 0 ? this._fmtDuration(r.durationMs) : '-';
                const costTitle = r.costEnabled
                    ? `按 env.js PRICING 估算：未命中 ${CONFIG.PRICING.inputPerM}/M · 缓存 ${CONFIG.PRICING.cachedPerM}/M · 输出 ${CONFIG.PRICING.outputPerM}/M`
                    : '未配置单价（env.js PRICING），不显示费用';
                return `<tr title="turnId: ${this._esc(r.turnId)}｜调用 ${r.calls} 次">
                <td class="npa-usage-time">${this._formatUsageTime(r.at)}</td>
                <td class="npa-usage-num" title="本轮端到端耗时（含审批等待）">${durText}</td>
                <td class="npa-usage-num" title="${this._esc(costTitle)}">${this._esc(r.costText || '-')}</td>
                <td class="npa-usage-agent" title="${this._esc(r.agent)}">${this._esc(r.agent)}</td>
                <td class="npa-usage-model" title="${this._esc(r.model)}">${this._esc(r.model)}</td>
                <td class="npa-usage-num">${r.prompt}</td>
                <td class="npa-usage-num">${r.completion}</td>
                <td class="npa-usage-num">${r.cached}</td>
                <td class="npa-usage-num">${r.miss}</td>
                <td class="npa-usage-rate npa-usage-num ${rateClass}">${r.rate.toFixed(1)}%</td>
                <td class="npa-usage-num npa-usage-total">${r.total}</td>
            </tr>`;
            }).join('')
            : `<tr class="npa-usage-empty">
                <td colspan="11">暂无输出：每轮聊天结束后，这里会追加一行 token 与耗时/费用。</td>
            </tr>`;

        // 列宽用 colgroup 固定（配合 CSS table-layout: fixed）——
        // 否则 Model 这种长文本列会把宽度都吃掉，数字列被挤得很散。
        return `<table class="npa-usage-table">
            <colgroup>
                <col class="npa-usage-col-time" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-agent" />
                <col class="npa-usage-col-model" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-num" />
                <col class="npa-usage-col-num" />
            </colgroup>
            <thead>
                <tr>
                    <th title="本轮结束时间（YYYY-MM-DD HH:mm:ss）">时间</th>
                    <th class="npa-usage-num" title="耗时：本轮端到端耗时（含协商/审批/模型/工具）">耗时</th>
                    <th class="npa-usage-num" title="费用：按 env.js PRICING 的单价估算（真实计费以账单为准）">费用</th>
                    <th title="Agent：实际处理本轮的智能体">Agent</th>
                    <th title="Model：实际调用的模型名">Model</th>
                    <th class="npa-usage-num" title="输入（Prompt）：本轮发给模型的全部上下文 token＝系统提示＋历史对话＋工具定义＋本轮提问，所以通常远大于输出">输入</th>
                    <th class="npa-usage-num" title="输出（Completion）：本轮模型生成的 token（含思考内容与工具调用参数），即模型真正“写”出来的量；回答越短该值越小">输出</th>
                    <th class="npa-usage-num" title="缓存（Cache）：输入中被服务端前缀缓存命中的 token，这部分更便宜、更快">缓存</th>
                    <th class="npa-usage-num" title="未命中（Miss）：输入中需要重新计算的 token＝输入－缓存">未命中</th>
                    <th class="npa-usage-num" title="命中率＝缓存 ÷ 输入">命中率</th>
                    <th class="npa-usage-num" title="合计＝输入＋输出（本轮实际消耗的 token 总量）">合计</th>
                </tr>
            </thead>
            <tbody>${body}</tbody>
        </table>`;
    },

    /**
     * 接收一轮聊天结束后的 token 用量（由 stream.js 广播）。
     * @param {{turnId?:string,agent?:string,model?:string,models?:string[],prompt?:number,
     *          completion?:number,cached?:number,miss?:number,total?:number,rate?:number,
     *          calls?:number,at?:number}} usage
     */
    appendTokenUsage(usage) {
        if (!usage) return;

        const prompt = Number(usage.prompt) || 0;
        const cached = Math.min(Number(usage.cached) || 0, prompt);
        const cost = estimateCost({ prompt, cached, miss: Number(usage.miss), completion: Number(usage.completion) });
        const row = {
            turnId: usage.turnId || '',
            at: Number(usage.at) || Math.floor(Date.now() / 1000),
            agent: usage.agent || 'unknown',
            model: usage.model || (Array.isArray(usage.models) ? usage.models.join(', ') : '') || '-',
            prompt,
            completion: Number(usage.completion) || 0,
            cached,
            miss: Number(usage.miss) >= 0 ? Number(usage.miss) : Math.max(0, prompt - cached),
            rate: Number(usage.rate) || 0,
            total: Number(usage.total) || (prompt + (Number(usage.completion) || 0)),
            calls: Number(usage.calls) || 0,
            cost: cost.amount,
            costText: cost.text,
            costEnabled: cost.enabled,
            durationMs: 0, // 由 timing 事件补齐（可能先到或后到，见 attachTurnTiming）
        };

        // timing 先到的情况：建行时回填
        const pending = this._pendingTimings?.get(row.turnId);
        if (pending) {
            row.durationMs = pending;
            this._pendingTimings.delete(row.turnId);
        }

        this.tokenUsageRows.unshift(row);
        if (this.tokenUsageRows.length > TOKEN_USAGE_MAX_ROWS) {
            this.tokenUsageRows.length = TOKEN_USAGE_MAX_ROWS;
        }

        this._refreshUsagePanel();
    },

    /**
     * 接收一轮的耗时分解（由 stream.js 广播），合并到「输出」面板的同一行。
     * 到达顺序不确定（timing 可能在 usage 之前），因此用 turnId 做后置合并：
     * 先到 timing 时暂存，等 usage 建行后再回填。
     * @param {{turnId?:string,totalMs?:number,approvalMs?:number,llmMs?:number,toolsMs?:number}} timing
     */
    attachTurnTiming(timing) {
        const turnId = String(timing?.turnId || '');
        if (!turnId) return;

        if (!this._pendingTimings) this._pendingTimings = new Map();
        const totalMs = Number(timing.totalMs) || 0;

        const row = this.tokenUsageRows.find(r => r.turnId === turnId);
        if (!row) {
            this._pendingTimings.set(turnId, totalMs);
            return;
        }
        row.durationMs = totalMs;
        this._refreshUsagePanel();
    },

    /** 只重渲染下框，避免整页重渲染（表格展开状态/滚动位置不受影响） */
    _refreshUsagePanel() {
        const host = this.comp?.query('#npaBottomFrameBody');
        const hint = this.comp?.query('.npa-pane-bottom-hint');
        if (host) host.innerHTML = this._renderTokenUsageHtml();
        if (hint) hint.textContent = `最近 ${this.tokenUsageRows.length} 次对话 · 输入=Prompt，输出=Completion，命中率=缓存/输入 · 费用=按单价估算`;
    },

    /* ========== 用户信息 / 侧边栏 ========== */
    updateUserInfo(username, displayName) {
        this.username = username || '';
        const display = displayName || username || '用户';
        this.els.homeUserName.textContent = display;
        this.els.homeAvatar.textContent = getInitials(display);
        // 用户名变化后重渲染当前菜单内容
        if (this.els.contentView) {
            this.selectMenu(this.currentMenu);
        }
    },

    /* ========== 用户菜单：修改密码 / 修改个人信息 ========== */
    toggleUserMenu() {
        const isOpen = this.els.userMenu.classList.contains('show');
        this.els.userMenu.classList.toggle('show', !isOpen);
    },

    closeUserMenu() {
        this.els.userMenu.classList.remove('show');
    },

    openChangePwdModal() {
        this.els.oldPassword.value = '';
        this.els.newPassword.value = '';
        this.els.confirmPassword.value = '';
        this.hideFormError(this.els.changePwdError);
        this.els.changePwdModal.classList.add('show');
        this.els.oldPassword.focus();
    },

    closeChangePwdModal() {
        this.els.changePwdModal.classList.remove('show');
    },

    submitChangePwd() {
        const oldPwd = this.els.oldPassword.value.trim();
        const newPwd = this.els.newPassword.value.trim();
        const confirmPwd = this.els.confirmPassword.value.trim();
        if (!oldPwd) { this.showFormError(this.els.changePwdError, '请输入原密码'); return; }
        if (!newPwd) { this.showFormError(this.els.changePwdError, '请输入新密码'); return; }
        if (newPwd.length < 6) { this.showFormError(this.els.changePwdError, '新密码至少 6 位'); return; }
        if (newPwd !== confirmPwd) { this.showFormError(this.els.changePwdError, '两次输入的新密码不一致'); return; }
        // 预留后端修改密码接口
        this.closeChangePwdModal();
    },

    openEditProfileModal() {
        this.els.profileDisplayName.value = this.username;
        this.els.profileEmail.value = '';
        this.hideFormError(this.els.editProfileError);
        this.els.editProfileModal.classList.add('show');
        this.els.profileDisplayName.focus();
    },

    closeEditProfileModal() {
        this.els.editProfileModal.classList.remove('show');
    },

    submitEditProfile() {
        const displayName = this.els.profileDisplayName.value.trim();
        if (!displayName) { this.showFormError(this.els.editProfileError, '请输入显示名称'); return; }
        // 更新本地用户信息并持久化（预留后端接口）
        this.updateUserInfo(this.username, displayName);
        if (State.user) {
            State.user.displayName = displayName;
            State.saveSession();
        }
        this.closeEditProfileModal();
    },

    showFormError(el, msg) {
        el.textContent = msg;
        el.style.display = 'block';
    },

    hideFormError(el) {
        el.textContent = '';
        el.style.display = 'none';
    },

    /* ========== 系统设置：Skills 筛选 ========== */
    setSkillsFilter(filter) {
        this.skillsFilter = filter;
        const btns = this.els.contentView.querySelectorAll('[data-skills-filter]');
        btns.forEach(b => b.classList.toggle('active', b.dataset.skillsFilter === filter));
        this._applySkillFilters();
    },

    _applySkillFilters() {
        const query = (this.els.contentView.querySelector('#skillsSearch')?.value || '').trim().toLowerCase();
        const cards = this.els.contentView.querySelectorAll('.skill-card');
        cards.forEach(card => {
            let show = true;
            const status = card.dataset.skillStatus;
            if (this.skillsFilter === 'enabled' && status !== 'enabled') show = false;
            if (this.skillsFilter === 'disabled' && status !== 'disabled') show = false;
            const name = (card.dataset.skillName || '').toLowerCase();
            if (query && !name.includes(query)) show = false;
            card.style.display = show ? '' : 'none';
        });
    },

    openLogoutConfirm() {
        this.els.logoutConfirm.classList.add('show');
    },

    closeLogoutConfirm() {
        this.els.logoutConfirm.classList.remove('show');
    },

    reset() {
        this.closeLogoutConfirm();
        this.closeWorkbenchDag();
        this.closeWorkbenchReport();
        this.closeUserMenu();
        this.closeChangePwdModal();
        this.closeEditProfileModal();
        this.workbenchRecords = [];
        this.workbenchLoading = false;
        this.workbenchError = '';
        this._workbenchReqSeq = (this._workbenchReqSeq || 0) + 1; // 丢弃进行中的旧请求（避免跨用户残留）
        this._wbSyncSeq = (this._wbSyncSeq || 0) + 1; // 丢弃进行中的自动同步（避免跨用户残留）
        if (this._wbSyncRetryTimer) {
            clearTimeout(this._wbSyncRetryTimer);
            this._wbSyncRetryTimer = null;
        }
        // 清空智能体缓存：切换登录用户后按新用户重新拉取（避免跨用户数据残留）
        this.agents = null;
        this.agentsLoading = false;
        this.agentsError = '';
        this.currentAgentDetail = null;
        this.startupFilesCache = null; // 切换登录用户后按新用户重新拉取（避免跨用户残留）
        this.skills = null;            // 技能列表（公司级）切换用户后重新拉取（避免跨用户残留）
        this.skillsError = '';
        this._skillsLoadPromise = null;
        this.menuHistory = [];         // 清空页面来源栈，避免跨用户残留
        this.updateUserInfo('');
        this.selectMenu(DEFAULT_MENU);
    },
};
