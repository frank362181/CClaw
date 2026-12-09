/**
* 对gorm DB的日志输出进行全局性的脱敏处理
**/

package dblogging

import (
	"log"
	"strings"
	"time"

	"gorm.io/gorm/logger"
)

func GetDbLogger(levelStr string) logger.Interface {
	return logger.New(
		log.New(DbLogWriter{}, "\r\n", log.LstdFlags),
		logger.Config{
			SlowThreshold:             50 * time.Millisecond,
			LogLevel:                  getLoggingLevel(levelStr),
			IgnoreRecordNotFoundError: true, //登录查无用户等“无记录”不再当错误刷屏
			Colorful:                  false,

			// 关键:SQL 里只输出 ? 占位符,不输出参数值
			// 参数值一律通过业务日志(且必须过 日志内容脱敏) 体现
			ParameterizedQueries: true, // 可以将其改成 false用于排查错误
		},
	)
}

func getLoggingLevel(s string) logger.LogLevel {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "silent":
		return logger.Silent
	case "error":
		return logger.Error
	case "info":
		return logger.Info
	default:
		return logger.Warn
	}
}
