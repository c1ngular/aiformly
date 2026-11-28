-- ==========================================
-- 0013: 字段默认值 + 选项颜色元数据
-- ==========================================
-- 说明：
--   * fields.default_value：新建填报时的预填值（仅创建时生效，编辑不受影响）。
--     适用单值类型；上传/多选/区间不支持（服务端字段保存时校验）。
--   * options.color：选项颜色元数据（#RRGGBB，可空），用于状态类选项的
--     色点展示——比独立 color 字段类型更正确的分类色标方案。

ALTER TABLE fields ADD COLUMN default_value TEXT NOT NULL DEFAULT '';
ALTER TABLE options ADD COLUMN color TEXT NOT NULL DEFAULT '';
