CREATE TABLE users (
    id            BIGSERIAL PRIMARY KEY,
    email         TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role          TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('admin', 'user')),
    balance       NUMERIC(20, 8) NOT NULL DEFAULT 0,
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 邀请码(注册用)与兑换码(充值用)共用一张表
CREATE TABLE codes (
    id         BIGSERIAL PRIMARY KEY,
    code       TEXT NOT NULL UNIQUE,
    kind       TEXT NOT NULL CHECK (kind IN ('invite', 'redeem')),
    amount     NUMERIC(20, 8),
    used_by    BIGINT REFERENCES users (id),
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE api_keys (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    key          TEXT NOT NULL UNIQUE,
    enabled      BOOLEAN NOT NULL DEFAULT TRUE,
    last_used_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE upstreams (
    id             BIGSERIAL PRIMARY KEY,
    name           TEXT NOT NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('sub2api', 'newapi')),
    base_url       TEXT NOT NULL,
    api_key        TEXT NOT NULL,
    quota_per_unit DOUBLE PRECISION NOT NULL DEFAULT 500000,
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    -- 优先级:tier 越小越优先,同一 tier 内按 weight 分流
    tier           INT NOT NULL DEFAULT 1,
    weight         INT NOT NULL DEFAULT 100,
    models         TEXT[] NOT NULL DEFAULT '{}',
    -- 时段费率:none 不分时,manual 手动填写,auto 自动获取
    rate_mode      TEXT NOT NULL DEFAULT 'none' CHECK (rate_mode IN ('none', 'manual', 'auto')),
    rates          JSONB NOT NULL DEFAULT '[]',
    balance        DOUBLE PRECISION,
    balance_unlimited BOOLEAN NOT NULL DEFAULT FALSE,
    balance_at     TIMESTAMPTZ,
    balance_error  TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE probes (
    id          BIGSERIAL PRIMARY KEY,
    upstream_id BIGINT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
    ok          BOOLEAN NOT NULL,
    latency_ms  INT NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX probes_upstream_time ON probes (upstream_id, created_at DESC);

-- 模型单价(美元 / 百万 token);model = '*' 为兜底价
CREATE TABLE model_prices (
    model        TEXT PRIMARY KEY,
    input_per_m  NUMERIC(20, 8) NOT NULL DEFAULT 0,
    output_per_m NUMERIC(20, 8) NOT NULL DEFAULT 0
);

CREATE TABLE usage_logs (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL REFERENCES users (id),
    key_id        BIGINT REFERENCES api_keys (id) ON DELETE SET NULL,
    upstream_id   BIGINT REFERENCES upstreams (id) ON DELETE SET NULL,
    model         TEXT NOT NULL,
    protocol      TEXT NOT NULL,
    input_tokens  BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    multiplier    DOUBLE PRECISION NOT NULL DEFAULT 1,
    cost          NUMERIC(20, 8) NOT NULL DEFAULT 0,
    status        INT NOT NULL,
    latency_ms    INT NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX usage_logs_user_time ON usage_logs (user_id, created_at DESC);
