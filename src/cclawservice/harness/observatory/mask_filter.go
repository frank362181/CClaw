/**
* 在持久化前是否需要脱敏过滤
**/

package observatory

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"my.favorite/cclawservice/config"
	"my.favorite/cclawservice/harness/observatory/metrics"
	pCommon "my.favorite/platformutility/common"
)

const preservePlaceHolder = "\x00RSV"

type MaskRedactor struct {
	lock   sync.RWMutex
	config config.PrivacyConfig

	allow []*regexp.Regexp
}

var maskPathPattern = regexp.MustCompile(`(?:[A-Za-z]:)?(?:/[^\s,，。;；:：()（）"']+)+`)

// NewMaskRedactor 不同场景需要不同的实例
func NewMaskRedactor(config config.PrivacyConfig) *MaskRedactor {
	masker := &MaskRedactor{config: config}
	masker.allow = make([]*regexp.Regexp, 0, len(config.WhitePatterns))
	for _, expr := range config.WhitePatterns {
		expr = strings.TrimSpace(expr)
		if expr == pCommon.BlankString {
			continue
		}

		compiled, err := regexp.Compile(expr)
		if err != nil {
			continue
		}

		masker.allow = append(masker.allow, compiled)
	}
	return masker
}

func (m *MaskRedactor) MaskText(text string) string {
	m.lock.RLock()
	enabled, dryRun, allow := m.config.Enabled, m.config.DryRun, m.allow
	m.lock.RUnlock()

	// 只是观测,不修改
	if dryRun {
		return text
	}

	text = strings.TrimSpace(text)
	if !enabled || len(text) == 0 {
		return text
	}

	for _, pattern := range allow {
		if pattern.MatchString(text) {
			return text
		}
	}

	out := pCommon.MaskText(text)
	return out
}

func (m *MaskRedactor) MaskPath(path string) string {
	m.lock.RLock()
	enabled := m.config.Enabled
	m.lock.RUnlock()

	if !enabled || len(path) == 0 {
		return path
	}

	return pCommon.MaskPath(path)
}

func (m *MaskRedactor) MaskPahForDB(path string) string {
	path = strings.TrimSpace(path)
	if path == pCommon.BlankString {
		return path
	}

	m.lock.RLock()
	enabled, redactDB, storeRawPath := m.config.Enabled, m.config.RedactDB, m.config.StoreRawPath
	m.lock.RUnlock()

	if !enabled || !redactDB || storeRawPath {
		return path
	}

	masked := maskPathPattern.ReplaceAllStringFunc(path, pCommon.MaskPath)
	if masked != path {
		metrics.GetMetricsRepo().
			Counter("obs_redact_applied_total", metrics.Labels{"outlet": "db"}).Inc()
	}

	return masked
}

func (m *MaskRedactor) MaskForDB(text string) string {
	m.lock.RLock()
	enabled, redactDB, dryRun, allow := m.config.Enabled, m.config.RedactDB, m.config.DryRun, m.allow
	preserveTokens := m.config.PreserveTokens
	m.lock.RUnlock()

	text = strings.TrimSpace(text)
	if !enabled || !redactDB || len(text) == 0 {
		return text
	}

	for _, pattern := range allow {
		if pattern.MatchString(text) {
			return text
		}
	}

	if dryRun {
		metrics.GetMetricsRepo().
			Counter("obs_redact_would_total", metrics.Labels{"outlet": "db"}).Inc()
		return text
	}

	working, saved := preserve(text, preserveTokens)

	out := pCommon.MaskText(working)
	if out == pCommon.BlankString {
		out = working
	}

	out = maskPathPattern.ReplaceAllStringFunc(out, pCommon.MaskPath)
	out = restorePreserved(out, saved)

	if out != text {
		// 实际改写了内容:与 log 出口共用 applied指标,靠outlet区别
		metrics.GetMetricsRepo().
			Counter("obs_redact_applied_total", metrics.Labels{"outlet": "db"}).Inc()
	}

	return out
}

func (m *MaskRedactor) MaskLog(text string) string {
	m.lock.RLock()
	enabled, dryRun, allow := m.config.Enabled, m.config.DryRun, m.allow
	m.lock.RUnlock()

	text = strings.TrimSpace(text)
	if !enabled || dryRun || len(text) == 0 {
		return text
	}

	for _, pattern := range allow {
		if pattern.MatchString(text) {
			return text
		}
	}

	out := pCommon.MaskText(text)
	if out == pCommon.BlankString {
		out = text
	}

	out = maskPathPattern.ReplaceAllStringFunc(out, pCommon.MaskPath)
	if out != text {
		metrics.GetMetricsRepo().Counter("obs_redact_applied_total", metrics.Labels{"outlet": "log"}).Inc()
	}

	return out
}

// 将可信的token换成占位符,避免被路径/敏感词规则改写
func preserve(text string, tokens []string) (string, []string) {
	saved := make([]string, 0, len(tokens))
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == pCommon.BlankString || !strings.Contains(text, token) {
			continue
		}

		text = strings.ReplaceAll(text, token, fmt.Sprintf("%s%d%s", preservePlaceHolder, len(saved), preservePlaceHolder))
		saved = append(saved, token)
	}

	return text, saved
}

func restorePreserved(text string, saved []string) string {
	for idx, token := range saved {
		text = strings.ReplaceAll(text, fmt.Sprintf("%s%d%s", preservePlaceHolder, idx, preservePlaceHolder), token)
	}

	return text
}
