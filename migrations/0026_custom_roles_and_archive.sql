-- ==========================================
-- 自定义角色 + 信息类型归档标志
-- ==========================================
-- 背景（两项都是「固定模型表达不了真实需求」的修正，非风格偏好）：
--
-- 1) 自定义角色
--    0015/0017 把角色写死为 systemadmin/admin/normal 三个值，且
--    workflow.transitions[].roles 只接受 admin/normal（当时 internal/workflow
--    的 ValidRole 白名单，本迁移后改为由类型编辑入口注入 roleExists 查 roles 表）。
--    后果是「审核员」这类角色——能流转状态、不能编辑记录——
--    在本系统里根本无法表达，而工作流状态流转正是核心功能。
--    同时「admin 只能编辑 normal 行」这条特例规则，也是角色固定才需要的
--    补丁；角色可扩展后，规则可统一为「不能授予自己没有的权限」
--    （且不能授予与自己同级的权限，见 permissions.Manager.CanGrantRole）。
--
-- 2) 归档标志
--    registry_types.enabled 一个标志同时承担「不再接受新填报」与「隐藏全部
--    历史数据」两种语义。停用类型但仍要查/导出历史记录是常见运维需求，
--    单一标志把它绑死了。拆为 enabled（停用：菜单隐藏、禁止新增）与
--    archived（归档：历史数据只读可导出）。
--
-- 本迁移把上述约束从「写死取值」改为「引用 roles 表」，并保留三个内置角色
-- （systemadmin 仍为代码地板，不入矩阵、不可编辑）。

-- ---------- 角色表 ----------
-- key 即 users.role / role_module_permissions.role / 类型级覆盖与
-- workflow.transitions[].roles 的取值，三处统一引用这里。
-- builtin=1 的角色不可删除、不可改 key（代码与前端有它们的固定语义）。
CREATE TABLE roles (
    key        TEXT PRIMARY KEY,
    name       TEXT    NOT NULL,
    builtin    INTEGER NOT NULL DEFAULT 0 CHECK (builtin IN (0, 1)),
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL DEFAULT (datetime('now'))
);

INSERT INTO roles (key, name, builtin, sort_order) VALUES
    ('systemadmin', '系统管理员', 1, 0),
    ('admin',       '运营管理员', 1, 1),
    ('normal',      '普通用户',   1, 2);

-- ---------- users：去掉写死的角色 CHECK ----------
-- 角色合法性改由应用层按 roles 表校验（唯一写入方是本应用，校验点集中且
-- 报错可读；此处不建外键是因为 roles 在本迁移才创建，而 users 早已存在，
-- 且 SQLite 的外键无法覆盖「删除角色时把用户改到别的角色」这类编排）。
CREATE TABLE users_new (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    username              TEXT    NOT NULL,
    password_hash         TEXT    NOT NULL,
    display_name          TEXT    NOT NULL DEFAULT '',
    email                 TEXT    NOT NULL DEFAULT '',
    phone                 TEXT    NOT NULL DEFAULT '',
    status                TEXT    NOT NULL DEFAULT 'active'
                          CHECK (status IN ('active', 'disabled')),
    failed_login_attempts INTEGER NOT NULL DEFAULT 0,
    locked_until          TEXT,
    last_login_at         TEXT,
    created_at            TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at            TEXT    NOT NULL DEFAULT (datetime('now')),
    role                  TEXT    NOT NULL DEFAULT 'normal',
    is_builtin            INTEGER NOT NULL DEFAULT 0
);

INSERT INTO users_new (id, username, password_hash, display_name, email, phone, status,
                       failed_login_attempts, locked_until, last_login_at,
                       created_at, updated_at, role, is_builtin)
SELECT id, username, password_hash, display_name, email, phone, status,
       failed_login_attempts, locked_until, last_login_at,
       created_at, updated_at, role, is_builtin
FROM users;

DROP TABLE users;
ALTER TABLE users_new RENAME TO users;

-- 重建 0001/0015/0020 的三个唯一索引（重建表会连带删除其索引）
CREATE UNIQUE INDEX idx_users_username ON users (username);
CREATE UNIQUE INDEX idx_users_email ON users (email COLLATE NOCASE) WHERE email <> '';
CREATE UNIQUE INDEX idx_users_phone ON users (phone) WHERE phone <> '';

-- ---------- role_module_permissions：去掉写死的角色 CHECK ----------
-- value 的取值域不变（allow/deny/own/all）；role 改为引用 roles.key。
CREATE TABLE role_module_permissions_new (
    role   TEXT NOT NULL,
    module TEXT NOT NULL,
    action TEXT NOT NULL,
    value  TEXT NOT NULL CHECK (value IN ('allow', 'deny', 'own', 'all')),
    PRIMARY KEY (role, module, action)
);

INSERT INTO role_module_permissions_new (role, module, action, value)
SELECT role, module, action, value FROM role_module_permissions;

DROP TABLE role_module_permissions;
ALTER TABLE role_module_permissions_new RENAME TO role_module_permissions;

-- ---------- registry_types：归档标志 ----------
-- enabled=0 且 archived=0：停用（菜单隐藏、禁止新增，历史数据仍可读写）
-- enabled=0 且 archived=1：归档（历史数据只读，可查询与导出，不可新增/修改/删除）
-- enabled=1 且 archived=1：非法组合（应用层校验拒绝）
ALTER TABLE registry_types ADD COLUMN archived INTEGER NOT NULL DEFAULT 0
    CHECK (archived IN (0, 1));
