-- 密钥自己的上游顺序。没有记录的密钥使用全局优先级。
CREATE TABLE key_routes (
    key_id      BIGINT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
    upstream_id BIGINT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
    position    INT NOT NULL,
    PRIMARY KEY (key_id, upstream_id)
);
