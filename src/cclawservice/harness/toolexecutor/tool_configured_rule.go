/**
* 定义工具执行的 **声明式** 安全策略
* 零值 {} = 不限制
**/

package toolexecutor

import (
	"path/filepath"
	"strings"

	"my.favorite/cclawservice/harness/security"
	pCommon "my.favorite/platformutility/common"
)

// ToolConfigRules 工具执行的声明式的安全策略
type ToolConfigRules struct {
	PolicyEnabled            bool     // false:表示无安全策略,全部放行
	AllowShell               bool     // false:决绝bash类无路径信息的命令执行工具
	SandboxEnabled           bool     //是否开启沙箱环境
	SandboxNetwork           bool     // 沙箱内是否允许访问网络,default=true
	AutoAllowBashIfSandboxed bool     // 如果开启了sandbox,只读工具是否自动放行
	ReadRoots                []string // 读类工具允许读取的根(空 = 不限制,沿用read.py现有的定义)
	WriteRoots               []string // 写类工具允许的落地的根(空 = ToolEnv.WorkRoot)
	DenyRoots                []string // 绝对禁止的路径前缀 / 文件名 / 后缀(任意工具都生效)
}

// ToolConfiguredRuleZero 空规则,0 值
var ToolConfiguredRuleZero = ToolConfigRules{}

// CheckReadPath 单路径只读准入:解析相对路径 -> deny 规则 -> ReadRoots 白名单
// 返回解析后的结对路径;
func (c ToolConfigRules) CheckReadPath(rawPath, workRoot string) (string, error) {
	resolved, err := pCommon.ResolvePath(rawPath, workRoot)
	if err != nil {
		permission := security.DenyRule(security.DenialRuleInvalidPath, "invalid path,error:%s", err.Error())
		permission.TargetPath = rawPath
		permission.Advice = security.InvalidPathAdvice(rawPath, workRoot)
		return pCommon.BlankString, permission.Error(SystemToolRead.String())
	}

	if hit, pattern := matchDenyRoot([]string{resolved}, c.DenyRoots); hit {
		permission := security.DenyRule(security.DenialRuleDenyPath, "denied by configured rules(rules=%s),reason=%s", pattern, pattern)
		permission.TargetPath = resolved
		permission.Sensitive = true
		permission.Advice = security.DenyPathAdvice(resolved, pattern)
		return pCommon.BlankString, permission.Error(SystemToolRead.String())
	}

	if len(c.ReadRoots) == 0 {
		return resolved, nil
	}

	roots := c.readRoots()
	if len(roots) == 0 {
		permission := security.DenyRule(security.DenialRuleReadOutsideRoot, "read roots invalid(must be absolute):%s", strings.Join(c.ReadRoots, ","))
		permission.TargetPath = resolved
		permission.Advice = security.InvalidRootsAdvice(c.readRoots())
		return pCommon.BlankString, permission.Error(SystemToolRead.String())
	}

	if !allToolWithinRoots([]string{resolved}, roots) {
		permission := security.DenyRule(security.DenialRuleReadOutsideRoot, "path outside roots:%s(allowed %s)", resolved, strings.Join(roots, ","))
		permission.TargetPath = resolved
		permission.Advice = security.ReadOutsideRootAdvice(resolved, roots)
		return pCommon.BlankString, permission.Error(SystemToolRead.String())
	}

	return resolved, nil
}

// AdmitRule 每次工具调用都要检查,纯函数调用,无副作用,幂等
func (c ToolConfigRules) AdmitRule(env ToolEnv, invocation ToolInvocation) security.Permission {
	if !c.PolicyEnabled {
		return security.AllowAll
	}

	// 1. unknown-tool
	spec, err := env.Spec(invocation.Name())
	if err != nil {
		permission := security.DenyRule(security.DenialRuleUnknownTool, "%s", err.Error())
		permission.Advice = security.GenerateDenialAdvice(security.DenialRuleUnknownTool, err.Error())
		return permission
	}

	// 2. invalid args
	input, err := spec.ValidateStringArgs(invocation.Args())
	if err != nil {
		permission := security.DenyCause(security.DenialRuleInvalidArgs, err)
		permission.Advice = security.GenerateDenialAdvice(security.DenialRuleInvalidArgs, err.Error())
		return permission
	}

	// 3~5. 工具对应的脚本路径是否生效
	if denied := c.admitPath(env, spec, input); !denied.Allow {
		return denied
	}

	// 6.shell 规则
	return c.admitShell(spec)
}

func (c ToolConfigRules) admitPath(env ToolEnv, spec ToolSpec, input map[string]any) security.Permission {
	rawPaths := extractToolPath(spec, input)
	if len(rawPaths) == 0 {
		return security.AllowAll
	}

	resolved := make([]string, 0, len(rawPaths))
	for _, rawPath := range rawPaths {
		realPath, err := pCommon.ResolvePath(rawPath, env.WorkRoot)
		if err != nil {
			permission := security.DenyRule(security.DenialRuleInvalidPath, "路径无法解析(格式非法或缺少工作区根)")
			permission.TargetPath = rawPath
			permission.Advice = security.InvalidPathAdvice(rawPath, env.WorkRoot)
			return permission
		}
		resolved = append(resolved, realPath)
	}

	// deny-path -- 最高优先级,任何工具、模式都不例外
	if hit, pattern := matchDenyRoot(resolved, c.DenyRoots); hit {
		permission := security.DenyRuleByIndex(security.DenialRuleDenyPath, c.DenyRoots, pattern)
		permission.TargetPath = resolved[0] // 本轮首个被检查的路径
		permission.Sensitive = true
		permission.Advice = security.DenyPathAdvice(resolved[0], pattern)
		return permission
	}

	// 分级包含性
	if spec.ReadOnly {
		// 读类
		if len(c.ReadRoots) > 0 {
			roots := c.readRoots()
			if len(roots) == 0 {
				permission := security.DenyRule(security.DenialRuleReadOutsideRoot, "读根配置非法(必须是绝对路径):%s", strings.Join(c.ReadRoots, ","))
				permission.TargetPath = resolved[0]
				permission.Advice = security.InvalidRootsAdvice(c.ReadRoots)
				return permission
			}

			if !allToolWithinRoots(resolved, roots) {
				permission := security.DenyRule(security.DenialRuleReadOutsideRoot, "读取路径不在允许的根内")
				permission.TargetPath = resolved[0]
				permission.Advice = security.ReadOutsideRootAdvice(resolved[0], roots)
				return permission
			}
		}

		return security.AllowAll
	}

	// 写类,WorkRoots为空时退化为WorkRoot
	roots := c.writeRoots(env.WorkRoot)
	if len(roots) == 0 {
		permission := security.DenyRule(security.DenialRuleNoWriteRoot, "未配置可写根,且Agent工作区未初始化")
		permission.TargetPath = resolved[0]
		permission.Advice = security.NoWriteRootAdvice(resolved[0], env.WorkRoot)
		return permission
	}

	if !allToolWithinRoots(resolved, roots) {
		permission := security.DenyRuleByIndex(security.DenialRuleWriteOutsideRoot, roots, resolved[0])
		permission.TargetPath = resolved[0]
		permission.Advice = security.WriteOutsideRootAdvice(resolved[0], roots)
		return permission
	}

	return security.AllowAll
}

func (c ToolConfigRules) admitShell(spec ToolSpec) security.Permission {
	// shell-disabled
	if c.AllowShell || !spec.Shelled {
		return security.AllowAll
	}

	// 允许 shell,且强制沙箱:只有真的能隔离才放行;否则将会更加危险
	if c.AutoAllowBashIfSandboxed && c.SandboxEnabled && GetSandboxMgr().Available() {
		return security.AllowAll
	}

	permission := security.DenyRule(security.DenialRuleShellDisabled, "命令执行类工具已经被禁用(allowShell=false)")
	permission.Advice = security.ShellDisabledAdvice()
	return permission
}

// =============================== private functions & methods for module & class =====================

// 返回写类工具允许的根:agent 工作去 应该包含在内,配置只能追加

func (c ToolConfigRules) writeRoots(workRoot string) []string {
	roots := make([]string, 0, len(c.WriteRoots)+1)
	if root := strings.TrimSpace(workRoot); root != pCommon.BlankString {
		roots = append(roots, root)
	}

	for _, root := range c.WriteRoots {
		root = strings.TrimSpace(root)
		if root == pCommon.BlankString || !filepath.IsAbs(root) {
			continue // 相对路径歧义太大
		}

		roots = append(roots, root)
	}

	return pCommon.NormalizeStrings(roots)
}

func (c ToolConfigRules) readRoots() []string {
	roots := make([]string, 0, len(c.ReadRoots))
	for _, root := range c.ReadRoots {
		root = strings.TrimSpace(root)
		if root == pCommon.BlankString || !filepath.IsAbs(root) {
			continue
		}

		roots = append(roots, root)
	}

	return roots
}
