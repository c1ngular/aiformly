# AIFormly 唯一性约束设计（迁移 0010）

> 状态：已实现（2026-11-28）。覆盖：字段级唯一开关、users 联系方式唯一、uploads 落盘名兜底、冗余索引清理、SQLite pragma 调优。

## 1. 目标与原则

- **用户选语义，代码管机制，数据库做保证**：管理员只面对"唯一"开关（含义），应用把它确定性地翻译成 DDL（机制），强制力由 SQLite 唯一索引承担（保证）。
- **唯一性强制定在 DB 层**：`entry_values` 写入是先 DELETE 再逐行 INSERT，应用层 check-then-insert 在 WAL 并发下有竞态窗口（两个 deferred 事务都能通过 SELECT 再各自提交）；DB 约束是唯一可靠兜底。
- **不自动清洗客户数据**：开启唯一前若存量已有重复值，服务端拒绝（409）并给出重复值样例，清理哪些行是客户的业务决策。
- **完全可逆**：关闭开关 = 删索引 = 立即放开，零清理（索引存在期间不可能产生重复，关闭时数据必然干净）；不存在"开启后反悔导致数据锁死"的路径。

## 2. 字段级唯一开关

### 2.1 判据：单值类型才可唯一

> 值的形态是"单个原子值"才可唯一；逗号拼接的多值类型一律排除（整串唯一无真实场景，且与按 token 匹配的筛选语义冲突）。

| 类型 | 支持 unique | 理由 |
|---|---|---|
| text / textarea / url / email / phone / landline / idcard / time / color | ✓ | 单值文本；手机号/邮箱/证件号主战场（2026-11-29 扩编类型默认支持） |
| number / date / datetime | ✓ | 单值；"每日期一条记录"等场景合法 |
| select | ✓ | 单值（少见但语义明确） |
| richtext | ✓ | 单值，技术上成立 |
| **user** | **条件支持** | `multiple=0` 单值 ✓；`multiple=1` 逗号拼接 ✗ |
| multiselect | ✗ | 逗号拼接多值 |
| image / video / audio / document / archive | ✗ | 逗号拼接多值（2026-11-28 file 拆分为 document/archive） |
| daterange / timerange / switch / rate | ✗ | 复合值 / 值域过小（2026-11-29 新增类型，默认不支持） |

- `email` 类型的唯一索引用 `COLLATE NOCASE`：`A@x.com` 与 `a@x.com` 视为同一值。
- 白名单由服务端强制（Create/Update 均校验），前端仅按 `/api/field-types` 新增的 `supports_unique` 隐藏开关——前端可被绕过，服务端是唯一防线。
- `user` 类型改 config `multiple=1` 或改类型到非白名单时，若开关处于开启状态 → 409"请先关闭唯一开关"，显式拒绝、不静默改写。

### 2.2 存储

`fields` 加一列（`ALTER TABLE ADD COLUMN`，无需重建表）：

```sql
ALTER TABLE fields ADD COLUMN unique_flag INTEGER NOT NULL DEFAULT 0;
```

不做成 per-type `ConfigParam`：唯一是横切关注点（需要 DB DDL + 值表约束），列形态让所有白名单类型统一表达，且 API/前端直接可读。

### 2.3 索引生命周期

按字段动态建删 partial unique index（SQLite 索引 WHERE 子句不允许子查询引用其他表，按字段建是唯一 DB 级方案）：

```sql
-- 命名固定 idx_ev_uniq_<field_id>，可重放、可清理
CREATE UNIQUE INDEX IF NOT EXISTS idx_ev_uniq_<field_id>
    ON entry_values (value COLLATE NOCASE)   -- 仅 email 类型加 NOCASE
    WHERE field_id = <field_id> AND value <> '';
DROP INDEX IF EXISTS idx_ev_uniq_<field_id>;
```

- **空值豁免**：`WHERE value <> ''`，非必填字段允许多条空值。
- 开关 OFF→ON：先查重（`GROUP BY value HAVING COUNT(*)>1`，取 5 条样例）→ 有重复 409，无重复建索引。
- 开关 ON→OFF：删索引，立即放开。
- 类型变更且开关保持 ON：索引 collation 可能变化（如 text→email），DROP + 重建。
- 字段删除：无存量值才允许删（既有规则），删除成功后同步 DROP 索引，不留孤儿。
- **信息类型删除**：字段随 CASCADE 删除但索引不会，先 DROP 该类型下所有唯一索引再删类型（同事务），避免孤儿索引残留。
- 字段停用：索引保留（停用字段不参与提交写入，索引闲置无害），重新启用后继续生效。

### 2.4 状态转换矩阵

| 转换 | 行为 | 数据影响 |
|---|---|---|
| OFF → ON（无重复） | 建索引，立即生效 | 无 |
| OFF → ON（有重复） | 拒绝，409 附重复值样例，存量不动 | 无，需人工清理后重试 |
| ON → OFF | 删索引，立即放开 | 无——开启期间 DB 不允许重复进入，关闭时数据必然干净 |
| ON → OFF → ON | 重新查重；OFF 窗口期累积的重复会挡住重新开启 | 无，同样先清后开 |

## 3. users 联系方式唯一

`users.email / users.phone` 是可选资料，补 partial unique index（空值豁免），由 **0020 迁移**落地：

```sql
CREATE UNIQUE INDEX idx_users_email ON users (email COLLATE NOCASE) WHERE email <> '';
CREATE UNIQUE INDEX idx_users_phone ON users (phone) WHERE phone <> '';
```

- **存量去重后强制建索引**（0020，取代此前的 fail-open 守护式创建）：迁移先把重复联系方式置空（同邮箱按 NOCASE、同手机号仅保留最早账号，其余即「未填写」），随后无条件创建索引——唯一性不依赖启动时机，应用不会因历史脏数据拒启。旧 fail-open 方案在存量重复时会静默失去唯一性且永不自愈，已随 0020 移除（`PostMigrate` 仅保留 `PRAGMA optimize`）。
- 邮箱按 `COLLATE NOCASE` 判重（大小写不同视为同一邮箱），与冲突定位查询同口径。
- Create/Update 捕获冲突后细分报错（查询定位冲突列）："用户名已存在" / "该邮箱已被其他用户使用" / "该手机号已被其他用户使用"。

## 4. uploads 落盘名兜底

`stored_name` 由服务端 `crypto/rand` 16 字节生成，碰撞概率≈0，但索引代价极低，加 UNIQUE 防患万一：

```sql
CREATE UNIQUE INDEX idx_uploads_stored_name ON uploads (stored_name);
```

随机名生成机制保证现存数据不可能重复，迁移中无条件创建。

## 5. 冗余索引清理

`idx_options_option_set_id` 是 `idx_options_set_value (option_set_id, value)` 的最左前缀，纯写放大无读收益，DROP（`IF EXISTS` 幂等）。

## 6. SQLite pragma 调优

- **`synchronous=NORMAL`**：WAL 模式下标准搭配——写吞吐显著提升，崩溃安全语义不变（WAL 保证不损坏，NORMAL 仅在 OS 级断电时可能丢失最近事务）。仅当 `database.journal_mode` 为 WAL 时追加，其他模式维持 SQLite 默认 FULL。
- **`PRAGMA optimize`**：启动迁移完成后执行一次，自动更新查询计划统计（sqlite_stat1），零维护成本。

## 7. API 与前端变更

| 端点/页面 | 变更 |
|---|---|
| `GET /api/field-types` | 类型目录新增 `supports_unique`（user 为条件支持，前端叠加 multiple 判断） |
| `POST /api/registry-types/{id}/fields`、`PUT /api/fields/{id}` | body/响应增加 `unique`；白名单校验、开启前查重（附样例）、索引生命周期管理 |
| `POST /api/registry-types/{id}/entries`、`PUT /api/entries/{id}` | 唯一冲突 → 409"字段 X：该值已存在（唯一约束）"；同事务先删后插，自更新无误报 |
| `DELETE /api/registry-types/{id}` | 删除前清理该类型下字段唯一索引（同事务） |
| `POST /api/users`、`PUT /api/users/{id}` | email/phone 冲突细分 409 |
| 字段 Create/Update（审查加固） | select/multiselect 未携带 option_set_id 时返回 400（原先为空指针 panic） |
| 字段管理页 | "必填"旁新增"唯一"开关（非白名单类型隐藏）；表格新增"唯一"列 |
| 填报表单 / 用户管理 | 复用现有错误展示路径（409 消息直接呈现），表单数据不丢失 |

## 8. 客户影响

- **新装客户**：迁移自动执行，开箱即用，无感知差异。
- **存量升级**：`ADD COLUMN ... DEFAULT 0` 秒级完成；所有现有字段默认非唯一，**行为零变化**；users 有历史重复仅日志告警不阻断启动；`synchronous=NORMAL` 上线后写响应更快。
- **管理员**：字段编辑多一个"唯一"开关；开启被拒时收到重复值样例；用户管理撞 email/phone 得到明确 409。
- **填报用户**：撞唯一值时表单不丢已填内容，报错精确到字段名；空值永远不受限；开关关闭后限制立即消失。
- **运维**：索引随 .db 备份走；回滚 = 删索引 + 忽略新列；API 新增字段均为增量变更，无破坏性。

## 9. 明确不做

- 不让用户自由管理任意索引（访问路径属于代码，运行时 DDL 仅限唯一开关这一条确定性路径）。
- 不自动去重/清洗任何存量业务数据。
- 不给多值类型提供唯一开关。
- 不做跨字段联合唯一（场景未出现，出现时再设计）。
- 不改填报值的存储语义（不做 trim 等归一化，存量数据行为不变）。
