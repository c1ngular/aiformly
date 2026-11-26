-- 0006: 选项集新增 leaf_only 配置（树形集合的选取语义）。
-- 1 = 仅允许选择末级叶子节点（默认，保证统计分组粒度一致）
-- 0 = 允许选择任意层级节点（父节点本身可作为合法值）
-- 仅影响新提交的登记；存量值宽容展示，切换不阻断。
ALTER TABLE option_sets ADD COLUMN leaf_only INTEGER NOT NULL DEFAULT 1;
