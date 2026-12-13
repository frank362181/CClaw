/**
* 报告类的通用函数
**/

package common

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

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
