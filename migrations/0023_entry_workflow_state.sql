-- ==========================================
-- 信息记录工作流状态：entries.state 列 + 类型×状态索引
-- ==========================================
-- 说明（设计见 docs/workflow_design.md）：
--   * state 存 workflow 状态的稳定 key；'' = 该类型未启用工作流
--     （存量数据/无 workflow 配置的类型），行为与升级前完全一致。
--   * 列表按状态筛选与统计走 (registry_type_id, state) 复合索引。

ALTER TABLE entries ADD COLUMN state TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_entries_type_state ON entries (registry_type_id, state);
