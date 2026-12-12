/**
* 报告类的通用函数
**/

package common

import (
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
