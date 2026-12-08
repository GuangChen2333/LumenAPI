-- 自动获取时段费率的状态
ALTER TABLE upstreams
    ADD COLUMN rate_at    TIMESTAMPTZ,
    ADD COLUMN rate_error TEXT NOT NULL DEFAULT '';
