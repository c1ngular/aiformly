-- ==========================================
-- 角色三分：superadmin（超级管理员）/ admin（管理员）/ normal（普通用户）
-- ==========================================
-- 说明：
--   * superadmin：系统负责人 —— 类型管理、用户管理（全角色分配）、系统管理
--   * admin：数据运营 —— 全部登记数据管理、字段/选项维护、管理普通用户账号
--   * normal：普通用户 —— 登记自己的数据
--   * SQLite 无法修改 CHECK 约束，重建 users 表；存量 admin 平滑升级为 superadmin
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
                          CHECK (role IN ('superadmin', 'admin', 'normal')),
    is_builtin            INTEGER NOT NULL DEFAULT 0
);

-- 列顺序与旧表一致（0004 ALTER 追加的 role/is_builtin 在末尾），直接整表搬运
INSERT INTO users_new SELECT * FROM users;

DROP TABLE users;
ALTER TABLE users_new RENAME TO users;
CREATE UNIQUE INDEX idx_users_username ON users (username);

-- 存量管理员升级为超级管理员
UPDATE users SET role = 'superadmin' WHERE role = 'admin';
