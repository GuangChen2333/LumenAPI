-- 上游:接口前缀探测结果、不分时统一倍率、模型筛选、主动探测开关与探测模型
ALTER TABLE upstreams
    ADD COLUMN api_prefix      TEXT NOT NULL DEFAULT '/v1',
    ADD COLUMN flat_multiplier DOUBLE PRECISION NOT NULL DEFAULT 1,
    ADD COLUMN disabled_models TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN active_probe    BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN probe_model     TEXT NOT NULL DEFAULT '';

-- 探测记录同时承载主动探测和真实请求(被动),并记录首字时间与生成速度
ALTER TABLE probes
    ADD COLUMN ttft_ms INT,
    ADD COLUMN tps     DOUBLE PRECISION,
    ADD COLUMN source  TEXT NOT NULL DEFAULT 'active' CHECK (source IN ('active', 'passive'));

ALTER TABLE usage_logs
    ADD COLUMN ttft_ms INT,
    ADD COLUMN tps     DOUBLE PRECISION;
