/**
* 一轮对话状态的生命周期管理
**/

package common

import (
	"context"
	"time"

	cCommon "my.favorite/cclawservice/common"
	"my.favorite/cclawservice/common/llmproto"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/harness/toolexecutor"
	"my.favorite/cclawservice/model/dataobject"
)

// TurnRole 定义每轮扮演的角色
type TurnRole int

const (
	TurnRoleRoot      TurnRole = iota + 1 // 入口轮
	TurnRoleGenerator                     // 子任务:目标Agent由计划给定
	TurnRoleEvaluator                     // 统一评估:目标Agent由pickEvaluator给定
)

func (t TurnRole) String() string {
	switch t {
	case TurnRoleGenerator:
		return "Generator"
	case TurnRoleEvaluator:
		return "Evaluator"
	default:
		return "Root"
	}
}

// Record 一条会话历史记录的值对象
// 维护流程(compact/merge) 需要 **正文**
type Record struct {
	Index      int
	Kind       string // user / assistant / tool / summary ...
	Title      string
	TimeText   string // 历史文件中只有文本类的时间
	Content    string
	CoversFrom int // kind = summary时有效;0 表示不覆盖
	CoversTo   int
}

// ITurnRegistrator 中断登记
// 替换 ctxmgr.GetTurnStreamMgr() 这个全局单例
// 测试时可注入 内存实现:键的构造规则也收回接口实现内部(不再散落在Service)
type ITurnRegistrator interface {
	Register(ctx context.Context, cmd Command) (context.Context, func())
	Cancel(sender, turnID string) bool
}

// ITurnPreparer 把Command转换成本轮可执行的TurnState
// 路由 -> Provider -> 技能 -> system prompt -> 工具/预算 -> Plan
type ITurnPreparer interface {
	Prepare(ctx context.Context, cmd Command) (*TurnState, error)
	PrepareFor(ctx context.Context, cmd Command, agent dataobject.TAgent, turnRole TurnRole) (*TurnState, error)
}

// ITurnReporter 可观测性
// 原先 WithTurn / OnTurnTiming / MilliDiff等
type ITurnReporter interface {
	Begin(ctx context.Context, c Command) (context.Context, *TurnTiming)
	End(ctx context.Context, t *TurnTiming, firstVisibleMs int64, r Reply, err error, startAt time.Time)
}

// TurnState 一轮对话的状态,生命周期 == 一次service.execute
type TurnState struct {
	Cmd      Command
	Agent    dataobject.TAgent
	Provider Provider

	SystemPrompt       hCommon.SystemPrompt
	SystemPromptString string
	VisibleTools       []llmproto.Tool
	TurnTool           IRoundTool
	Policy             hCommon.ContextPolicy // 完整预算策略
	ToolsMaxRunes      int                   //单条工具结果回填给模型的上限

	Scripts  toolexecutor.IScriptsResolver
	WorkRoot string // agent的工作区根目录

	Timing *TurnTiming
	Ledger IMemoryLedger

	Session Session

	Streamed bool //本轮是否为流式
	Scope    string

	SkillDocuments []hCommon.SkillDocument
	ActiveSkills   []string
	ActiveFiles    []string

	// 可变:消息序列 + 工具结果
	messages []llmproto.ChatMessage
	outcomes []toolexecutor.ToolOutcome
}

// TurnRequest 一轮对话的输入
type TurnRequest struct {
	Cmd  Command
	Turn *TurnState // 必须有Prepare 构造完成
	Role TurnRole
	Sink cCommon.ISink

	// 是否允许写历史
	// 最终以journal.Begin返回的Session.Recordable()为准
	AllowRecord bool

	DisableTool bool

	ParentTurnID string
	StartAt      time.Time //计时起点,调用方传入
}

// TurnOutcome 一轮聊天的执行结果
type TurnOutcome struct {
	TurnReply      Reply
	Llm            llmproto.LlmReply
	Rounds         int // 上游调用轮次
	ToolCalls      int //工具调用次数
	ElapseMs       int64
	FirstVisibleMs int64
}

// -----------------------每轮聊天计时------------------

// TurnTiming 本轮 **自增**的计数器
type TurnTiming struct {
	TurnScope string //归因标识(turnID); 由TurnReporter.Begin填写
	AgentId   string // 目标Agent;由Preparer.Prepare在路由完成后填写

	ConcurrencyMs int64 // Agent并发闸等待
	RouteMs       int64 // 路由(会话绑定/ 关键词 / LLM分类)
	SkillMs       int64 // 技能读盘 + 工具合成
	PromptMs      int64 // 意图门 + system prompt + 首轮计划

	NegotiationMs int64 // 协商阶段,含plan展开/预算
	ApprovalMs    int64 // 人工审批等待

	LlmMs     int64 // 所有上游调用耗时之和
	ToolsMs   int64 // 所有工具调用之和
	Rounds    int   // 上游调用轮次
	ToolCalls int   // 工具调用次数
}
