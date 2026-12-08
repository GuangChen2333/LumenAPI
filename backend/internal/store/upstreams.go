package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrChannelNeedsGroup 表示渠道至少要有一个分组。
var ErrChannelNeedsGroup = errors.New("渠道至少需要一个分组")

// ActiveModels 是实际参与调度的模型:探测到的模型去掉管理员取消勾选的。
func (u *Upstream) ActiveModels() []string {
	if len(u.DisabledModels) == 0 {
		return u.Models
	}
	off := make(map[string]bool, len(u.DisabledModels))
	for _, m := range u.DisabledModels {
		off[m] = true
	}
	out := make([]string, 0, len(u.Models))
	for _, m := range u.Models {
		if !off[m] {
			out = append(out, m)
		}
	}
	return out
}

// Serves 判断这个分组能否处理客户端请求的模型,并给出发往上游时应使用的模型名。
// 别名优先于同名的真实模型;别名指向的模型要在可用模型里,尚未探测到模型清单时不做限制。
func (u *Upstream) Serves(model string) (real string, ok bool) {
	active := u.ActiveModels()
	if target, mapped := u.ModelMap[model]; mapped && (len(u.Models) == 0 || contains(active, target)) {
		return target, true
	}
	if len(u.Models) == 0 || contains(active, model) {
		return model, true
	}
	return "", false
}

// ModelNames 是这个分组对客户端提供的模型名:可用模型加上别名。
func (u *Upstream) ModelNames() []string {
	out := append([]string(nil), u.ActiveModels()...)
	for alias, target := range u.ModelMap {
		if !contains(out, alias) && (len(u.Models) == 0 || contains(u.ActiveModels(), target)) {
			out = append(out, alias)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

type RateWindow struct {
	Label      string  `json:"label"`
	Start      string  `json:"start"` // HH:MM
	End        string  `json:"end"`   // HH:MM,早于 start 表示跨天
	Multiplier float64 `json:"multiplier"`
	// Timezone 为空时使用服务器时区;自动获取的费率按上游声明的时区判断
	Timezone string `json:"timezone,omitempty"`
}

// Channel 是一个站点:地址、类型和余额。余额用 BalanceGroupID 指向的分组的密钥查询。
type Channel struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
	// APIPrefix 是探测出的接口前缀:/v1 或空(接口直接挂在地址下)
	APIPrefix        string     `json:"api_prefix"`
	Website          string     `json:"website"`
	Note             string     `json:"note"`
	QuotaPerUnit     float64    `json:"quota_per_unit"`
	BalanceScript    string     `json:"balance_script"`
	BalanceGroupID   *int64     `json:"balance_group_id"`
	Balance          *float64   `json:"balance"`
	BalanceUnlimited bool       `json:"balance_unlimited"`
	BalanceAt        *time.Time `json:"balance_at"`
	BalanceError     string     `json:"balance_error"`
	Groups           []int64    `json:"groups"`
	// AccountToken 和 AccountUserID 是 new-api 账号的访问令牌与用户 ID,用来查账号余额。
	// 令牌不返回给前端,只告诉它有没有设置;更新时留空表示不修改,ClearAccountToken 表示清除。
	AccountToken      string `json:"-"`
	AccountUserID     string `json:"account_user_id"`
	HasAccountToken   bool   `json:"has_account_token"`
	ClearAccountToken bool   `json:"-"`
}

// Upstream 是渠道下的一个分组。渠道的地址、类型、余额等字段读取时一并带出,
// 调度和请求转发把它当作一个完整的上游使用。
type Upstream struct {
	ID        int64  `json:"id"`
	ChannelID int64  `json:"channel_id"`
	Name      string `json:"name"`
	// 以下来自所属渠道
	ChannelName string `json:"channel_name"`
	// Label 是给人看的名称:始终是"渠道 · 分组"
	Label            string     `json:"label"`
	Kind             string     `json:"kind"`
	BaseURL          string     `json:"base_url"`
	APIPrefix        string     `json:"api_prefix"`
	Website          string     `json:"website"`
	Note             string     `json:"note"`
	QuotaPerUnit     float64    `json:"quota_per_unit"`
	BalanceScript    string     `json:"balance_script"`
	Balance          *float64   `json:"balance"`
	BalanceUnlimited bool       `json:"balance_unlimited"`
	BalanceAt        *time.Time `json:"balance_at"`
	BalanceError     string     `json:"balance_error"`
	AccountToken     string     `json:"-"`
	AccountUserID    string     `json:"-"`
	// 以下属于分组自己
	APIKey  string   `json:"-"`
	Enabled bool     `json:"enabled"`
	Tier    int      `json:"tier"`
	Weight  int      `json:"weight"`
	Models  []string `json:"models"`
	// DisabledModels 是管理员取消勾选的模型,不参与调度、不出现在模型列表里
	DisabledModels []string `json:"disabled_models"`
	// ModelMap 是别名到上游真实模型名的映射
	ModelMap    map[string]string `json:"model_map"`
	ActiveProbe bool              `json:"active_probe"`
	// ProbeModel 为空时自动挑一个便宜的模型做探测
	ProbeModel string `json:"probe_model"`
	// FlatMultiplier 是"不分时"模式下全天统一的费率倍数
	FlatMultiplier float64      `json:"flat_multiplier"`
	RateMode       string       `json:"rate_mode"`
	Rates          []RateWindow `json:"rates"`
	RateAt         *time.Time   `json:"rate_at"`
	RateError      string       `json:"rate_error"`
}

const upstreamCols = `g.id, g.channel_id, g.name, c.name, c.kind, c.base_url, c.api_prefix, c.website, c.note, c.quota_per_unit, c.balance_script,
	c.balance, c.balance_unlimited, c.balance_at, c.balance_error, c.account_token, c.account_user_id,
	g.api_key, g.enabled, g.tier, g.weight, g.models, g.disabled_models, g.active_probe, g.probe_model, g.flat_multiplier,
	g.rate_mode, g.rates, g.rate_at, g.rate_error, g.model_map`

const upstreamFrom = ` FROM upstreams g JOIN channels c ON c.id = g.channel_id`

type scanner interface{ Scan(dest ...any) error }

func scanUpstream(row scanner) (*Upstream, error) {
	var u Upstream
	var rates, modelMap []byte
	if err := row.Scan(&u.ID, &u.ChannelID, &u.Name, &u.ChannelName, &u.Kind, &u.BaseURL, &u.APIPrefix, &u.Website, &u.Note, &u.QuotaPerUnit, &u.BalanceScript,
		&u.Balance, &u.BalanceUnlimited, &u.BalanceAt, &u.BalanceError, &u.AccountToken, &u.AccountUserID,
		&u.APIKey, &u.Enabled, &u.Tier, &u.Weight, &u.Models, &u.DisabledModels, &u.ActiveProbe, &u.ProbeModel, &u.FlatMultiplier,
		&u.RateMode, &rates, &u.RateAt, &u.RateError, &modelMap); err != nil {
		return nil, notFound(err)
	}
	u.Label = u.ChannelName + " · " + u.Name
	if err := json.Unmarshal(rates, &u.Rates); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(modelMap, &u.ModelMap); err != nil {
		return nil, err
	}
	if u.ModelMap == nil {
		u.ModelMap = map[string]string{}
	}
	if u.Rates == nil {
		u.Rates = []RateWindow{}
	}
	return &u, nil
}

// ListUpstreams 返回所有分组,按档位排序。
func (s *Store) ListUpstreams(ctx context.Context) ([]*Upstream, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+upstreamCols+upstreamFrom+` ORDER BY g.tier, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Upstream{}
	for rows.Next() {
		u, err := scanUpstream(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) GetUpstream(ctx context.Context, id int64) (*Upstream, error) {
	return scanUpstream(s.pool.QueryRow(ctx, `SELECT `+upstreamCols+upstreamFrom+` WHERE g.id = $1`, id))
}

const channelCols = `c.id, c.name, c.kind, c.base_url, c.api_prefix, c.website, c.note, c.quota_per_unit, c.balance_script, c.balance_group_id,
	c.balance, c.balance_unlimited, c.balance_at, c.balance_error, c.account_token, c.account_user_id,
	coalesce((SELECT array_agg(g.id ORDER BY g.id) FROM upstreams g WHERE g.channel_id = c.id), '{}')`

func scanChannel(row scanner) (*Channel, error) {
	var c Channel
	if err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.BaseURL, &c.APIPrefix, &c.Website, &c.Note, &c.QuotaPerUnit, &c.BalanceScript, &c.BalanceGroupID,
		&c.Balance, &c.BalanceUnlimited, &c.BalanceAt, &c.BalanceError, &c.AccountToken, &c.AccountUserID, &c.Groups); err != nil {
		return nil, notFound(err)
	}
	c.HasAccountToken = c.AccountToken != ""
	return &c, nil
}

func (s *Store) ListChannels(ctx context.Context) ([]*Channel, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+channelCols+` FROM channels c ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Channel{}
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChannel(ctx context.Context, id int64) (*Channel, error) {
	return scanChannel(s.pool.QueryRow(ctx, `SELECT `+channelCols+` FROM channels c WHERE c.id = $1`, id))
}

// insertGroup 在渠道下新增一个分组,默认排在最后一档。
func insertGroup(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, channelID int64, g *Upstream) (int64, error) {
	rates, _ := json.Marshal(g.Rates)
	modelMap, _ := json.Marshal(nonNilMap(g.ModelMap))
	var id int64
	err := q.QueryRow(ctx, `
		INSERT INTO upstreams (channel_id, name, api_key, rate_mode, rates, flat_multiplier, disabled_models, active_probe, probe_model, model_map, tier)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, (SELECT coalesce(max(tier), 0) + 1 FROM upstreams))
		RETURNING id`, channelID, g.Name, g.APIKey, g.RateMode, rates, g.FlatMultiplier, nonNil(g.DisabledModels), g.ActiveProbe, g.ProbeModel, modelMap).Scan(&id)
	return id, err
}

// CreateChannel 新建渠道和它的第一个分组,余额用这个分组的密钥查询。
func (s *Store) CreateChannel(ctx context.Context, c *Channel, first *Upstream) (*Channel, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO channels (name, kind, base_url, website, note, quota_per_unit, balance_script, account_token, account_user_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
			c.Name, c.Kind, c.BaseURL, c.Website, c.Note, c.QuotaPerUnit, c.BalanceScript, c.AccountToken, c.AccountUserID).Scan(&id); err != nil {
			return err
		}
		gid, err := insertGroup(ctx, tx, id, first)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE channels SET balance_group_id = $2 WHERE id = $1`, id, gid)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetChannel(ctx, id)
}

// UpdateChannel 更新渠道的可编辑字段。地址变化时把接口前缀重置为 /v1,由下一次探测重新判断。
// 余额来源分组必须属于这个渠道。
func (s *Store) UpdateChannel(ctx context.Context, c *Channel) (*Channel, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE channels SET name = $2, kind = $3,
			api_prefix = CASE WHEN base_url <> $4 THEN '/v1' ELSE api_prefix END, base_url = $4,
			website = $5, note = $6, quota_per_unit = $7, balance_script = $8,
			balance_group_id = CASE WHEN EXISTS (SELECT 1 FROM upstreams WHERE id = $9 AND channel_id = $1) THEN $9 ELSE balance_group_id END,
			account_user_id = $10,
			account_token = CASE WHEN $11 THEN '' WHEN $12 = '' THEN account_token ELSE $12 END
		WHERE id = $1`, c.ID, c.Name, c.Kind, c.BaseURL, c.Website, c.Note, c.QuotaPerUnit, c.BalanceScript, c.BalanceGroupID,
		c.AccountUserID, c.ClearAccountToken, c.AccountToken)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetChannel(ctx, c.ID)
}

// DeleteChannel 删除渠道及其全部分组。
func (s *Store) DeleteChannel(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM channels WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// CreateGroup 在已有渠道下添加一个分组。
func (s *Store) CreateGroup(ctx context.Context, channelID int64, g *Upstream) (*Upstream, error) {
	if _, err := s.GetChannel(ctx, channelID); err != nil {
		return nil, err
	}
	id, err := insertGroup(ctx, s.pool, channelID, g)
	if err != nil {
		return nil, err
	}
	return s.GetUpstream(ctx, id)
}

// UpdateGroup 更新分组的可编辑字段;apiKey 为空时保持原密钥。
func (s *Store) UpdateGroup(ctx context.Context, g *Upstream, apiKey string) (*Upstream, error) {
	rates, _ := json.Marshal(g.Rates)
	modelMap, _ := json.Marshal(nonNilMap(g.ModelMap))
	tag, err := s.pool.Exec(ctx, `
		UPDATE upstreams SET name = $2, rate_mode = $3, rates = $4, flat_multiplier = $5, disabled_models = $6,
			active_probe = $7, probe_model = $8, model_map = $10, api_key = CASE WHEN $9 = '' THEN api_key ELSE $9 END
		WHERE id = $1`, g.ID, g.Name, g.RateMode, rates, g.FlatMultiplier, nonNil(g.DisabledModels), g.ActiveProbe, g.ProbeModel, apiKey, modelMap)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetUpstream(ctx, g.ID)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// SetPrefix 保存探测出的接口前缀(属于渠道)。
func (s *Store) SetPrefix(ctx context.Context, channelID int64, prefix string) error {
	_, err := s.pool.Exec(ctx, `UPDATE channels SET api_prefix = $2 WHERE id = $1`, channelID, prefix)
	return err
}

// DeleteGroup 删除一个分组。渠道的最后一个分组不能删除;若它是余额来源,改由编号最小的其余分组承担。
func (s *Store) DeleteGroup(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var channelID int64
		if err := tx.QueryRow(ctx, `SELECT channel_id FROM upstreams WHERE id = $1 FOR UPDATE`, id).Scan(&channelID); err != nil {
			return notFound(err)
		}
		var heir *int64
		if err := tx.QueryRow(ctx, `SELECT min(id) FROM upstreams WHERE channel_id = $1 AND id <> $2`, channelID, id).Scan(&heir); err != nil {
			return err
		}
		if heir == nil {
			return ErrChannelNeedsGroup
		}
		if _, err := tx.Exec(ctx, `UPDATE channels SET balance_group_id = $2 WHERE id = $1 AND balance_group_id = $3`, channelID, *heir, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM upstreams WHERE id = $1`, id)
		return err
	})
}

type Route struct {
	UpstreamID int64 `json:"upstream_id"`
	Weight     int   `json:"weight"`
	Enabled    bool  `json:"enabled"`
}

// SetPriority 按档的顺序写入优先级,tiers[0] 为第 1 档。
func (s *Store) SetPriority(ctx context.Context, tiers [][]Route) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for i, tier := range tiers {
		for _, r := range tier {
			w := r.Weight
			if w < 1 {
				w = 1
			}
			if _, err := tx.Exec(ctx, `UPDATE upstreams SET tier = $1, weight = $2, enabled = $3 WHERE id = $4`, i+1, w, r.Enabled, r.UpstreamID); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

// SetBalance 保存渠道余额;失败时保留上一次成功的金额。
func (s *Store) SetBalance(ctx context.Context, channelID int64, balance *float64, unlimited bool, errMsg string) error {
	if errMsg != "" {
		_, err := s.pool.Exec(ctx, `UPDATE channels SET balance_error = $2 WHERE id = $1`, channelID, errMsg)
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE channels SET balance = $2, balance_unlimited = $3, balance_at = now(), balance_error = '' WHERE id = $1`, channelID, balance, unlimited)
	return err
}

// SetRates 保存自动获取的分组时段费率;失败时保留原有费率,只记录原因。
func (s *Store) SetRates(ctx context.Context, id int64, rates []RateWindow, errMsg string) error {
	if errMsg != "" {
		_, err := s.pool.Exec(ctx, `UPDATE upstreams SET rate_error = $2 WHERE id = $1`, id, errMsg)
		return err
	}
	raw, _ := json.Marshal(rates)
	_, err := s.pool.Exec(ctx, `UPDATE upstreams SET rates = $2, rate_at = now(), rate_error = '' WHERE id = $1`, id, raw)
	return err
}

func (s *Store) SetModels(ctx context.Context, id int64, models []string) error {
	_, err := s.pool.Exec(ctx, `UPDATE upstreams SET models = $2 WHERE id = $1`, id, models)
	return err
}

// Probe 是一次可用性记录:来自主动探测(source=active)或真实请求(source=passive)。
type Probe struct {
	OK        bool
	LatencyMS int
	// TTFTMS 是首字时间,TPS 是生成速度;非流式或输出太短时为 nil
	TTFTMS *int
	TPS    *float64
	Source string
	At     time.Time
}

const keepProbes = 200

func (s *Store) AddProbe(ctx context.Context, id int64, p Probe) error {
	if p.Source == "" {
		p.Source = "active"
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO probes (upstream_id, ok, latency_ms, ttft_ms, tps, source) VALUES ($1, $2, $3, $4, $5, $6)`,
		id, p.OK, p.LatencyMS, p.TTFTMS, p.TPS, p.Source); err != nil {
		return err
	}
	// 只保留最近 keepProbes 条
	_, err := s.pool.Exec(ctx, `DELETE FROM probes WHERE upstream_id = $1 AND id < (SELECT id FROM probes WHERE upstream_id = $1 ORDER BY id DESC OFFSET $2 LIMIT 1)`, id, keepProbes-1)
	return err
}

// RecentProbes 返回每个上游最近的记录,按时间从旧到新。
func (s *Store) RecentProbes(ctx context.Context) (map[int64][]Probe, error) {
	rows, err := s.pool.Query(ctx, `SELECT upstream_id, ok, latency_ms, ttft_ms, tps, source, created_at FROM probes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Probe{}
	for rows.Next() {
		var id int64
		var p Probe
		if err := rows.Scan(&id, &p.OK, &p.LatencyMS, &p.TTFTMS, &p.TPS, &p.Source, &p.At); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}
