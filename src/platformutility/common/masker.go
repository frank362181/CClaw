/**
* PII脱敏:统一出口(日志/落库),默认开启,支持白名单与dryRun
* 误伤控制:身份证 GB11643 校验位、银行卡Luhn;合同编号字母不会被命中
*
**/

package common

import (
	"regexp"
	"strings"
)

// 私用区其实码位:PII 正则都不会匹配它们,可安全充当占位符
const protectBase = '\uE000'

// idProvinceCodes 省级行政区划码前两位
var idProvinceCodes = map[string]struct{}{
	"11": {}, "12": {}, "13": {}, "14": {}, "15": {},
	"21": {}, "22": {}, "23": {},
	"31": {}, "32": {}, "33": {}, "34": {}, "35": {}, "36": {}, "37": {},
	"41": {}, "42": {}, "43": {}, "44": {}, "45": {}, "46": {},
	"50": {}, "51": {}, "52": {}, "53": {}, "54": {},
	"61": {}, "62": {}, "63": {}, "64": {}, "65": {},
	"71": {}, "81": {}, "82": {}, "91": {},
}

var (
	// 身份证脱敏 regexp:18 位(末位可为 X)或 15 位
	idCardPattern = regexp.MustCompile(`\b\d{17}[\dXx]\b|\b\d{15}\b`)

	// 手机号脱敏 regexp
	phonePattern = regexp.MustCompile(`\b1[3-9]\d{9}\b`)

	// 银行卡号脱敏 regexp
	bankCardPattern = regexp.MustCompile(`\b\d{16,19}\b`)

	// email PII masker regexp
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

	// 密码/token masker regexp
	secretPattern = regexp.MustCompile(`(?i)\b(sk-[A-Za-z0-9]{16,}|AKIA[0-9A-Z]{16}|Bearer\s+[A-Za-z0-9._\-]{16,})\b`)

	// login token masker regexp
	authHeaderPat = regexp.MustCompile(`(?i)(AUTHORIZATION\s*[:=]\s*)\S+`)
)

func MaskText(text string) string {
	// 脱敏
	text = strings.TrimSpace(text)
	if text == BlankString {
		return text
	}

	out := text
	out = idCardPattern.ReplaceAllStringFunc(out, func(s string) string {
		if !looksLikeIDCard(s) {
			return s
		}

		if len(s) == 18 && !validIDCard(s) {
			return s
		}

		return maskKeepHeadTail(s, 3, 2)
	})

	out = bankCardPattern.ReplaceAllStringFunc(out, func(s string) string {
		if !validLuhn(s) {
			return s
		}

		return maskKeepHeadTail(s, 0, 4)
	})

	out = phonePattern.ReplaceAllStringFunc(out, func(s string) string { return maskKeepHeadTail(s, 3, 4) })
	out = emailPattern.ReplaceAllStringFunc(out, maskEmail)
	out = secretPattern.ReplaceAllString(out, "***")
	out = authHeaderPat.ReplaceAllString(out, "${1}***")

	return out
}

// MaskPath 对路径进行脱敏
func MaskPath(path string) string {
	cleanedPath := strings.TrimSpace(path)
	if cleanedPath == BlankString {
		return cleanedPath
	}

	sep := "/"
	if strings.Contains(cleanedPath, "\\") {
		sep = "\\"
	}

	leading := strings.HasPrefix(cleanedPath, sep)
	trimmed := strings.Trim(cleanedPath, sep)
	if trimmed == BlankString {
		return sep
	}

	parts := SplitStringEx(trimmed, sep)
	masked := make([]string, 0, len(parts))
	masked = append(masked, parts[0]) // 只留根: Users / private / Volumes
	for _, part := range parts[1:] {  // 保留根与一层目录名
		if part == BlankString {
			continue
		}
		masked = append(masked, "***")
	}

	out := strings.Join(masked, sep)
	if leading {
		out = sep + out
	}

	return out
}

// ================================= helper functions ========================

// 判断是否为身份证: 18位或15位,且行政区域与出生日期合法
func looksLikeIDCard(s string) bool {
	switch len(s) {
	case 18:
		return validIDRegion(s[0:6]) && IsDateYYYYMMDD(s[6:14])
	case 15:
		return validIDRegion(s[0:6]) && IsDateYYMMDD(s[6:12])
	default:
		return false
	}
}

func validIDRegion(s string) bool {
	if len(s) != 6 || !IsAllDigital(s) {
		return false
	}

	_, ok := idProvinceCodes[s[0:2]]
	return ok
}

func maskKeepHeadTail(s string, head, tail int) string {
	runs := []rune(s)
	if len(runs) <= head+tail {
		return "***"
	}

	return string(runs[:head]) + strings.Repeat("*", len(runs)-head-tail) + string(runs[len(runs)-tail:])
}

func maskEmail(email string) string {
	at := strings.Index(email, "@")
	if at <= 1 {
		return "***" + email[at:]
	}

	return string(email[0]) + "***" + email[at:]
}

// GB11643 校验位校验,只在SkipInvalidChecksum时使用
func validIDCard(s string) bool {
	if len(s) != 18 {
		return false
	}

	weights := []int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	codes := []byte("10X98765432")

	sum := 0
	for i := 0; i < 17; i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
		sum += int(c-'0') * weights[i]
	}

	check := codes[sum%11]
	last := s[17]
	if last == 'x' {
		last = 'X'
	}

	return check == last
}

func validLuhn(s string) bool {
	if !IsAllDigital(s) {
		return false
	}

	sum, alt := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		d := int(s[i] - '0')
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}

		sum += d
		alt = !alt
	}

	return sum%10 == 0
}
