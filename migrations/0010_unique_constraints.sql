-- ==========================================
-- 0010: 唯一性约束补全
-- ==========================================
-- 说明（设计见 docs/unique_constraint_design.md）：
--   * fields 加唯一开关列；默认 0 = 非唯一，存量字段行为零变化。
--   * 白名单（单值类型）由服务端 fields 包强制，DB 层不枚举类型。
--   * entry_values 的按字段唯一索引不在本迁移建——索引随开关动态
--     建/删（fields_handler 生命周期管理），命名 idx_ev_uniq_<field_id>。
--   * users.email/phone 唯一索引同样不在本迁移：存量部署可能已有
--     重复值，CREATE UNIQUE INDEX 会失败并阻断启动；由服务端启动时
--     守护式创建（有重复则跳过并告警，下次重启重试），见 db 包。
--   * uploads.stored_name 由服务端随机生成，现存数据不可能重复，
--     可无条件创建唯一索引兜底。
--   * idx_options_option_set_id 是 idx_options_set_value 的最左前缀，
--     纯写放大无读收益，删除。

ALTER TABLE fields ADD COLUMN unique_flag INTEGER NOT NULL DEFAULT 0;

CREATE UNIQUE INDEX idx_uploads_stored_name ON uploads (stored_name);

DROP INDEX IF EXISTS idx_options_option_set_id;
