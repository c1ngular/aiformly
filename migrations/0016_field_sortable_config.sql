-- 字段列表排序配置规范化：为存量 fields.config 一次性补全公共键 sortable，
-- 使全部字段 config 与字段类型 schema 完全一致（前端不再做任何缺键兜底）。
-- 键清单与 internal/fields/types.go 的 buildCatalog 注册保持同步：
--   sortable（全类型，list 组）：单值有序类型默认 1（文本/链接/邮箱/手机/固话/
--   身份证/数字/评分/日期/日期时间/时间/日期区间/时间区间/是否/单选/颜色）；
--   长文/多选/人员/富文本/上传类默认 0。
-- 已存在的键一律保留原值（COALESCE 取现值，缺键才落默认）。

-- 空 config 先归一为空对象（0014 之后新插入的行可能仍为空串），后续语句可直接 json_extract
UPDATE fields SET config = '{}' WHERE TRIM(COALESCE(config, '')) = '';

UPDATE fields SET config = json_set(
    config,
    '$.sortable', CASE
        WHEN field_type IN ('text', 'url', 'email', 'phone', 'landline', 'idcard',
                            'number', 'rate', 'date', 'datetime', 'time',
                            'daterange', 'timerange', 'switch', 'select', 'color')
            THEN COALESCE(json_extract(config, '$.sortable'), 1)
        ELSE COALESCE(json_extract(config, '$.sortable'), 0)
    END
);
