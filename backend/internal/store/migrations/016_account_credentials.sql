-- new-api 的账号余额要用账号的访问令牌查,不能用分组里调用模型的密钥。
-- 它属于渠道(整个站点共用一个账号),用户 ID 是旧版 new-api 要求随请求带上的。
ALTER TABLE channels
    ADD COLUMN account_token   TEXT NOT NULL DEFAULT '',
    ADD COLUMN account_user_id TEXT NOT NULL DEFAULT '';
