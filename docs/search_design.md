# 全局搜索设计（global search）

跨信息类型的关键字搜索：一次查询命中所有可见类型的全部可检索字段值。
基于 SQLite FTS5 内建实现——不引入外部搜索引擎（保持离线单二进制、
单 SQLite 文件、事务一致的部署形态）。

## 1. 分词器：trigram

FTS5 默认分词器 `unicode61` 把一整段连续汉字当作一个 token，
中文子串搜索基本不可用。本系统内容以中文为主，选用 **trigram** 分词器：

```sql
tokenize = 'trigram case_sensitive 0'
```

| 维度 | unicode61（默认） | trigram（采用） |
|---|---|---|
| 中文分词 | 整段连续汉字算 1 个 token，搜「填报」匹配不到 | 滑动三元组，任意 ≥3 字子串可命中 |
| 英文/数字 | 按词切分 | 子串匹配（`log` 命中 `login`），搜索框场景反而符合直觉 |
| 最短查询词 | 无限制 | ≥3 字符；更短走 LIKE 兜底 |
| 索引体积 | 约 1x 原文 | 约 3x 原文 |

- 分词器在建表时固定，事后更换须重建表——新项目在 dev 期从第一天即用 trigram，零迁移成本。
- 中文用户高频输入 1–2 字关键词（如「值班」）：低于 3 字符的查询自动回退
  对同一张 FTS 表做 `LIKE '%q%'` 全表扫描（内部系统量级完全可承受）。
- 保持 `detail=full`（默认），`snippet()` 高亮依赖它。

## 2. 索引模型：一条记录一行

`entry_values` 是 EAV（一字段一行），搜索以记录为粒度，故 FTS 表按
**记录聚合**建模，元数据列不参与分词：

```sql
CREATE VIRTUAL TABLE entries_fts USING fts5(
    content,              -- 全部可检索字段值的聚合文本
    title,                -- 首个可检索 text 字段值（列表摘要同口径），bm25 加权用
    entry_id UNINDEXED,   -- 冗余列：rowid 已对齐 entry_id（迁移 0028），保留兼容
    tokenize = 'trigram case_sensitive 0'
);
```

**rowid 对齐 entry_id（迁移 0028）**：`entry_id` 是 UNINDEXED 列，`DELETE ... WHERE
entry_id = ?` 无法走索引——每条记录的新增/编辑/删除都要把整张 FTS 表扫一遍。
FTS5 的隐式 `rowid` 是主键索引，写入时显式指定 `rowid = entry_id`，删除/定位与
查询连接（`JOIN entries e ON e.id = entries_fts.rowid`）全部走 rowid（O(log N)）。
类型维度不进 FTS 表（权限与类型过滤永远后置，见 §5）。

## 3. 可检索文本渲染（`searchableText`）

不索引原始存储值（`entry_values.value`），索引**人可读的渲染文本**，
与导出/列表摘要同口径。单一函数按字段类型渲染：

| Storage | 类型 | 索引内容 |
|---|---|---|
| text | text / textarea / url / email / phone / landline / idcard / time / 区间 / color | 原值 |
| text（选项） | select / multiselect | **选项标签**（存量存的是选项值，须解析标签） |
| user | user | **所选用户的显示名**（存量存的是用户 id） |
| html | richtext | **去 HTML 标签后的纯文本** |
| file | image / video / audio / document / archive | **uploads 表中的文件名**（存量存的是文件 id） |
| number | number / rate | 渲染后的数值文本 |
| date | date / datetime | 渲染后的日期文本 |

字段级开关沿用公共配置项模式（同 `print_visible` / `export_visible` / `sortable`）：
新增 `searchable`（Group `"search"`，0 关 / 1 开），默认值按类型适配——
文本类、选项标签、上传文件名默认开；switch / rate / color 默认关。
迁移一次性回填存量字段 config 键（同 0016 的做法）。

## 4. 写路径：事务内同步

不用触发器——选项标签 / 用户名 / 文件名的解析需要 Go 侧查表，
且保存路径本就持有这些数据。**在记录创建/更新/删除的同一事务内**
重建该记录的单条 FTS 行（按 `rowid` 删除 + 带 `rowid` 插入）：

- 记录删除：FTS 虚拟表不参与外键级联，删除路径显式同步。
- 漂移修正：维护页新增「重建搜索索引」动作（全量重建，事务内分块提交）；
  迁移时对存量记录做一次性回填。

## 5. 查询路径

```
q → 拆分 token → 每个用双引号包裹（防 FTS5 语法注入）
  → 有 <3 字符 token → 整体回退 LIKE '%q%'（对 content/title）
  → 否则 MATCH entries_fts
  → JOIN entries e ON e.id = entries_fts.rowid 取元数据（registry_type_id / state / updated_at）
  → 服务端权限过滤（永远后置于 MATCH，权限不入索引）：
      类型 view=deny → 排除；类型不存在 → 排除
      作用域 own → created_by = 当前用户
  → 可选 ?type_id= / ?state= 过滤
  → ORDER BY bm25(entries_fts, 1.0, 4.0)   -- 列序 content=1.0、title=4.0（title 权重 > 正文）
  → LIMIT / OFFSET + snippet(entries_fts, 0, '<mark>', '</mark>', '…', 12)
```

- 权限口径与列表页一致（经 `internal/policy.VisibleTypes` 解析 view 作用域），
  搜索结果与列表可见性零分歧（`internal/api/search_handler.go:108-121`）。
- **不再按 `enabled = 1` 过滤**（迁移 0026 后已修正）：停用与归档类型的历史记录
  仍会出现在搜索结果里，与记录列表/详情/导出/概览统计同口径。
- 空白查询 → 400；结果带 type_id / type_name / title / snippet / updated_at。

## 6. API

| 端点 | 权限 | 说明 |
|---|---|---|
| `GET /api/search?q=&type_id=&state=&limit=&offset=` | 登录 | 全局搜索；权限后置过滤 |
| `POST /api/maintenance/search/rebuild` | 矩阵 `system.admin` | 全量重建 FTS 索引（维护页动作） |

## 7. 前端

- `BasicLayout` 顶栏新增全局搜索框（防抖，回车跳转结果页）。
- `/search` 结果页：按信息类型分组展示，类型徽标 + 标题 + 高亮摘要 +
  更新时间，点击进入记录详情页 `/registry/:typeId/entry/:id`。
- 字段编辑抽屉自动按 schema 渲染 `searchable` 开关（Group search 卡）。

## 8. 迁移（0024 / 0028）

```sql
-- 0024：建表 + 存量字段 config 回填 searchable 缺省值（同 0016 模式）
CREATE VIRTUAL TABLE entries_fts USING fts5(...);
-- 0028：重建表并把 rowid 对齐 entry_id（消除每次写入的全表扫描，见 §2）
```

存量记录的 FTS 回填在 Go 侧 post-migrate 执行（需解析选项标签/用户名/文件名）；
回填幂等（FTS 行数与 entries 行数一致则跳过）。0028 是一次性重建（复制全部索引行），
大库首次升级会多花一点启动时间。

## 10. 已知边界

- **用户改名不触发重建**：选项标签变更（`UpdateOption`）与字段定义变更
  （searchable 开关/类型/选项集）会按类型自动重建索引，但用户 display_name
  变更暂不触发（涉及全类型扫描，阻塞写请求不值得）——由维护页
  「重建搜索索引」兜底刷新。
- 富文本去标签采用**空串替换**（非空格）：行内标签（如 `<b>`）不打断中文
  词序，跨标签子串仍可命中；块级标签相邻产生的跨段连接只可能造成无害的
  多余可命中子串。
- 记录流转状态（workflow transition）不参与索引渲染，改状态无需重建索引行；
  查询侧 `state` 筛选经 JOIN entries 实时过滤。

## 9. 测试

- `internal/search` 单测：渲染表全类型覆盖、token 转义（引号/FTS 语法字符）、
  <3 字符 LIKE 兜底、权限后置过滤（deny 剔除 / own 限定）、重建幂等。
- API 测试：搜索端点权限矩阵、type_id/state 过滤、空查询 400。
- 迁移测试：entries_fts 表与 trigram 分词器、searchable 缺省回填（显式值保留）、
  中文子串 MATCH。
- 门禁：npm test + build / gofmt / vet / `go test -race ./...`（见 `.github/workflows/ci.yml`）；
  dev 环境浏览器端到端（中文关键词、短词兜底、结果点击进详情、维护页重建）。
