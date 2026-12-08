-- 改为个人自用:只保留管理员账号,去掉邀请码/兑换码、余额和多角色,用量只记标准消耗。
DROP TABLE codes;
DELETE FROM usage_logs WHERE user_id IN (SELECT id FROM users WHERE role <> 'admin');
DELETE FROM users WHERE role <> 'admin';
ALTER TABLE users DROP COLUMN balance, DROP COLUMN role, DROP COLUMN disabled;
ALTER TABLE usage_logs DROP COLUMN cost;
