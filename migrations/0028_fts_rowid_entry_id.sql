-- ==========================================
-- 全局搜索索引：rowid 对齐 entry_id，消除每次写入的全表扫描
-- ==========================================
-- 背景（docs/search_design.md §4）：entries_fts 的 entry_id 是 UNINDEXED 列，
-- `DELETE FROM entries_fts WHERE entry_id = ?` 无法走索引——每条记录的新增/编辑/
-- 删除都要把整张 FTS 表扫一遍（O(N)）。FTS5 的隐式 rowid 是主键索引：把 rowid
-- 对齐成 entry_id 后，定位/删除走 rowid（O(log N)）。
--
-- 虚拟表不能改列定义，故重建后逐行复制；ROW_NUMBER 去重兜住历史漂移
-- （旧实现若留下重复 entry_id，直接复制会撞 rowid 唯一约束导致迁移失败）。

CREATE VIRTUAL TABLE entries_fts_new USING fts5(
    content,
    title,
    entry_id UNINDEXED,
    tokenize = 'trigram case_sensitive 0'
);

INSERT INTO entries_fts_new (rowid, content, title, entry_id)
SELECT entry_id, content, title, entry_id FROM (
    SELECT entry_id, content, title,
           ROW_NUMBER() OVER (PARTITION BY entry_id ORDER BY rowid) AS rn
    FROM entries_fts
    WHERE entry_id IS NOT NULL
) WHERE rn = 1;

DROP TABLE entries_fts;
ALTER TABLE entries_fts_new RENAME TO entries_fts;
