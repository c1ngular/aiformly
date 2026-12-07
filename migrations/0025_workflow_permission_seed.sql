-- ==========================================
-- 权限矩阵：补 workflow.transition 模块种子行
-- ==========================================
-- 0023 引入工作流状态流转时，workflow.transition 只存在于代码种子
-- （internal/permissions/permissions.go），没有任何迁移写入数据库行。后果：
--   * Manager.Matrix() 只拷贝数据库行，矩阵页该格空白、无法配置；
--   * 部署侧看到的可配置面与代码实际生效面不一致。
-- 本迁移补齐两行种子，与代码种子一致（admin=allow / normal=allow）。
--
-- normal 缺省 allow 是刻意设计：流转的细粒度控制由类型级
-- workflow.transitions[].roles 承担；若总闸缺省 deny，
-- 类型级授予 normal 的流转角色会成为死信。
--
-- 由 TestMatrixMatchesSeeds 守护：跑完全部迁移后，矩阵每格必须等于
-- internal/permissions 的 DefaultValue，否则测试失败。

INSERT INTO role_module_permissions (role, module, action, value) VALUES
    ('admin',  'workflow', 'transition', 'allow');

INSERT INTO role_module_permissions (role, module, action, value) VALUES
    ('normal', 'workflow', 'transition', 'allow');
