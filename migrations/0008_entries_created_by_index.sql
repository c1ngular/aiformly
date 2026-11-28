-- 0008: entries.created_by 索引
-- ==========================================
-- 说明：
--   * 普通用户「仅本人记录」过滤、统计概览"我的"指标、导出范围限定、
--     用户删除前的存量记录检查均按 created_by 查询，补索引避免全表扫描。

CREATE INDEX idx_entries_created_by ON entries (created_by);
