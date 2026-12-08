-- 定价来源与官方参考价(来自 models.dev),以及每次请求在官方价下的消耗
ALTER TABLE model_prices
    ADD COLUMN source TEXT NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'models.dev')),
    ADD COLUMN ref_input_per_m       NUMERIC(20, 8),
    ADD COLUMN ref_output_per_m      NUMERIC(20, 8),
    ADD COLUMN ref_cache_read_per_m  NUMERIC(20, 8),
    ADD COLUMN ref_cache_write_per_m NUMERIC(20, 8);

ALTER TABLE usage_logs ADD COLUMN standard_cost NUMERIC(20, 8) NOT NULL DEFAULT 0;
-- 历史记录没有官方价,按未叠加倍率的原价近似
UPDATE usage_logs SET standard_cost = CASE WHEN multiplier > 0 THEN cost / multiplier ELSE cost END;
