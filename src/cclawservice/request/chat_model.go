package request

// ChatRequest =================聊天所需的信令==================
type ChatRequest struct {
	SenderId    string `json:"senderId"`    //发送者,以服务端认证信息为准
	SessionId   string `json:"sessionId"`   //表示会话的session，在一个会话中的就属于同一个session
	TurnId      string `json:"turnId"`      //turn id
	ReqMsg      string `json:"requestMsg"`  //聊天的内容
	ChatType    int    `json:"chatType"`    //聊天类型，0/1:私聊/群聊
	ChatChannel int    `json:"chatChannel"` //聊天的频道,1=WEB,2=FEISHU 等
	AgentId     string `json:"agentId"`     //可选:会话对应的目标Agent(暂未启用)
	GenAt       int64  `json:"genAt"`       // 消息的发送时间
}

// SessionTurnsRequest 读取某一会话的历史轮次所需参数（只读查询，不含聊天内容）
type SessionTurnsRequest struct {
	SessionId string `json:"sessionId"` //会话标识,对应聊天时使用的 sessionId
}

// ChatInterruptRequest 中断进行中的流式聊天所需参数
// 仅需会话标识(turnId),对应发起聊天时 ChatRequest.turnId;发送者由服务端认证决定。
type ChatInterruptRequest struct {
	SessionId string `json:"sessionId"`
	TurnId    string `json:"turnId"` //会话标识,对应发起聊天时的 sessionId
}

type ChatResponse struct {
	SenderId    string `json:"senderId"` //发送者,以服务端认证信息为准
	SessionId   string `json:"sessionId"`
	ChatType    int    `json:"chatType"`    //聊天类型，0/1:私聊/群聊
	ChatChannel int    `json:"chatChannel"` //聊天的频道,1=WEB,2,FEISHU 等
	TurnId      string `json:"turnId"`      //本次聊天的消息ID,用于标识本次聊天的位置
	Reply       string `json:"reply"`       //AI 回复内容(由 LLM 引擎返回的真实回复)
	RespTime    int64  `json:"respTime"`    //消息响应的时间
}

// ChatApprovalRequest 审批的决策参数
type ChatApprovalRequest struct {
	NegID    string `json:"negId"`
	TurnId   string `json:"turnId"`
	Approved bool   `json:"approved"`
}

// ChatViewFileRequest 分片读取报告文件内容(供 UI 查看报告)
type ChatViewFileRequest struct {
	Path   string `json:"path"`   // 报告的文件路径(绝对路径, 来自 plan.result.reportPath)
	Offset int64  `json:"offset"` // 起始字节偏移, 默认 0
	Limit  int    `json:"limit"`  // 期望分片字节数, <=0 用服务端默认(64KB), 超过上限按上限
}

// ReportFileChunkView 文件的一个分片(供 UI 查看报告)
type ReportFileChunkView struct {
	Name    string `json:"name"`             // 文件名
	Path    string `json:"path"`             // 绝对路径
	Offset  int64  `json:"offset"`           // 本分片起始字节偏移
	Next    int64  `json:"next"`             // 下一分片起始字节偏移(>= Size 表示已到文件尾)
	Size    int64  `json:"size"`             // 文件总字节数
	Content string `json:"content"`          // 本分片正文(尾部对齐到 UTF-8 字符边界)
	Cached  bool   `json:"cached,omitempty"` // 是否命中分片缓存
}
