package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type APIKey struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	Key     string  `json:"key"`
	Enabled bool    `json:"enabled"`
	Spend   float64 `json:"spend"`
	// UpstreamIDs 是密钥自己选的上游,按尝试顺序排列;为空表示使用全局优先级
	UpstreamIDs []int64    `json:"upstream_ids"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (s *Store) ListKeys(ctx context.Context, userID int64) ([]APIKey, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT k.id, k.name, k.key, k.enabled, coalesce(sum(l.standard_cost), 0)::float8, k.last_used_at, k.created_at,
			coalesce((SELECT array_agg(r.upstream_id ORDER BY r.position) FROM key_routes r WHERE r.key_id = k.id), '{}')
		FROM api_keys k LEFT JOIN usage_logs l ON l.key_id = k.id
		WHERE k.user_id = $1 GROUP BY k.id ORDER BY k.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.Name, &k.Key, &k.Enabled, &k.Spend, &k.LastUsedAt, &k.CreatedAt, &k.UpstreamIDs); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func saveRoutes(ctx context.Context, tx pgx.Tx, keyID int64, upstreamIDs []int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM key_routes WHERE key_id = $1`, keyID); err != nil {
		return err
	}
	for i, uid := range upstreamIDs {
		// 只写入确实存在的上游;重复的 ID 只保留第一次出现的位置
		if _, err := tx.Exec(ctx, `INSERT INTO key_routes (key_id, upstream_id, position) SELECT $1, id, $3 FROM upstreams WHERE id = $2 ON CONFLICT DO NOTHING`, keyID, uid, i); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateKey(ctx context.Context, userID int64, name, key string, upstreamIDs []int64) (*APIKey, error) {
	var k APIKey
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO api_keys (user_id, name, key) VALUES ($1, $2, $3) RETURNING id, name, key, enabled, created_at`,
			userID, name, key).Scan(&k.ID, &k.Name, &k.Key, &k.Enabled, &k.CreatedAt); err != nil {
			return err
		}
		return saveRoutes(ctx, tx, k.ID, upstreamIDs)
	})
	if err != nil {
		return nil, err
	}
	k.UpstreamIDs, err = s.keyRoutes(ctx, k.ID)
	return &k, err
}

// SetKeyRoutes 替换密钥自己的上游顺序,空列表表示回到全局优先级。
func (s *Store) SetKeyRoutes(ctx context.Context, userID, keyID int64, upstreamIDs []int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var owned bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1 AND user_id = $2)`, keyID, userID).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return ErrNotFound
		}
		return saveRoutes(ctx, tx, keyID, upstreamIDs)
	})
}

func (s *Store) keyRoutes(ctx context.Context, keyID int64) ([]int64, error) {
	var ids []int64
	err := s.pool.QueryRow(ctx, `SELECT coalesce(array_agg(upstream_id ORDER BY position), '{}') FROM key_routes WHERE key_id = $1`, keyID).Scan(&ids)
	return ids, err
}

func (s *Store) SetKeyEnabled(ctx context.Context, userID, keyID int64, enabled bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE api_keys SET enabled = $1 WHERE id = $2 AND user_id = $3`, enabled, keyID, userID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) DeleteKey(ctx context.Context, userID, keyID int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM api_keys WHERE id = $1 AND user_id = $2`, keyID, userID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// KeyInfo 是凭密钥查到的调用方:用户、密钥 ID 和密钥自己选的上游(空表示使用全局优先级)。
type KeyInfo struct {
	User    *User
	KeyID   int64
	KeyName string
	Routes  []int64
}

// KeyOwner 按密钥查找所属用户,密钥被停用时视为不存在。
func (s *Store) KeyOwner(ctx context.Context, key string) (*KeyInfo, error) {
	var info KeyInfo
	var uid int64
	err := s.pool.QueryRow(ctx, `SELECT id, user_id, name FROM api_keys WHERE key = $1 AND enabled`, key).Scan(&info.KeyID, &uid, &info.KeyName)
	if err != nil {
		return nil, notFound(err)
	}
	if info.Routes, err = s.keyRoutes(ctx, info.KeyID); err != nil {
		return nil, err
	}
	if info.User, err = s.UserByID(ctx, uid); err != nil {
		return nil, err
	}
	return &info, nil
}

func (s *Store) TouchKey(ctx context.Context, keyID int64) {
	_, _ = s.pool.Exec(ctx, `UPDATE api_keys SET last_used_at = now() WHERE id = $1`, keyID)
}
