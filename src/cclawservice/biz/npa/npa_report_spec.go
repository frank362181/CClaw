/**
* 不良资产最终报告所需的参数,并对其进行校验
**/

package npa

import (
	"fmt"
	"path/filepath"
	"strings"

	myCommon "my.favorite/cclawservice/biz/common"
	pCommon "my.favorite/platformutility/common"
)

// ReportSpec 需求规约
type ReportSpec struct {
	ProjectDir string // 材料目录(原始材料,只读输入)
	ReportDir  string // 报告产出目录(系统生成:<workspace>/reports/<档案号>),与材料目录分开
	ArchiveNo  string // 需求档案号
	ReportKind string
	Today      string
	OCR        string
}

// ReportRoot 报告产出的根目录:<workspace>/reports
func ReportRoot(workspaceRoot string) string {
	root := strings.TrimSpace(workspaceRoot)
	if root == pCommon.BlankString {
		return pCommon.BlankString
	}

	return filepath.Join(root, ReportDirName)
}

// ReportDir 单个案件的报告产出目录:<workspace>/reports/<档案号>
func ReportDir(workspaceRoot, archiveNo string) string {
	root := ReportRoot(workspaceRoot)
	no := strings.TrimSpace(archiveNo)
	if root == pCommon.BlankString || no == pCommon.BlankString {
		return pCommon.BlankString
	}

	return filepath.Join(root, no)
}

func (r ReportSpec) NormalizePaths(workRoot string) ReportSpec {
	raw := strings.TrimSpace(r.ProjectDir)
	if raw == "" {
		return r
	}

	resolved, err := pCommon.ResolvePath(raw, workRoot)
	if err != nil || strings.TrimSpace(resolved) == "" {
		return r
	}

	r.ProjectDir = resolved
	return r
}

// Fields 供模版渲染使用(键名即 ${spec.<key>}
func (r ReportSpec) Fields() map[string]string {
	return map[string]string{
		"project_dir": r.ProjectDir,
		"report_dir":  r.ReportDir,
		"archive_no":  r.ArchiveNo,
		"report_kind": r.ReportKind,
		"today":       r.Today,
		"ocr":         r.OCR,
	}
}

func (r ReportSpec) WithField(key, value string) myCommon.ISpec {
	fields := r.Fields()
	if key == "" {
		return r
	}

	switch key {
	case "project_dir":
		r.ProjectDir = value
	case "report_dir":
		r.ReportDir = value
	case "archive_no":
		r.ArchiveNo = value
	case "report_kind":
		r.ReportKind = value
	case "ocr":
		r.OCR = value
	default:
		_ = fields
	}

	return r
}

func (r ReportSpec) Brief() string {
	archiveNo := strings.TrimSpace(r.ArchiveNo)
	if archiveNo == "" {
		archiveNo = "(空)"
	}

	return fmt.Sprintf("目录=%s,报告目录=%s,档案号=%s,类型=%s,OCR=%s",
		r.ProjectDir, r.ReportDir, archiveNo, r.ReportKind, r.OCR)
}

var _ myCommon.ISpec = ReportSpec{}
