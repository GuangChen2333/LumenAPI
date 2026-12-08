package upstream

import (
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

func at(hhmm string) time.Time {
	t, _ := time.Parse("15:04", hhmm)
	return time.Date(2026, 12, 6, t.Hour(), t.Minute(), 0, 0, time.UTC)
}

func TestMultiplier(t *testing.T) {
	u := &store.Upstream{RateMode: "manual", Rates: []store.RateWindow{
		{Label: "白天", Start: "08:00", End: "23:00", Multiplier: 1},
		{Label: "夜间", Start: "23:00", End: "08:00", Multiplier: 0.6},
	}}
	cases := map[string]float64{"08:00": 1, "12:30": 1, "22:59": 1, "23:00": 0.6, "03:00": 0.6, "07:59": 0.6}
	for hhmm, want := range cases {
		if got := Multiplier(u, at(hhmm)); got != want {
			t.Errorf("%s: got %v want %v", hhmm, got, want)
		}
	}
}

func TestMultiplierNoneAndMiss(t *testing.T) {
	if got := Multiplier(&store.Upstream{RateMode: "none", Rates: []store.RateWindow{{Start: "00:00", End: "00:00", Multiplier: 3}}}, at("10:00")); got != 1 {
		t.Errorf("none mode ignores windows and defaults to 1, got %v", got)
	}
	if got := Multiplier(&store.Upstream{RateMode: "none", FlatMultiplier: 0.8}, at("03:00")); got != 0.8 {
		t.Errorf("none mode uses the flat multiplier all day, got %v", got)
	}
	u := &store.Upstream{RateMode: "manual", Rates: []store.RateWindow{{Start: "10:00", End: "12:00", Multiplier: 2}}}
	if got := Multiplier(u, at("15:00")); got != 1 {
		t.Errorf("no window hit must be 1, got %v", got)
	}
	all := &store.Upstream{RateMode: "manual", Rates: []store.RateWindow{{Start: "00:00", End: "24:00", Multiplier: 1.2}}}
	if got := Multiplier(all, at("23:59")); got != 1.2 {
		t.Errorf("all-day window: got %v", got)
	}
}
