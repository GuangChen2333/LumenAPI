-- 渠道/分组:渠道是一个站点(地址、类型、余额),分组是渠道下的一个密钥(优先级、模型、费率)。
-- upstreams 表继续作为分组,调度、优先级、密钥路由、探测和用量记录对它的引用保持不变。
CREATE TABLE channels (
    id               BIGSERIAL PRIMARY KEY,
    name             TEXT NOT NULL,
    kind             TEXT NOT NULL CHECK (kind IN ('sub2api', 'newapi', 'custom')),
    base_url         TEXT NOT NULL,
    api_prefix       TEXT NOT NULL DEFAULT '/v1',
    website          TEXT NOT NULL DEFAULT '',
    note             TEXT NOT NULL DEFAULT '',
    quota_per_unit   DOUBLE PRECISION NOT NULL DEFAULT 500000,
    balance_script   TEXT NOT NULL DEFAULT '',
    -- 余额用这个分组的密钥查询
    balance_group_id BIGINT,
    balance          DOUBLE PRECISION,
    balance_unlimited BOOLEAN NOT NULL DEFAULT FALSE,
    balance_at       TIMESTAMPTZ,
    balance_error    TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE upstreams ADD COLUMN channel_id BIGINT REFERENCES channels (id) ON DELETE CASCADE;

-- 已有上游按"余额所属"归并:被共用的归到来源所在的渠道,其余各自成为一个渠道。
-- 渠道沿用来源上游的名称、地址、余额;分组沿用上游自己的名称。
INSERT INTO channels (name, kind, base_url, api_prefix, website, note, quota_per_unit, balance_script,
                      balance_group_id, balance, balance_unlimited, balance_at, balance_error, created_at)
SELECT name, kind, base_url, api_prefix, website, note, quota_per_unit, balance_script,
       id, balance, balance_unlimited, balance_at, balance_error, created_at
FROM upstreams WHERE balance_from IS NULL ORDER BY id;

UPDATE upstreams u SET channel_id = c.id FROM channels c WHERE c.balance_group_id = u.id;
UPDATE upstreams u SET channel_id = o.channel_id FROM upstreams o WHERE u.balance_from = o.id AND u.channel_id IS NULL;

ALTER TABLE channels ADD CONSTRAINT channels_balance_group_fkey
    FOREIGN KEY (balance_group_id) REFERENCES upstreams (id) ON DELETE SET NULL;

ALTER TABLE upstreams ALTER COLUMN channel_id SET NOT NULL;
CREATE INDEX upstreams_channel_idx ON upstreams (channel_id);

ALTER TABLE upstreams
    DROP COLUMN kind, DROP COLUMN base_url, DROP COLUMN api_prefix, DROP COLUMN website, DROP COLUMN note,
    DROP COLUMN quota_per_unit, DROP COLUMN balance_script, DROP COLUMN balance, DROP COLUMN balance_unlimited,
    DROP COLUMN balance_at, DROP COLUMN balance_error, DROP COLUMN balance_from;
