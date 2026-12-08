package store

import (
	"context"
	"time"
)

type Price struct {
	Model     string  `json:"model"`
	InputPerM float64 `json:"input_per_m"`
	OutPerM   float64 `json:"output_per_m"`
	// 缓存读、写单价;为 nil 时按输入单价计
	CacheReadPerM  *float64 `json:"cache_read_per_m"`
	CacheWritePerM *float64 `json:"cache_write_per_m"`
	// Source 是 manual 或 models.dev;手动定价不会被同步覆盖
	Source string `json:"source"`
	// 官方参考价,用来计算"标准消耗";没同步过的模型为 nil,此时以上面的单价为标准
	RefInputPerM      *float64 `json:"ref_input_per_m"`
	RefOutPerM        *float64 `json:"ref_output_per_m"`
	RefCacheReadPerM  *float64 `json:"ref_cache_read_per_m"`
	RefCacheWritePerM *float64 `json:"ref_cache_write_per_m"`
}

const priceCols = `model, input_per_m::float8, output_per_m::float8, cache_read_per_m::float8, cache_write_per_m::float8, source,
	ref_input_per_m::float8, ref_output_per_m::float8, ref_cache_read_per_m::float8, ref_cache_write_per_m::float8`

func scanPrice(row scanner) (Price, error) {
	var p Price
	err := row.Scan(&p.Model, &p.InputPerM, &p.OutPerM, &p.CacheReadPerM, &p.CacheWritePerM, &p.Source,
		&p.RefInputPerM, &p.RefOutPerM, &p.RefCacheReadPerM, &p.RefCacheWritePerM)
	return p, err
}

func (s *Store) ListPrices(ctx context.Context) ([]Price, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+priceCols+` FROM model_prices ORDER BY model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Price{}
	for rows.Next() {
		p, err := scanPrice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPrice 手动定价:标记为 manual,保留已有的官方参考价。
func (s *Store) SetPrice(ctx context.Context, p Price) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO model_prices (model, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, source) VALUES ($1, $2, $3, $4, $5, 'manual')
		ON CONFLICT (model) DO UPDATE SET input_per_m = EXCLUDED.input_per_m, output_per_m = EXCLUDED.output_per_m,
			cache_read_per_m = EXCLUDED.cache_read_per_m, cache_write_per_m = EXCLUDED.cache_write_per_m, source = 'manual'`,
		p.Model, p.InputPerM, p.OutPerM, p.CacheReadPerM, p.CacheWritePerM)
	return err
}

// SyncPrice 写入来自 models.dev 的官方价,单价与参考价都取官方价。
// 已经手动定价的模型不会被覆盖,此时返回 false。
func (s *Store) SyncPrice(ctx context.Context, p Price) (bool, error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO model_prices (model, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, source,
			ref_input_per_m, ref_output_per_m, ref_cache_read_per_m, ref_cache_write_per_m)
		VALUES ($1, $2, $3, $4, $5, 'models.dev', $2, $3, $4, $5)
		ON CONFLICT (model) DO UPDATE SET input_per_m = EXCLUDED.input_per_m, output_per_m = EXCLUDED.output_per_m,
			cache_read_per_m = EXCLUDED.cache_read_per_m, cache_write_per_m = EXCLUDED.cache_write_per_m,
			ref_input_per_m = EXCLUDED.ref_input_per_m, ref_output_per_m = EXCLUDED.ref_output_per_m,
			ref_cache_read_per_m = EXCLUDED.ref_cache_read_per_m, ref_cache_write_per_m = EXCLUDED.ref_cache_write_per_m
		WHERE model_prices.source = 'models.dev'`,
		p.Model, p.InputPerM, p.OutPerM, p.CacheReadPerM, p.CacheWritePerM)
	return err == nil && tag.RowsAffected() > 0, err
}

func (s *Store) DeletePrice(ctx context.Context, model string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM model_prices WHERE model = $1`, model)
	return err
}

// PriceFor 返回模型单价,没有专属价时回退到 '*' 兜底价,都没有则为 nil。
func (s *Store) PriceFor(ctx context.Context, model string) (*Price, error) {
	p, err := scanPrice(s.pool.QueryRow(ctx, `SELECT `+priceCols+` FROM model_prices
		WHERE model IN ($1, '*') ORDER BY (model = '*') LIMIT 1`, model))
	if err != nil {
		if e := notFound(err); e == ErrNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

type UsageLog struct {
	UserID       int64
	KeyID        int64
	UpstreamID   int64
	Model        string
	Protocol     string
	InputTokens  int64
	OutputTokens int64
	CacheRead    int64
	CacheWrite   int64
	Multiplier   float64
	// StandardCost 是同样的 token 按官方价计的消耗,不含上游倍率
	StandardCost float64
	Status       int
	LatencyMS    int
	TTFTMS       *int
	TPS          *float64
}

func (s *Store) AddUsage(ctx context.Context, l UsageLog) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO usage_logs (user_id, key_id, upstream_id, model, protocol, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, multiplier, standard_cost, status, latency_ms, ttft_ms, tps)
		VALUES ($1, NULLIF($2, 0), NULLIF($3, 0), $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		l.UserID, l.KeyID, l.UpstreamID, l.Model, l.Protocol, l.InputTokens, l.OutputTokens, l.CacheRead, l.CacheWrite, l.Multiplier, l.StandardCost, l.Status, l.LatencyMS, l.TTFTMS, l.TPS)
	return err
}

type DayCost struct {
	Day      time.Time `json:"day"`
	Standard float64   `json:"standard"`
}

// DailyCost 返回最近 days 天(含今天)的每日标准消耗。
func (s *Store) DailyCost(ctx context.Context, userID int64, days int, loc *time.Location) ([]DayCost, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d::date, coalesce(sum(l.standard_cost), 0)::float8
		FROM generate_series((now() AT TIME ZONE $3)::date - ($2::int - 1), (now() AT TIME ZONE $3)::date, interval '1 day') d
		LEFT JOIN usage_logs l ON (l.created_at AT TIME ZONE $3)::date = d::date AND l.user_id = $1
		GROUP BY d ORDER BY d`, userID, days, loc.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DayCost{}
	for rows.Next() {
		var d DayCost
		if err := rows.Scan(&d.Day, &d.Standard); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type UsageRow struct {
	ID           int64     `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	Upstream     string    `json:"upstream,omitempty"`
	Model        string    `json:"model"`
	Protocol     string    `json:"protocol"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	CacheRead    int64     `json:"cache_read_tokens"`
	CacheWrite   int64     `json:"cache_write_tokens"`
	Multiplier   float64   `json:"multiplier"`
	StandardCost float64   `json:"standard_cost"`
	Status       int       `json:"status"`
	LatencyMS    int       `json:"latency_ms"`
	TTFTMS       *int      `json:"ttft_ms"`
	TPS          *float64  `json:"tps"`
}

// ListUsage 分页返回用量明细,新的在前。
func (s *Store) ListUsage(ctx context.Context, userID int64, limit, offset int) ([]UsageRow, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM usage_logs WHERE user_id = $1`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT l.id, l.created_at, coalesce(up.name, ''), l.model, l.protocol, l.input_tokens, l.output_tokens,
			l.cache_read_tokens, l.cache_write_tokens, l.multiplier, l.standard_cost::float8, l.status, l.latency_ms, l.ttft_ms, l.tps
		FROM usage_logs l LEFT JOIN upstreams up ON up.id = l.upstream_id
		WHERE l.user_id = $1 ORDER BY l.id DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []UsageRow{}
	for rows.Next() {
		var r UsageRow
		if err := rows.Scan(&r.ID, &r.CreatedAt, &r.Upstream, &r.Model, &r.Protocol, &r.InputTokens, &r.OutputTokens,
			&r.CacheRead, &r.CacheWrite, &r.Multiplier, &r.StandardCost, &r.Status, &r.LatencyMS, &r.TTFTMS, &r.TPS); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// TodayStats 是今天的请求概况:请求数、平均首字时间与生成速度。
type TodayStats struct {
	Requests int     `json:"requests"`
	TTFTMS   float64 `json:"avg_ttft_ms"`
	TPS      float64 `json:"avg_tps"`
}

// TodayServiceStats 统计今天的请求。
func (s *Store) TodayServiceStats(ctx context.Context, userID int64, loc *time.Location) (TodayStats, error) {
	var st TodayStats
	err := s.pool.QueryRow(ctx, `
		SELECT count(*), coalesce(avg(ttft_ms), 0)::float8, coalesce(avg(tps), 0)::float8
		FROM usage_logs WHERE user_id = $2 AND (created_at AT TIME ZONE $1)::date = (now() AT TIME ZONE $1)::date`, loc.String(), userID).Scan(&st.Requests, &st.TTFTMS, &st.TPS)
	return st, err
}
