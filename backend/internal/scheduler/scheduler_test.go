package scheduler

import (
	"testing"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

func up(id int64, tier, weight int, models ...string) *store.Upstream {
	return &store.Upstream{ID: id, Name: "u", Enabled: true, Tier: tier, Weight: weight, Models: models, ActiveProbe: true}
}

func sched(list ...*store.Upstream) *Scheduler {
	s := &Scheduler{cooldown: map[int64]time.Time{}}
	for _, u := range list {
		s.entries = append(s.entries, build(u, nil))
	}
	return s
}

func ids(list []*store.Upstream) []int64 {
	out := []int64{}
	for _, u := range list {
		out = append(out, u.ID)
	}
	return out
}

func TestPickTierOrderAndModelFilter(t *testing.T) {
	s := sched(up(1, 1, 100, "a"), up(2, 2, 100, "a", "b"), up(3, 3, 100, "b"))
	if got := ids(s.Pick("a", nil)); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("a: %v", got)
	}
	if got := ids(s.Pick("b", nil)); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("b: %v", got)
	}
	if got := s.Pick("zzz", nil); len(got) != 0 {
		t.Fatalf("zzz: %v", ids(got))
	}
}

func TestPickSkipsUnroutable(t *testing.T) {
	disabled := up(1, 1, 100)
	disabled.Enabled = false
	empty := up(2, 1, 100)
	zero := 0.0
	empty.Balance = &zero
	unlimited := up(3, 1, 100)
	unlimited.Balance, unlimited.BalanceUnlimited = &zero, true
	s := sched(disabled, empty, unlimited, up(4, 2, 100))
	if got := ids(s.Pick("m", nil)); len(got) != 2 || got[0] != 3 || got[1] != 4 {
		t.Fatalf("got %v", got)
	}
}

func TestPickUnknownModelsMeansAll(t *testing.T) {
	s := sched(up(1, 1, 100))
	if len(s.Pick("anything", nil)) != 1 {
		t.Fatal("upstream without model list should accept any model")
	}
}

func TestProbeFailureMarksBad(t *testing.T) {
	e := build(up(1, 1, 100), []store.Probe{{OK: true}, {OK: false}})
	if e.Status != "bad" || e.Routable || e.Uptime != 50 {
		t.Fatalf("active probe failure must stop routing: %+v", e)
	}
	low := 1.0
	u := up(2, 1, 100)
	u.Balance = &low
	if e := build(u, []store.Probe{{OK: true}}); e.Status != "warn" || !e.Routable {
		t.Fatalf("low balance should warn but stay routable: %+v", e)
	}
}

func TestPassiveModeNeverLocksOut(t *testing.T) {
	u := up(1, 1, 100)
	u.ActiveProbe = false
	failed := []store.Probe{{OK: false, Source: "passive"}, {OK: false, Source: "passive"}, {OK: false, Source: "passive"}}
	e := build(u, failed)
	if e.Status != "bad" || !e.Routable {
		t.Fatalf("passive failures mark bad but must stay routable so it can recover: %+v", e)
	}
	// 两次失败还不够标异常
	if e := build(u, failed[:2]); e.Status != "ok" {
		t.Fatalf("2 failures should not flag: %+v", e)
	}
	// 成功一次后恢复
	if e := build(u, append(failed, store.Probe{OK: true, Source: "passive"})); e.Status != "ok" {
		t.Fatalf("recovery: %+v", e)
	}
	// 主动探测关闭后,旧的主动探测失败记录不再生效
	old := []store.Probe{{OK: false, Source: "active"}}
	if e := build(u, old); !e.Routable {
		t.Fatalf("stale active failure must be ignored once active probing is off: %+v", e)
	}
}

func TestAveragesIgnoreMissingValues(t *testing.T) {
	a, b, tp := 200, 400, 50.0
	probes := []store.Probe{{OK: true, TTFTMS: &a}, {OK: true}, {OK: true, TTFTMS: &b, TPS: &tp}}
	ttft, tps := averages(probes)
	if ttft == nil || *ttft != 300 || tps == nil || *tps != 50 {
		t.Fatalf("%v %v", ttft, tps)
	}
	if ttft, tps := averages(nil); ttft != nil || tps != nil {
		t.Fatal("no data must give nil")
	}
}

func TestDisabledModelsAreNotRouted(t *testing.T) {
	u := up(1, 1, 100, "a", "b")
	u.DisabledModels = []string{"b"}
	s := sched(u)
	if len(s.Pick("a", nil)) != 1 || len(s.Pick("b", nil)) != 0 {
		t.Fatalf("a=%d b=%d", len(s.Pick("a", nil)), len(s.Pick("b", nil)))
	}
	if m := s.Models(nil); len(m) != 1 || m[0] != "a" {
		t.Fatalf("model list must hide disabled models: %v", m)
	}
}

func TestCooldown(t *testing.T) {
	s := sched(up(1, 1, 100), up(2, 1, 100))
	s.MarkFailed(1)
	for i := 0; i < 20; i++ {
		if got := ids(s.Pick("m", nil)); len(got) != 1 || got[0] != 2 {
			t.Fatalf("cooldown not applied: %v", got)
		}
	}
}

func TestWeightedDistribution(t *testing.T) {
	list := []candidate{{up(1, 1, 70), 70}, {up(2, 1, 30), 30}}
	first := map[int64]int{}
	const n = 20000
	for i := 0; i < n; i++ {
		first[weightedOrder(list)[0].ID]++
	}
	if r := float64(first[1]) / n; r < 0.67 || r > 0.73 {
		t.Fatalf("weight 70 picked first %.3f of the time", r)
	}
}

// 分时方案:命中时间段时,用方案里的档位、权重和启用状态替换默认设置。
func schedWith(sc store.Schedule, list ...*store.Upstream) *Scheduler {
	s := sched(list...)
	routes := map[int64]store.ScheduleRoute{}
	for _, r := range sc.Routes {
		routes[r.UpstreamID] = r
	}
	s.schedules = []schedule{{Schedule: sc, routes: routes}}
	return s
}

func TestScheduleOverridesPriority(t *testing.T) {
	always := store.Schedule{ID: 7, Enabled: true, Start: "00:00", End: "00:00", Routes: []store.ScheduleRoute{
		{UpstreamID: 1, Tier: 2, Weight: 100, Enabled: true}, {UpstreamID: 2, Tier: 1, Weight: 100, Enabled: true},
	}}
	s := schedWith(always, up(1, 1, 100), up(2, 2, 100)) // 默认 1 在前,方案里 2 在前
	if got := ids(s.Pick("m", nil)); len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Fatalf("schedule must reorder: %v", got)
	}
	if s.ActiveSchedule() != 7 {
		t.Fatal("active schedule id")
	}
}

func TestScheduleOutsideWindowAndDisabledAreIgnored(t *testing.T) {
	now := time.Now()
	later := now.Add(3 * time.Hour).Format("15:04")
	later2 := now.Add(4 * time.Hour).Format("15:04")
	sc := store.Schedule{ID: 1, Enabled: true, Start: later, End: later2, Routes: []store.ScheduleRoute{
		{UpstreamID: 1, Tier: 2, Weight: 100, Enabled: true}, {UpstreamID: 2, Tier: 1, Weight: 100, Enabled: true},
	}}
	s := schedWith(sc, up(1, 1, 100), up(2, 2, 100))
	if got := ids(s.Pick("m", nil)); got[0] != 1 {
		t.Fatalf("outside window must use default order: %v", got)
	}
	sc.Enabled, sc.Start, sc.End = false, "00:00", "00:00"
	if s := schedWith(sc, up(1, 1, 100), up(2, 2, 100)); ids(s.Pick("m", nil))[0] != 1 || s.ActiveSchedule() != 0 {
		t.Fatal("disabled schedule must be ignored")
	}
}

func TestScheduleCanDisableUpstreamAndFallsBackForMissing(t *testing.T) {
	sc := store.Schedule{ID: 1, Enabled: true, Start: "00:00", End: "00:00", Routes: []store.ScheduleRoute{
		{UpstreamID: 1, Tier: 1, Weight: 100, Enabled: false}, // 方案里关闭上游 1
	}}
	// 上游 3 是方案创建之后才加的,方案里没有它,沿用默认设置
	s := schedWith(sc, up(1, 1, 100), up(2, 2, 100), up(3, 3, 100))
	if got := ids(s.Pick("m", nil)); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("got %v", got)
	}
}

func TestKeyRoutesUseGivenOrderOnly(t *testing.T) {
	off := up(4, 1, 100, "m")
	off.Enabled = false
	s := sched(up(1, 1, 100, "m"), up(2, 2, 100, "m"), up(3, 3, 100, "other"), off)
	s.MarkFailed(2)
	if got := ids(s.Pick("m", []int64{3, 4, 2, 1, 99})); len(got) != 1 || got[0] != 1 {
		t.Fatalf("only routable upstreams supporting the model, got %v", got)
	}
	s = sched(up(1, 1, 100, "m"), up(2, 2, 100, "m"), up(5, 9, 1, "m"))
	for i := 0; i < 20; i++ {
		if got := ids(s.Pick("m", []int64{5, 2})); len(got) != 2 || got[0] != 5 || got[1] != 2 {
			t.Fatalf("must follow the key's order regardless of tier and weight: %v", got)
		}
	}
	if m := s.Models([]int64{5}); len(m) != 1 {
		t.Fatalf("models must be limited to the key's upstreams: %v", m)
	}
}

func TestPickPreferOnlyBreaksTiesWithinTier(t *testing.T) {
	s := sched(up(1, 1, 100, "m"), up(2, 1, 1, "m"), up(3, 2, 100, "m"))
	for i := 0; i < 30; i++ {
		got := ids(s.PickPrefer("m", nil, 2))
		if got[0] != 2 || got[1] != 1 || got[2] != 3 {
			t.Fatalf("preferred first in its tier, lower tier order kept: %v", got)
		}
	}
	for i := 0; i < 30; i++ {
		got := ids(s.PickPrefer("m", nil, 3))
		if got[2] != 3 {
			t.Fatalf("a preferred upstream in a lower tier must not jump ahead: %v", got)
		}
	}
	if got := ids(s.PickPrefer("m", nil, 99)); len(got) != 3 {
		t.Fatalf("unknown preference is ignored: %v", got)
	}
}

func TestPickPreferIgnoredWhenKeyHasItsOwnOrder(t *testing.T) {
	s := sched(up(1, 1, 100, "m"), up(2, 1, 100, "m"))
	if got := ids(s.PickPrefer("m", []int64{1, 2}, 2)); got[0] != 1 || got[1] != 2 {
		t.Fatalf("key order is strict: %v", got)
	}
}

func TestPickWithoutModelDoesNotFilter(t *testing.T) {
	s := sched(up(1, 1, 100, "a"), up(2, 2, 100, "b"))
	if got := ids(s.Pick("", nil)); len(got) != 2 {
		t.Fatalf("no model means any upstream: %v", got)
	}
}

func TestPickAndModelsFollowAliases(t *testing.T) {
	a := up(1, 1, 100, "real")
	a.ModelMap = map[string]string{"alias": "real"}
	s := sched(a, up(2, 2, 100, "other"))
	if got := ids(s.Pick("alias", nil)); len(got) != 1 || got[0] != 1 {
		t.Fatalf("alias routes to the group that owns it: %v", got)
	}
	if m := s.Models(nil); len(m) != 3 || m[0] != "alias" {
		t.Fatalf("aliases are listed: %v", m)
	}
}
