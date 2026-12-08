package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// ScheduleRoute 是某个分时方案里一个上游的档位、权重和启用状态。
type ScheduleRoute struct {
	UpstreamID int64 `json:"upstream_id"`
	Tier       int   `json:"tier"`
	Weight     int   `json:"weight"`
	Enabled    bool  `json:"enabled"`
}

// Schedule 是一个分时优先级方案:在每天的 [Start, End) 时间段内,按自己的 Routes 调度。
type Schedule struct {
	ID      int64           `json:"id"`
	Name    string          `json:"name"`
	Start   string          `json:"start"`
	End     string          `json:"end"`
	Enabled bool            `json:"enabled"`
	Routes  []ScheduleRoute `json:"routes"`
}

func (s *Store) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, start_time, end_time, enabled FROM priority_schedules ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	var out []Schedule
	index := map[int64]int{}
	for rows.Next() {
		var sc Schedule
		if err := rows.Scan(&sc.ID, &sc.Name, &sc.Start, &sc.End, &sc.Enabled); err != nil {
			rows.Close()
			return nil, err
		}
		sc.Routes = []ScheduleRoute{}
		index[sc.ID] = len(out)
		out = append(out, sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rr, err := s.pool.Query(ctx, `SELECT schedule_id, upstream_id, tier, weight, enabled FROM schedule_routes ORDER BY tier, upstream_id`)
	if err != nil {
		return nil, err
	}
	defer rr.Close()
	for rr.Next() {
		var sid int64
		var r ScheduleRoute
		if err := rr.Scan(&sid, &r.UpstreamID, &r.Tier, &r.Weight, &r.Enabled); err != nil {
			return nil, err
		}
		if i, ok := index[sid]; ok {
			out[i].Routes = append(out[i].Routes, r)
		}
	}
	return out, rr.Err()
}

// CreateSchedule 新建方案,初始排序复制当前的默认排序,方便在它基础上微调。
func (s *Store) CreateSchedule(ctx context.Context, name, start, end string) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO priority_schedules (name, start_time, end_time, position)
			VALUES ($1, $2, $3, (SELECT coalesce(max(position), 0) + 1 FROM priority_schedules)) RETURNING id`, name, start, end).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO schedule_routes (schedule_id, upstream_id, tier, weight, enabled)
			SELECT $1, id, tier, weight, enabled FROM upstreams`, id)
		return err
	})
	return id, err
}

func (s *Store) UpdateSchedule(ctx context.Context, id int64, name, start, end string, enabled bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE priority_schedules SET name = $2, start_time = $3, end_time = $4, enabled = $5 WHERE id = $1`, id, name, start, end, enabled)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// SetScheduleRoutes 整体替换一个方案的排序,tiers[0] 为第 1 档。
func (s *Store) SetScheduleRoutes(ctx context.Context, id int64, tiers [][]Route) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM schedule_routes WHERE schedule_id = $1`, id); err != nil {
			return err
		}
		for i, tier := range tiers {
			for _, r := range tier {
				w := max(r.Weight, 1)
				if _, err := tx.Exec(ctx, `INSERT INTO schedule_routes (schedule_id, upstream_id, tier, weight, enabled)
					SELECT $1, id, $3, $4, $5 FROM upstreams WHERE id = $2`, id, r.UpstreamID, i+1, w, r.Enabled); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) DeleteSchedule(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM priority_schedules WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
