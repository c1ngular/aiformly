-- ==========================================
-- 角色语义澄清：systemadmin（系统管理员）/ admin（运营管理员）/ normal（普通用户）
-- ==========================================
-- 说明：
--   * systemadmin：系统管理员 —— 全权（系统面：用户/系统管理/类型生命周期；
--     数据面：一切数据操作）
--   * admin：运营管理员 —— 特定权限（数据运营、字段/选项维护、管理普通用户账号），
--     自身也是普通用户（可填报、维护本人数据）
--   * normal：普通用户 —— 填报、维护自己的数据
--   * 仅重命名角色值 superadmin → systemadmin，权限矩阵与层级关系不变；
--     SQLite 无法修改 CHECK 约束，重建 users 表
--   * 迁移 runner 已在事务外关闭外键，重建后自动做 foreign_key_check

CREATE TABLE users_new (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    username              TEXT    NOT NULL,
    password_hash         TEXT    NOT NULL,                -- argon2id 编码串
    display_name          TEXT    NOT NULL DEFAULT '',
    email                 TEXT    NOT NULL DEFAULT '',
    phone                 TEXT    NOT NULL DEFAULT '',
    status                TEXT    NOT NULL DEFAULT 'active'
                          CHECK (status IN ('active', 'disabled')),
    failed_login_attempts INTEGER NOT NULL DEFAULT 0,
    locked_until          TEXT,                            -- 登录锁定截止时间
    last_login_at         TEXT,
    created_at            TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at            TEXT    NOT NULL DEFAULT (datetime('now')),
    role                  TEXT    NOT NULL DEFAULT 'normal'
                          CHECK (role IN ('systemadmin', 'admin', 'normal')),
    is_builtin            INTEGER NOT NULL DEFAULT 0
);

-- 列顺序与旧表一致（0007 重建后未再变更）；搬运时原地改写角色值——
-- 新表 CHECK 只接受 systemadmin/admin/normal，若先整表搬运后 UPDATE，
-- 存量 superadmin 行会在搬运阶段就违反 CHECK 导致迁移失败
INSERT INTO users_new (id, username, password_hash, display_name, email, phone, status,
                       failed_login_attempts, locked_until, last_login_at,
                       created_at, updated_at, role, is_builtin)
SELECT id, username, password_hash, display_name, email, phone, status,
       failed_login_attempts, locked_until, last_login_at,
       created_at, updated_at,
       CASE role WHEN 'superadmin' THEN 'systemadmin' ELSE role END, is_builtin
FROM users;

DROP TABLE users;
ALTER TABLE users_new RENAME TO users;
CREATE UNIQUE INDEX idx_users_username ON users (username);
