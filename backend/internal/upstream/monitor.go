package upstream

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/lumenapi/lumenapi/internal/store"
)

// 余额、费率和模型列表的刷新间隔;主动探测的间隔由配置决定(默认一分钟)。
const slowInterval = 10 * time.Minute

// maxConcurrent 限制同时对外发出的探测数量。
const maxConcurrent = 8

// Monitor 定时探测上游可用性、刷新模型列表并抓取余额。
// 主动探测(真实发一条极短的对话)可以按上游单独关闭,关闭后只依据真实请求被动统计。
type Monitor struct {
	st            *store.Store
	probeInterval time.Duration
	onChange      func()

	mu     sync.Mutex
	pinged map[int64]time.Time // 分组上次为了产生消费记录而发请求的时间
}

func NewMonitor(st *store.Store, probeInterval time.Duration, onChange func()) *Monitor {
	return &Monitor{st: st, probeInterval: probeInterval, onChange: onChange, pinged: map[int64]time.Time{}}
}

func (m *Monitor) Run(ctx context.Context) {
	m.sweep(ctx, true, true)
	probe := time.NewTicker(m.probeInterval)
	slow := time.NewTicker(slowInterval)
	defer probe.Stop()
	defer slow.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-probe.C:
			m.sweep(ctx, true, false)
		case <-slow.C:
			m.sweep(ctx, false, true)
		}
	}
}

// sweep 并发处理所有上游:probe 做主动探测,slow 刷新模型列表、余额和费率。
func (m *Monitor) sweep(ctx context.Context, probe, slow bool) {
	list, err := m.st.ListUpstreams(ctx)
	if err != nil {
		log.Printf("monitor: list upstreams: %v", err)
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrent)
	if slow {
		m.balances(ctx, list)
	}
	for _, u := range list {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if slow {
				m.RefreshModels(ctx, u)
				m.RatesOne(ctx, u)
			}
			if probe && u.Enabled {
				m.ProbeOne(ctx, u, false)
			}
		}()
	}
	wg.Wait()
	m.onChange()
}

// RefreshModels 请求模型列表,顺便确定接口前缀。成功时保存模型清单和前缀。
func (m *Monitor) RefreshModels(ctx context.Context, u *store.Upstream) Discovery {
	d := Discover(ctx, u.BaseURL, u.APIKey, u.APIPrefix)
	if !d.OK() {
		return d
	}
	if d.Prefix != u.APIPrefix {
		if err := m.st.SetPrefix(ctx, u.ChannelID, d.Prefix); err != nil {
			log.Printf("monitor: save prefix: %v", err)
		} else {
			u.APIPrefix = d.Prefix
		}
	}
	if err := m.st.SetModels(ctx, u.ID, d.Models); err != nil {
		log.Printf("monitor: save models: %v", err)
	} else {
		u.Models = d.Models
	}
	return d
}

// ProbeOne 做一次主动探测并记录结果。upstream 关闭了主动探测时跳过,除非 force(手动刷新)。
// 优先发真实对话以测出首字时间和速度;没有可用模型时退回到只请求模型列表。
func (m *Monitor) ProbeOne(ctx context.Context, u *store.Upstream, force bool) {
	if !u.ActiveProbe && !force {
		return
	}
	if len(u.Models) == 0 {
		m.RefreshModels(ctx, u)
	}
	probe := store.Probe{Source: "active"}
	if model := PickProbeModel(u); model != "" {
		r := ChatProbe(ctx, u, model)
		probe.OK, probe.LatencyMS, probe.TTFTMS, probe.TPS = r.OK, r.LatencyMS, r.TTFTMS, r.TPS
	} else {
		d := m.RefreshModels(ctx, u)
		probe.OK, probe.LatencyMS = d.OK(), d.LatencyMS
	}
	if err := m.st.AddProbe(ctx, u.ID, probe); err != nil {
		log.Printf("monitor: save probe: %v", err)
	}
}

// balances 每个渠道只查询一次余额,用余额来源分组的密钥。
func (m *Monitor) balances(ctx context.Context, list []*store.Upstream) {
	chans, err := m.st.ListChannels(ctx)
	if err != nil {
		log.Printf("monitor: list channels: %v", err)
		return
	}
	byID := make(map[int64]*store.Upstream, len(list))
	for _, u := range list {
		byID[u.ID] = u
	}
	var wg sync.WaitGroup
	for _, c := range chans {
		if c.BalanceGroupID == nil || byID[*c.BalanceGroupID] == nil {
			continue
		}
		u := byID[*c.BalanceGroupID]
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.BalanceOne(ctx, u)
		}()
	}
	wg.Wait()
}

// BalanceOne 用一个分组的密钥抓取所属渠道的余额,失败时保留上一次成功的金额并记录原因。
func (m *Monitor) BalanceOne(ctx context.Context, u *store.Upstream) {
	b, err := FetchBalance(ctx, u)
	if errors.Is(err, errNoScript) {
		return
	}
	if err != nil {
		_ = m.st.SetBalance(ctx, u.ChannelID, nil, false, err.Error())
		return
	}
	var remaining *float64
	if !b.Unlimited {
		remaining = &b.Remaining
	}
	_ = m.st.SetBalance(ctx, u.ChannelID, remaining, b.Unlimited, "")
}

// pingEvery 是同一个分组两次自动发请求(为了产生消费记录)的最短间隔。
// 站点关了消费日志时发多少次都读不到,不能每轮都发。
const pingEvery = time.Hour

// RatesOne 为开启自动获取的上游更新时段费率,失败时保留旧费率并记录原因。后台定时刷新用它。
func (m *Monitor) RatesOne(ctx context.Context, u *store.Upstream) { m.ratesOne(ctx, u, false) }

// ratesOne 的 force 表示用户主动操作(新增、手动刷新、保存):不受 pingEvery 限制。
func (m *Monitor) ratesOne(ctx context.Context, u *store.Upstream, force bool) {
	if u.RateMode != "auto" {
		return
	}
	m.mu.Lock()
	mayPing := force || time.Since(m.pinged[u.ID]) >= pingEvery
	m.mu.Unlock()
	rates, pinged, err := FetchRatesAuto(ctx, u, mayPing)
	if pinged {
		m.mu.Lock()
		m.pinged[u.ID] = time.Now()
		m.mu.Unlock()
	}
	if err != nil {
		_ = m.st.SetRates(ctx, u.ID, nil, err.Error())
		return
	}
	_ = m.st.SetRates(ctx, u.ID, rates, "")
}

// Refresh 对一个上游做一次完整的刷新(模型列表与前缀、探测、余额、费率),供新增和手动刷新使用。
func (m *Monitor) Refresh(ctx context.Context, id int64) {
	u, err := m.st.GetUpstream(ctx, id)
	if err != nil {
		return
	}
	m.RefreshModels(ctx, u)
	m.ProbeOne(ctx, u, true)
	m.RefreshBalance(ctx, u.ChannelID)
	m.ratesOne(ctx, u, true)
	m.onChange()
}

// RefreshRates 只重新获取一个分组的自动费率,不探测也不查余额。编辑分组后用它,
// 避免为了更新倍率而强制发一次真实对话(上游慢时要等很久)。
func (m *Monitor) RefreshRates(ctx context.Context, id int64) {
	u, err := m.st.GetUpstream(ctx, id)
	if err != nil {
		return
	}
	m.ratesOne(ctx, u, true)
	m.onChange()
}

// RefreshBalance 重新查询一个渠道的余额,用它的余额来源分组的密钥。
func (m *Monitor) RefreshBalance(ctx context.Context, channelID int64) {
	c, err := m.st.GetChannel(ctx, channelID)
	if err != nil || c.BalanceGroupID == nil {
		return
	}
	if g, err := m.st.GetUpstream(ctx, *c.BalanceGroupID); err == nil {
		m.BalanceOne(ctx, g)
	}
}
