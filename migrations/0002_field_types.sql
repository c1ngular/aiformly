-- 0002: 字段类型注册表化 —— fields 去掉 field_type CHECK 约束、加 config 列；新增 uploads 表。
-- 说明：
--   * 合法 field_type 由服务端类型注册表（internal/fields）校验，不在 DB 层枚举。
--   * SQLite 移除 CHECK 需重建表；迁移 runner 在事务内执行，重建段依赖
--     foreign_keys=OFF（runner 连接约定，见 db.Migrate 调用方）。

CREATE TABLE fields_new (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    registry_type_id INTEGER NOT NULL REFERENCES registry_types (id) ON DELETE CASCADE,
    key              TEXT    NOT NULL,
    name             TEXT    NOT NULL,
    field_type       TEXT    NOT NULL,   -- 合法值由服务端类型注册表校验
    required         INTEGER NOT NULL DEFAULT 0,
    option_set_id    INTEGER REFERENCES option_sets (id),   -- 仅 select/multiselect 使用
    config           TEXT    NOT NULL DEFAULT '{}',     -- 类型特有配置（JSON，schema 由注册表定义）
    sort_order       INTEGER NOT NULL DEFAULT 0,
    enabled          INTEGER NOT NULL DEFAULT 1,
    created_at       TEXT    NOT NULL DEFAULT (datetime('now')),
    updated_at       TEXT    NOT NULL DEFAULT (datetime('now'))
);
INSERT INTO fields_new
    (id, registry_type_id, key, name, field_type, required, option_set_id,
     sort_order, enabled, created_at, updated_at)
SELECT id, registry_type_id, key, name, field_type, required, option_set_id,
       sort_order, enabled, created_at, updated_at
FROM fields;
DROP TABLE fields;
ALTER TABLE fields_new RENAME TO fields;
CREATE UNIQUE INDEX idx_fields_type_key ON fields (registry_type_id, key);
CREATE INDEX idx_fields_type_sort ON fields (registry_type_id, sort_order);

-- ---------- 上传文件 ----------
-- 上传先落盘 + 入库，字段值里只存 upload id（多文件逗号分隔，同 multiselect 约定）
CREATE TABLE uploads (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    stored_name   TEXT    NOT NULL,      -- 磁盘文件名（随机名 + 白名单扩展名）
    original_name TEXT    NOT NULL,      -- 用户原始文件名快照
    mime          TEXT    NOT NULL DEFAULT '',
    size          INTEGER NOT NULL DEFAULT 0,
    kind          TEXT    NOT NULL CHECK (kind IN ('image', 'video', 'audio', 'file')),
    uploaded_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at    TEXT    NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_uploads_uploaded_by ON uploads (uploaded_by);
