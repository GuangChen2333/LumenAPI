-- 自定义上游:额度由管理员编写的脚本获取
ALTER TABLE upstreams DROP CONSTRAINT upstreams_kind_check;
ALTER TABLE upstreams ADD CONSTRAINT upstreams_kind_check CHECK (kind IN ('sub2api', 'newapi', 'custom'));
ALTER TABLE upstreams ADD COLUMN balance_script TEXT NOT NULL DEFAULT '';
