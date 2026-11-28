-- ==========================================
-- AIFormly 初始库表结构
-- ==========================================
-- 说明：
--   * 时间统一用 SQLite TEXT 存储 ISO8601（UTC）。
--   * WAL / busy_timeout / foreign_keys 等由服务端启动时按
--     config/app.yaml database 配置逐连接设置，不写入迁移。
--   * 迁移由服务端启动时按文件名顺序执行，并在 schema_migrations
--     中记录已应用版本；本文件不自行写入版本记录。
--   * 内置管理员（admin）与内置角色由服务端首次启动的引导逻辑
--     创建（密码哈希需 argon2id 运行时生成），不放在迁移里。

-- ---------- 用户 ----------
-- （迁移版本表 schema_migrations 由迁移 runner 自行创建，不在迁移脚本中）
CREATE TABLE users (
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
    updated_at            TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX idx_users_username ON users (username);

-- ---------- 会话（id = session token 的 SHA-256 哈希） ----------
CREATE TABLE sessions (
    id                  TEXT    PRIMARY KEY,
    user_id             INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at          TEXT    NOT NULL DEFAULT (datetime('now')),
    last_seen_at        TEXT    NOT NULL DEFAULT (datetime('now')),
    expires_at          TEXT    NOT NULL,   -- 滑动过期（30m）
    absolute_expires_at TEXT    NOT NULL,   -- 绝对过期（8h）
    ip                  TEXT    NOT NULL DEFAULT '',
    user_agent          TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX idx_sessions_user_id    ON sessions (user_id);
CREATE INDEX idx_sessions_expires_at ON sessions (expires_at);

-- ---------- 角色 / 权限（RBAC，默认拒绝） ----------
CREATE TABLE roles (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    is_system   INTEGER NOT NULL DEFAULT 0,   -- 内置角色不可删除
    created_at  TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at  TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX idx_roles_code ON roles (code);

CREATE TABLE permissions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT NOT NULL,                -- 如 field:create、entry:read
    name        TEXT NOT NULL,
    module      TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX idx_permissions_code ON permissions (code);

CREATE TABLE user_roles (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role_id INTEGER NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, role_id)
);

CREATE TABLE role_permissions (
    role_id       INTEGER NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    permission_id INTEGER NOT NULL REFERENCES permissions (id) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission_id)
);

-- ---------- 信息记录配置 ----------
CREATE TABLE registry_types (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    sort_order  INTEGER NOT NULL DEFAULT 0,
    enabled     INTEGER NOT NULL DEFAULT 1,
    created_at  TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at  TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX idx_registry_types_code ON registry_types (code);

-- 选项集全局共享，字段按需引用
CREATE TABLE option_sets (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    code        TEXT NOT NULL,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at  TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX idx_option_sets_code ON option_sets (code);

CREATE TABLE options (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    option_set_id INTEGER NOT NULL REFERENCES option_sets (id) ON DELETE CASCADE,
    label         TEXT    NOT NULL,
    value         TEXT    NOT NULL,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    enabled       INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX idx_options_option_set_id ON options (option_set_id);

-- 字段按信息类型分组；key 类型内唯一
CREATE TABLE fields (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    registry_type_id INTEGER NOT NULL REFERENCES registry_types (id) ON DELETE CASCADE,
    key              TEXT    NOT NULL,
    name             TEXT    NOT NULL,
    field_type       TEXT    NOT NULL
                     CHECK (field_type IN
                     ('text', 'textarea', 'number', 'date', 'select', 'multiselect')),
    required         INTEGER NOT NULL DEFAULT 0,
    option_set_id    INTEGER REFERENCES option_sets (id),   -- 仅 select/multiselect 使用
    sort_order       INTEGER NOT NULL DEFAULT 0,
    enabled          INTEGER NOT NULL DEFAULT 1,
    created_at       TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at       TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE UNIQUE INDEX idx_fields_type_key ON fields (registry_type_id, key);
CREATE INDEX idx_fields_type_sort ON fields (registry_type_id, sort_order);

-- ---------- 信息数据 ----------
-- 不内置业务列：经办人、发生日期等都是普通字段（读写归属由 entries 创建者与角色校验控制）
CREATE TABLE entries (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    registry_type_id INTEGER NOT NULL REFERENCES registry_types (id) ON DELETE CASCADE,
    created_by       INTEGER NOT NULL REFERENCES users (id),
    updated_by       INTEGER NOT NULL REFERENCES users (id),
    created_at       TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at       TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_entries_type_time ON entries (registry_type_id, created_at);

-- 动态字段值：一字段一行，统一 TEXT 存储；多选存逗号分隔值
CREATE TABLE entry_values (
    entry_id INTEGER NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    field_id INTEGER NOT NULL REFERENCES fields (id) ON DELETE CASCADE,
    value    TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (entry_id, field_id)
) WITHOUT ROWID;
-- 按字段筛选/统计用
CREATE INDEX idx_entry_values_field_value ON entry_values (field_id, value);

-- ---------- 审计 ----------
-- username 冗余快照：用户被删除后审计记录仍可读
CREATE TABLE audit_logs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER REFERENCES users (id) ON DELETE SET NULL,
    username    TEXT    NOT NULL DEFAULT '',
    action      TEXT    NOT NULL,       -- login / logout / login_failed / data_change ...
    object_type TEXT    NOT NULL DEFAULT '',
    object_id   TEXT    NOT NULL DEFAULT '',
    detail      TEXT    NOT NULL DEFAULT '',   -- JSON 文本
    ip          TEXT    NOT NULL DEFAULT '',
    user_agent  TEXT    NOT NULL DEFAULT '',
    created_at  TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_audit_logs_user    ON audit_logs (user_id, created_at);
CREATE INDEX idx_audit_logs_created ON audit_logs (created_at);
