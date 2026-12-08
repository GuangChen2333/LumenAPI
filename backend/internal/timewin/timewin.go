// Package timewin 判断一个时刻是否落在每天重复的时间窗口里。
package timewin

import "time"

// Minutes 把 "HH:MM" 解析成当天的分钟数。"24:00" 表示一天结束。
func Minutes(hhmm string) (int, bool) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		if hhmm == "24:00" {
			return 24 * 60, true
		}
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// Valid 判断开始、结束时间的格式是否有效。
func Valid(start, end string) bool {
	_, ok1 := Minutes(start)
	_, ok2 := Minutes(end)
	return ok1 && ok2
}

// Contains 判断 now(按 tz 换算)是否在 [start, end) 内。
// end 早于 start 表示跨天(如 23:00–08:00);start 与 end 相等表示全天。tz 为空时用 now 自带的时区。
func Contains(start, end, tz string, now time.Time) bool {
	s, ok1 := Minutes(start)
	e, ok2 := Minutes(end)
	if !ok1 || !ok2 {
		return false
	}
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			now = now.In(loc)
		}
	}
	cur := now.Hour()*60 + now.Minute()
	switch {
	case s == e:
		return true
	case s > e:
		return cur >= s || cur < e
	default:
		return cur >= s && cur < e
	}
}
