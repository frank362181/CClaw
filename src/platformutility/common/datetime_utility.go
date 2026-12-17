/*******************************************************
* @Summary:
*	日期工具类，以及函数定义
*
*	这里实现了singleton模式,但是 并不能阻止使用者 new DatetimeUtility()
*	方式创建一个实例。
* @Author:
*	Frank Ng
* @Date:
* 	Jun 19, 2026
*******************************************************/

package common

import (
	"strconv"
	"time"
)

func TimestampText(timestamp int64) string {
	if timestamp <= 0 {
		return GetDatetimeUtilityInstance().getCurrentDatetime().DatetimeStr
	}

	return time.Unix(timestamp, 0).Format("2006-01-02 15:04:05")
}

// MilliDiff 获取与当前时间的毫秒数
func MilliDiff(t time.Time) int64 {
	return time.Since(t).Milliseconds()
}

// MilliDiff2 与当前时间的差值的毫秒数
func MilliDiff2(oldTime int64) int64 {
	nowTime := GetDatetimeUtilityInstance().getCurrentDatetime().MilliTimestamp
	return nowTime - oldTime
}

// MilliDiff3 根据两个时间来计算时间差
func MilliDiff3(oldTime, nowTime int64) int64 {
	if oldTime <= 0 || nowTime <= 0 {
		return 0
	}

	diff := nowTime - oldTime
	if diff <= 0 {
		return 0
	}

	return diff * 1000
}

// weekdayCN 中文星期名(下标与 time.Weekday 对齐,0=周日)
var weekdayCN = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// FormatCurrentTime 渲染"当前时间"注入文本(注入在 system prompt 末尾)。
//
// 为什么必须注入:模型自身不知道"今天"是几号,而历史回放里的工具结果/消息不带时间语义时
// 它无法分辨新旧,会把旧结果当当下复述。文本给出完整日期+星期+时区,
// 并明确要求"相对日期以当前时间为准",供模型做"今天/明天/后天"的换算与新旧核对。
func FormatCurrentTime() string {
	now := time.Now().In(time.Local)
	return now.Format("2006-01-02 15:04:05 -0700") +
		"(" + weekdayCN[now.Weekday()] + ", " + now.Format("MST") + ")" +
		"。用户说的\"今天/明天/后天\"一律以此为准;历史消息与工具结果带的是各自的记录时间," +
		"可能已经过期 —— 引用任何历史数据前,先与当前时间核对。"
}

// SecondsToDuration 秒(float,可含小数) → time.Duration;<=0 返回 0。
// 用于把配置中的秒数(如 retry_max_delay=60.0)统一换算为时长。
func SecondsToDuration(seconds float64) time.Duration {
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

func IsDateYYYYMMDD(s string) bool {
	if len(s) != 8 || !IsAllDigital(s) {
		return false
	}

	year, _ := strconv.Atoi(s[0:4])
	month, _ := strconv.Atoi(s[4:6])
	day, _ := strconv.Atoi(s[6:8])

	return IsMonthDay(year, month, day)
}

func IsDateYYMMDD(s string) bool {
	if len(s) != 6 || !IsAllDigital(s) {
		return false
	}

	year, _ := strconv.Atoi(s[0:2])
	month, _ := strconv.Atoi(s[2:4])
	day, _ := strconv.Atoi(s[4:6])

	return IsMonthDay(year+1900, month, day)
}

func IsMonthDay(year, month, day int) bool {
	if year < 1900 || year > time.Now().Year() {
		return false
	}

	if month < 1 || month > 12 || day < 1 || day > 31 {
		return false
	}

	// 用time归一化处理,剔除2月30日这类非法日期
	parsed := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	return parsed.Year() == year && int(parsed.Month()) == month && parsed.Day() == day
}

type DatetimeUtility struct {
	timezone *time.Location
}

var datetimeUtilityInstance = GetSingleton(func() *DatetimeUtility {
	return &DatetimeUtility{timezone: time.Local}
}).Instance()

func GetDatetimeUtilityInstance() *DatetimeUtility {
	return datetimeUtilityInstance
}

func (u *DatetimeUtility) GetCurrentDatetime() *DatetimeItem {
	datetimeItem := u.getCurrentDatetime()
	return datetimeItem
}

func (u *DatetimeUtility) GetNow() time.Time {
	return time.Now().In(u.timezone)
}

func (u *DatetimeUtility) Until(s, e int64) time.Duration {
	diff := e - s
	return time.Duration(diff) * time.Second
}

// GetCurrentDatetime 获取当前系统时间
func (u *DatetimeUtility) getCurrentDatetime() *DatetimeItem {
	now := time.Now().In(u.timezone)

	return &DatetimeItem{
		DatetimeStr: now.Format("2006-01-02 15:04:05"),
		DateStr:     now.Format("2006-01-02"),
		TimeStr:     now.Format("15:04:05"),
		Year:        now.Year(),
		Month:       int(now.Month()),
		Day:         now.Day(),
		Hour:        now.Hour(),
		Minute:      now.Minute(),
		Second:      now.Second(),
		Weekday:     int(now.Weekday()),
		YearDay:     now.YearDay(),

		Timestamp:      now.Unix(),
		MilliTimestamp: now.UnixMilli(),
		MicroTimestamp: now.UnixMicro(),
		NanoTimestamp:  now.UnixNano(),
	}
}

type DatetimeItem struct {
	DatetimeStr string
	DateStr     string
	TimeStr     string

	Year   int
	Month  int
	Day    int
	Hour   int
	Minute int
	Second int

	Timestamp      int64
	MilliTimestamp int64
	MicroTimestamp int64
	NanoTimestamp  int64

	Weekday int
	YearDay int
}

func (d *DatetimeItem) Equals(right *DatetimeItem) bool {
	return d.Timestamp == right.Timestamp
}

// Distance /*
// > 0 表示未来时间比当前时间晚
// < 0 未来时间比当前时间早*/
func (d *DatetimeItem) Distance(other *DatetimeItem, distance int64) int64 {
	return d.MilliTimestamp - other.MilliTimestamp - distance
}

// Until 表示到目标时间t的秒数
func (d *DatetimeItem) Until(t int64) time.Duration {
	diff := t - d.Timestamp
	return time.Duration(diff) * time.Second
}

func (d *DatetimeItem) Add(seconds int64) int64 {
	return time.Now().Add(time.Duration(seconds) * time.Second).Unix()
}

func (d *DatetimeItem) IsBefore(other *DatetimeItem) bool {
	return d.MilliTimestamp < other.MilliTimestamp
}

func (d *DatetimeItem) IsAfter(other *DatetimeItem) bool {
	return d.MilliTimestamp > other.MilliTimestamp
}

func (d *DatetimeItem) BeforeNow(distance int64) bool {
	currentNow := datetimeUtilityInstance.getCurrentDatetime()
	return currentNow.Distance(d, distance) > 0
}

func (d *DatetimeItem) AfterNow(distance int64) bool {
	currentNow := datetimeUtilityInstance.getCurrentDatetime()
	return currentNow.Distance(d, distance) < 0
}
