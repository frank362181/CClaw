/**
* 工具拒绝建议(tool_denial_advice.go)单元测试
*
* 验证"拒绝 -> 下一步怎么做"这条链路真的能把可执行信息送到模型手里:
*   1. 建议能被序列化回填(ForModel),且包含规则/允许的根/下一步/禁止重试策略;
*   2. 根外读取能在允许的根内找到同名文件,并直接给出可读的绝对路径;
*   3. Permission.Error() 生成的错误必须带上建议(否则 GetDenialAdviceFromError 取不到,
*      回填会退回"请改用被允许的方式"这种模型无从下手的通用文案);
*   4. 回填文本里的规则标记能被 parseDenialRule 解析,供 loop guard 做同类拒绝熔断。
**/

package security

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pCommon "my.favorite/platformutility/common"
)

// TestDenialAdviceForModel 空建议返回空串;非空建议序列化为 JSON,且 retryPolicy 缺省补齐
func TestDenialAdviceForModel(t *testing.T) {
	if got := GenerateEmptyDenialAdvice().ForModel(); got != pCommon.BlankString {
		t.Fatalf("空建议应回填空串, got %q", got)
	}

	advice := DenialAdvice{Rule: DenialRuleReadOutsideRoot, Hint: "h", Next: "n"}
	encoded := advice.ForModel()
	for _, want := range []string{`"rule"`, `"hint"`, `"next"`, `"retryPolicy"`, DenialRetryNever} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("ForModel() 缺少 %s: %s", want, encoded)
		}
	}
}

// TestReadOutsideRootAdviceSuggestsExistingFile 根内有同名文件时,建议里要给出可直接读取的绝对路径
func TestReadOutsideRootAdviceSuggestsExistingFile(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "10罗勇兴")
	if err := os.MkdirAll(caseDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	want := filepath.Join(caseDir, "报告.md")
	if err := os.WriteFile(want, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	advice := ReadOutsideRootAdvice("/outside/bin/default/报告.md", []string{root})

	if advice.Rule != DenialRuleReadOutsideRoot {
		t.Fatalf("rule want %s got %s", DenialRuleReadOutsideRoot, advice.Rule)
	}
	if advice.SuggestPath != want {
		t.Fatalf("suggestPath want %s got %s", want, advice.SuggestPath)
	}
	if len(advice.AllowedRoots) != 1 || advice.AllowedRoots[0] != root {
		t.Fatalf("allowedRoots got %v want [%s]", advice.AllowedRoots, root)
	}
	if advice.RetryPolicy != DenialRetryNever {
		t.Fatalf("retryPolicy want %s got %s", DenialRetryNever, advice.RetryPolicy)
	}
	if !strings.Contains(advice.Next, "suggest_path") || strings.Contains(advice.Next, "allowed_roots") {
		t.Fatalf("命中替代路径时 next 应只指向 suggest_path, got %q", advice.Next)
	}

	// 回填给模型的 JSON 必须带出这条可读路径
	if encoded := advice.ForModel(); !strings.Contains(encoded, "suggestPath") || !strings.Contains(encoded, want) {
		t.Fatalf("ForModel() 未带出 suggestPath: %s", encoded)
	}
}

// TestReadOutsideRootAdviceWithoutSibling 根内没有同名文件时不编造路径,只给允许的根与下一步
func TestReadOutsideRootAdviceWithoutSibling(t *testing.T) {
	root := t.TempDir()

	advice := ReadOutsideRootAdvice("/outside/bin/default/不存在.md", []string{root})

	if advice.SuggestPath != pCommon.BlankString {
		t.Fatalf("根内无同名文件时不应给 suggestPath, got %q", advice.SuggestPath)
	}
	if !strings.Contains(advice.Next, "allowed_roots") {
		t.Fatalf("next 应指向 allowed_roots, got %q", advice.Next)
	}
}

// TestReadOutsideRootAdviceTruncatesRoots 允许的根去重后只回填前 maxAdviceRoots 个,但保留总数
func TestReadOutsideRootAdviceTruncatesRoots(t *testing.T) {
	roots := make([]string, 0, 8)
	for i := 0; i < 6; i++ {
		roots = append(roots, filepath.Join(t.TempDir(), "root"))
	}
	roots = append(roots, roots[0]) // 重复项必须被去重

	advice := ReadOutsideRootAdvice("/outside/a.md", roots)

	if len(advice.AllowedRoots) != maxAdviceRoots {
		t.Fatalf("allowedRoots 应截断到 %d 个, got %d", maxAdviceRoots, len(advice.AllowedRoots))
	}
	if advice.RootsTotal != 6 {
		t.Fatalf("rootsTotal want 6 got %d", advice.RootsTotal)
	}
}

// TestDenyPathAdviceForbidsVariants 敏感路径不能给出任何"换个写法再试"的暗示
func TestDenyPathAdviceForbidsVariants(t *testing.T) {
	advice := DenyPathAdvice("/root/.ssh/id_rsa", ".ssh")

	if !strings.Contains(advice.Next, "不要尝试任何变体") {
		t.Fatalf("deny-path 的建议必须明确禁止变体重试, got %q", advice.Next)
	}
	if advice.SuggestPath != pCommon.BlankString {
		t.Fatalf("deny-path 不应给替代路径, got %q", advice.SuggestPath)
	}
	if advice.Rule != DenialRuleDenyPath {
		t.Fatalf("rule want %s got %s", DenialRuleDenyPath, advice.Rule)
	}
}

// TestPermissionErrorCarriesAdvice 拒绝错误必须带出建议;未显式给建议时也要用规则兜底生成
func TestPermissionErrorCarriesAdvice(t *testing.T) {
	t.Run("显式建议", func(t *testing.T) {
		permission := DenyRule(DenialRuleReadOutsideRoot, "读取路径不在允许的根内")
		permission.Advice = ReadOutsideRootAdvice("/outside/a.md", []string{"/allowed"})

		got, ok := GetDenialAdviceFromError(permission.Error("read"))
		if !ok {
			t.Fatal("Permission.Error() 必须把 Advice 带进 DeniedError,否则回填只剩通用文案")
		}
		if got.Rule != DenialRuleReadOutsideRoot || got.Next == pCommon.BlankString {
			t.Fatalf("advice 不完整: %+v", got)
		}
	})

	t.Run("兜底生成", func(t *testing.T) {
		permission := DenyRule(DenialRuleShellDisabled, "命令执行类工具已经被禁用")

		got, ok := GetDenialAdviceFromError(permission.Error("bash"))
		if !ok {
			t.Fatal("未显式给建议时必须兜底生成,不能返回无建议的拒绝")
		}
		if got.Rule != DenialRuleShellDisabled || got.RetryPolicy != DenialRetryNever {
			t.Fatalf("兜底建议不符合预期: %+v", got)
		}
	})
}

// TestGetDenialAdviceFromErrorIgnoresNonDenial 非拒绝类错误 / 无建议的拒绝 不应被当成建议
func TestGetDenialAdviceFromErrorIgnoresNonDenial(t *testing.T) {
	cases := map[string]error{
		"nil":              nil,
		"普通错误":             errors.New("boom"),
		"无建议的 DeniedError": &DeniedError{Tool: "read", Rule: DenialRuleReadOutsideRoot},
	}
	for name, err := range cases {
		if _, ok := GetDenialAdviceFromError(err); ok {
			t.Fatalf("%s: 不应取出建议", name)
		}
	}
}

// TestParseDenialRule 兼容标注格式与旧报错格式;成功输出里出现同名字样不算拒绝
func TestParseDenialRule(t *testing.T) {
	cases := []struct {
		name     string
		resultOK bool
		result   string
		want     string
	}{
		{
			name:   "denial 标注",
			result: `{"error":"x"}` + "\n\n[denial rule=read_outside_root]{}",
			want:   DenialRuleReadOutsideRoot,
		},
		{
			name:   "旧报错格式",
			result: `{"error":"tool read denied by configured rules(rule=deny_path),reason=x"}`,
			want:   DenialRuleDenyPath,
		},
		{
			name:     "成功输出不算拒绝",
			resultOK: true,
			result:   `[denial rule=deny_path]{}`,
			want:     pCommon.BlankString,
		},
		{
			name:   "空输出",
			result: pCommon.BlankString,
			want:   pCommon.BlankString,
		},
		{
			name:   "无规则信息",
			result: `{"error":"file not found"}`,
			want:   pCommon.BlankString,
		},
	}
	for _, tc := range cases {
		if got := parseDenialRule(tc.resultOK, tc.result); got != tc.want {
			t.Fatalf("%s: want %q got %q", tc.name, tc.want, got)
		}
	}
}

// TestDenialAdviceRuleIds 各拒绝类型都必须给出规则名 + 非空 next(只有规则名,模型仍不知道怎么做)
func TestDenialAdviceRuleIds(t *testing.T) {
	cases := map[string]DenialAdvice{
		"invalidPath":      InvalidPathAdvice("/a", "/work"),
		"invalidRoots":     InvalidRootsAdvice([]string{"relative/root"}),
		"writeOutsideRoot": WriteOutsideRootAdvice("/a", []string{"/b"}),
		"noWriteRoot":      NoWriteRootAdvice("/a", "/work"),
		"shellDisabled":    ShellDisabledAdvice(),
		"fallback":         GenerateDenialAdvice(DenialRuleUnknownTool, "unknown tool bash2"),
	}
	for name, advice := range cases {
		if advice.Empty() {
			t.Fatalf("%s: rule 不能为空", name)
		}
		if strings.TrimSpace(advice.Next) == pCommon.BlankString {
			t.Fatalf("%s: next 不能为空", name)
		}
		if advice.RetryPolicy != DenialRetryNever {
			t.Fatalf("%s: retryPolicy want %s got %s", name, DenialRetryNever, advice.RetryPolicy)
		}
	}
}
