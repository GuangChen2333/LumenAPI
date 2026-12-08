package timewin

import (
	"testing"
	"time"
)

func at(hhmm string) time.Time {
	t, _ := time.Parse("15:04", hhmm)
	return time.Date(2026, 12, 6, t.Hour(), t.Minute(), 0, 0, time.UTC)
}

func TestContains(t *testing.T) {
	cases := []struct {
		start, end, now string
		want            bool
	}{
		{"08:00", "23:00", "08:00", true}, {"08:00", "23:00", "22:59", true}, {"08:00", "23:00", "23:00", false}, {"08:00", "23:00", "07:59", false},
		{"23:00", "08:00", "23:00", true}, {"23:00", "08:00", "03:00", true}, {"23:00", "08:00", "08:00", false}, {"23:00", "08:00", "12:00", false},
		{"00:00", "00:00", "13:00", true}, {"00:00", "24:00", "23:59", true}, {"09:00", "24:00", "23:59", true},
		{"bad", "08:00", "03:00", false},
	}
	for _, c := range cases {
		if got := Contains(c.start, c.end, "", at(c.now)); got != c.want {
			t.Errorf("%s-%s @%s: got %v want %v", c.start, c.end, c.now, got, c.want)
		}
	}
	// 时区换算:UTC 03:00 是上海 11:00
	if !Contains("10:00", "18:00", "Asia/Shanghai", at("03:00")) || Contains("10:00", "18:00", "Asia/Shanghai", at("12:00")) {
		t.Error("timezone conversion")
	}
}

func TestValid(t *testing.T) {
	if !Valid("00:00", "24:00") || Valid("25:00", "08:00") || Valid("", "08:00") {
		t.Error("Valid")
	}
}
