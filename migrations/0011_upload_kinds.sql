-- ==========================================
-- 0011: 上传类型细化 —— 泛型 file 拆分为 document 与 archive
-- ==========================================
-- 说明（设计见 docs/field_design.md §6）：
--   * 泛型「文件上传」语义过宽，拆为两个内容明确的类型：
--     document 文档上传（pdf/word/excel/ppt/txt/csv/md）
--     archive  压缩包上传（zip/7z/rar/tar/gz/tgz/bz2/xz）
--   * uploads.kind 的 CHECK 约束枚举需更新；SQLite 不能 ALTER CHECK，
--     按标准流程重建表。kind='file' 的存量行统一映射为 'document'
--     （存量 zip 附件不受影响，仍可正常下载；如需继续上传压缩包，
--     请在类型管理中改用 archive 字段）。
--   * fields.field_type 无 CHECK 约束（0002 已移除），直接 UPDATE 即可；
--     config（max_size_mb/max_count）schema 与 document 完全一致，无需变更。
--   * 落盘文件名与 kind 无关（随机名平铺存储），重建表不影响存量文件读取。

UPDATE fields SET field_type = 'document' WHERE field_type = 'file';

CREATE TABLE uploads_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    stored_name   TEXT    NOT NULL,      -- 磁盘文件名（随机名 + 白名单扩展名）
    original_name TEXT    NOT NULL,      -- 用户原始文件名快照
    mime          TEXT    NOT NULL DEFAULT '',
    size          INTEGER NOT NULL DEFAULT 0,
    kind          TEXT    NOT NULL CHECK (kind IN ('image', 'video', 'audio', 'document', 'archive')),
    uploaded_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at    TEXT    NOT NULL DEFAULT (datetime('now'))
);

INSERT INTO uploads_new (id, stored_name, original_name, mime, size, kind, uploaded_by, created_at)
SELECT id, stored_name, original_name, mime, size,
       CASE kind WHEN 'file' THEN 'document' ELSE kind END,
       uploaded_by, created_at
FROM uploads;

DROP TABLE uploads;
ALTER TABLE uploads_new RENAME TO uploads;

CREATE INDEX idx_uploads_uploaded_by ON uploads (uploaded_by);
CREATE UNIQUE INDEX idx_uploads_stored_name ON uploads (stored_name);
