package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// PluginMatch 限定插件作用的请求;空列表表示不限。
type PluginMatch struct {
	Keys      []int64  `json:"keys"`
	Models    []string `json:"models"`
	Protocols []string `json:"protocols"`
	// Groups 是分组 ID。分组在调度之后才确定,只有选出上游之后的钩子能按它过滤
	Groups []int64 `json:"groups"`
}

type Plugin struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Note      string          `json:"note"`
	Source    string          `json:"source"`
	Enabled   bool            `json:"enabled"`
	Position  int             `json:"position"`
	Config    json.RawMessage `json:"config"`
	Match     PluginMatch     `json:"match"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type PluginLog struct {
	ID        int64     `json:"id"`
	PluginID  int64     `json:"plugin_id"`
	Hook      string    `json:"hook"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

const pluginCols = `id, name, note, source, enabled, position, config, match, updated_at`

func scanPlugin(row pgx.Row) (*Plugin, error) {
	var p Plugin
	var match []byte
	if err := row.Scan(&p.ID, &p.Name, &p.Note, &p.Source, &p.Enabled, &p.Position, &p.Config, &match, &p.UpdatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(match, &p.Match)
	return &p, nil
}

func (s *Store) ListPlugins(ctx context.Context) ([]Plugin, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+pluginCols+` FROM plugins ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Plugin{}
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) GetPlugin(ctx context.Context, id int64) (*Plugin, error) {
	return scanPlugin(s.pool.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE id = $1`, id))
}

func (s *Store) CreatePlugin(ctx context.Context, p *Plugin) (*Plugin, error) {
	return scanPlugin(s.pool.QueryRow(ctx, `
		INSERT INTO plugins (name, note, source, enabled, config, match, position)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE((SELECT MAX(position) + 1 FROM plugins), 0))
		RETURNING `+pluginCols, p.Name, p.Note, p.Source, p.Enabled, jsonOr(p.Config, "{}"), matchJSON(p.Match)))
}

func (s *Store) UpdatePlugin(ctx context.Context, p *Plugin) (*Plugin, error) {
	return scanPlugin(s.pool.QueryRow(ctx, `
		UPDATE plugins SET name = $2, note = $3, source = $4, enabled = $5, config = $6, match = $7, updated_at = now()
		WHERE id = $1 RETURNING `+pluginCols, p.ID, p.Name, p.Note, p.Source, p.Enabled, jsonOr(p.Config, "{}"), matchJSON(p.Match)))
}

func (s *Store) DeletePlugin(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM plugins WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ReorderPlugins 按给定顺序重写 position,未出现的插件排在最后并保持原相对顺序。
func (s *Store) ReorderPlugins(ctx context.Context, ids []int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for i, id := range ids {
		if _, err := tx.Exec(ctx, `UPDATE plugins SET position = $2 WHERE id = $1`, id, i); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE plugins SET position = position + $1 WHERE id <> ALL($2)`, len(ids), ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

const maxPluginLogs = 200

// AddPluginLogs 写入一批日志,并把该插件的日志裁剪到最近 maxPluginLogs 条。
func (s *Store) AddPluginLogs(ctx context.Context, logs []PluginLog) error {
	if len(logs) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	seen := map[int64]bool{}
	for _, l := range logs {
		// 日志是攒着批量写的,期间插件可能已被删除,跳过它们而不是让整批失败
		b.Queue(`INSERT INTO plugin_logs (plugin_id, hook, level, message) SELECT $1, $2, $3, $4 WHERE EXISTS (SELECT 1 FROM plugins WHERE id = $1)`, l.PluginID, l.Hook, l.Level, l.Message)
		seen[l.PluginID] = true
	}
	for id := range seen {
		b.Queue(`DELETE FROM plugin_logs WHERE plugin_id = $1 AND id NOT IN (SELECT id FROM plugin_logs WHERE plugin_id = $1 ORDER BY id DESC LIMIT $2)`, id, maxPluginLogs)
	}
	res := s.pool.SendBatch(ctx, b)
	defer res.Close()
	for i := 0; i < len(logs)+len(seen); i++ {
		if _, err := res.Exec(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) PluginLogs(ctx context.Context, pluginID int64, limit int) ([]PluginLog, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, plugin_id, hook, level, message, created_at FROM plugin_logs WHERE plugin_id = $1 ORDER BY id DESC LIMIT $2`, pluginID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginLog{}
	for rows.Next() {
		var l PluginLog
		if err := rows.Scan(&l.ID, &l.PluginID, &l.Hook, &l.Level, &l.Message, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) ClearPluginLogs(ctx context.Context, pluginID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM plugin_logs WHERE plugin_id = $1`, pluginID)
	return err
}

func jsonOr(raw json.RawMessage, def string) []byte {
	if len(raw) == 0 {
		return []byte(def)
	}
	return raw
}

func matchJSON(m PluginMatch) []byte {
	if m.Keys == nil {
		m.Keys = []int64{}
	}
	if m.Models == nil {
		m.Models = []string{}
	}
	if m.Protocols == nil {
		m.Protocols = []string{}
	}
	if m.Groups == nil {
		m.Groups = []int64{}
	}
	b, _ := json.Marshal(m)
	return b
}

// KVItem 是插件键值存储里的一项。ExpiresAt 为 nil 表示不过期。
type KVItem struct {
	Value     json.RawMessage
	ExpiresAt *time.Time
}

// LoadPluginKV 读出一个插件所有未过期的键值。
func (s *Store) LoadPluginKV(ctx context.Context, pluginID int64) (map[string]KVItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, value, expires_at FROM plugin_kv WHERE plugin_id = $1 AND (expires_at IS NULL OR expires_at > now())`, pluginID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]KVItem{}
	for rows.Next() {
		var k string
		var it KVItem
		if err := rows.Scan(&k, &it.Value, &it.ExpiresAt); err != nil {
			return nil, err
		}
		out[k] = it
	}
	return out, rows.Err()
}

// SavePluginKV 在一个事务里写入变更并删除指定的键。
func (s *Store) SavePluginKV(ctx context.Context, pluginID int64, set map[string]KVItem, del []string) error {
	if len(set) == 0 && len(del) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for k, it := range set {
			if _, err := tx.Exec(ctx, `
				INSERT INTO plugin_kv (plugin_id, key, value, expires_at) VALUES ($1, $2, $3, $4)
				ON CONFLICT (plugin_id, key) DO UPDATE SET value = EXCLUDED.value, expires_at = EXCLUDED.expires_at`,
				pluginID, k, []byte(it.Value), it.ExpiresAt); err != nil {
				return err
			}
		}
		if len(del) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_kv WHERE plugin_id = $1 AND key = ANY($2)`, pluginID, del); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearPluginKV 清空一个插件的全部键值。
func (s *Store) ClearPluginKV(ctx context.Context, pluginID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM plugin_kv WHERE plugin_id = $1`, pluginID)
	return err
}
