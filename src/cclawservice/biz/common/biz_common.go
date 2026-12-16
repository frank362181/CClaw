package common

import "context"

const (
	BizBlankString  = ""
	TruncatedMarker = "…"
)

const (
	ArtifactKindText = "text"
	ArtifactKindFile = "file"
	ArtifactKindDir  = "dir"
	ArtifactKindJson = "json"

	ArtifactContentField = "__content__"
)

const (
	// DegradedSectionMarker 段降级占位符的固定标志
	// 写入方和检查方都使用该常量
	DegradedSectionMarker = "⚠️ 本节生成失败"
)

// Artifact 产物引用(name -> 可解析的定位)
type Artifact struct {
	Name         string            // 产物名
	ArtifactKind string            // file | dir | json | text
	AbsolutePath string            // 绝对路径
	Context      string            // 文本正文(text有效,如 merge产物)
	Digest       string            // 内容指纹
	Fields       map[string]string // 常用字段预取(path|file|pages|files_need_ocr...)
}

type CheckTaskRequest struct {
	TurnID    string
	SessionID string
	NegID     string

	TaskID    string
	Checks    []string // SKILL.md 里声明的检查名
	Materials map[string]Artifact
	Spec      map[string]string // 协商确定的 spec(对账用)
}

// CheckTaskResponse 一条检验的结论
type CheckTaskResponse struct {
	Code   string
	Detail string
	Fail   bool // true=阻断(Gap.SeverityFail);false=仅展示
	Passed bool // true=检查通过
}

type ISOPChecker interface {
	RunCheck(ctx context.Context, req CheckTaskRequest) []CheckTaskResponse
}

// SopPolicyBundle 技能在plan mode模式下技能扩展所需的扩展点
type SopPolicyBundle struct {
	Content     ISopContentPolicy
	PlanDisplay IPlanDisplayPolicy
	Checker     ISOPChecker
	Result      ISopResultPolicy // 结果摘要的业务表述(Optional)
}

type NopChecker struct{}

var _ ISOPChecker = (*NopChecker)(nil)

func (NopChecker) RunCheck(context.Context, CheckTaskRequest) []CheckTaskResponse {
	return []CheckTaskResponse{{Code: "checker_missing", Detail: "技能未注册校验器(ISOPChecker),本步骤无法机检", Fail: true}}
}
