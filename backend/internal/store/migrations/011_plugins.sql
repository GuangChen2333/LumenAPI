-- 插件:管理员用 TypeScript 写的钩子脚本,全局生效,按 position 顺序执行。
CREATE TABLE plugins (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT        NOT NULL,
    note        TEXT        NOT NULL DEFAULT '',
    source      TEXT        NOT NULL,
    enabled     BOOLEAN     NOT NULL DEFAULT TRUE,
    position    INT         NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 最近的运行记录:只保留出错和日志输出,便于在后台排查。
CREATE TABLE plugin_logs (
    id         BIGSERIAL PRIMARY KEY,
    plugin_id  BIGINT      NOT NULL REFERENCES plugins (id) ON DELETE CASCADE,
    hook       TEXT        NOT NULL,
    level      TEXT        NOT NULL,
    message    TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX plugin_logs_plugin_idx ON plugin_logs (plugin_id, id DESC);
