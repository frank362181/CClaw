/**
* observability的公共工具函数
**/

package observatory

import (
	"strings"

	"my.favorite/cclawservice/harness/observatory/metrics"
	pCommon "my.favorite/platformutility/common"
)

func sanitizeLabels(labels map[string]any, excludeKey string) metrics.Labels {
	if len(labels) == 0 {
		return nil
	}

	out := make(metrics.Labels, len(labels))
	for key, value := range labels {
		name := strings.TrimSpace(key)
		if name == pCommon.BlankString || name == excludeKey {
			continue
		}

		if _, denied := labelDenyList[name]; denied {
			metrics.GetMetricsRepo().
				Counter("obs_label_rejected_total", metrics.Labels{"key": name}).
				Inc()
			continue
		}

		if _, allowed := labelAllowList[name]; !allowed {
			metrics.GetMetricsRepo().
				Counter("obs_label_rejected_total", metrics.Labels{"key:": "unknown" + name}).
				Inc()
			continue
		}

		if len(out) >= maxObservabilityLabels {
			metrics.GetMetricsRepo().
				Counter("obs_label_rejected_total", metrics.Labels{"key": "overflow"}).
				Inc()
			break
		}

		out[name] = normalizeLabelValue(value, "none", maxMetricValueRunes)
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// 将参数归一化:去掉空白/小写/限长
func normalizeLabelValue(value any, dft string, maxLength int) string {
	text := strings.TrimSpace(pCommon.Value2String(value))
	if text == pCommon.BlankString {
		return dft
	}

	text = strings.ToLower(text)
	if runes := []rune(text); len(runes) > maxLength {
		text = string(runes[:maxLength])
	}

	return text
}
