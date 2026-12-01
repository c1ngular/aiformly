-- ==========================================
-- 权限矩阵：entries.view 折叠信息数据可见性（废弃 entries_visibility 设置）
-- ==========================================
-- 0019 起 entries.view 与 update/delete 同域（deny/own/all），
-- view 作用域解析链收敛为：类型级覆盖 > 模块级矩阵。
-- 原 entries_visibility 运行时设置（0009）的职责由矩阵格子承担：
--   1) 存量设置值转写为 normal 行 view 格子（保留行为）；
--      INSERT OR IGNORE：部署若已在矩阵页显式配置过 view，尊重既有配置；
--   2) admin 行 view 同域化（allow 开关值 → all 作用域值）；
--   3) 删除废弃设置键。
-- 种子缺省（无设置行）= all，与历史缺省一致。

INSERT OR IGNORE INTO role_module_permissions (role, module, action, value)
SELECT 'normal', 'entries', 'view',
       CASE WHEN (SELECT value FROM settings WHERE key = 'entries_visibility') = 'own'
            THEN 'own' ELSE 'all' END;

UPDATE role_module_permissions SET value = 'all'
 WHERE role = 'admin' AND module = 'entries' AND action = 'view' AND value = 'allow';

DELETE FROM settings WHERE key = 'entries_visibility';
