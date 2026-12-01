-- ==========================================
-- 权限矩阵：拆分「字段与选项管理」为字段管理 / 选项管理两个独立模块
-- ==========================================
-- 0017 的 field_admin 同时承载字段与选项写操作；本迁移新增 option_admin
-- 模块行，种子与原 field_admin 一致（admin=allow / normal=deny），
-- 拆分后行为零变化——部署可在矩阵页对两者独立授权。

INSERT INTO role_module_permissions (role, module, action, value) VALUES
    ('admin',  'option_admin', 'admin', 'allow');

INSERT INTO role_module_permissions (role, module, action, value) VALUES
    ('normal', 'option_admin', 'admin', 'deny');
