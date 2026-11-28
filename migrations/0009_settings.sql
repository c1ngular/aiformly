-- ==========================================
-- 0009: 运行时设置表
-- ==========================================
-- 说明：
--   * 存放管理员可在线调整的行为开关（区别于 app.yaml：改 yaml 需重启）。
--   * 键不存在时代码使用内置缺省值，因此不预置数据行；
--     当前唯一键 entries_visibility（all=登录可查看全部信息记录 / own=仅本人），
--     缺省 all。
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
