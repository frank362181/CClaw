/*
* 用来对用户在登录时做防爆破登录
**/

package core

import (
	"strings"
	"time"

	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/logging"
	memoryCommon "my.favorite/platformutility/memory_db/common"
)

// 登录爆破保护：账号维度失败计数 + 锁定
// 关键约束：锁定与计数均只返回“统一凭据”，绝不暴露账号状态（配合枚举修复）
const (
	LoginFailWindow   = 15 * time.Minute //失败计数滑动窗口
	LoginMaxFailures  = 5                //窗口内允许的最大失败次数
	LoginLockDuration = 15 * time.Minute //超限后锁定时长

	loginFailKeyPrefix  = "login_fail_"
	loginLocalKeyPrefix = "login_lock_"

	LoginIPFailWindow   = 15 * time.Minute // IP登录超过失败上限后的窗口期
	LoginIPMaxFailures  = 30
	LoginIPLockDuration = 15 * time.Minute

	loginIPFailKeyPrefix  = "login_fail_ip_"
	loginIPLocalKeyPrefix = "login_lock_ip_"
)

type ThrottleService struct {
	memoryDB memoryCommon.IMemoryDB
}

func NewThrottleService(memoryDB memoryCommon.IMemoryDB) *ThrottleService {
	return &ThrottleService{
		memoryDB: memoryDB,
	}
}

func (service *ThrottleService) IsIPLocked(ip string) bool {
	ip = strings.TrimSpace(ip)
	if service.memoryDB == nil || ip == pCommon.BlankString {
		return false
	}

	_, err := service.memoryDB.Get(loginIPLocalKeyPrefix + ip)
	return err == nil
}

// IsLocked 账号当前是否锁定（锁定键存在即锁定）。存储故障按未锁定处理(fail-open)
func (service *ThrottleService) IsLocked(userName string) bool {
	if service.memoryDB == nil {
		return false
	}

	_, err := service.memoryDB.Get(loginLocalKeyPrefix + strings.ToLower(strings.TrimSpace(userName)))

	return err == nil
}

func (service *ThrottleService) RecordIPFailures(ip string) {
	ip = strings.TrimSpace(ip)
	if service.memoryDB == nil || ip == pCommon.BlankString {
		return
	}

	val, err := service.memoryDB.IncrementWithExpiration(loginIPFailKeyPrefix+ip, 1, LoginIPFailWindow)
	if err != nil {
		return
	}

	if val >= LoginIPMaxFailures {
		_ = service.memoryDB.Set(loginLocalKeyPrefix+ip, "1", LoginIPLockDuration)
	}
}

// RecordFailure 记录一次失败：达到阈值则锁定，原子性操作，多实例安全
func (service *ThrottleService) RecordFailure(userName string) {
	if service.memoryDB == nil {
		return
	}

	uName := strings.ToLower(strings.TrimSpace(userName))
	val, err := service.memoryDB.IncrementWithExpiration(loginFailKeyPrefix+uName, 1, LoginFailWindow)
	if err != nil {
		logging.LogWarnF("[ThrottleService] record failure failed for user %s: %s", userName, err.Error())
		return
	}

	if val >= LoginMaxFailures {
		_ = service.memoryDB.Set(loginLocalKeyPrefix+uName, "1", LoginLockDuration)
	}
}

func (service *ThrottleService) Reset(userName string) {
	if service.memoryDB == nil {
		return
	}

	uName := strings.ToLower(strings.TrimSpace(userName))
	_, _ = service.memoryDB.Delete(loginFailKeyPrefix+uName, loginLocalKeyPrefix+uName)
}

func (service *ThrottleService) ResetIP(ip string) {
	if service.memoryDB == nil {
		return
	}

	ip = strings.TrimSpace(ip)
	if ip == pCommon.BlankString {
		return
	}

	_, _ = service.memoryDB.Delete(loginIPFailKeyPrefix+ip, loginLocalKeyPrefix+ip)
}
