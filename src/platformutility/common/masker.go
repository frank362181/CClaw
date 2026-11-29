/**
* PII脱敏:统一出口(日志/落库),默认开启,支持白名单与dryRun
* 误伤控制:身份证 GB11643 校验位、银行卡Luhn;合同编号字母不会被命中
**/

package common

import (
	"regexp"
	"strings"
	"sync"
	//pCommon "my.favorite/platformutility/common"
)

// MaskConfit 脱敏配置
type MaskConfit struct {
	Enabled       bool
	MaskDb        bool
	DryRun        bool     // 仅统计不修改
	PatternString []string // 白名单正则:命中不脱敏
}

type Masker struct {
	lock sync.RWMutex

	config   MaskConfit
	allow    []*regexp.Regexp
	hitCount int64
}

var (
	// 身份证脱敏regexp
	idCardPattern = regexp.MustCompile(`\b\d{17}[\dXx]\b|\b\d{15}\b`)

	// 手机号脱敏regexp
	phonePattern = regexp.MustCompile(`\b1[3-9]\d{9}\b`)

	// 银行卡号脱敏regexp
	bankCardPattern = regexp.MustCompile(`\b\d{16,19}\b`)

	// email PII masker regexp
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

	// 密码masker regexp
	secretPattern = regexp.MustCompile(`(?i)\b(sk-[A-Za-z0-9]{16,}|AKIA[0-9A-Z]{16}|Bearer\s+[A-Za-z0-9._\-]{16,})\b`)

	// login token masker regexp
	authHeaderPat = regexp.MustCompile(`(?i)(AUTHORIZATION\s*[:=]\s*)\S+`)
)

var masker = GetSingleton(func() *Masker {
	return &Masker{}
}).Instance()

func GetMasker(cfg MaskConfit) (*Masker, error) {
	masker.config = cfg
	masker.allow = masker.allow[:0]

	for _, pattern := range cfg.PatternString {
		if strings.TrimSpace(pattern) == BlankString {
			continue
		}

		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}

		masker.allow = append(masker.allow, compiled)
	}

	return masker, nil
}

func (m *Masker) Enabled() bool {
	m.lock.RLock()
	defer m.lock.RUnlock()

	return m.config.Enabled
}

// DBEnabled 落库前是否脱敏
func (m *Masker) DBEnabled() bool {
	m.lock.RLock()
	defer m.lock.RUnlock()

	return m.config.Enabled && m.config.MaskDb
}

func (m *Masker) MaskText(text string) string {
	m.lock.RLock()
	enabled, dryRun, allow := m.config.Enabled, m.config.DryRun, m.allow
	m.lock.RUnlock()

	if dryRun {
		return text // 只观测不修改
	}

	// 脱敏
	text = strings.TrimSpace(text)
	if !enabled || text == BlankString {
		return text
	}

	for _, pattern := range allow {
		if pattern.MatchString(text) {
			return text
		}
	}

	out := text
	out = replaceAllFunc(out, idCardPattern, func(s string) string {
		if len(s) == 18 && !validIDCard(s) {
			return s
		}

		return maskKeepHeadTail(s, 3, 2)
	})

	out = replaceAllFunc(out, bankCardPattern, func(s string) string {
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

// ================================= helper functions ========================

func replaceAllFunc(text string, pattern *regexp.Regexp, fn func(string) string) string {
	return pattern.ReplaceAllStringFunc(text, fn)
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

func validIDCard(s string) bool {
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
	sum, alt := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}

		d := int(c - '0')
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
