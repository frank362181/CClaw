/**
* 报告产出目录布局测试
*
* 约定:
*   - 原始材料: <workspace>/10罗勇兴 (project_dir, 只读)
*   - 报告产物: <workspace>/reports/<档案号>/ (report_dir, 与材料目录同级)
* 报告不能落在材料目录内,否则下一轮 ingest 会把报告当材料读回来。
**/

package npa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	hCommon "my.favorite/cclawservice/harness/common"
)

// TestReportDirLayout 报告目录 = <workspace>/reports/<档案号>,与材料目录同级
func TestReportDirLayout(t *testing.T) {
	workspace := t.TempDir()

	if got, want := reportRoot(workspace), filepath.Join(workspace, ReportDirName); got != want {
		t.Fatalf("ReportRoot want %s got %s", want, got)
	}

	got := reportDir(workspace, "NPA-20261214-AB12CD")
	want := filepath.Join(workspace, "reports", "NPA-20261214-AB12CD")
	if got != want {
		t.Fatalf("ReportDir want %s got %s", want, got)
	}

	if reportDir(workspace, "") != "" {
		t.Fatal("档案号为空时无法确定报告目录,应返回空串")
	}
	if reportDir("", "NPA-20261214-AB12CD") != "" {
		t.Fatal("workspace 为空时应返回空串")
	}
}

// TestEnsureIDDoesNotCreateReportDir 协商阶段只分配档案号与 report_dir,不建目录;
// 目录必须等用户确认执行(PrepareOutput)后才建在 workspace/reports 下
func TestEnsureIDDoesNotCreateReportDir(t *testing.T) {
	workspace := t.TempDir()
	caseDir := filepath.Join(workspace, "10罗勇兴")
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	spec := NewNPANegotiationSpec(hCommon.SkillFrontMatter{}, caseDir, workspace, workspace)
	got, ok := spec.EnsureID(NReportSpec{ProjectDir: caseDir}, nil).(NReportSpec)
	if !ok {
		t.Fatal("EnsureID 应返回 ReportSpec")
	}

	if got.ArchiveNo == "" {
		t.Fatal("档案号未生成")
	}

	wantDir := filepath.Join(workspace, "reports", got.ArchiveNo)
	if got.ReportDir != wantDir {
		t.Fatalf("report_dir want %s got %s", wantDir, got.ReportDir)
	}

	// 协商阶段(用户还没确认执行)不应创建 reports 根目录
	if _, err := os.Stat(reportRoot(workspace)); !os.IsNotExist(err) {
		t.Fatalf("协商阶段不应创建 reports 根目录: err=%v", err)
	}

	// 用户点"执行":此时才创建报告产出目录
	if err := spec.PrepareOutput(got); err != nil {
		t.Fatalf("PrepareOutput failed: %v", err)
	}

	info, err := os.Stat(wantDir)
	if err != nil || !info.IsDir() {
		t.Fatalf("确认执行后产出目录未创建: %s (err=%v)", wantDir, err)
	}

	// 幂等:续跑/重复确认再调一次不报错
	if err := spec.PrepareOutput(got); err != nil {
		t.Fatalf("PrepareOutput 应幂等: %v", err)
	}

	// 材料目录必须保持干净:档案目录不能建在它里面
	if entries, _ := os.ReadDir(caseDir); len(entries) != 0 {
		t.Fatalf("材料目录被写入内容: %v", entries)
	}
}

// TestEnsureIDKeepsReportDirOnResume 续跑时档案号来自持久化字段,产出目录必须一致
func TestEnsureIDKeepsReportDirOnResume(t *testing.T) {
	workspace := t.TempDir()
	caseDir := filepath.Join(workspace, "10罗勇兴")
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	const archiveNo = "NPA-20261214-AB12CD"
	spec := NewNPANegotiationSpec(hCommon.SkillFrontMatter{}, caseDir, workspace, workspace)
	got, ok := spec.EnsureID(NReportSpec{ProjectDir: caseDir}, map[string]string{SpecFieldArchiveNo: archiveNo}).(NReportSpec)
	if !ok {
		t.Fatal("EnsureID 应返回 ReportSpec")
	}

	if got.ArchiveNo != archiveNo {
		t.Fatalf("档案号应沿用持久化值, got %s", got.ArchiveNo)
	}
	if want := filepath.Join(workspace, "reports", archiveNo); got.ReportDir != want {
		t.Fatalf("resume 后 report_dir want %s got %s", want, got.ReportDir)
	}
}

// TestValidateReportDirRejectsInsideMaterials 报告目录落在材料目录内必须报错
func TestValidateReportDirRejectsInsideMaterials(t *testing.T) {
	projectDir := filepath.Join(t.TempDir(), "workspace", "10罗勇兴")

	bad := filepath.Join(projectDir, "reports")
	issues := validateReportDir(bad, projectDir)
	if len(issues) != 1 || issues[0].Field != SpecFieldReportDir {
		t.Fatalf("材料目录内应报 1 条 %s 问题, got %+v", SpecFieldReportDir, issues)
	}
	if !strings.Contains(issues[0].Detail, "不能落在材料目录内") {
		t.Fatalf("错误文案不对: %s", issues[0].Detail)
	}

	good := filepath.Join(filepath.Dir(projectDir), "reports", "NPA-20261214-AB12CD")
	if issues := validateReportDir(good, projectDir); len(issues) != 0 {
		t.Fatalf("同级 reports 下不应报错, got %+v", issues)
	}

	// 系统字段:协商阶段还没有 report_dir,不应报错
	if issues := validateReportDir("", projectDir); len(issues) != 0 {
		t.Fatalf("report_dir 为空不应报错, got %+v", issues)
	}
}

// TestGenerateDocumentNoDoesNotCreateDir 编号分配不落盘;目录创建交给确认执行后的 ensureReportDir
func TestGenerateDocumentNoDoesNotCreateDir(t *testing.T) {
	outputRoot := filepath.Join(t.TempDir(), "reports") // 故意不预先创建

	archiveNo := generateDocumentNo(outputRoot, "NPA")
	if !strings.HasPrefix(archiveNo, "NPA-") {
		t.Fatalf("档案号格式错误: %q", archiveNo)
	}

	// 生成编号只做重名检查,不创建任何目录
	if _, err := os.Stat(outputRoot); !os.IsNotExist(err) {
		t.Fatalf("生成编号时不应创建 reports 根目录: err=%v", err)
	}

	// outputRoot 为空时只生成编号,不建目录(保留给无工作区上下文的调用)
	if got := generateDocumentNo("", "NPA"); !strings.HasPrefix(got, "NPA-") {
		t.Fatalf("空 outputRoot 应只返回编号, got %q", got)
	}

	// ensureReportDir 才真正落盘(含父目录 reports/)
	target := filepath.Join(outputRoot, archiveNo)
	if err := ensureReportDir(target); err != nil {
		t.Fatalf("ensureReportDir failed: %v", err)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("ensureReportDir 未创建目录: %v", err)
	}

	// 空目录名不报错
	if err := ensureReportDir(""); err != nil {
		t.Fatalf("空目录名应直接返回: %v", err)
	}
}
