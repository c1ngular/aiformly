-- 0003: 选项管理完整化 —— 选项集支持 list/tree 结构、选项支持父子层级、value 集合内唯一。
-- 说明：
--   * kind 区分选项集结构：list 平铺（行为与旧版一致），tree 层级（前端用级联/树选择渲染）。
--   * options.parent_id 仅 tree 使用；创建后不可变（只能挂到已存在节点，天然无环）。
--   * value 全集合内唯一；建唯一索引前需确认存量无重复（全新库必然满足）。

ALTER TABLE option_sets ADD COLUMN kind TEXT NOT NULL DEFAULT 'list'
    CHECK (kind IN ('list', 'tree'));

ALTER TABLE options ADD COLUMN parent_id INTEGER REFERENCES options (id) ON DELETE CASCADE;

CREATE UNIQUE INDEX idx_options_set_value ON options (option_set_id, value);
