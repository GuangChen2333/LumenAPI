-- 分时优先级:在指定的每日时间段内,用一套独立的档位排序替换默认排序
CREATE TABLE priority_schedules (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT NOT NULL,
    start_time TEXT NOT NULL,
    end_time   TEXT NOT NULL,
    enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    position   INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE schedule_routes (
    schedule_id BIGINT NOT NULL REFERENCES priority_schedules (id) ON DELETE CASCADE,
    upstream_id BIGINT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
    tier        INT NOT NULL,
    weight      INT NOT NULL DEFAULT 100,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    PRIMARY KEY (schedule_id, upstream_id)
);
