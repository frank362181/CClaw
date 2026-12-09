-- 创建 LLM 供应商配置表
CREATE TABLE t_llm (
    -- 主键与标识
                                id INTEGER NOT NULL primary key AUTOINCREMENT,  -- 记录ID，自增
                                provider_id VARCHAR(8) NOT NULL unique,         -- 大模型的ID，业务主键

    -- 归属与权限隔离
                                owner_id VARCHAR(16) NOT NULL DEFAULT '000000',  -- 与登录用户的category有关

    -- 基本信息
                                provider_name VARCHAR(64) NOT NULL,              -- LLM名称
                                alias_name VARCHAR(64) DEFAULT NULL,             -- LLM别名

    -- API连接信息
                                base_url VARCHAR(128) NOT NULL,                  -- API端点地址
                                model VARCHAR(64) DEFAULT NULL,                  -- 实际请求使用的模型名(厂商命名,如 deepseek-v4-pro);为空回退 provider_id
                                vendor VARCHAR(32) NOT NULL,                     -- LLM厂家名称
                                api VARCHAR(32) NOT NULL,                        -- API协议类型

    -- 能力参数
                                reasoning INTEGER NOT NULL DEFAULT 0,            -- 是否支持推理 (0/1)
                                reasoning_ex INTEGER DEFAULT 0,                  -- 是否支持推理力度参数 (0/1)
                                input INTEGER NOT NULL DEFAULT 0,                -- 支持的输入模态 (0:text/1:image/2:audio)
                                context_window INTEGER NOT NULL,                 -- 上下文窗口大小 (token数量)
                                max_tokens_field VARCHAR(64) DEFAULT NULL,       -- max_tokens的字段名
                                usage_in_streaming INTEGER NOT NULL DEFAULT 0,   -- 流式响应是否带用量 (0/1)

    -- 计费信息 (每百万token单价)
                                input_cost REAL NOT NULL,                        -- 输入单价
                                output_cost REAL NOT NULL,                       -- 输出单价
                                cached_read_cost REAL DEFAULT NULL,              -- 缓存读单价
                                cached_write_cost REAL DEFAULT NULL,            -- 缓存写单价

    -- 认证与状态
                                auth_mode INTEGER NOT NULL DEFAULT 0,            -- 认证方式 (0/1/2/3)
                                api_key VARCHAR(128) DEFAULT NULL,               -- 供应商鉴权密钥(不入 JSON,仅服务端读取)
                                disabled INTEGER NOT NULL DEFAULT 0,             -- 是否禁用 (0/1)
                                deleted INTEGER NOT NULL DEFAULT 0,              -- 是否删除 (0/1)
                                d_version INTEGER NOT NULL DEFAULT 0             -- 乐观锁版本号
);

-- 创建索引以提升查询性能
CREATE INDEX idx_t_llm_owner_id ON t_llm(owner_id);
CREATE INDEX idx_t_llm_vendor ON t_llm(vendor);


-- 创建 Agent 信息表
CREATE TABLE t_agent (
    -- 主键与标识
                         id INTEGER NOT NULL primary key AUTOINCREMENT,   -- 记录ID，自增
                         agent_id VARCHAR(8) NOT NULL unique,            -- Agent ID，业务主键

    -- 归属与权限隔离
                         owner_id VARCHAR(16) NOT NULL DEFAULT '000000',  -- 与登录用户的category有关

    -- 基本信息
                         agent_name VARCHAR(64) NOT NULL,                 -- Agent名称（可重复）
                         description VARCHAR(128) DEFAULT NULL,           -- Agent描述（用于列表展示）
                         primary_model VARCHAR(32) NOT NULL,              -- 主模型（LLM Provider ID）
                         fallbacks VARCHAR(128) DEFAULT NULL,             -- 兜底模型，逗号分割
                         is_default INTEGER NOT NULL DEFAULT 0,           -- 是否是默认模型

    -- 路径与工作空间
                         agent_dir VARCHAR(128) NOT NULL,                 -- agent启动文件路径（相对路径）,每个agent一个
                         workspace VARCHAR(256) NOT NULL,                 -- 工作空间,每个所属的单位一个工作空间

    -- 形象配置
                         image_name VARCHAR(32) DEFAULT NULL,             -- 公共形象名称
                         image_emoji VARCHAR(32) DEFAULT NULL,            -- 公共形象表情
                         image_theme VARCHAR(64) DEFAULT NULL,            -- 公共形象主题

    -- 上下文与压缩策略
                         compaction_mode INTEGER NOT NULL DEFAULT 0,      -- 上下文压缩策略 (0:default/1:safeguard)
                         reverse_token_floor INTEGER DEFAULT NULL,        -- 为系统提示(7 个启动文档 + 折叠进 system 的摘要)预留的最小 token 额度
                         bootstrap_total_chars INTEGER DEFAULT NULL,      -- 启动文档注入总预算(rune;0/NULL → MaxBootstrapTotalChars,负 → 不限制)
                         max_history_tokens INTEGER DEFAULT NULL,         -- 历史回放上限(tokens;NULL/0 → DefaultMaxHistoryTokens,负 → 不限制)

    -- 并发与限制
                         max_concurrent INTEGER NOT NULL DEFAULT 1,       -- 主agent并发会话上限
                         subagents INTEGER NOT NULL DEFAULT 0,            -- 可派生sub agent的上限

    -- 推理与工具配置
                         reasoning_mode INTEGER NOT NULL DEFAULT 0,       -- 推理展示方式 (0:off/1:on/2:stream)
                         tool_progress INTEGER NOT NULL DEFAULT 0,        -- 工具执行进度 (0:explain/1:raw)

    -- 状态与乐观锁
                         deleted INTEGER NOT NULL DEFAULT 0,              -- 是否删除 (0/1)
                         disabled INTEGER NOT NULL DEFAULT 0,             -- 是否禁用 (0/1)
                         d_version INTEGER NOT NULL DEFAULT 0             -- 乐观锁版本号
);

-- 创建索引以提升查询性能
CREATE INDEX idx_t_agent_owner_id ON t_agent(owner_id);
CREATE INDEX idx_t_agent_agent_name ON t_agent(agent_name);

-- 插入一条 Agent 记录
INSERT INTO t_agent (
    agent_id,
    owner_id,
    agent_name,
    description,
    primary_model,
    agent_dir,
    workspace,
    max_concurrent,
    subagents
) VALUES (
             'agent_001',
             '100001',
             '不良资产智能助手',
             '生成不良资产尽调报告',
             'deep_seek_v4_flash',
             'amc_jk',
             'jk',
             10,
             3
         );


-- 创建 Skill 信息表
CREATE TABLE t_skill (
    id INTEGER NOT NULL primary key AUTOINCREMENT,
    skill_id VARCHAR(8) NOT NULL unique,
    owner_id VARCHAR(16) NOT NULL DEFAULT '000000',
    skill_name VARCHAR(64) NOT NULL,

    -- skill_dir:技能目录名(相对 skills 根的安全相对路径),一个目录一个技能。
    --   例:skill_dir='npa-report' ⇒ 技能文档 = <exeDir>/cclaw/skills/npa-report/SKILL.md
    --   兼容历史写法:也可直接写 'npa-report/SKILL.md'(代码取其上层层级,见 common.NormalizeSkillDir)
    skill_dir VARCHAR(256) NOT NULL,

    -- skill_scope:作用域 0 系统 / 1 个人 / 2 项目 / 3 插件(见 dataobject.SkillScope)
    --   0/3 全局可见;1/2 仅 owner_id 自身可见(防跨单位越权引用,见 TSkill.IsSkillVisibleTo)
    --   与 t_agent_skill 的分工:关联表决定"某 agent 是否启用",作用域决定"该归属能否使用"
    skill_scope INTEGER NOT NULL DEFAULT 0,

    disabled INTEGER NOT NULL DEFAULT 0,
    deleted INTEGER NOT NULL DEFAULT 0,
    d_version INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_t_skill_owner_id ON t_skill(owner_id);
CREATE INDEX idx_t_skill_skill_name ON t_skill(skill_name);


-- 创建 Agent 内容路由关键词规则表(方案C:关键词路由层)
CREATE TABLE t_agent_route_rule (
    id INTEGER NOT NULL primary key AUTOINCREMENT,
    owner_id VARCHAR(16) NOT NULL DEFAULT '000000',   -- 归属(与登录用户的 comCode 对齐)
    agent_id VARCHAR(8) NOT NULL,                     -- 目标 Agent(关联 t_agent.agent_id)
    keywords VARCHAR(512) NOT NULL,                   -- 逗号分隔的关键词,命中任一即路由
    priority INTEGER NOT NULL DEFAULT 0,              -- 命中优先级(数值大者优先)
    disabled INTEGER NOT NULL DEFAULT 0,              -- 是否禁用(0/1)
    deleted INTEGER NOT NULL DEFAULT 0                -- 是否删除(0/1)
);

CREATE INDEX idx_t_agent_route_rule_owner_id ON t_agent_route_rule(owner_id);
CREATE INDEX idx_t_agent_route_rule_agent_id ON t_agent_route_rule(agent_id);

-- 不良资产智能助手(agent_001)的关键词路由规则示例(按需调整)
INSERT INTO t_agent_route_rule (owner_id, agent_id, keywords, priority) VALUES (
    '100001',
    'agent_001',
    '不良资产,尽调,尽职调查,估值,评估,处置,清收,回收,债权,债务,抵押,质押,AMC,资产包,组包,诉讼,法拍,司法拍卖,核销,债转股,重组,资产保全,财务报表,财务分析,财务尽调,财务尽职调查,财务评估,财务处置,财务清收,财务回收,财务债权,财务债务,财务抵押,财务质押,财务AMC,财务资产包,财务组包,财务诉讼,财务法拍,财务司法拍卖,财务核销,财务债转股,财务重组,财务资产保全',
    10
);

-- ============================================================
-- 会话管理模块（SQLite3）
-- 严格按照 Excel 设计：表名、字段名、类型、长度、属性
-- 例外：session_id / turn_id 由 VARCHAR(32) 加宽为 VARCHAR(40)，
--       原因：session_id 为“单位编码前缀 + UUID”（见 common.NewCompactId），
--             40 可容纳前缀且保留完整 UUID 随机位；turn_id 为纯 UUID（32）。
-- ============================================================

-- 表 1：会话管理表 t_session
CREATE TABLE IF NOT EXISTS t_session (
                                         ID                  INTEGER PRIMARY KEY AUTOINCREMENT,  -- Auto Incr Not Null
                                         session_id          VARCHAR(40)  NOT NULL UNIQUE,       -- Not Null Primary Key（SQLite 用 UNIQUE 替代）
    session_name        VARCHAR(64)  NOT NULL,              -- 会话名称
    agent_id            VARCHAR(8)   NOT NULL,              -- 该 session 对应的 agent
    begin_timestamp     INTEGER      NOT NULL,              -- 会话开始时间（1970-1-1 0:0:0 起的秒数）
    chat_type           INTEGER      NOT NULL,              -- 聊天类型：0/1 私聊/群聊
    chat_channel        INTEGER      NOT NULL,              -- 聊天渠道
    sender              VARCHAR(16)  NOT NULL,              -- 创建 Session 的 UserName
    archived            INTEGER      NOT NULL DEFAULT 0,    -- 是否归档：0/1 否(default)/是
    archived_timestamp  INTEGER,                            -- 归档时间
    chat_data           VARCHAR(256),                       -- 聊天的历史文件，文件名
    ended               INTEGER      NOT NULL DEFAULT 0,    -- 是否结束：0(default)/1 否/是
    end_reason          INTEGER,                            -- 结束原因：0 空闲超时；1 手动结束；2 触发 compact
    end_timestamp       INTEGER,                            -- 结束时间
    removed             INTEGER      NOT NULL DEFAULT 0     -- 是否删除：0/1 否/是
);

-- 表 2：聊天记录表 t_turn
CREATE TABLE IF NOT EXISTS t_turn (
                                      ID          INTEGER PRIMARY KEY AUTOINCREMENT,  -- Auto Incr Not Null
                                      turn_id     VARCHAR(40)  NOT NULL UNIQUE,       -- Not Null Primary Key（SQLite 用 UNIQUE 替代）
    session_id  VARCHAR(40)  NOT NULL,              -- 会话ID，所属 Session
    seq         INTEGER      NOT NULL,              -- 消息序号，从 1 开始，无顺序则为 0
    chat_time   INTEGER      NOT NULL,              -- 聊天时间（1970-1-1 0:0:0 起的秒数）
    chat_index  INTEGER,                            -- 问题的索引（在 memory_{datetime}.md 中的位置）
    resp_time   INTEGER      NOT NULL,              -- 响应时间
    resp_index  INTEGER,                            -- 回复消息的索引位置
    status      INTEGER      NOT NULL DEFAULT 0,    -- 轮次落库状态：0=正常 / 1=中断且无产出 / 2=中断且有产出 / 3=助手记录未落盘（写失败，或该会话当时无历史文件）
    interrupt_reason INTEGER NOT NULL DEFAULT 0,    -- 未正常结束的来源：0=未中断 / 1=用户中断 / 2=客户端断开 / 3=运行超时 / 4=上游流取消 / 5=其它错误 / 6=历史数据未区分
    FOREIGN KEY (session_id) REFERENCES t_session(session_id)
);

-- 表 3：聊天调用工具表 t_turn_tool
CREATE TABLE IF NOT EXISTS t_turn_tool (
                                           ID          INTEGER PRIMARY KEY AUTOINCREMENT,  -- Auto Incr Not Null
                                           turn_id     VARCHAR(64)  NOT NULL,              -- turn ID
    seq         INTEGER      NOT NULL,              -- 调用工具的顺序号
    tool_called INTEGER      NOT NULL DEFAULT 0,    -- 是否调用了工具：0/1 否(default)/是
    call_time   INTEGER,                            -- 调用的时间
    tool_name   VARCHAR(64)  NOT NULL,              -- 工具名称
    tool_resp   VARCHAR(256),                       -- tool 的返回值
    resp_time   INTEGER,                            -- 返回的时间
    FOREIGN KEY (turn_id) REFERENCES t_turn(turn_id)
);

-- 可选索引，提升查询效率
CREATE INDEX IF NOT EXISTS idx_t_session_agent_id ON t_session(agent_id);
CREATE INDEX IF NOT EXISTS idx_t_session_sender ON t_session(sender);
CREATE INDEX IF NOT EXISTS idx_t_turn_session_id ON t_turn(session_id);
CREATE INDEX IF NOT EXISTS idx_t_turn_tool_turn_id ON t_turn_tool(turn_id);

-- 幂等保证（阶段1双写新增）：同一会话内 seq 唯一。
-- 会话内 seq/索引分配由服务端串行化，该唯一约束作为最后一道防线，
-- 防止重试或多实例并发导致同一轮被重复落库。
CREATE UNIQUE INDEX IF NOT EXISTS idx_t_turn_session_seq ON t_turn(session_id, seq);

-- agent skill 关联表 t_agent_skill
create table if not exists t_agent_skill (
    ID integer primary key autoincrement,
    agent_id varchar(8) not null,
    skill_id varchar(8) not null,
    disabled integer not null default 0,
    deleted integer not null default 0,
    foreign key(agent_id) references t_agent(agent_id),
    foreign key(skill_id) references t_skill(skill_id)
);

CREATE TABLE IF NOT EXISTS t_tool (
    ID           INTEGER PRIMARY KEY AUTOINCREMENT,     -- Auto Incr Not Null
    tool_id      VARCHAR(8)  NOT NULL UNIQUE,           -- Not Null Primary Key（SQLite 用 UNIQUE 替代）
    tool_name    VARCHAR(32)  NOT NULL,                 -- tool名称
    description  VARCHAR(64)   NOT NULL,                -- 描述
    script       VARCHAR(128)      NOT NULL,            -- 脚本相对路径
    visible    INTEGER      NOT NULL DEFAULT 1,            -- 是否可见：0 否/1 是
    input_schema VARCHAR(128)      NOT NULL,            -- schema 相对路径
    disabled     INTEGER NOT NULL DEFAULT 0,            -- 是否禁用：0 否/1 是
    deleted      INTEGER NOT NULL DEFAULT 0,            -- 是否删除 0 否 / 1 是
    d_version    INTEGER      NOT NULL DEFAULT 0        -- 乐观锁
);

-- ============================================================================
-- 编排/计划落库（5 张表）
--
-- 命名与实体严格对齐：
--   t_plan               ← dataobject.TPlan
--   t_plan_task          ← dataobject.TPlanTask
--   t_plan_gap           ← dataobject.TPlanGap
--   t_artifact           ← dataobject.TArtifact
--   t_intention_decision ← dataobject.TIntentionDecision
--
-- 三处 UNIQUE 是 upsert 的前提：accessor 用 clause.OnConflict 指定这些列，
-- 缺索引会直接报 "ON CONFLICT clause does not match any PRIMARY KEY or UNIQUE constraint"。
-- ============================================================================

PRAGMA foreign_keys = OFF;

BEGIN;

-- 先删子表再删父表（旧表带 FK；即使外键未启用，顺序也保持安全）
DROP TABLE IF EXISTS t_plan_task;
DROP TABLE IF EXISTS t_plan_gap;
DROP TABLE IF EXISTS t_artifact;
DROP TABLE IF EXISTS t_plan;

CREATE TABLE t_plan (
                        id             INTEGER PRIMARY KEY AUTOINCREMENT,
                        neg_id         VARCHAR(36)  NOT NULL DEFAULT '',
                        turn_id        VARCHAR(64)  NOT NULL UNIQUE,
                        session_id     VARCHAR(40)  NOT NULL,
                        skill_id       VARCHAR(16)  NOT NULL,
                        project_dir_masked VARCHAR(512) NOT NULL,
                        spec_json      TEXT         NOT NULL DEFAULT '',
                        platter_json   TEXT         NOT NULL DEFAULT '',
                        json_digest    VARCHAR(64)  NOT NULL DEFAULT '',
                        waves          INTEGER      NOT NULL DEFAULT 0,
                        task_count     INTEGER      NOT NULL DEFAULT 0,
                        est_tokens     INTEGER      NOT NULL DEFAULT 0,
                        est_latency_ms INTEGER      NOT NULL DEFAULT 0,
                        material_files INTEGER      NOT NULL DEFAULT 0,
                        material_bytes INTEGER      NOT NULL DEFAULT 0,
                        status         VARCHAR(16)  NOT NULL DEFAULT '',
                        lint_ok        INTEGER      NOT NULL DEFAULT 0,
                        created_at     INTEGER      NOT NULL DEFAULT 0,
                        updated_at     INTEGER      NOT NULL DEFAULT 0
);
-- SavePlan 的 ON CONFLICT(neg_id,session_id,turn_id) 必须能匹配到这个索引
CREATE UNIQUE INDEX uk_t_plan_neg_session_turn ON t_plan(neg_id, session_id, turn_id);

CREATE TABLE t_plan_task (
                             id           INTEGER PRIMARY KEY AUTOINCREMENT,
                             neg_id       VARCHAR(36) NOT NULL ,
                             turn_id      VARCHAR(64)   NOT NULL,
                             task_id      VARCHAR(128)  NOT NULL,
                             kind         VARCHAR(16)   NOT NULL DEFAULT '',
                             action       VARCHAR(64)   NOT NULL DEFAULT '',
                             section      VARCHAR(64)   NOT NULL DEFAULT '',
                             status       VARCHAR(16)   NOT NULL DEFAULT '',
                             tries        INTEGER       NOT NULL DEFAULT 0,
                             started_at   INTEGER       NOT NULL DEFAULT 0,
                             ended_at     INTEGER       NOT NULL DEFAULT 0,
                             input_digest VARCHAR(64)   NOT NULL DEFAULT '',
                             output_name  VARCHAR(64)   NOT NULL DEFAULT '',
                             gate_pass    INTEGER       NOT NULL DEFAULT 0,
                             err          VARCHAR(1024) NOT NULL DEFAULT '',
                             updated_at   INTEGER       NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX uk_t_plan_task_turn_task ON t_plan_task(turn_id, task_id);

CREATE TABLE t_plan_gap (
                            id         INTEGER PRIMARY KEY AUTOINCREMENT,
                            turn_id    VARCHAR(64)   NOT NULL,
                            round      INTEGER       NOT NULL DEFAULT 0,
                            code       VARCHAR(64)   NOT NULL DEFAULT '',
                            task_id    VARCHAR(128)  NOT NULL DEFAULT '',
                            section    VARCHAR(64)   NOT NULL DEFAULT '',
                            severity   VARCHAR(16)   NOT NULL DEFAULT '',
                            detail     VARCHAR(2048) NOT NULL DEFAULT '',
                            fixed      INTEGER       NOT NULL DEFAULT 0,
                            created_at INTEGER       NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX uk_t_plan_gap_round_code ON t_plan_gap(turn_id, round, task_id, code);

CREATE TABLE t_artifact (
                            id          INTEGER PRIMARY KEY AUTOINCREMENT,
                            turn_id     VARCHAR(64)   NOT NULL,
                            name        VARCHAR(64)   NOT NULL,
                            rev         INTEGER       NOT NULL DEFAULT 1,
                            kind        VARCHAR(16)   NOT NULL DEFAULT '',
                            ref         VARCHAR(1024) NOT NULL DEFAULT '',
                            digest      VARCHAR(64)   NOT NULL DEFAULT '',
                            size        INTEGER       NOT NULL DEFAULT 0,
                            fields_json TEXT          NOT NULL DEFAULT '',
                            created_at  INTEGER       NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX uk_t_artifact_rev ON t_artifact(turn_id, name, rev);

CREATE TABLE IF NOT EXISTS t_intention_decision (
    ID         INTEGER PRIMARY KEY AUTOINCREMENT,
    neg_id VARCHAR(36) NOT NULL DEFAULT '',
    sender VARCHAR(32) NOT NULL DEFAULT '',
    session_id VARCHAR(64) NOT NULL DEFAULT '',
    turn_id    VARCHAR(64) NOT NULL,
    attempt  INTEGER NOT NULL DEFAULT 1,
    skill_id   VARCHAR(64) NOT NULL DEFAULT '',
    question VARCHAR(512) NOT NULL DEFAULT '',
    decision   VARCHAR(24) NOT NULL DEFAULT '',
    reason     VARCHAR(512) NOT NULL DEFAULT '',
    missing    VARCHAR(512) NOT NULL DEFAULT '',
    rounds     INTEGER     NOT NULL DEFAULT 0,
    elapsed_ms INTEGER     NOT NULL DEFAULT 0,
    operator_hash VARCHAR(64) NOT NULL DEFAULT '',
    created_at INTEGER     NOT NULL DEFAULT 0
);
-- SaveDecision 的 ON CONFLICT(neg_id,turn_id,attempt)
CREATE UNIQUE INDEX IF NOT EXISTS uk_t_decision_neg_turn_attempt ON t_intention_decision(neg_id, turn_id, attempt);

-- 可观测性相关的表
CREATE TABLE IF NOT EXISTS t_negotiation_probe (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    com_code VARCHAR() NOT NULL,
    session_id VARCHAR(64) NOT NULL,
    turn_id VARCHAR(64) NOT NULL,
    attempt INTEGER NOT NULL DEFAULT 1,
    max_rounds INTEGER NOT NULL DEFAULT 0,
    round INTEGER NOT NULL DEFAULT 1,
    seq INTEGER NOT NULL DEFAULT 0,
    tool VARCHAR(64) NOT NULL,
    args_digest VARCHAR(64),
    args_bytes INTEGER NOT NULL DEFAULT 0,
    outcome VARCHAR(24) NOT NULL,
    elapsed_ms INTEGER NOT NULL DEFAULT 0,
    out_bytes INTEGER NOT NULL DEFAULT 0,
    out_digest VARCHAR(64),
    out_head VARCHAR(200),
    rule VARCHAR(64),
    created_at INTEGER NOT NULL
    );
CREATE INDEX IF NOT EXISTS idx_t_probe_turn ON t_negotiation_probe(turn_id);
CREATE INDEX IF NOT EXISTS idx_t_probe_time ON t_negotiation_probe(created_at);
CREATE INDEX IF NOT EXISTS idx_t_probe_com  ON t_negotiation_probe (com_code, created_at);



-- t_approval：每轮、每类审批的最终结果（含拒绝/超时/断连/中断）
-- decision 取值：approved / rejected / timeout / client_gone / interrupted / pending
--   * pending：G8 的"审批请求"占位行，决策后会被 upsert 成终态
--   * no_waiter（超时后再点按钮）按设计**不入库**：只记 approve_no_waiter_total
--     指标 + warn 日志，避免 (turn_id,kind,...) 唯一键覆盖已终结的审计行
CREATE TABLE IF NOT EXISTS t_approval (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    com_code VARCHAR(32) NOT NULL DEFAULT '',
    neg_id VARCHAR(48) NOT NULL DEFAULT '',
    turn_id VARCHAR(64) NOT NULL,
    kind VARCHAR(24) NOT NULL,
    session_id VARCHAR(64),
    sender VARCHAR(32) NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 0,
    stage VARCHAR(16) NOT NULL DEFAULT '',
    tool VARCHAR(32) NOT NULL DEFAULT '',
    rule VARCHAR(64) NOT NULL DEFAULT '',
    sensitive INTEGER NOT NULL DEFAULT 0,
    requested_at INTEGER NOT NULL,
    decided_at INTEGER,
    decision VARCHAR(24),
    waited_ms INTEGER NOT NULL DEFAULT 0,
    warning_count INTEGER NOT NULL DEFAULT 0,
    repeat_count INTEGER NOT NULL DEFAULT 0, -- 表示多次审批
    reason VARCHAR(400),
    path_digest VARCHAR(64),
    path_masked VARCHAR(512),
    created_at INTEGER NOT NULL
    );

-- 与 accessor 的 OnConflict 必须一致
CREATE UNIQUE INDEX IF NOT EXISTS uk_t_approval_turn
    ON t_approval(turn_id, kind, attempt, tool, rule);
CREATE INDEX IF NOT EXISTS idx_t_approval_session ON t_approval(session_id);
CREATE INDEX IF NOT EXISTS idx_t_approval_path ON t_approval(path_digest);
CREATE INDEX IF NOT EXISTS idx_t_approval_time     ON t_approval(created_at);
CREATE INDEX IF NOT EXISTS idx_t_approval_decision ON t_approval(decision, created_at);
CREATE INDEX IF NOT EXISTS idx_t_approval_com          ON t_approval (com_code, created_at);

-- A9/A10:长度口径
-- t_negotiation_probe: args_digest VARCHAR(64), out_digest VARCHAR(64), out_head VARCHAR(512)
-- t_audit_deny:        path_digest VARCHAR(64), path_masked VARCHAR(512), reason VARCHAR(512)
CREATE INDEX IF NOT EXISTS idx_t_probe_turn  ON t_negotiation_probe(turn_id);
CREATE INDEX IF NOT EXISTS idx_t_probe_time  ON t_negotiation_probe(created_at);
CREATE INDEX IF NOT EXISTS idx_t_deny_session ON t_audit_deny(session_id);


-- 导出任务:落库后重启不丢"进行中/已完成未过期"的任务,下载链接不再 404
CREATE TABLE IF NOT EXISTS t_export_task (
                                             task_id     TEXT    PRIMARY KEY,
                                             com_code    TEXT    NOT NULL DEFAULT '',
                                             owner       TEXT    NOT NULL DEFAULT '',
                                             turn_id     TEXT    NOT NULL DEFAULT '',
                                             kind        TEXT    NOT NULL DEFAULT '',
                                             from_ts     INTEGER NOT NULL DEFAULT 0,
                                             to_ts       INTEGER NOT NULL DEFAULT 0,
                                             max_rows    INTEGER NOT NULL DEFAULT 0,
                                             status      TEXT    NOT NULL DEFAULT '',
                                             stage       TEXT    NOT NULL DEFAULT '',
                                             progress    INTEGER NOT NULL DEFAULT 0,
                                             total_rows  INTEGER NOT NULL DEFAULT 0,
                                             written     INTEGER NOT NULL DEFAULT 0,
                                             bytes       INTEGER NOT NULL DEFAULT 0,
                                             truncated   INTEGER NOT NULL DEFAULT 0,
                                             file_name   TEXT    NOT NULL DEFAULT '',
                                             error       TEXT    NOT NULL DEFAULT '',
                                             created_at  INTEGER NOT NULL DEFAULT 0,
                                             updated_at  INTEGER NOT NULL DEFAULT 0,
                                             finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_t_export_task_owner  ON t_export_task (owner, created_at);
CREATE INDEX IF NOT EXISTS idx_t_export_task_status ON t_export_task (status, created_at);
CREATE INDEX IF NOT EXISTS idx_t_export_task_com    ON t_export_task (com_code, created_at);

COMMIT;

-- 关键：把变更强制写入主库文件，避免"只在 -wal 里存在"
PRAGMA wal_checkpoint(TRUNCATE);