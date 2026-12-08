-- 官网链接与备注,仅用于管理端展示
ALTER TABLE upstreams
    ADD COLUMN website TEXT NOT NULL DEFAULT '',
    ADD COLUMN note    TEXT NOT NULL DEFAULT '';
