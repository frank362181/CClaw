/**
* 报告类的通用函数
**/

package common

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode"
)

func IsWindows() bool {
	osType := getOSType()
	return strings.ToLower(osType) == "windows"
}

func JoinString(prefix, value string, catStr string) string {
	if prefix == "" {
		return value
	}

	return prefix + catStr + value
}

func Value2String(v any) string {
	value, ok := value2String(v)
	if ok {
		return value
	}

	return BizBlankString
}

// NormalizeStrings 对成员进行归一化处理:去空白、丢弃空串、去重、保持首次出现顺序。
func NormalizeStrings(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(lines))
	out := make([]string, 0, len(lines))

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == BizBlankString {
			continue
		}

		if _, ok := seen[line]; ok {
			continue
		}

		seen[line] = struct{}{}
		out = append(out, line)
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// NormalizeHeadingText 归一化标题文本：只保留字母/数字/汉字并转小写
//
//	"一、基本信息"        -> "一基本信息"
//	"## basic_info"     -> "basicinfo"
//	"三、担保情况（Collateral）" -> "三担保情况collateral"
func NormalizeHeadingText(text string) string {
	var sb strings.Builder
	for _, r := range text {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			sb.WriteRune(unicode.ToLower(r))
		}
	}

	return sb.String()
}

// TruncateRunes 按 rune 安全截断,避免截断多字节字符;fast-path 直接按字节比较,加上Marker
func TruncateRunes(s string, max int, marker string) string {
	if max <= 0 || len(s) <= max {
		return s
	}

	runes := []rune(s)
	if len(runes) <= max {
		return s
	}

	// 无 marker 时是"纯截断",应保留 max 个 rune
	if marker == BizBlankString {
		return string(runes[:max])
	}

	return string(runes[:max-1]) + marker
}

// TrimFloat 去掉多余小数(2000 不要变成 2000.0000
func TrimFloat(value float64) string {
	text := fmt.Sprintf("%.4f", value)
	text = strings.TrimRight(text, "0")
	text = strings.TrimRight(text, ".")

	return text
}

func GetArtifactBody(artifact Artifact) string {
	if body := strings.TrimSpace(artifact.Context); body != BizBlankString {
		return body
	}

	path := strings.TrimSpace(artifact.AbsolutePath)
	if path == BizBlankString {
		return BizBlankString
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return BizBlankString
	}

	if len(data) > nopDigestMaxRunes {
		data = data[:nopDigestMaxRunes]
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return FlattenJSONEx(data)
	}

	return string(data)
}

func FlattenJSONEx(data []byte) string {
	var payload interface{}
	if err := json.Unmarshal(data, &payload); err != nil {
		return string(data)
	}

	var sb strings.Builder
	var walk func(v interface{}, depth int)
	walk = func(v interface{}, depth int) {
		if depth > 8 {
			return
		}

		switch v := v.(type) {
		case map[string]interface{}:
			for key, child := range v {
				switch strings.ToLower(key) {
				case "context", "content", "text":
					if s, ok := child.(string); ok && strings.TrimSpace(s) != BizBlankString {
						sb.WriteString(s)
						sb.WriteString("\n")
						continue
					}
				}
				walk(child, depth+1)
			}
		case []interface{}:
			for _, child := range v {
				walk(child, depth+1)
			}
		}
	}
	walk(payload, 0)
	if sb.Len() == 0 {
		return string(data)
	}

	return sb.String()
}

func FlattenJSON(prefix string, value interface{}, maxLength int, out map[string]string) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, child := range v {
			FlattenJSON(JoinString(prefix, key, "."), child, maxLength, out)
		}
	case []interface{}:
		// 标量数组压成逗号串(如files_need_ocr);对象数组只保留计数
		texts := make([]string, 0, len(v))
		for _, child := range v {
			if text, ok := value2String(child); ok {
				texts = append(texts, text)
			}
		}

		if len(texts) == len(v) {
			out[prefix] = strings.Join(texts, ",")
			out[prefix+".count"] = fmt.Sprintf("%d", len(v))
			return
		}

		out[prefix+".count"] = fmt.Sprintf("%d", len(v))
	case nil:
	// 空值不落字段:任务执行后的检查器就当"没有",不要塞空串
	default:
		if text, ok := value2String(v); ok && len(text) <= maxLength {
			out[prefix] = text
		}
	}
}

func UnmarshalJson(value string, v any) error {
	if v == nil {
		return fmt.Errorf("invalid parameter")
	}

	return json.Unmarshal([]byte(value), &v)
}

// FileURLToPath converts a file ://URL to an O-native path
func FileURLToPath(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "file" {
		trimmed := strings.TrimPrefix(rawURL, "file://")
		return filepath.FromSlash(trimmed)
	}

	p := u.Path
	if IsWindows() && len(p) > 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}

	return filepath.FromSlash(p)
}

var unicodeSpacesRegex = regexp.MustCompile("[\u00A0\u2000-\u200A\u202F\u205F\u3000]")

func NormalizePath(path string, homeDir string, trim bool, expandTilde bool, stripAtPrefix bool, normalizeUnicodeSpace bool) string {
	if len(path) == 0 {
		return ""
	}

	normalizedPath := path
	if trim {
		normalizedPath = strings.TrimSpace(normalizedPath)
	}

	if normalizeUnicodeSpace {
		normalizedPath = unicodeSpacesRegex.ReplaceAllString(normalizedPath, " ")
	}

	if stripAtPrefix && strings.HasPrefix(normalizedPath, "@") {
		normalizedPath = normalizedPath[1:]
	}

	if expandTilde {
		home := homeDir
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				home = ""
			}
		}

		if home != "" {
			if normalizedPath == "~" {
				return home
			}

			if strings.HasPrefix(normalizedPath, "~/") || (IsWindows() && strings.HasPrefix(normalizedPath, "~\\")) {
				return filepath.Join(home, normalizedPath[2:])
			}
		}
	}

	if strings.HasPrefix(normalizedPath, "file://") {
		return FileURLToPath(normalizedPath)
	}

	return normalizedPath
}

// ResolvePath 将两个目录合并,并规范化后返回绝对路径
// - 展开 ~/,~/xxx,去 Unicode 空格、识别 file:\\ --与脚本(如read.py等脚本)侧口径一致
// - 相对路径以baseDir为基准
// - 存在则EvalSymlinks; 不存在则沿父链解析后拼回
func ResolvePath(raw, baseDir string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return BizBlankString, fmt.Errorf("path is empty")
	}

	p := NormalizePath(trimmed, "", true, true, false, true)
	if len(p) == 0 {
		return BizBlankString, fmt.Errorf("path is empty")
	}

	if !filepath.IsAbs(p) {
		root := strings.TrimSpace(baseDir)
		if len(root) == 0 {
			return BizBlankString, fmt.Errorf("relative path %s without work root", raw)
		}
		p = filepath.Join(root, p)
	}

	realPath := ResolveRealPath(filepath.Clean(p))
	if len(realPath) == 0 {
		return BizBlankString, fmt.Errorf("resolve path %s failed", raw)
	}

	return realPath, nil
}

// ResolveRealPath 解析路径的真实路径;文件不存在时沿父目录链向上找最近存在的祖先,
// 解析其真实路径后拼接剩余部分,保证符号链接前缀(如 macOS /var -> /private/var)也被正确解析。
func ResolveRealPath(path string) string {
	var missing []string
	cur := path

	for {
		realPath, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if len(missing) == 0 {
				return realPath
			}
			parts := append([]string{realPath}, missing...)
			return filepath.Join(parts...)
		}

		if !os.IsNotExist(err) {
			return BizBlankString
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return BizBlankString
		}

		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
	}
}

func getOSType() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "MacOS"
	case "linux":
		return "Linux"
	case "freebsd":
		return "freebsd"
	case "openbsd":
		return "openbsd"
	case "plan9":
		return "plan9"
	case "solaris":
		return "solaris"
	default:
		return "unknown"
	}
}

// ValueToString 把配置树节点转换为字符串。
// 对象/数组返回其 JSON 文本；nil 视为不存在（返回 false）;其余类型转换为字符串表示。
func value2String(v any) (string, bool) {
	switch value := v.(type) {
	case nil:
		return BizBlankString, false
	case string:
		return value, true
	case bool:
		return strconv.FormatBool(value), true
	case json.Number:
		return value.String(), true
	case float64:
		return TrimFloat(value), true
	case float32:
		return TrimFloat(float64(value)), true
	case int:
		return strconv.Itoa(value), true
	case int64:
		return strconv.FormatInt(value, 10), true
	case uint64:
		return strconv.FormatUint(value, 10), true
	default:
		// map / slice / 其他自定义类型：序列化为 JSON 文本
		content, err := json.Marshal(value)
		if err != nil {
			return BizBlankString, false
		}
		return string(content), true
	}
}
