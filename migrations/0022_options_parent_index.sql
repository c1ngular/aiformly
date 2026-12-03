-- ==========================================
-- options.parent_id 索引
-- ==========================================
-- parent_id 是自引用外键（tree 选项集父子关系，ON DELETE CASCADE）。
-- 删除任一选项节点时，SQLite 需按 parent_id 定位其子孙行以级联删除；
-- 无索引时每删一行都触发全表扫描。补索引同时覆盖「按父节点查子选项」
-- 的树形读取路径。

CREATE INDEX idx_options_parent_id ON options (parent_id);
