-- 同一站点的多个密钥(分组)共用一份余额:balance_from 指向持有余额的上游,不允许再串联。
ALTER TABLE upstreams ADD COLUMN balance_from BIGINT REFERENCES upstreams (id) ON DELETE SET NULL;
