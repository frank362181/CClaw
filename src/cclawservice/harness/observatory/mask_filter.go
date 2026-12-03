/**
* 在持久化前是否需要脱敏过滤
**/

package observatory

import (
	"regexp"
	"strings"
	"sync"

	"my.favorite/cclawservice/harness/observatory/metrics"
	pCommon "my.favorite/platformutility/common"
)

type RedactConfig struct {
	Enabled       bool
	RedactDB      bool
	DryRun        bool
	WhitePatterns []string // 白名单正则表达式:命中则不脱敏
}

type MaskRedactor struct {
	lock   sync.RWMutex
	config RedactConfig

	allow []*regexp.Regexp
}

var maskPathPattern = regexp.MustCompile(`(?:[A-Za-z]:)?(?:/[^\s,，。;；:：()（）"']+)+`)

// NewMaskRedactor 不同场景需要不同的实例
func NewMaskRedactor(config RedactConfig) *MaskRedactor {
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

func (m *MaskRedactor) MaskForDB(text string) string {
	m.lock.RLock()
	enabled, redactDB, dryRun, allow := m.config.Enabled, m.config.RedactDB, m.config.DryRun, m.allow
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

	out := pCommon.MaskText(text)
	if out == pCommon.BlankString {
		out = text
	}

	return maskPathPattern.ReplaceAllStringFunc(out, pCommon.MaskPath)
}
