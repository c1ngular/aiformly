-- ==========================================
-- 权限模型简化：移除 RBAC（角色/权限表），
-- 用户仅分 admin / normal 两种角色
-- ==========================================
-- 说明：
--   * users.role: admin（管理员，管理配置与全部用户）/ normal（普通用户）
--   * users.is_builtin: 内置管理员标记（不可删除/停用/降级）
--   * 旧库中持有内置 admin 角色的用户平滑升级为 role=admin + is_builtin=1
--   * 四张 RBAC 表（roles/permissions/user_roles/role_permissions）直接删除

ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'normal'
    CHECK (role IN ('admin', 'normal'));

ALTER TABLE users ADD COLUMN is_builtin INTEGER NOT NULL DEFAULT 0;

-- 旧库：曾拥有内置 admin 角色的用户继承管理员身份
UPDATE users SET role = 'admin', is_builtin = 1
WHERE id IN (
    SELECT ur.user_id FROM user_roles ur
    JOIN roles r ON r.id = ur.role_id
    WHERE r.code = 'admin'
);

DROP TABLE role_permissions;
DROP TABLE user_roles;
DROP TABLE permissions;
DROP TABLE roles;
