-- ==========================================
-- users.email / users.phone 补充唯一约束
-- ==========================================
-- 0001 仅对 username 建了唯一索引，users_handler.uniqueConflictMessage
-- 的邮箱/手机号冲突文案防的是一个不存在的约束（分支不可达）。
-- 0020 起数据库层与应用层对齐，邮箱/手机号作为联系方式全局唯一：
--   1) 存量去重：同邮箱（大小写不敏感）/同手机号的多行仅保留最早账号的
--      联系方式，其余置空（系统尚处开发期、无生产数据负担；置空即「未填写」，
--      不参与唯一性）；
--   2) 建部分唯一索引：email 按 COLLATE NOCASE（与冲突定位查询
--      `email = ? COLLATE NOCASE` 同口径），phone 原样；均限定 <> ''，
--      允许多个用户同时留空。
-- 本迁移取代 PostMigrate 的 fail-open 兜底（旧方案在存量重复时静默失去
-- 唯一性且永不自愈）；ensureUserContactUniqueIndexes 已随之删除。

UPDATE users SET email = ''
WHERE email <> ''
  AND id NOT IN (SELECT MIN(id) FROM users WHERE email <> '' GROUP BY email COLLATE NOCASE);

UPDATE users SET phone = ''
WHERE phone <> ''
  AND id NOT IN (SELECT MIN(id) FROM users WHERE phone <> '' GROUP BY phone);

CREATE UNIQUE INDEX idx_users_email ON users (email COLLATE NOCASE) WHERE email <> '';
CREATE UNIQUE INDEX idx_users_phone ON users (phone) WHERE phone <> '';
