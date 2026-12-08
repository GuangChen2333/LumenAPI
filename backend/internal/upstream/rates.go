package upstream

import (
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/timewin"
)

// Multiplier 返回上游在 now 时刻生效的费率倍数。
// 不分时:全天统一的倍率;分时:命中的时段倍率,没有命中的时段为 1。
// 它只用于展示上游的计费情况,不参与用户扣费。
func Multiplier(u *store.Upstream, now time.Time) float64 {
	if u.RateMode == "none" {
		if u.FlatMultiplier > 0 {
			return u.FlatMultiplier
		}
		return 1
	}
	for _, r := range u.Rates {
		if r.Multiplier > 0 && timewin.Contains(r.Start, r.End, r.Timezone, now) {
			return r.Multiplier
		}
	}
	return 1
}
