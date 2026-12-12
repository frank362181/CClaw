/**
* 计划产物的"落盘"能力
*
* 设计:
* - 将计划的产物先落盘,工具按照路径找到该文件
*	实现计划结果作为参数体积过大与参数大小限制之间的耦合
**/

package plan_mode

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"

	chatCommon "my.favorite/cclawservice/runtime/common"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/logging"
)

const (
	planArtifactDir = "temp/artifacts"

	planArtifactFileMode = 0o644 // 文件权限
	planArtifactDirMode  = 0o755 // 目录权限

	planArtifactNameLength = 80 // artifact file length
)

// 返回本轮artifact所在的目录
func getPlanArtifactDir(turnID string) string {
	planArtifactRoot := filepath.Join(pCommon.GetExecutableDir(), planArtifactDir)

	if planArtifactRoot == pCommon.BlankString {
		planArtifactRoot = filepath.Join(os.TempDir(), planArtifactDir)
	}

	return filepath.Join(planArtifactRoot, safeArtifactFileName(turnID))
}

// 将产物名/轮次 转变成 安全的文件名片段
func safeArtifactFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == pCommon.BlankString {
		return "artifact"
	}

	var sb strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.':
			sb.WriteRune(r)
		default:
			sb.WriteRune('_')
		}
	}

	out := strings.Trim(sb.String(), "_")
	if out == pCommon.BlankString {
		out = "artifact"
	}

	if runes := []rune(out); len(runes) > planArtifactNameLength {
		out = string(runes[:planArtifactNameLength])
	}

	return out
}

// 将文本产物写入到本轮目录,返回绝对路径
func writeTextArtifact(turnID, name, content string) (string, error) {
	dir := getPlanArtifactDir(turnID)
	// 必须用 MkdirAll：<exe>/temp/artifacts 首次运行时并不存在，
	if err := os.MkdirAll(dir, planArtifactDirMode); err != nil {
		return pCommon.BlankString, err
	}

	path := filepath.Join(dir, safeArtifactFileName(name)+".md")
	if err := os.WriteFile(path, []byte(content), planArtifactFileMode); err != nil {
		return pCommon.BlankString, err
	}

	return path, nil
}

// 确保所有有正文但文件不可读的文本产物重新落盘
// 触发场景:
// - 断点续跑:产物从数据库恢复时AbsolutePath可能为空 / 指向已被清理的临时文件
// - 降级产物:runLLMTask的占位内容只写 context,没有文件
// 返回 产物名 -> 路径
func materializeTextArtifacts(turnID string, repo *chatCommon.ArtifactMgr) map[string]string {
	if repo == nil {
		return nil
	}

	written := make(map[string]string, 4)
	for _, name := range repo.Names() {
		artifact, ok := repo.Get(name)
		if !ok {
			continue
		}

		if strings.TrimSpace(artifact.Context) == pCommon.BlankString {
			continue
		}

		// 已经有可读文件,无需处理
		if path := strings.TrimSpace(artifact.AbsolutePath); path != pCommon.BlankString {
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				continue
			}
		}

		path, err := writeTextArtifact(turnID, name, artifact.Context)
		if err != nil {
			logging.LogWarnF("plan artifact materialize failed:turn=%s name=%s,error=%s", turnID, name, err.Error())
			continue
		}

		artifact.AbsolutePath = path
		if artifact.Fields == nil {
			artifact.Fields = make(map[string]string, 2)
		}
		artifact.Fields["path"] = path

		repo.Put(artifact) // 重新回填
		written[name] = path
	}

	return written
}

// 清理本轮临时目录(计划终态后调用)
func cleanupTextArtifacts(turnID string) {
	dir := getPlanArtifactDir(turnID)
	if strings.TrimSpace(dir) == pCommon.BlankString {
		return
	}

	if err := os.RemoveAll(dir); err != nil {
		logging.LogWarnF("plan artifact cleanup failed: turn=%s dir=%s error=%s",
			turnID, dir, err.Error())
	}
}
