-- ==========================================
-- 0012: fields 增加字段说明列（tips）
-- ==========================================
-- 说明：
--   * tips 为字段级展示属性（控件下方说明文字），对所有类型生效，
--     与 required/enabled 同层，不进类型 config schema（避免 25 类重复声明）。
--   * 前端经 t-form-item help 渲染；纯展示，无校验语义。

ALTER TABLE fields ADD COLUMN tips TEXT NOT NULL DEFAULT '';
