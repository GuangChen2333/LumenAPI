-- 插件:配置、作用范围、持久化键值。
ALTER TABLE plugins
    ADD COLUMN config JSONB NOT NULL DEFAULT '{}',
    ADD COLUMN match  JSONB NOT NULL DEFAULT '{}';

CREATE TABLE plugin_kv (
    plugin_id  BIGINT      NOT NULL REFERENCES plugins (id) ON DELETE CASCADE,
    key        TEXT        NOT NULL,
    value      JSONB       NOT NULL,
    expires_at TIMESTAMPTZ,
    PRIMARY KEY (plugin_id, key)
);
