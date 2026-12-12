/**
 * ============================================================
 * 认证管理
 * ============================================================
 */

import { API } from './api.js';
import { State } from './state.js';
import { LoginPage } from './login.js';
import { ChatPage } from './chat.js?v=20261210g';
import { HomePage } from './home.js?v=20261210g';
import { StreamEngine } from './stream.js';
import { isReauthCode, LOGIN } from './codes.js';

export const Auth = {
    /**
     * 登录态失效的**唯一全局入口**（由 http.js 在收到 3001/3004/3005 时广播）。
     * 采用去重：一次失效可能触发多个并发请求的广播，只登出一次。
     * @param {{code:number|null,msg:string}} [detail] 后端业务码与文案
     */
    handleSessionExpired(detail) {
        // 已经在登录页则不再重复刷屏
        if (!State.isLoggedIn()) return;
        console.warn('[Auth] 登录态失效:', detail);
        const msg = detail?.msg
            || (Number(detail?.code) === LOGIN.NON_TOKEN ? '登录状态缺失，请重新登录' : '登录已过期，请重新登录');
        // 不调 logout 接口（令牌已无效），直接本地清理并回登录页
        State.logout();
        try {
            StreamEngine.cancel();
        } catch (_) { /* ignore */ }
        try {
            ChatPage.hide();
            ChatPage.reset();
            ChatPage.setInputEnabled(false);
            HomePage.hide();
            HomePage.reset();
        } finally {
            LoginPage.show();
            LoginPage.showError(msg);
        }
    },

    async login(username, password) {
        // ① 真正的登录失败：网络错误 / 后端返回失败（API.login 失败会 throw）
        let result;
        try {
            result = await API.login(username, password);
        } catch (err) {
            LoginPage.showError(err.message || '登录失败，请重试');
            return false;
        }

        // 防御：返回结构不符合预期（无 success）也按失败处理
        if (!result || result.success !== true) {
            LoginPage.showError('登录失败，请重试');
            return false;
        }

        // ② 持久化登录态：这是登录成功的核心，保存失败视为未登录成功
        try {
            State.login(result.user.userName, result.token, {
                displayName: result.user.displayName,
                expiresAt: result.expiresAt,
                comCode: result.user.comCode,
            });
        } catch (err) {
            console.error('登录状态持久化失败:', err);
            LoginPage.showError('登录状态保存失败，请重试');
            return false;
        }

        // ③ 渲染会话与页面切换：渲染异常只记录日志，不再误报为“登录失败”
        try {
            ChatPage.updateUserInfo(result.user.userName);
            HomePage.updateUserInfo(result.user.userName, result.user.displayName);
            const conv = State.getCurrentConversation();
            if (conv) {
                ChatPage.renderMessages(conv);
                ChatPage.updateChatTitle(conv.title, conv.agentId);
            } else {
                const newConv = State.createConversation('新对话');
                ChatPage.renderMessages(newConv);
                ChatPage.updateChatTitle(newConv.title, newConv.agentId);
            }
            ChatPage.setInputEnabled(true);
            ChatPage.updateSendButton();
        } catch (err) {
            console.error('登录成功但页面渲染异常:', err);
        } finally {
            // 无论渲染是否异常都切到主页，避免卡在登录页（右侧聊天面板常驻）
            LoginPage.hide();
            HomePage.show();
            ChatPage.show();
        }

        return true;
    },

    async logout() {
        if (StreamEngine.isActive()) {
            StreamEngine.cancel();
        }
        try {
            if (State.user?.token) {
                await API.logout(State.user.token);
            }
        } catch (e) { /* ignore */ }
        State.logout();
        // 页面切换：隐藏主页与聊天组件、重置状态，并展示登录组件。
        // 使用 try/finally 确保即使异常也能回到登录页。
        try {
            ChatPage.hide();
            ChatPage.reset();
            ChatPage.setInputEnabled(false);
            HomePage.hide();
            HomePage.reset();
        } finally {
            LoginPage.show();
            LoginPage.hideError();
        }
    },

    async restore() {
        State.loadSession();
        if (State.isLoggedIn()) {
            try {
                await API.validateSession(State.user.token);
            } catch (error) {
                // 只有后端明确回“未认证/未携带 Token/Token 无效”（3001/3004/3005）才登出；
                // 网络抖动、后端重启（无响应）不能把用户踢回登录页 —— 那是旧的误伤。
                if (error?.reauth || isReauthCode(error?.code)) {
                    console.warn('登录态已失效(业务码 %s)，需要重新登录', error?.code, error);
                    State.logout();
                } else {
                    console.warn('会话校验暂时失败（非鉴权问题），保留本地登录态:', error);
                }
            }
        }
        if (State.isLoggedIn()) {
            ChatPage.updateUserInfo(State.user.username);
            HomePage.updateUserInfo(State.user.username, State.user.displayName);
            if (State.conversations.length === 0) {
                State.createConversation('新对话');
            }
            if (!State.currentConvId) {
                State.currentConvId = State.conversations[0]?.id || null;
            }
            State.save();
            const conv = State.getCurrentConversation();
            if (conv) {
                ChatPage.renderMessages(conv);
                ChatPage.updateChatTitle(conv.title, conv.agentId);
            }
            ChatPage.setInputEnabled(true);
            ChatPage.updateSendButton();
            LoginPage.hide();
            HomePage.show();
            ChatPage.show();
            return true;
        } else {
            ChatPage.hide();
            ChatPage.setInputEnabled(false);
            HomePage.hide();
            LoginPage.show();
            return false;
        }
    },
};
