# AIFormly 字段管理设计（Phase 2：字段类型体系）

> 状态：已实现（2026-11-25）。迁移 SQL 已用 sqlite3 验证；服务端 + 字段管理页已落地并完成端到端冒烟。
> Phase 1（字段/信息类型 CRUD + 字段管理页）已在 ac88298 落地，本文档在其上扩展。
> 后续演进：2026-11-28 上传类型拆分（§6.4，迁移 0011）；2026-11-29 类型扩编至 25 种
> （§4，含 rate）+ pattern/日期范围配置 + 字段级单文件上限强制（§6.2）+ 字段级 tips
> 说明（迁移 0012）+ 布局/步长/多选上限等控件行为配置；2026-11-29 默认值 + 选项颜色
> 元数据（迁移 0013）+ 日期快捷项/含秒/自适应行数/工具栏预设/拖拽/树形展开层级/周起始日；
> 2026-12-02 条件字段显示（§9.1，迁移 0021）。

## 1. 目标与原则

- **类型注册表是唯一事实来源**：字段类型的合法清单、显示名、存储语义、特有配置、值校验规则全部收敛到 Go 代码一处；DB 不再用 CHECK 约束锁类型清单。
- **元数据驱动前端**：服务端通过 `GET /api/field-types` 输出类型目录（含配置项 schema），前端字段管理页的类型下拉、配置表单、填报表单控件全部由目录驱动，加类型不改前端结构。
- **新增类型零迁移**：加类型 = 注册一个 `FieldTypeDef`（+前端控件映射），不写 SQL 迁移。
- **值统一 TEXT 存储**：`entry_values.value` 约定不变；多选与多文件均用逗号分隔 id/value。
- **上传安全红线**：扩展名+MIME 白名单、大小上限、随机落盘文件名、HTML/JS/SVG 等可执行内容一律拒绝或强制下载。

## 2. 现状与问题

| 问题 | 现状表现 |
|---|---|
| 类型清单三处重复 | `fields.field_type` CHECK 约束、[fields_handler.go](../internal/api/fields_handler.go) `validFieldTypes` map、前端硬编码下拉 |
| 新增类型要改迁移 | CHECK 约束导致每加一种类型都要重建表 |
| 类型无特有配置 | 数字没法限 min/max，文本没法限长度 |
| 值校验缺失 | 填报值不按类型校验格式与范围 |
| 上传类字段不存在 | 图片/文件填报无承载 |

## 3. 类型注册表（Go）

```go
// internal/fields/types.go（与实现一致）
type ConfigParam struct {
    Key     string   `json:"key"`              // 如 max_length
    Type    string   `json:"type"`             // number / string
    Label   string   `json:"label"`            // 如 "最大长度"
    Control string   `json:"control,omitempty"` // 控件提示：switch / date（缺省按 Type 推导）
    Kind    string   `json:"kind,omitempty"`   // string 附加格式约束：regex / date（保存时校验）
    Min,Max *float64 `json:"min,omitempty"`    // number：范围；string：Max=最大长度
    Default any      `json:"default,omitempty"`
}

type FieldTypeDef struct {
    Code           string        // text / number / image ...
    Name           string        // 显示名（单行文本）
    Storage        string        // text / number / date / html / file / user
    NeedsOptionSet bool          // select/multiselect 必须挂选项集
    SupportsUnique bool          // 单值类型才支持唯一开关（user 另需 multiple=0）
    ConfigSchema   []ConfigParam // 配置项 schema（服务端校验 + 前端渲染）
    validate       func(value string, cfg map[string]any) error // 私有，经 ValidateValue/ValidateValueFull 调用
}

// UploadKind()：上传类（Storage==file）返回 code（= uploads.kind），其余空串
```

- `ConfigSchema` 同时承担两个职责：服务端校验/规范化 `fields.config` JSON（未知键、越界值、
  `kind` 格式约束拒绝），前端按 schema 动态渲染"字段配置"表单。
- `validate` 只做值格式校验；必填（required）、引用有效性（选项集/用户/上传 id）由
  `ValidateValueFull` 查库统一处理。

## 4. 类型目录（25 种）

| Code | 名称 | Storage | Config 配置项 | 值校验 |
|---|---|---|---|---|
| text | 单行文本 | text | `max_length`(默认200), `placeholder`, `pattern`(正则，RE2) | 长度 ≤ max_length；pattern 非空时须匹配 |
| textarea | 多行文本 | text | `max_length`(默认2000), `placeholder`, `pattern`(正则，RE2), `min_rows`(默认3), `max_rows`(0 不限) | 同上 |
| number | 数字 | number | `min`, `max`, `decimal_places`(0-6，默认 2，0 为整数), `step`(步长，UI 行为), `suffix`(单位后缀) | ParseFloat + 范围 + 精度 |
| date | 日期 | date | `min_date`, `max_date`（YYYY-MM-DD，可选）, `presets`(快捷项 token 集合) | `2006-01-02` + 范围 |
| **datetime** | 日期时间 | date | `min_date`, `max_date`, `presets` | `2006-01-02T15:04:05` + 范围 |
| select | 单选 | text | `layout`(dropdown/radio), `expand_level`(树形展开层级) | 值 ∈ 选项集启用项 |
| multiselect | 多选 | text | `layout`(dropdown/checkbox), `max_selected`(0 不限), `expand_level` | 逗号分隔，逐项 ∈ 启用项，去重，≤ max_selected |
| **user** | 人员 | user | `multiple`(默认 false) | user_id（多选逗号分隔），须为存在用户；展示反查姓名。如"填报人"、"添加人" |
| **url** | 链接 | text | — | http/https 且可解析，≤ 2000 字符 |
| **email** | 邮箱 | text | — | net/mail 可解析，≤ 254 字符 |
| **phone** | 手机号 | text | — | `^1[3-9]\d{9}$` |
| **landline** | 固定电话 | text | — | `^0\d{2,3}-\d{7,8}(-\d{1,6})?$`（区号-号码-可选分机） |
| **idcard** | 身份证号 | text | — | 18 位 GB 11643 校验码 + 出生日期段验证 |
| **time** | 时间 | text | `with_seconds`(默认 false) | `HH:mm`；含秒时兼容 `HH:mm:ss` |
| **daterange** | 日期区间 | text | `presets` | `start,end` 两段日期，start ≤ end（端点相同合法） |
| **timerange** | 时间区间 | text | `with_seconds` | `start,end` 两段 HH:mm(:ss)，start ≤ end |
| **color** | 颜色 | text | — | `#RRGGBB` |
| **switch** | 是否 | text | — | 仅 "1"/"0" |
| **rate** | 评分 | number | `max`(1-10，默认5), `allow_half`(默认 false) | 0 ~ max；整数或 0.5 步进（按 allow_half）；0 = 清除态 |
| **richtext** | 富文本 | html | `max_length`(默认20000), `toolbar`(full/simple), `height`(px，默认300), `placeholder` | 入库前白名单净化（§7） |
| **image** | 图片上传 | file | `max_size_mb`(默认5), `max_count`(默认5) | §6 |
| **video** | 视频上传 | file | `max_size_mb`(默认200), `max_count`(默认3) | §6 |
| **audio** | 音频上传 | file | `max_size_mb`(默认20), `max_count`(默认5) | §6 |
| **document** | 文档上传 | file | `max_size_mb`(默认50), `max_count`(默认10), `draggable`(默认 true) | §6 |
| **archive** | 压缩包上传 | file | `max_size_mb`(默认200), `max_count`(默认5), `draggable`(默认 true) | §6 |

- `pattern`（text/textarea）与 `min_date`/`max_date`（date/datetime）为 string 类配置项，
  带 `kind` 格式约束（regex / date / presets），字段保存时即校验配置本身合法性（非法正则/
  非法日期/非法快捷项 token 拒绝）；`layout` 为 enum 约束（`ConfigParam.Enum`），非法取值
  同样保存时拒绝。presets 词表：today/yesterday/this_week/last_week/this_month/last_month。
- 配置分组 `ConfigParam.Group`（2026-11-30）：空 = 基础配置（抽屉内联）；`print` = 打印设置卡；
  `export` = 导出设置卡。前端字段编辑抽屉按分组渲染独立卡片，卡片内嵌渲染示例
  （共享组件 FieldValueView，`mode: web/print/export` 三态，与详情页/打印/Excel 导出同源口径）。
- 公共配置项 `print_visible`（所有类型，print 组）：打印/PDF 的字段级可见开关，
  0 隐藏 / 1 显示（默认 1），buildCatalog 统一注册进全部类型 schema；打印时隐藏的字段
  在 Web 视图不受影响。
- 公共配置项 `full_width`（所有类型，print 组）：「独占整行」，卡片式布局统一语义——
  详情页双列网格、打印/PDF（所见即所得）、未来 .doc 导出中独占整行；Excel 为列式表格，
  该概念不适用。默认值按类型适配（richtext/textarea/image/video/audio/document/archive
  默认 1，其余默认 0），字段可按需覆盖。打印/PDF 为 WYSIWYG：列数与独占整行 span
  与详情页布局一致，不再强制单列。
- 公共配置项 `export_visible`（所有类型，export 组，2026-11-30）：导出对话框「导出字段」
  的字段级默认预选开关（默认 1 预选）。软默认语义——用户导出时可手动增删，服务端
  以对话框提交的字段清单为准。
- 公共配置项 `sortable`（所有类型，list 组，2026-11-30）：数据填报列表的列级排序开关
  （默认 1 开启）。默认值按类型适配（`sortableByDefault`）：单值有序类型默认开启
  （text/url/email/phone/landline/idcard/number/rate/date/datetime/time/daterange/
  timerange/switch/select/color），textarea/multiselect/user/richtext/上传五类默认 0，
  字段可按需覆盖。关闭后列表该列不显示排序箭头，服务端排序白名单同样拒绝该字段；
  排序表达式按字段类型映射，见 entry_design.md §2.1。迁移 0016 为存量 config 补全该键。
- 类型级呈现选项 `print_style`（print 组，仅存在呈现分歧的类型注册，2026-11-30）：
  image `thumb 缩略图 / link 文件名链接`（默认 thumb）、richtext `rich 富文本 / plain 纯文本`
  （默认 rich）、rate `text 文本 3/5 / stars 星级`（默认 text）、color `swatch 色块+HEX /
  text 纯HEX`（默认 swatch）、url `link 可点击 / text 纯文本`（默认 link）。
  固定退化形态（不设选项）：switch → 是/否文本、video/audio → 文件名链接、
  document/archive → 文件名链接、select/multiselect → 色点+标签。
- 类型级呈现选项 `export_style`（export 组，2026-11-30）：
  上传五类（image/video/audio/document/archive）`name 文件名 / link 文件名+单元格超链接`
  （默认 name；单值单元格才可点击，链接指向 `<scheme>://<host>/api/uploads/{id}/content`）、
  url `text 纯文本 / hyperlink 单元格超链接`（默认 text）、
  color `text HEX 文本 / fill 单元格填充色块`（默认 text）。
  固定导出口径（labeler.display）：选项/人员 → 显示文本（顿号连接）、richtext → 去标签
  纯文本、switch → 是/否、区间 → `A ~ B`、rate → 数值单元格。
- 导出对话框系统列（2026-11-30）：「序号列」（include_id，默认开）= 首列输出记录序号
  （entry ID，可回溯详情页「序号 #N」）；「提交信息」（include_created，默认开）=
  提交人/提交时间；「更新信息」（include_updated，默认开）= 更新人/更新时间
  （entries.updated_by 始终有值，与详情页口径一致；原 include_system 单开关废弃）。
- 存量数据一致性：迁移 0014 一次性按 schema 补全全部字段 config（公共键 + 类型级键，
  已有键保留），此后前端不做任何缺键兜底——config 键集与 schema 完全一致是前后端的
  共同契约。
- 字段级 `tips` 说明（迁移 0012）：控件下方说明文字，对所有类型生效，与 required 同层
  （字段属性而非类型 config），≤ 200 字符，前端经 t-form-item help 渲染。
- 字段级 `default_value` 默认值（迁移 0013）：新建填报时预填（编辑不受影响）；仅单值类型
  支持（上传/多选/区间除外，user 仅单选），字段保存时经 ValidateValueFull 查库校验
  （select 值 ∈ 启用项、user id 存在等）。
- 字段级 `visibility` 显示条件（迁移 0021，2026-12-02）：见 §9.1。
- 区间类型（daterange/timerange）与 switch/rate 不支持唯一约束（复合值/值域过小）。
- 2026-11-29 新增：phone/landline/idcard/time/daterange/timerange/color/switch/rate；
  前端控件对应 TDesign TimePicker / DateRangePicker / TimeRangePicker / ColorPicker /
  Switch / Rate。

`NeedsOptionSet` 为 true 的仅 select/multiselect，规则不变（创建/更新时必须挂选项集，其他类型强制清空引用）。

## 5. fields 表变更（迁移 0002，已验证）

- 新增 `config TEXT NOT NULL DEFAULT '{}'`（类型特有配置 JSON）。
- 去掉 `field_type` CHECK 约束（SQLite 需重建表；在 `foreign_keys=OFF` 下 `CREATE new → INSERT SELECT → DROP → RENAME`，存量数据原样保留，索引重建）。
- 新增 `uploads` 表（§6）。

```sql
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
```

完整迁移脚本见 `migrations/0002_field_types.sql`；`uploads.kind` 的 CHECK 约束后续由
迁移 0011 重建更新（file → document/archive），见 §6.4。

## 6. 上传子系统

### 6.1 流程

```
前端选文件 ──► POST /api/uploads (multipart: file + kind)
                 │  1) 登录即可（无独立权限码；普通用户填报也需要上传）
                 │  2) kind 合法；大小 ≤ 全局按 kind 上限（config/app.yaml security.upload）
                 │  3) 扩展名 ∈ 该 kind 白名单；MIME 探测（http.DetectContentType 前 512B）与扩展名族匹配
                 │  4) stored_name = crypto/rand 16字节 hex + 扩展名，落盘 uploads_dir
                 │  5) INSERT uploads；审计 upload:create
                 └─► 返回 {id, name, size, mime, url}

字段值提交 ──► entry_values.value = 逗号分隔 upload id（同 multiselect 约定）
              校验：id 均存在 uploads 表、kind 与字段类型匹配、数量 ≤ config.max_count
展示 ──► GET /api/uploads/{id}/content 流式返回（登录可见）
```

### 6.2 白名单与上限

| kind | 扩展名 | MIME 族 | 默认全局上限 |
|---|---|---|---|
| image | png jpg jpeg gif webp | image/* | 5 MB |
| video | mp4 webm | video/* | 200 MB |
| audio | mp3 wav ogg m4a | audio/* | 20 MB |
| document | pdf doc docx xls xlsx ppt pptx txt csv md | 按 magic 探测 | 50 MB |
| archive | zip 7z rar tar gz tgz bz2 xz | 按 magic 探测 | 200 MB |

- **拒绝清单优先**：html/htm/svg/js/exe/bat/sh 等无论挂哪个 kind 都拒绝（svg 含 XSS 向量）。
- `kind=document/archive` 的下载一律 `Content-Disposition: attachment`；image/video/audio 按 inline 返回且 `Content-Type` 用入库时的 mime。
- `fields.config.max_size_mb` 字段保存时强制 ≤ 对应 kind 全局上限（fields_handler 拒绝）；
  填报保存时对照 `uploads.size` 逐文件强制（ValidateValueFull，2026-11-29 补齐此前
  「仅 schema 声明、实际未强制」的缺口）。字段级 `max_count` 1-20。
- 存量上传的清理不靠删除端点，而靠引用扫描：记录单删/批删与编辑移除附件后自动清扫不再被引用的上传（`purgeUploads`）；表单里已上传但未随记录保存的草稿孤儿由系统维护页的 `POST /api/maintenance/uploads/purge-orphans` 按年龄护栏清扫（见 docs/maintenance_design.md §5.2）。引用扫描与删行同处一个写事务，扫描/删行失败整体跳过（宁留孤儿不误删在用文件）；记录写入侧在事务内复核新增引用的附件仍存在，避免清扫与写入交叉产生悬挂引用。
- **引用关系已归一化**（迁移 0029 `entry_upload_refs(upload_id, entry_id, field_id)`）：填报值里只存逗号分隔的 upload id，附件访问判定（`policy.CanAccessUpload`）、批量元数据与孤儿清扫原先都要对 `entry_values` 做 `instr` 整值匹配（无法走索引，每次下载一次全表扫描），现全部走该表索引。记录创建/更新在同事务内重写引用行，删除记录/字段时清理（另有外键级联兜底）；`upload_id` 不建外键（悬挂引用不得让保存历史记录失败，访问判定先查 `uploads` 行、不存在即拒绝）。

### 6.3 配置

复用 `config/app.yaml` 既有的 `security.upload` 段（扩展 dir 与按 kind 上限）：

```yaml
security:
  upload:
    enabled: true
    dir: "/var/lib/aiformly/uploads"   # 默认 data/uploads；生产随 SQLite 数据目录同寿命
    max_file_size: 268435456          # 单次上传请求硬上限（字节）
    max_size_mb: {image: 5, video: 200, audio: 20, document: 50, archive: 200}
```

字段级 `config.max_size_mb` 只能 ≤ 对应 kind 全局上限；上传目录不入 git。

### 6.4 类型拆分（迁移 0011，2026-11-28）

泛型「文件上传」（code `file`）语义过宽，拆为两个内容明确的类型：

- **document 文档上传**：pdf/doc/docx/xls/xlsx/ppt/pptx/txt/csv/md
- **archive 压缩包上传**：zip/7z/rar/tar/gz/tgz/bz2/xz（默认上限 200 MB）

迁移内容：`uploads.kind` 的 CHECK 约束更新（SQLite 不能 ALTER CHECK，按
`CREATE new → INSERT SELECT（file→document 映射）→ DROP → RENAME` 重建，索引重建）；
`fields.field_type` 无 CHECK，直接 UPDATE `file` → `document`（config schema 与
document 完全一致，存量配置无需变更）。存量 zip 附件不受影响（落盘文件名与 kind
无关），如需继续上传压缩包请改用 archive 字段。

## 7. 富文本（richtext）安全

- 值为 HTML 文本，直接 TEXT 存 `entry_values.value`。
- **入库前服务端净化**（白名单：段落/标题/加粗/斜体/列表/链接/表格等结构性标签，剥 script/style/事件属性），引入 `github.com/microcosm-CC/bluemonday`（本仓库首个第三方安全依赖，仅一处用途）。净化已接入填报 API 落库路径（`entries_handler` 新建/编辑两处，含「存量值原样放行」分支）。
- 前端编辑器用 wangEditor（TDesign 无自带富文本，官方示例即此集成）；展示时 `v-html` 已净化的内容。

## 8. 值校验分层（填报提交时）

```
1 必填     required=1 且值为空 → 400；required 仅对可见字段强制——条件字段
             显示条件未命中（§9.1）时视为隐藏，空值/漏提交均跳过不写行
2 格式     按 Storage/类型：number→ParseFloat、date/datetime→ISO8601（date 粒度
             范围约束）、time→HH:mm、phone/landline/idcard/color/switch→格式
             （idcard 含 GB11643 校验码）、url/email→格式 + 长度上限、
             user→user_id 存在 users 表（multiple 时逗号分隔逐个校验）、
             document/archive→逗号分隔 upload id 存在且 kind 匹配、
             单文件大小 ≤ 字段级 max_size_mb（对照 uploads.size）
           text/textarea→长度 + pattern（RE2，pattern 非空时须匹配）
3 范围     config：min/max/decimal_places、max_length、max_count
4 区间     daterange/timerange：逗号两段、逐段格式合法、start ≤ end
5 选项集   select/multiselect 值 ∈ 选项集启用项（option_set_id 引用规则不变）
```

- 校验失败逐字段返回错误明细（字段 key + 原因），前端定位到具体控件；格式类字段
  （email/phone/landline/idcard/color）前端 blur 即时校验与服务端对齐，复杂校验
  （pattern/区间先后）以服务端为单一事实来源。
- 存量值不回溯校验：config 收紧只影响后续写入。

## 9. 字段类型变更规则

- 字段**已有填报值**（`entry_values` 存在该 field_id 记录）时：允许改 key/name/config/enabled/sort_order，**拒绝改 field_type、拒绝换绑选项集**（409，提示先清空该字段存量数据）——避免旧值违反新定义成为脏数据或孤儿值。
- 字段已有填报值时**拒绝删除**（409，建议改用停用）——删除会经外键 CASCADE 静默清掉全部历史填报值；零数据字段可正常删除。
- 无值时可自由改类型；改类型时按新类型重置 `option_set_id`（需挂则必填，否则清空）。

### 9.1 条件字段显示（迁移 0021，2026-12-02）

条件字段仅当**源字段**的提交值命中指定取值时，才在填报表单中显示。模型刻意最小化：
单条件、无链式——评估恒为一层（O(fields)），无循环，无需图检测。

```sql
ALTER TABLE fields ADD COLUMN visibility TEXT NOT NULL DEFAULT '';
-- '' = 无条件（恒显示）；条件 JSON：
-- {"source_field_id": <同类型源字段 ID>, "values": ["<选项值>", ...]}
```

- **结构模型**（[internal/fields/visibility.go](../internal/fields/visibility.go)）：`ParseVisibility`
  严格解析（键集固定，未知键拒绝；source_field_id 为正；values 1-50 项、去重、单项 ≤100
  字符）；`Matches(sourceValue)` 按逗号拆 token 任一命中即真（与 multiselect 存储口径一致）。
  不选 config 键方案：visibility 是**跨字段引用**而非类型特有配置，独立列使
  「列出引用字段 X 的条件」成为简单查询，且不动 ConfigParam（number/string）类型系统。
- **保存校验**（fields_handler.normalizeVisibility）：源字段须存在、同 registry_type、启用、
  类型 ∈ select/multiselect/switch（可枚举取值）、非自身、**自身无条件（禁链式，天然消除
  循环）**；values 逐项须为源字段选项集的启用选项（switch 限 1/0）。
- **引用保护**（更新/删除路径）：字段被其他字段的显示条件引用为源时，**变更类型 / 停用 /
  换绑选项集 / 新增自身条件** 一律 409（报错点名引用方），不静默改写其他字段定义；
  删除源字段（零数据可删）时同事务级联清空条件字段的 visibility（字段保留）。
- **选项保护**（options_handler）：选项被显示条件引用时**删除/停用**阻断（409，防止死条件）；
  改标签/颜色不受影响。
- **填报语义**（entries_handler.validateValues + visibleNow）：可见性按本次提交值判定，
  源字段值为空 → 条件未命中 → 隐藏。`required` 仅对**可见**字段强制（提交值与漏提交两处
  检查均生效）；隐藏 ≠ 禁止——隐藏时提交的值仍走完整格式校验并入库；隐藏字段的空值
  跳过不写行。显示条件只影响**填报表单**，详情/打印/导出仍展示存量值
  （「定义层演进不追溯历史事实」）。
- **前端**：`useFieldVisibility` 组合式函数（isFieldVisible 纯函数 + onHidden 回调）驱动
  填报表单 `v-show`；字段由可见转隐藏即类型感知清值（数组/富文本/标量），formRules 与
  serializeForm 同口径跳过隐藏字段——陈旧值不随表单提交，与服务端校验一致。
  字段编辑抽屉新增「显示条件」卡：源字段下拉（仅合法源）+ 取值勾选（switch 固定 是/否）；
  行内启停开关显式携带 visibility 防止误清条件。
- **测试**：fields_visibility_test.go（保存校验 8 例拒绝/自引用/引用保护四类/级联/选项保护/
  填报 6 场景含更新路径）、useFieldVisibility.test.js（匹配语义/隐藏回调/重算）。

## 10. API 变更清单

| 端点 | 变更 | 权限 |
|---|---|---|
| `GET /api/field-types` | 新增：类型目录（含 ConfigSchema） | 登录即可（填报表单也要用） |
| `POST /api/registry-types/{id}/fields` / `PUT /api/fields/{id}` | body 增加 `config`、`visibility`（§9.1）；服务端按 schema 校验并规范化 | 矩阵 `field_admin.admin` |
| `PUT /api/fields/{id}` | 有存量值时拒绝改 field_type（409）；被显示条件引用为源时拒绝改类型/停用/换绑选项集/新增自身条件（409，§9.1） | 矩阵 `field_admin.admin` |
| `DELETE /api/options/{id}` / `PUT /api/options/{id}` | 被显示条件引用的选项拒绝删除/停用（409，§9.1） | 矩阵 `option_admin.admin` |
| `GET /api/option-sets` / `GET /api/option-sets/{id}` / `GET /api/option-sets/{id}/options` | 三个**管理读**端点由「登录即可」收口为管理权限（原先任意登录用户可枚举全部选项集） | 矩阵 `option_admin.admin` |
| `GET /api/registry-types/{id}/options` | 新增：渲染专用，`{"sets": {"<optionSetID>": {"kind", "leaf_only", "options": [option, ...]}}}`，只返回该类型**启用字段**引用的选项集及其元信息 | 登录 + 该类型 view 非 deny（deny → 403） |
| `GET /api/users/options` | 人员字段数据源**不再返回 `username`**，仅 `[{id, display_name}]`（username 是登录标识，泄漏即绕过 `users.view`） | 登录即可 |
| `POST /api/uploads` | 新增：multipart 上传 | 登录即可（普通用户填报也需要上传） |
| `GET /api/uploads/{id}/content` | 新增：流式下载/预览 | 上传者本人，或存在对该用户可见的引用记录（`internal/policy.CanAccessUpload`；无权 404） |
| `GET /api/registry-types/{id}/fields` 等 | 响应增加 `config` 字段 | 登录 + 该类型 view 非 deny |

选项渲染的数据源口径见 [option_design.md §4](option_design.md)；类型生命周期（停用/归档）
对字段与选项读取的影响见 [permission_design.md §5](permission_design.md)。

审计新增：`upload:create`（detail 存 original_name/size/kind）。

## 11. 前端设计

| 页面/组件 | 变更 |
|---|---|
| 字段管理页 | 类型下拉改由 `/api/field-types` 驱动；抽屉新增"字段说明"（tips）与"字段配置"区，按 ConfigSchema 动态渲染（switch 开关 / date 选择器 / enum 下拉（layout 等）/ number 输入 / 文本输入——regex 参数带占位提示，无配置的类型隐藏该区）；抽屉新增「显示条件」卡（§9.1：启用开关 + 源字段下拉 + 命中取值勾选，源候选按合法性过滤） |
| 填报表单 | 按 field_type 映射 TDesign 控件：t-input（text/url/email/phone/landline/idcard）/ t-textarea / t-input-number / t-date-picker（datetime 开 enable-time-picker）/ t-time-picker（time）/ t-date-range-picker + t-time-range-picker（区间，经 rangeValueOf/setRangeValue 与 "start,end" 存储值互转）/ t-switch（switch）/ t-rate（rate，count=max、allow-half 按配置）/ t-color-picker（color）/ t-select + t-cascader / t-tree-select（选项集树形）/ user 用 t-select 拉用户列表（显示姓名存 user_id，multiple 支持多选）/ wangEditor / t-upload（accept 按 kind 白名单，多文件按 max_count） |
| 值展示 | upload 类型渲染文件下载链接（原文件名）；richtext 渲染净化后 HTML；user 类型渲染姓名；select/multiselect 渲染选项 label（带选项颜色色点，树形含层级路径）；switch 渲染 是/否；daterange/timerange 渲染 `start ~ end`；color 渲染色样+色值（色值经 #RRGGBB 校验后才可入 style，防样式注入）；其余直接文本 |
| 客户端校验 | 必填动态规则 + 格式类字段 blur 即时校验（email/phone/landline/idcard/color 正则与服务端对齐）；pattern/区间先后以服务端为单一事实来源；条件字段经 useFieldVisibility 控制渲染与必填规则（§9.1），隐藏即清值、serializeForm 同口径跳过 |
| 控件行为配置 | 字段 tips 经 t-form-item help 渲染；默认值预填（仅新建；resetForm(useDefaults)）；text/textarea maxlength 客户端镜像；number 透传 step/suffix；textarea autosize 行数；select/multiselect 按 layout 渲染平铺控件；date 系透传 presets（token→值函数）与 first-day-of-week（运行时设置 first_day_of_week，经 /api/app-config 下发）；time/range 按 with_seconds 切格式；richtext 工具栏预设/高度/占位；上传受控 files（__fid ↔ upload id 双向同步），image 类 theme=image-flow，文档/压缩包 draggable，树形 tree-select 透传 expandLevel |

数据源口径（2026-12-04 起）：

- **user 类型**：人员下拉与姓名反查统一走 `GET /api/users/options`，响应只有
  `{id, display_name}`（无 `username`）；`useEntryDisplay.userName()` 仍兼容 `u.username` 兜底，
  但服务端已不再返回该字段。
- **select/multiselect 类型**：选项与集合元信息（kind/leaf_only）统一取自
  `GET /api/registry-types/{id}/options`（按类型 view 作用域收口）——
  `useEntryDisplay.loadFields()`（`useEntryDisplay.js:23-57`）与字段管理页的类型级选项
  （`FieldManagement.vue:133-143`）均已迁移，读 `sets` 段的 kind/leaf_only/options。
  仍调用三个管理读端点（`option_admin.admin`）的只剩字段管理页的管理动作
  （关联选项集下拉、字段编辑抽屉的选项集详情），且已做 403 降级
  （见 [option_design.md §4](option_design.md)）。

### 11.1 复审修正（2026-11-29，浏览器端到端验证暴露）

| 问题 | 修正 |
|---|---|
| 字段列表 SELECT 误重复一列 `tips`（16 列 vs scanField 15 目标），`GET /api/registry-types/{id}/fields` 恒 500 | 去重列；补内存库全量迁移回归测试（TestFieldsListByType） |
| 前端 `configOf` 对 API 返回的 config **对象**再走 `JSON.parse` 抛错吞成 `{}`（自 b3b80a1 起全部 config 驱动行为静默失效：placeholder/min-max/precision/multiple/layout/presets/step/suffix/expand_level 等）| 对象直接采用，仅字符串形态兜底解析；FieldManagement 编辑保存此前会把自定义 config 重置为 schema 默认（数据丢失），同修 |
| `optionLabelHtml` 引用 formatCell 局部 `esc`，select/multiselect 列渲染色点抛 `esc is not defined`，填报列表整表渲染失败（显示 共 0 条数据）| `esc` 提升为模块级常量共用 |

## 12. 路线图

1. **迁移 0002** + Go 类型注册表 + `GET /api/field-types`
2. fields CRUD 接入 config（schema 校验）+ 类型变更守卫
3. 上传子系统（存储配置、上传/下载端点、白名单、审计、权限种子）
4. 值校验分层接入（先于填报 API 实现，Phase 3 直接复用）
5. 前端字段管理页（类型目录驱动 + config 表单）
6. 每步 `go vet/build/test` + Docker 环境端到端冒烟
