-- ==========================================
-- options 表补充元数据：created_at / updated_at
-- ==========================================
-- 说明：
--   * SQLite 的 ALTER TABLE ADD COLUMN 不支持表达式默认值，
--     因此按标准流程重建表（数据原样保留）。
--   * 旧行的时间戳统一取迁移执行时刻（原值未记录过）。
--   * 重建表必须保留 0003 引入的 parent_id（树形结构），
--     并同步迁移该列数据。

CREATE TABLE options_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    option_set_id INTEGER NOT NULL REFERENCES option_sets (id) ON DELETE CASCADE,
    parent_id     INTEGER REFERENCES options (id) ON DELETE CASCADE,
    label         TEXT    NOT NULL,
    value         TEXT    NOT NULL,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    enabled       INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at    TEXT    NOT NULL DEFAULT (datetime('now'))
);

INSERT INTO options_new (id, parent_id, option_set_id, label, value, sort_order, enabled)
    SELECT id, parent_id, option_set_id, label, value, sort_order, enabled FROM options;

DROP TABLE options;
ALTER TABLE options_new RENAME TO options;

CREATE INDEX idx_options_option_set_id ON options (option_set_id);
CREATE UNIQUE INDEX idx_options_set_value ON options (option_set_id, value);
