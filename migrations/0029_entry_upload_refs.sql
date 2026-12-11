-- ==========================================
-- 附件引用表：把「逗号分隔 upload id」的填报值归一化，附件判定与清扫走索引
-- ==========================================
-- 背景：填报值里只存 upload id（多文件逗号分隔、无外键），附件访问判定
-- （policy.CanAccessUpload）、批量元数据、孤儿清扫都要对 entry_values 做
-- instr(',' || value || ',', ',' || ? || ',') 整值匹配——该谓词无法走索引，
-- 每次附件下载都是一次 entry_values 全表扫描（批量元数据最多 100 次）。
-- 归一化成 (upload_id, entry_id, field_id) 后三者都走主键/二级索引。
--
-- 维护点（见 internal/api/entries_handler.go）：
--   * 记录创建/更新在同事务内重写本表；
--   * 记录删除、字段删除靠外键级联；
--   * 字段改类型要求无存量值（fields_handler 护栏），故无需按类型重建引用。
--   * upload_id 刻意不建外键：存量/历史值可能引用已被清理的上传（悬挂引用），
--     建外键会让保存这样的记录直接失败；访问判定先查 uploads 行，不存在即拒绝，
--     悬挂引用不会放大权限。
-- 上传类字段类型清单须与 internal/fields 注册表 Storage="file" 保持一致：
-- image / video / audio / document / archive。

CREATE TABLE entry_upload_refs (
    upload_id INTEGER NOT NULL,
    entry_id  INTEGER NOT NULL,
    field_id  INTEGER NOT NULL,
    PRIMARY KEY (upload_id, entry_id, field_id),
    FOREIGN KEY (entry_id) REFERENCES entries(id) ON DELETE CASCADE,
    FOREIGN KEY (field_id) REFERENCES fields(id)  ON DELETE CASCADE
);
CREATE INDEX idx_entry_upload_refs_entry ON entry_upload_refs(entry_id);

-- 存量回填：递归 CTE 按逗号拆分，仅保留纯数字 token（脏值不入表）。
WITH RECURSIVE split(entry_id, field_id, token, rest) AS (
    SELECT ev.entry_id, ev.field_id, '', ev.value || ','
    FROM entry_values ev
    JOIN fields f ON f.id = ev.field_id
    WHERE f.field_type IN ('image', 'video', 'audio', 'document', 'archive')
      AND TRIM(ev.value) <> ''
    UNION ALL
    SELECT entry_id, field_id,
           TRIM(SUBSTR(rest, 1, INSTR(rest, ',') - 1)),
           SUBSTR(rest, INSTR(rest, ',') + 1)
    FROM split
    WHERE rest <> ''
)
INSERT OR IGNORE INTO entry_upload_refs (upload_id, entry_id, field_id)
SELECT DISTINCT CAST(token AS INTEGER), entry_id, field_id
FROM split
WHERE token <> '' AND token NOT GLOB '*[^0-9]*';
