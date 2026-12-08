-- 缓存 token 单独计价:NULL 表示按输入单价计
ALTER TABLE model_prices
    ADD COLUMN cache_read_per_m  NUMERIC(20, 8),
    ADD COLUMN cache_write_per_m NUMERIC(20, 8);

ALTER TABLE usage_logs
    ADD COLUMN cache_read_tokens  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN cache_write_tokens BIGINT NOT NULL DEFAULT 0;
