/**
 * ============================================================
 * 根据部署环境修改 NODE_ENV 和 API_BASE_URL
 * ============================================================
 */

export const ENV = {
    APP_TITLE : '资产管理智能助手', //在浏览器上的标题栏显示的应用名称
    
    // 环境标识: 'development' | 'production' | 'test'
    NODE_ENV: 'development',

    // 后端 API 基础地址 (替换为真实地址)
    API_BASE_URL: 'https://localhost:8443/api',

    // 应用版本
    APP_VERSION: '1.0.0',

    // 是否启用 Mock 数据 (开发调试用)
    // true: 使用模拟流式回复 (无需后端)
    // false: 调用真实后端接口
    ENABLE_MOCK: false,

    // 预留:LLM 流式引擎接入后的聊天返回格式: 'sse' | 'text'（当前真实聊天为一次性 JSON 应答）
    CHAT_STREAM_FORMAT: 'sse',

    // 请求超时时间 (毫秒) — LLM 真实推理/工具循环较慢,放宽到 30 分钟以免浏览器提前断开
    // 注意:须不小于服务端 [server] writeTimeout(现为 1800s),否则客户端会比服务端先断
    REQUEST_TIMEOUT: 1800000,

    // 是否开启调试日志
    DEBUG: true,

    // ===== 成本折算（P3）：按模型官方价目表填写，单位 = 元 / 百万 tokens =====
    // 说明：这里只做"展示层估算"，真实计费以账单为准。留空或 0 则不显示费用。
    // 同一套价格对所有模型生效；如需按模型分别配置，把 PRICING 改成 { 模型名: {…} } 并在
    // config.js 的 resolvePricing() 里加一层查表即可。
    PRICING: {
        currency: '¥',
        inputPerM: 2.0,      // 输入（未命中缓存）单价
        cachedPerM: 0.5,     // 输入（前缀缓存命中）单价
        outputPerM: 8.0,     // 输出单价
    },
};
