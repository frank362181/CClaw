package npa

import (
	"fmt"
	"regexp"
)

// 单字段保留的上限长度:超长字段进registry没有意义,还会撑爆日志
const (
	ModuleName     = "NPA" // 模块名称
	maxFieldLength = 512
)

const (
	SpecFieldProjectDir = "project_dir" // 材料目录(原始材料,只读输入)
	SpecFieldReportDir  = "report_dir"  // 报告产出目录(系统生成:<workspace>/reports/<archive_no>)
	SpecFieldArchiveNo  = "archive_no"  // 档案号
	SpecFieldReportKind = "report_kind" // 报告类型
	SpecFieldOCR        = "ocr"         // OCR模式

	// ReportDirName 报告产出根目录名:位于 workspace 根下,与案件材料目录同级。
	// 必须与 skills/npa-report/scripts/*.py 里的 GENERATED_REPORT_DIR 保持一致
	ReportDirName = "reports"

	SpecDateLayout = "2006-01-02" // 日期格式

	DefaultReportKind = "不良资产尽职调查报告" //默认报告类型
	DefaultOCRMode    = "auto"       // OCR 默认模式

	MaterialsScanDepth = 2  // 材料扫描的深度
	MaterialScanLimit  = 32 // 材料扫描上限

	IntentionGuard = " - 材料位置的两种写法：①材料目录绝对路径；②债务人姓名(如 罗勇兴、10罗勇兴)。\n" +
		" - 只给姓名时：用 glob 查材料，参数 path=<材料根目录>、pattern=\"*<姓名>*/**\"；\n" +
		"   命中一个目录就用它的绝对路径填 project_dir；命中多个就 need_more_info 让用户选；\n" +
		"   一个都没有就追问准确姓名或要绝对路径。\n"
)

const (
	HeadingTitleBasic      = "basic_info"
	HeadingTitleContracts  = "contracts"
	HeadingTitleCollateral = "collateral"
	HeadingTitleLitigation = "litigation"
	HeadingTitleValuation  = "valuation"
	HeadingTitleRisk       = "risk"
	HeadingTitleConclusion = "conclusion"
)

var (
	// SectionHeading 报告章节
	sectionHeading = map[string]string{
		HeadingTitleBasic:      "一、基本信息",
		HeadingTitleContracts:  "二、合同信息",
		HeadingTitleCollateral: "三、抵质押物",
		HeadingTitleLitigation: "四、诉讼与执行",
		HeadingTitleValuation:  "五、估值与回收",
		HeadingTitleRisk:       "六、风险提示",
		HeadingTitleConclusion: "七、结论与建议",
	}

	// 每个章节的输出预算
	sectionOutputTBudgetTokens = map[string]int{
		HeadingTitleBasic:      24576,
		HeadingTitleContracts:  20480,
		HeadingTitleCollateral: 16384,
		HeadingTitleLitigation: 24576,
		HeadingTitleValuation:  16384,
		HeadingTitleRisk:       16384,
		HeadingTitleConclusion: 12288,
	}
)

// ToolArtifact 抽取出的产物不应包含SOP,避免cycle import
type ToolArtifact struct {
	Name   string
	TAKind string
	Ref    string
	Fields map[string]string
}

// 工具 -> 产物映射
type artifactSpec struct {
	Name    string
	TAKind  string
	RefKeys []string //依次尝试,取第一个非空
}

var (
	archiveNoPattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9\-_]{2,31}$`)

	// citationPattern 真正的引用标记：[来源:…] / （来源:…）
	citationPattern = regexp.MustCompile(`\[来源[:：][^\]]{2,90}\]|（来源[:：][^）]{2,80}）`)
	// citePagePattern 引用里是否带页码：p3 / p3-4 / p3、p5
	citePagePattern = regexp.MustCompile(`p\s*\d`)
)

// DefaultOCRModes OCR的默认模式
var DefaultOCRModes = []string{"auto", "on", "off"}

// SpecIssue 规约的一条校验问题
type SpecIssue struct {
	Field  string `json:"field"`
	Detail string `json:"detail"`
}

func (s SpecIssue) String() string {
	return fmt.Sprintf("%s:%s", s.Field, s.Detail)
}
