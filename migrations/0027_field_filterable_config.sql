-- 字段列表筛选配置规范化：为存量单选/多选字段的 fields.config 一次性补全
-- 公共键 filterable（列表筛选栏开关，internal/fields/types.go 的
-- filterableByDefault 注册给 select/multiselect，默认 1）。
-- filterable 是能力声明型配置项：仅可筛选类型注册该键，其余类型 schema 无
-- 此配置项、不补键（前端以 config.filterable === 1 判定，未注册类型天然为假）。
-- 已存在的键一律保留原值（COALESCE 取现值，缺键才落默认）。

-- 空 config 先归一为空对象（防 json_set 作用于非法 JSON），与 0016 同款兜底
UPDATE fields SET config = '{}' WHERE TRIM(COALESCE(config, '')) = '';

UPDATE fields SET config = json_set(
    config,
    '$.filterable', COALESCE(json_extract(config, '$.filterable'), 1)
)
WHERE field_type IN ('select', 'multiselect');
