-- 字段打印/导出配置规范化：为存量 fields.config 一次性补全公共键与类型级呈现键，
-- 使全部字段 config 与字段类型 schema 完全一致（此前端不再做任何缺键兜底）。
-- 键清单与 internal/fields/types.go 的 buildCatalog 注册保持同步：
--   公共键（全类型）：print_visible=1、export_visible=1、full_width（内容宽/媒体类=1，其余=0）
--   类型级键：print_style/export_style，仅注册给存在呈现分歧的类型，默认值与既有行为一致。
-- 已存在的键一律保留原值（COALESCE 取现值，缺键才落默认）。

-- 空 config 先归一为空对象，后续语句可直接 json_extract
UPDATE fields SET config = '{}' WHERE TRIM(COALESCE(config, '')) = '';

-- 公共键：全类型
UPDATE fields SET config = json_set(
    config,
    '$.print_visible',  COALESCE(json_extract(config, '$.print_visible'), 1),
    '$.export_visible', COALESCE(json_extract(config, '$.export_visible'), 1),
    '$.full_width', CASE
        WHEN field_type IN ('richtext', 'textarea', 'image', 'video', 'audio', 'document', 'archive')
            THEN COALESCE(json_extract(config, '$.full_width'), 1)
        ELSE COALESCE(json_extract(config, '$.full_width'), 0)
    END
);

-- 图片：打印缩略图 / 导出文件名
UPDATE fields SET config = json_set(
    config,
    '$.print_style',  COALESCE(json_extract(config, '$.print_style'), 'thumb'),
    '$.export_style', COALESCE(json_extract(config, '$.export_style'), 'name')
) WHERE field_type = 'image';

-- 富文本：打印富文本
UPDATE fields SET config = json_set(
    config,
    '$.print_style', COALESCE(json_extract(config, '$.print_style'), 'rich')
) WHERE field_type = 'richtext';

-- 评分：打印文本（3 / 5）
UPDATE fields SET config = json_set(
    config,
    '$.print_style', COALESCE(json_extract(config, '$.print_style'), 'text')
) WHERE field_type = 'rate';

-- 颜色：打印色块+HEX / 导出 HEX 文本
UPDATE fields SET config = json_set(
    config,
    '$.print_style',  COALESCE(json_extract(config, '$.print_style'), 'swatch'),
    '$.export_style', COALESCE(json_extract(config, '$.export_style'), 'text')
) WHERE field_type = 'color';

-- 链接：打印可点击 / 导出纯文本
UPDATE fields SET config = json_set(
    config,
    '$.print_style',  COALESCE(json_extract(config, '$.print_style'), 'link'),
    '$.export_style', COALESCE(json_extract(config, '$.export_style'), 'text')
) WHERE field_type = 'url';

-- 上传类（视频/音频/文档/压缩包）：导出文件名
UPDATE fields SET config = json_set(
    config,
    '$.export_style', COALESCE(json_extract(config, '$.export_style'), 'name')
) WHERE field_type IN ('video', 'audio', 'document', 'archive');
