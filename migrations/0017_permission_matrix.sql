-- ==========================================
-- 权限矩阵：模块级 role × module × action + 类型级覆盖列
-- ==========================================
-- 说明：
--   * role_module_permissions：可配置权限矩阵（admin / normal 两行；
--     systemadmin 全量为代码地板，不入库不可配置）。0026 起行的取值改引用
--     roles 表（自定义角色同样可配），不再写死这两个值。
--     种子 = 历史硬编码行为（RequireAdmin / RequireSystemAdmin /
--     entries 本人归属校验），升级后行为零变化。
--     取值：allow/deny（能力开关）；own/all（作用域，entries 的
--     view/update/delete 用）。
--   * registry_types.config：JSON 配置列，本次仅承载 permissions 键
--     （类型级填报动作覆盖，优先级高于模块级矩阵），其余键保留扩展。
--   * 0004 曾删除旧 RBAC 的 role_permissions（role_id/permission_id 外键表），
--     本表结构与之无关，命名带 module 以示区分。

CREATE TABLE role_module_permissions (
    role   TEXT NOT NULL CHECK (role IN ('admin', 'normal')),
    module TEXT NOT NULL,
    action TEXT NOT NULL,
    value  TEXT NOT NULL CHECK (value IN ('allow', 'deny', 'own', 'all')),
    PRIMARY KEY (role, module, action)
);

-- 种子：admin 行（原 adminOnly/systemAdminOnly 路由的硬编码语义）
-- entries.view/update/delete 是作用域型动作，取值域为 deny/own/all（不可用 allow）；
-- 与 internal/permissions/permissions.go 的 seeds 逐格一致，由
-- TestMatrixMatchesSeeds 守护（迁移种子与代码种子漂移即测试失败）。
INSERT INTO role_module_permissions (role, module, action, value) VALUES
    ('admin', 'entries',    'view',   'all'),
    ('admin', 'entries',    'create', 'allow'),
    ('admin', 'entries',    'update', 'all'),
    ('admin', 'entries',    'delete', 'all'),
    ('admin', 'entries',    'export', 'allow'),
    ('admin', 'type_admin', 'admin',  'deny'),
    ('admin', 'field_admin', 'admin', 'allow'),
    ('admin', 'users',      'view',   'allow'),
    ('admin', 'users',      'admin',  'allow'),
    ('admin', 'system',     'admin',  'deny'),
    ('admin', 'license',    'admin',  'allow'),
    ('admin', 'backups',    'admin',  'deny'),
    ('admin', 'perm_admin', 'admin',  'allow');

-- 种子：user 行（原普通用户语义：填报/导出本人可见范围，其余不可）
-- view 与 update/delete 同域（0019 起），缺省 all = 历史 entries_visibility 缺省值。
INSERT INTO role_module_permissions (role, module, action, value) VALUES
    ('normal', 'entries',    'view',   'all'),
    ('normal', 'entries',    'create', 'allow'),
    ('normal', 'entries',    'update', 'own'),
    ('normal', 'entries',    'delete', 'own'),
    ('normal', 'entries',    'export', 'allow'),
    ('normal', 'type_admin', 'admin',  'deny'),
    ('normal', 'field_admin', 'admin', 'deny'),
    ('normal', 'users',      'view',   'deny'),
    ('normal', 'users',      'admin',  'deny'),
    ('normal', 'system',     'admin',  'deny'),
    ('normal', 'license',    'admin',  'deny'),
    ('normal', 'backups',    'admin',  'deny'),
    ('normal', 'perm_admin', 'admin',  'deny');

-- 类型级权限覆盖承载列（JSON；缺省空对象）
ALTER TABLE registry_types ADD COLUMN config TEXT NOT NULL DEFAULT '{}';
