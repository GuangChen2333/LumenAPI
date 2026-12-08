package scheduler

import (
	"context"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
	"github.com/lumenapi/lumenapi/internal/timewin"
)

const (
	lowBalance = 5.0              // 余额低于该值(美元)时标为"余额偏低"
	cooldown   = 30 * time.Second // 请求失败后暂时跳过该上游
)

// Entry 是上游的运行时视图:配置加上探测得出的可用性。
type Entry struct {
	*store.Upstream
	Status string // ok | warn | bad
	// Healthy 表示没有因余额耗尽或主动探测失败被排除;Routable 还要求上游本身处于启用状态
	Healthy   bool
	Routable  bool
	Uptime    float64
	LatencyMS int
	LastProbe *time.Time
	History   []bool
	// TTFTMS 和 TPS 是最近若干次记录的平均首字时间与生成速度,没有数据时为 nil
	TTFTMS *float64
	TPS    *float64
}

const (
	historyLen   = 48 // 可用率和色条统计最近这么多条记录
	statWindow   = 20 // 首字与速度取最近这么多条里有数据的求平均
	passiveFails = 3  // 被动模式下连续失败这么多次才标为异常
)

// Scheduler 在内存里缓存上游状态,按优先级档和权重为请求挑选上游。
type Scheduler struct {
	st *store.Store

	loc *time.Location

	mu        sync.RWMutex
	entries   []Entry
	schedules []schedule
	cooldown  map[int64]time.Time

	// Notify 在上游状态变化时被调用,事件名与数据见 notifyChanges。可以为 nil。
	Notify func(event string, data map[string]any)
}

// schedule 是分时方案的运行时形式,routes 按上游 ID 索引。
type schedule struct {
	store.Schedule
	routes map[int64]store.ScheduleRoute
}

func New(st *store.Store, loc *time.Location) *Scheduler {
	return &Scheduler{st: st, loc: loc, cooldown: map[int64]time.Time{}}
}

// Reload 重新读取上游和探测结果,配置变更或探测完成后调用。
func (s *Scheduler) Reload(ctx context.Context) error {
	list, err := s.st.ListUpstreams(ctx)
	if err != nil {
		return err
	}
	probes, err := s.st.RecentProbes(ctx)
	if err != nil {
		return err
	}
	stored, err := s.st.ListSchedules(ctx)
	if err != nil {
		return err
	}
	entries := make([]Entry, 0, len(list))
	for _, u := range list {
		entries = append(entries, build(u, probes[u.ID]))
	}
	schedules := make([]schedule, 0, len(stored))
	for _, sc := range stored {
		r := make(map[int64]store.ScheduleRoute, len(sc.Routes))
		for _, route := range sc.Routes {
			r[route.UpstreamID] = route
		}
		schedules = append(schedules, schedule{Schedule: sc, routes: r})
	}
	s.mu.Lock()
	prev := s.entries
	s.entries, s.schedules = entries, schedules
	s.mu.Unlock()
	s.notifyChanges(prev, entries)
	return nil
}

// notifyChanges 比较前后两次的上游状态,发出 upstream.status_changed 和 upstream.balance_low 事件。
// 第一次加载(没有上一次状态)不发事件。
func (s *Scheduler) notifyChanges(prev, cur []Entry) {
	if s.Notify == nil || prev == nil {
		return
	}
	old := make(map[int64]string, len(prev))
	for _, e := range prev {
		old[e.ID] = e.Status
	}
	for _, e := range cur {
		from, seen := old[e.ID]
		if !seen || from == e.Status {
			continue
		}
		s.Notify("upstream.status_changed", map[string]any{"id": e.ID, "name": e.Name, "from": from, "to": e.Status})
		if e.Status == "warn" && e.Balance != nil {
			s.Notify("upstream.balance_low", map[string]any{"id": e.ID, "name": e.Label, "balance": *e.Balance})
		}
	}
}

func build(u *store.Upstream, probes []store.Probe) Entry {
	e := Entry{Upstream: u, Status: "ok"}
	window := probes
	if len(window) > historyLen {
		window = window[len(window)-historyLen:]
	}
	okCount := 0
	e.History = make([]bool, 0, len(window))
	for _, p := range window {
		e.History = append(e.History, p.OK)
		if p.OK {
			okCount++
		}
	}
	if n := len(window); n > 0 {
		last := window[n-1]
		e.Uptime = float64(okCount) * 100 / float64(n)
		if last.OK {
			e.LatencyMS = last.LatencyMS
		}
		e.LastProbe = &last.At
	}
	e.TTFTMS, e.TPS = averages(probes)

	// 开启主动探测时,最近一次主动探测失败就不再调度;
	// 被动记录里连续失败只标为异常,仍允许调度(失败后的冷却会拉开重试间隔),这样请求成功后能自动恢复。
	badActive := u.ActiveProbe && lastActiveFailed(probes)
	badPassive := consecutiveFailures(probes) >= passiveFails
	exhausted := u.Balance != nil && !u.BalanceUnlimited && *u.Balance <= 0
	if badActive || badPassive {
		e.Status = "bad"
	} else if u.Balance != nil && !u.BalanceUnlimited && *u.Balance < lowBalance {
		e.Status = "warn"
	}
	e.Healthy = !exhausted && !badActive
	e.Routable = u.Enabled && e.Healthy
	return e
}

func lastActiveFailed(probes []store.Probe) bool {
	for i := len(probes) - 1; i >= 0; i-- {
		if probes[i].Source != "passive" {
			return !probes[i].OK
		}
	}
	return false
}

func consecutiveFailures(probes []store.Probe) int {
	n := 0
	for i := len(probes) - 1; i >= 0 && !probes[i].OK; i-- {
		n++
	}
	return n
}

// averages 返回最近 statWindow 条记录里有数据的首字时间和生成速度的平均值。
func averages(probes []store.Probe) (ttft, tps *float64) {
	recent := probes
	if len(recent) > statWindow {
		recent = recent[len(recent)-statWindow:]
	}
	var tSum, pSum float64
	var tN, pN int
	for _, p := range recent {
		if p.TTFTMS != nil {
			tSum += float64(*p.TTFTMS)
			tN++
		}
		if p.TPS != nil {
			pSum += *p.TPS
			pN++
		}
	}
	if tN > 0 {
		v := tSum / float64(tN)
		ttft = &v
	}
	if pN > 0 {
		v := pSum / float64(pN)
		tps = &v
	}
	return
}

// Entries 返回按优先级排序的上游运行时视图。
func (s *Scheduler) Entries() []Entry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Entry, len(s.entries))
	copy(out, s.entries)
	return out
}

// supports 判断分组能否处理该模型;model 为空表示请求里没有模型,不做限制。
func supports(u *store.Upstream, model string) bool {
	if model == "" {
		return true
	}
	_, ok := u.Serves(model)
	return ok
}

// Pick 返回请求该模型时依次尝试的上游。only 为空时按全局优先级:按档从小到大,档内按权重随机排序;
// 不为空时只用这些上游,严格按给定顺序,不受档位、权重和分时方案影响。
func (s *Scheduler) Pick(model string, only []int64) []*store.Upstream {
	return s.PickPrefer(model, only, 0)
}

// PickPrefer 与 Pick 相同,但全局优先级下,prefer 所在的档里它排在最前面(会话粘性)。
// 档与档之间的先后不变,所以粘性只在同档的上游之间起作用。
func (s *Scheduler) PickPrefer(model string, only []int64, prefer int64) []*store.Upstream {
	s.mu.RLock()
	entries := make([]Entry, len(s.entries))
	copy(entries, s.entries)
	cool := make(map[int64]time.Time, len(s.cooldown))
	for k, v := range s.cooldown {
		cool[k] = v
	}
	active := s.activeLocked(s.now())
	s.mu.RUnlock()

	now := time.Now()
	if len(only) > 0 {
		byID := make(map[int64]Entry, len(entries))
		for _, e := range entries {
			byID[e.ID] = e
		}
		var out []*store.Upstream
		for _, id := range only {
			if e, ok := byID[id]; ok && e.Routable && supports(e.Upstream, model) && !now.Before(cool[id]) {
				out = append(out, e.Upstream)
			}
		}
		return out
	}
	tiers := map[int][]candidate{}
	var order []int
	for _, e := range entries {
		tier, weight, enabled := e.Tier, e.Weight, e.Enabled
		if active != nil { // 分时方案里没有这个上游(比如方案建好之后才添加的)时沿用默认设置
			if r, ok := active.routes[e.ID]; ok {
				tier, weight, enabled = r.Tier, r.Weight, r.Enabled
			}
		}
		if !enabled || !e.Healthy || !supports(e.Upstream, model) || now.Before(cool[e.ID]) {
			continue
		}
		if _, ok := tiers[tier]; !ok {
			order = append(order, tier)
		}
		tiers[tier] = append(tiers[tier], candidate{e.Upstream, max(weight, 1)})
	}
	sort.Ints(order)
	var out []*store.Upstream
	for _, t := range order {
		list := tiers[t]
		for i, c := range list {
			if prefer != 0 && c.u.ID == prefer {
				out = append(out, c.u)
				list = append(append([]candidate(nil), list[:i]...), list[i+1:]...)
				break
			}
		}
		out = append(out, weightedOrder(list)...)
	}
	return out
}

func (s *Scheduler) now() time.Time {
	if s.loc != nil {
		return time.Now().In(s.loc)
	}
	return time.Now()
}

// activeLocked 返回此刻生效的分时方案:按顺序第一个启用且时间段命中的。调用方需持有读锁。
func (s *Scheduler) activeLocked(now time.Time) *schedule {
	for i := range s.schedules {
		sc := &s.schedules[i]
		if sc.Enabled && timewin.Contains(sc.Start, sc.End, "", now) {
			return sc
		}
	}
	return nil
}

// ActiveSchedule 返回此刻生效的分时方案 ID,没有则为 0。
func (s *Scheduler) ActiveSchedule() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sc := s.activeLocked(s.now()); sc != nil {
		return sc.ID
	}
	return 0
}

type candidate struct {
	u      *store.Upstream
	weight int
}

// weightedOrder 按权重不放回地随机抽取,权重越大越可能排在前面。
func weightedOrder(list []candidate) []*store.Upstream {
	rest := append([]candidate(nil), list...)
	out := make([]*store.Upstream, 0, len(rest))
	for len(rest) > 0 {
		total := 0
		for _, c := range rest {
			total += c.weight
		}
		n := rand.IntN(total)
		for i, c := range rest {
			n -= c.weight
			if n < 0 {
				out = append(out, c.u)
				rest = append(rest[:i], rest[i+1:]...)
				break
			}
		}
	}
	return out
}

// MarkFailed 让上游暂时退出调度,避免连续请求都打到故障上游。
func (s *Scheduler) MarkFailed(id int64) {
	s.mu.Lock()
	s.cooldown[id] = time.Now().Add(cooldown)
	s.mu.Unlock()
}

// Models 返回可路由上游提供的模型并集;only 不为空时只统计这些上游。
func (s *Scheduler) Models(only []int64) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	allowed := make(map[int64]bool, len(only))
	for _, id := range only {
		allowed[id] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range s.entries {
		if !e.Routable || (len(only) > 0 && !allowed[e.ID]) {
			continue
		}
		for _, m := range e.ModelNames() {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	sort.Strings(out)
	return out
}

// Run 按间隔重新加载运行时状态。被动统计来自真实请求,需要定期刷新才能反映到调度和管理端。
func (s *Scheduler) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = s.Reload(ctx)
		}
	}
}
