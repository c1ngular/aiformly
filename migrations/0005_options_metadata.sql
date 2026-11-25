-- ==========================================
-- options 表补充元数据：created_at / updated_at
-- ==========================================
-- 说明：
--   * SQLite 的 ALTER TABLE ADD COLUMN 不支持表达式默认值，
--     因此按标准流程重建表（数据原样保留）。
--   * 旧行的时间戳统一取迁移执行时刻（原值未记录过）。

CREATE TABLE options_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    option_set_id INTEGER NOT NULL REFERENCES option_sets (id) ON DELETE CASCADE,
    label         TEXT    NOT NULL,
    value         TEXT    NOT NULL,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    enabled       INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at    TEXT    NOT NULL DEFAULT (datetime('now'))
);

INSERT INTO options_new (id, option_set_id, label, value, sort_order, enabled)
    SELECT id, option_set_id, label, value, sort_order, enabled FROM options;

DROP TABLE options;
ALTER TABLE options_new RENAME TO options;

CREATE INDEX idx_options_option_set_id ON options (option_set_id);
