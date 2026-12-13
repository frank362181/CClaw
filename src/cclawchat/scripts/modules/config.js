/**
 * ============================================================
 * 应用配置
 * ============================================================
 */

import { ENV } from '../../config/env.js';

export const CONFIG = {
    // 应用基础信息
    APP_NAME: ENV.APP_TITLE,
    VERSION: ENV.APP_VERSION,

    // API 配置
    API_BASE: ENV.API_BASE_URL,
    TIMEOUT: ENV.REQUEST_TIMEOUT,

    // 签名密钥（HMAC-SHA256，须与后端 signKey 一致；纯浏览器下非保密，仅防随意篡改）
    SIGN_KEY: '123456',

    // 存储键名
    STORAGE_KEY_PREFIX: 'cclaw_chat_data:',
    USER_KEY: 'cclaw_chat_session',

    // 业务限制
    MAX_MESSAGES_PER_CONV: 200,

    // 流式模拟延迟范围 (ms) —— 仅当 ENABLE_MOCK = true 时生效
    STREAM_DELAY_MIN: 15,
    STREAM_DELAY_MAX: 45,

    // 默认用户名
    DEFAULT_USERNAME: '用户',

    // 运行时标志 (从环境变量派生)
    IS_DEV: ENV.NODE_ENV === 'development',
    IS_PROD: ENV.NODE_ENV === 'production',
    ENABLE_MOCK: ENV.ENABLE_MOCK,
    CHAT_STREAM_FORMAT: ENV.CHAT_STREAM_FORMAT || 'sse',
    // 会话主题列表（后端 ChatController.GetSessions，POST；按时间倒序返回最近 15 条）
    // 该接口同时用于刷新页面时校验令牌是否仍然有效
    SESSIONS_PATH: '/GetSessions',
    // 某会话的历史轮次（后端 ChatController.GetSessionTurns，POST；返回最近 15 轮）
    SESSION_TURNS_PATH: '/GetSessionTurns',
    DEBUG: ENV.DEBUG,

    // 成本折算单价（元 / 百万 tokens）；未配置时费用一律显示为 '-'，不臆造数字
    PRICING: {
        currency: ENV.PRICING?.currency || '¥',
        inputPerM: Number(ENV.PRICING?.inputPerM) || 0,
        cachedPerM: Number(ENV.PRICING?.cachedPerM) || 0,
        outputPerM: Number(ENV.PRICING?.outputPerM) || 0,
    },
};

/**
 * 按 token 用量估算一轮的费用（展示层估算，真实计费以账单为准）。
 * 拆分口径与「输出」面板一致：miss = 输入未命中、cached = 输入命中、completion = 输出。
 * @param {{prompt?:number, cached?:number, miss?:number, completion?:number}} usage
 * @returns {{amount:number, text:string, enabled:boolean}}
 */
export function estimateCost(usage) {
    const p = CONFIG.PRICING;
    const enabled = (p.inputPerM > 0 || p.cachedPerM > 0 || p.outputPerM > 0);
    if (!enabled) return { amount: 0, text: '-', enabled: false };

    const prompt = Number(usage?.prompt) || 0;
    const cached = Math.min(Number(usage?.cached) || 0, prompt > 0 ? prompt : Number(usage?.cached) || 0);
    const miss = Number.isFinite(Number(usage?.miss)) && usage?.miss !== undefined
        ? Math.max(0, Number(usage.miss))
        : Math.max(0, prompt - cached);
    const completion = Number(usage?.completion) || 0;

    const amount = (miss / 1e6) * p.inputPerM + (cached / 1e6) * p.cachedPerM + (completion / 1e6) * p.outputPerM;
    // 小额保留到分，大额保留到元；始终给出符号，避免把 0.00 误当成"没花钱"
    const text = `${p.currency}${amount < 1 ? amount.toFixed(3) : amount.toFixed(2)}`;
    return { amount, text, enabled: true };
}
