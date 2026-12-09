/**
 * ============================================================
 * HTTP 客户端包（基于 axios）— 全局可复用的 http 实例
 * ============================================================
 * 定位类似 config/env.js：任意模块 import 即可全局使用，无需重复配置。
 *
 * 说明：
 *  - axios 库本体由 index.html 以 <script> 通过 UMD 全局引入（本地 vendor，
 *    挂载到 window.axios），本包在其之上只做一次实例化与全局拦截器配置。
 *  - 导出：
 *      axios —— 原始 axios（需要自定义新实例等场景时使用）
 *      http  —— 已配置的统一实例（业务模块推荐直接使用）
 *  - 响应统一解包；认证头由需要鉴权的业务接口显式传入。
 *  - 不在浏览器中伪造请求签名；服务端认证依赖会话令牌。
 */

import { CONFIG } from './config.js';
import { busiError, isReauthCode, OK } from './codes.js';

// 原始 axios 库（全局 UMD；若未来改为打包/ESM 方式，可换成 import axios from 'axios'）
export const axios = window.axios;

// 统一 axios 实例：收敛 baseURL / 超时 / 默认请求头
export const http = axios.create({
    baseURL: CONFIG.API_BASE,
    timeout: CONFIG.TIMEOUT,
    headers: { 'Content-Type': 'application/json' },
});

/**
 * 解析后端业务响应体。
 * 正常是一个 JSON 对象；但后端某些异常路径会把响应写两次（如 401 后紧跟一个
 * 500/1008 的 body），导致响应体变成 `{...}{...}` 这种非法 JSON，axios 只能保留
 * 字符串。此时逐次缩短末尾尝试解析出**第一个** JSON 对象，保住其中的 respCode。
 * @param {*} data axios 的 response.data
 * @returns {object|null}
 */
function parseBusiBody(data) {
    if (data && typeof data === 'object') return data;
    if (typeof data !== 'string') return null;
    const start = data.indexOf('{');
    if (start === -1) return null;
    for (let cut = data.lastIndexOf('}'); cut > start; cut = data.lastIndexOf('}', cut - 1)) {
        try {
            return JSON.parse(data.slice(start, cut + 1));
        } catch (_) { /* 不是合法 JSON，继续缩短末尾 */ }
    }
    return null;
}

/**
 * 广播"登录态失效"（仅针对后端明确的 3001/3004/3005，不猜、不扩大范围）。
 * 由 auth.js 监听 `cclaw:session-expired` 统一登出并回到登录页。
 * 这样即便某个业务调用忘了处理鉴权错误，也不会停留在"半登录"的假状态。
 */
function broadcastSessionExpired(payload) {
    try {
        window.dispatchEvent(new CustomEvent('cclaw:session-expired', {
            detail: {
                code: typeof payload?.respCode === 'number' ? payload.respCode : null,
                msg: payload?.respMsg || '',
            },
        }));
    } catch (_) { /* 事件广播失败不影响原错误抛出 */ }
}

// 响应拦截器：统一解包业务 JSON；HTTP / 网络错误保留后端业务码
http.interceptors.response.use(
    (response) => {
        const data = response.data;
        // HTTP 200 也可能带非 0 respCode（如 3003 用户名或密码错误）。
        // 这里只对"鉴权失效"做全局广播，其余业务码交由调用方用 ensureOk 处理。
        if (data && typeof data.respCode === 'number' && data.respCode !== OK
            && isReauthCode(data.respCode)) {
            broadcastSessionExpired(data);
        }
        return data;
    },
    (error) => {
        const resp = error.response;
        // 后端可能因重复写响应导致 body 非法 JSON（见 parseBusiBody），先尽量抢救出 respCode
        const body = resp ? parseBusiBody(resp.data) : null;
        // 关键修正：后端鉴权失败是 HTTP 401 + {respCode:3004/3005,...}。
        // 旧实现只回 "请求失败 (HTTP 401)"，把业务码丢了，前端无法判断"该重新登录"。
        const err = busiError(body || {}, resp
            ? `请求失败 (HTTP ${resp.status})`
            : '网络请求失败，无法连接服务器');
        err.httpStatus = resp ? resp.status : null;
        err.network = !resp; // 没有响应 = 纯网络问题，不能据此登出
        // 兜底口径：本服务的 HTTP 401 只会由 login 域三种 Kind 产生（3001/3004/3005）
        if (resp && resp.status === 401) err.reauth = true;
        if (err.reauth) {
            broadcastSessionExpired(body || {});
        }
        return Promise.reject(err);
    }
);
