-- ==========================================
-- 全局搜索：FTS5 全文索引表 + 字段可检索开关回填
-- ==========================================
-- 说明（设计见 docs/search_design.md）：
--   * entries_fts 一条记录一行：content 聚合全部可检索字段值的渲染文本
--     （选项标签/人员姓名/文件名/去标签富文本），title 为首个文本字段值
--     （bm25 加权），entry_id 关联 entries（UNINDEXED）。
--   * 分词器 trigram（case_sensitive 0）：中文子串检索的根本前提，
--     unicode61 会把整段连续汉字当一个 token（搜「登记」匹配不到）。
--     分词器建表时固定，事后更换须重建表。
--   * 存量记录的索引回填在 Go 侧启动时执行（需解析选项/人员/文件引用，
--     search.BackfillIfNeeded 幂等：行数一致即跳过）。
--   * 字段级 searchable 开关回填同 0016 模式：已存在的键保留原值，缺键落
--     与 internal/fields/types.go searchableByDefault 一致的缺省值。

CREATE VIRTUAL TABLE entries_fts USING fts5(
    content,
    title,
    entry_id UNINDEXED,
    tokenize = 'trigram case_sensitive 0'
);

-- 空 config 先归一为空对象，后续语句可直接 json_extract
UPDATE fields SET config = '{}' WHERE TRIM(COALESCE(config, '')) = '';

UPDATE fields SET config = json_set(
    config,
    '$.searchable', CASE
        WHEN field_type IN ('text', 'textarea', 'richtext', 'url', 'email', 'phone',
                            'landline', 'idcard', 'time', 'daterange', 'timerange', 'select',
                            'multiselect', 'user', 'number', 'date', 'datetime',
                            'image', 'video', 'audio', 'document', 'archive')
            THEN COALESCE(json_extract(config, '$.searchable'), 1)
        ELSE COALESCE(json_extract(config, '$.searchable'), 0)
    END
);
