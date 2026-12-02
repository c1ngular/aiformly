-- ==========================================
-- fields.visibility 字段显示条件
-- ==========================================
-- 条件字段：仅当源字段（同类型、启用、select/multiselect/switch 类型）的
-- 提交值命中指定选项时，该字段才在填报表单中显示（录入语义，不影响
-- 详情/打印/导出的存量值展示）。结构：
--   {"source_field_id": <源字段 ID>, "values": ["<选项值>", ...]}
-- '' = 无条件（恒显示）。引用有效性（源字段存在/启用/类型/选项归属）与
-- 禁链式（源字段不得再配置条件，天然消除循环）由 fields 包与 API 层校验，
-- 见 internal/fields/visibility.go 与 fields_handler.normalizeVisibility。

ALTER TABLE fields ADD COLUMN visibility TEXT NOT NULL DEFAULT '';
