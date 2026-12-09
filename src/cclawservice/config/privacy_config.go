/**
* 脱敏与观测数据的配置信息,对应ini文件中的privacy段
**/

package config

import (
	"os"
	"strings"

	pCommon "my.favorite/platformutility/common"
	pConfig "my.favorite/platformutility/config"
)

const (
	defaultProbeRetentionDays          = 30
	defaultApprovalRetentionDays       = 90
	defaultPendingAlertHours           = 24
	defaultRetentionSweepIntervalHours = 6
)

type PrivacyConfig struct {
	Enabled        bool     // 脱敏总开关
	RedactDB       bool     // DB 出口是否脱敏
	StoreRawPath   bool     // 审计路径是否保留铭文(企业内网或外网用来控制)
	DryRun         bool     // 只统计不修改
	WhitePatterns  []string // 命中整体跳过脱敏的正则
	PreserveTokens []string // 可信token:脱敏前后原样保留

	ProbeRetentionDays    int
	ApprovalRetentionDays int
	PendingAlertHours     int

	RetentionSweepIntervalHours int
}

func LoadPrivacyConfig(helper *pConfig.ConfigurationHelper) (PrivacyConfig, error) {
	if helper == nil {
		return PrivacyConfig{}, nil
	}

	var privacyConfig PrivacyConfig

	privacyConfig.Enabled, _ = helper.GetBoolValueDefault("privacy", "enabled", true)
	privacyConfig.RedactDB, _ = helper.GetBoolValueDefault("privacy", "redactDB", true)
	privacyConfig.StoreRawPath, _ = helper.GetBoolValueDefault("privacy", "storeRawPath", true)
	privacyConfig.DryRun, _ = helper.GetBoolValueDefault("privacy", "dryRun", false)
	list, _ := helper.GetStringValueDefault("privacy", "whitePatterns", "")
	privacyConfig.WhitePatterns = pCommon.SplitStringEx(list, ",")

	list, _ = helper.GetStringValueDefault("privacy", "preserveTokens", "")
	privacyConfig.PreserveTokens = pCommon.SplitStringEx(list, ",")

	denyRoots, _ := helper.GetStringValueDefault("toolRule", "denyRoots", "")
	tmpDenyRoots := pCommon.SplitStringEx(denyRoots, ",")
	for _, root := range tmpDenyRoots {
		root = strings.TrimSpace(root)
		if root == pCommon.BlankString {
			continue
		}

		privacyConfig.PreserveTokens = append(privacyConfig.PreserveTokens, root)

		// 关键：reason里的解析后的绝对路径,~/xxx 必须同时展开形式保留
		if strings.HasPrefix(root, "~") {
			if home, homeErr := os.UserHomeDir(); homeErr == nil && home != pCommon.BlankString {
				privacyConfig.PreserveTokens = append(privacyConfig.PreserveTokens, home+strings.TrimPrefix(root, "~"))
			}
		}
	}

	privacyConfig.ProbeRetentionDays, _ = helper.GetIntValueDefault("privacy", "probeRetentionDays", defaultProbeRetentionDays)
	privacyConfig.ApprovalRetentionDays, _ = helper.GetIntValueDefault("privacy", "approvalRetentionDays", defaultApprovalRetentionDays)
	privacyConfig.PendingAlertHours, _ = helper.GetIntValueDefault("privacy", "pendingAlertHours", defaultPendingAlertHours)
	privacyConfig.RetentionSweepIntervalHours, _ = helper.GetIntValueDefault("privacy", "retentionSweepIntervalHours", defaultRetentionSweepIntervalHours)

	return privacyConfig, nil
}

func NormalizePrivacyConfig(cfg PrivacyConfig) PrivacyConfig {
	if cfg.ProbeRetentionDays <= 0 {
		cfg.ProbeRetentionDays = defaultProbeRetentionDays
	}

	if cfg.ApprovalRetentionDays <= 0 {
		cfg.ApprovalRetentionDays = defaultApprovalRetentionDays
	}

	if cfg.PendingAlertHours <= 0 {
		cfg.PendingAlertHours = defaultPendingAlertHours
	}

	if cfg.RetentionSweepIntervalHours <= 0 {
		cfg.RetentionSweepIntervalHours = defaultRetentionSweepIntervalHours
	}

	return cfg
}
