# AIFormly 填报模块设计（Phase 3）

> 状态：设计定稿（2026-11-25），已实现；2026-12-04 迁移 0026 引入自定义角色与类型归档标志。
> 依赖：Phase 2 字段类型体系（internal/fields 值校验）、Phase 2.5 选项管理（list/tree）。

## 1. 权限模型（角色三分起于迁移 0007；0026 起角色可扩展）

RBAC 四表已删除（迁移 0004）。角色存 `users.role` 单列，取值引用 `roles` 表（迁移 0026）：
**systemadmin（系统管理员，全权，代码地板）/ admin（运营管理员）/ normal（普通用户）**
三个内置角色（`builtin=1`，不可修改/删除）+ **部署可自建角色**（如「审核员」：
能流转工作流状态、不能编辑记录；新建即 deny-by-default，权限经矩阵逐格授予）。
另有内置系统管理员账号
（`users.is_builtin = 1`，不可删除/停用/降级，由 bootstrap 在无任何管理员时自动创建
一次；登录名由 app.yaml `bootstrap.admin.username` 配置，缺省 `admin`，创建后即为
保留用户名，display_name 缺省"系统管理员"；存量 admin 自动升级 systemadmin，
2026-11-30 迁移 0015 将角色值 `superadmin` 改名为 `systemadmin`）。
用户名规则：字母/数字/`_-./`，不含汉字。用户无法自助注册，全部由管理员创建。

角色委派（唯一规则：**不能授予自己没有的权限，且不能授予与自己同级的权限**，
`permissions.CanGrantRole`，详见 permission_design.md §4）：

- 目标角色必须已在 `roles` 表定义（否则 400）；其全部权限必须被调用者自身覆盖（否则 403）。
- 权限集合与调用者完全相同的角色不可授予（同级授予 = 账号自我复制/横向扩散），
  故 `admin` 仍不能创建另一个 `admin`——但由规则导出，不再是硬编码特例。
- 编辑用户时，目标用户的**现有**角色也必须可授予（否则 403「不能管理权限高于自己的账号」）。
- 最后一个系统管理员不可降级/停用/删除；内置管理员账号不可停用/降级/删除。
- 用户列表（`GET /api/users`）与账号操作（重置密码/删除，走 `actorManagesTarget`）
  同样统一按 `CanGrantRole` 判定：列表只返回调用者可授予其角色的账号，操作目标账号的
  现有角色必须可授予——不再硬编码 `role='normal'`
  （`internal/api/users_handler.go:98-146`、`:467-495`）。

| 操作 | 普通用户 | 运营管理员 | 系统管理员 |
|---|---|---|---|
| 信息记录列表/详情 | 全部记录（只读他人） | 全部记录 | 全部记录 |
| 新增填报 / 附件 | ✓ | ✓ | ✓ |
| 编辑/删除/批量删除记录 | 仅本人创建的 | 任何记录 | 任何记录 |
| 导出 Excel | 仅本人记录 | 全部 | 全部 |
| 类型管理（类型 CRUD/启停） | ✗ | ✗ | ✓ |
| 字段/选项管理 | ✗ | ✓ | ✓ |
| 用户管理 | ✗ | 可授予其角色的账号（种子下 = 普通用户账号） | 全部 + 全角色分配 |
| 系统管理 | ✗ | ✗ | ✓ |
| 修改个人信息/改密 | 仅本人 | 仅本人 | 仅本人 |

> 上表为**种子默认值**（= 历史行为，升级零变化）；每个格子均可配置并支持类型级覆盖，
> 详见 permission_design.md。导出与可见范围同口径（「能看多少就能导多少」）。
> 自定义角色无种子，全部格子缺省 `deny`。

- 服务端：路由层按权限矩阵模块动作校验（`RequireModule`，`users.view/admin`、
  `type_admin`、`field_admin`、`option_admin`、`system` 等，种子=历史行为，详见 permission_design.md），
  handler 内再做作用域/角色授予校验；entries 登录即可 + 矩阵作用域（own/all）+ 属主校验
- 前端：菜单按权限快照分段（全员：数据概览 + 每个启用类型的独立菜单项；其余菜单按
  快照格子显隐），行操作按 `isOwnAction`（update/delete 作用域 + 属主）渲染。
  自定义角色已接入前端：角色表经 `frontend/src/composables/useRoles.js` 共享加载，
  权限矩阵页（`PermissionMatrix.vue`）按 `roles` 渲染列并提供角色增删改，
  用户管理/类型管理/顶栏的角色文案统一走 `utils/roles.js`（`BUILTIN_ROLE_LABELS`/`BUILTIN_ROLE_THEMES` 兜底）。

## 2. API

| 端点 | 权限 | 说明 |
|---|---|---|
| `GET /api/registry-types/{id}/entries` | 登录 | 分页列表。query：`page`/`page_size`（默认 1/20，≤100）、`from`/`to`（created_at 范围）、`f_{field_id}={value}`（字段筛选）、`q`（text/textarea/url/email LIKE）、`sort`/`order`（列排序，见下） |
| `POST /api/registry-types/{id}/entries` | 登录 | `{values: {field_id: value}}` |
| `GET /api/entries/{id}` | 登录 | 详情含 created_by_name/updated_by_name |
| `PUT /api/entries/{id}` | update 作用域（own=owner / all） | 全量更新启用字段的 values；停用字段存量值保留；未变更值原样放行（grandfathered），updated_by 刷新 |
| `DELETE /api/entries/{id}` | delete 作用域（own=owner / all） | values 随 CASCADE |
| `POST /api/registry-types/{id}/entries/export` | 矩阵 `entries.export` + 作用域 | Excel 导出（`scope=filtered` 时同口径传 `sort`/`order`，行序与列表一致） |
| `POST /api/registry-types/{id}/entries/batch-delete` | 矩阵 `entries.delete` + 作用域 | 批量删除（≤500，服务端按作用域校验记录归属） |
| `GET /api/entries/{id}/export/doc` | 与详情查看同口径 | 详情页 Word 导出（打印口径所见即所得） |
| `POST /api/entries/{id}/transition` | 登录 + 工作流允许的流转 | 工作流状态流转（五步链校验在 handler 内，见 docs/workflow_design.md §3） |
| `GET /api/registry-types/{id}/workflow` | 登录 + view 非 deny | 该类型的工作流状态定义 + 当前用户可执行的流转（`allowed` 已算好） |
| `GET /api/registry-types/{id}/options` | 登录 + 该类型 view 非 deny | **填报表单/列表/详情渲染专用**：只返回该类型**启用字段**引用的选项集，形如 `{"sets": {"<optionSetID>": {"kind", "leaf_only", "options": [option, ...]}}}`（`internal/api/options_handler.go:34-129`） |
| `GET /api/users/options` | 登录 | 人员字段（user 类型）下拉数据源，**仅返回 `[{id, display_name}]`**——不返回 `username`（登录标识；在 `users.view=deny` 的部署里交给任意登录用户等于绕过该权限泄漏账号名，`internal/api/entries_handler.go:545-573`） |

选项集三个**管理**读端点 `GET /api/option-sets`、`GET /api/option-sets/{id}`、
`GET /api/option-sets/{id}/options` 已收口到矩阵 `option_admin.admin`
（`internal/app/routes.go:184-186`）——它们是管理视图，对非管理员开放等于给了任意登录用户
枚举全部选项集的手段；表单渲染改走上面的类型级专用端点。

用户管理（`users.view`/`users.admin` + 角色授予规则，见 §1）：`GET/POST /api/users`、
`PUT /api/users/{id}`（资料/角色/状态）、`PUT /api/users/{id}/password`（重置并强制下线）、
`DELETE /api/users/{id}`（内置管理员与本人不可删；名下有信息记录时拒绝；最后系统管理员不可删）。
角色管理：`GET /api/roles`（`users.admin` 或 `perm_admin.admin` 之一）、
`POST/PUT/DELETE /api/roles[/{key}]`（`perm_admin.admin`；内置角色不可改删，仍有用户属于该角色 → 409）。
信息类型 CRUD（`type_admin.admin`，种子仅 systemadmin）：`POST/PUT/DELETE /api/registry-types`
（List 登录可读）。本人端点：`PUT /api/me`（姓名/邮箱/手机）、`PUT /api/me/password`（需旧密码）。
登录与 `/api/auth/me` 返回 `role` 字段。

列表返回：`{total, items: [{id, values, created_by_name, updated_by_name, created_at, updated_at}]}`，values 键为 field_id（数字转字符串）。

### 2.0 类型生命周期对记录接口的影响（迁移 0026）

作用域解析统一经 `internal/policy.EntryScopeForType`（`internal/api/entries_handler.go:594-611`），
生命周期限制叠加在矩阵/类型级作用域之上（systemadmin 为代码地板，不受限）：

| 类型状态 | 列表/详情/导出 | 新增 | 编辑 | 删除/批量删除 | 菜单 |
|---|:-:|:-:|:-:|:-:|---|
| 启用 | ✓ | ✓ | ✓ | ✓ | 显示 |
| **停用**（`enabled=0, archived=0`） | ✓ | ✗ | ✓ | ✓ | 隐藏 |
| **归档**（`enabled=0, archived=1`） | ✓ | ✗ | ✗ | ✗ | 隐藏 |

停用/归档类型的历史数据因此仍可查询、导出，附件也仍可被有权查看的用户下载；
`internal/policy.VisibleTypes` 不再按 `enabled` 过滤，故**概览统计**（summary/trend/recent/distribution）、
**全局搜索**（`internal/api/search_handler.go:108-121`）与**我的填报**
（`internal/api/me_handler.go:43-99`）全部包含停用与归档类型的历史记录——三者已统一走
`internal/policy`，不再自带 `enabled = 1` 过滤。
归档的「只读」除 create/update/delete 外**也覆盖工作流流转**：流转会改写记录状态，属写操作，
`POST /api/entries/{id}/transition` 在可见性校验后用 `policy.IsArchived` 显式判定生命周期并 403
（`internal/api/entries_handler.go:705-716`）——刻意不用 `update` 作用域当代理，
否则 `entries.update=deny` 的审核员角色会被误判成归档而无法流转。
归档标志**可经 API 写入**：`POST`/`PUT /api/registry-types` 的 body 接受 `archived`
（`internal/api/registry_handler.go:138`、`:228`），`enabled=1 && archived=1` 的非法组合
在创建与更新两处均返回 400；详见 permission_design.md §5。

### 2.1 列排序（sort/order）

排序完全在服务端 SQL 完成（EAV + 分页，前端只上报列头点击，不排当页）。

- 参数：`sort`（列键）+ `order`（`asc`/`desc`，缺省 `asc`，大小写不敏感）。缺省排序 `created_at DESC, e.id DESC`
- 白名单（`entrySortClause`）：系统列 `id` / `created_at` / `updated_at` / `created_by`
  （创建人显示名）；字段列 `f_{field_id}`，仅接受该类型 **enabled 且 `config.sortable=1`** 的字段
- 非法/未授权键（已删字段、关闭排序、注入串）一律**静默回退默认排序**，与旧客户端/失效列头兼容
- 字段排序按类型映射（`fieldSortExpr`）：number/rate → `CAST(sv.value AS REAL)`（数值序）；
  select → LEFT JOIN options 按选项集 `sort_order`（管理员定义顺序，孤立值退化末尾）；
  其余类型（含日期/时间/区间/是否等零填充格式）→ `sv.value COLLATE NOCASE`（字典序）
- ORDER BY 形态：`ORDER BY (sv.value IS NULL), <expr> <dir>, e.id DESC`——缺值记录恒排末尾
  （与方向无关）；`e.id` 兜底保证分页切片稳定（LIMIT/OFFSET 不重不漏）
- 导出（scope=filtered）同口径传 `sort`/`order`，Excel 行序与列表视图一致

字段级开关见字段配置 `sortable`（list 组，迁移 0016 补全存量默认值）。

## 3. 写入校验（复用 internal/fields）

1. 加载该信息类型 enabled 字段；body 中未知 field_id → 400
2. required 空值 → 400；非必填空 → **不写 entry_values 行**（缺失即空）
3. **编辑时与存量值相同的字段原样放行**（grandfathered：定义层演进如停用选项不追溯
   历史事实；多选按逗号 token 集合比较忽略顺序）；**变更的值**走 `fields.ValidateValueFull`
   （select/multiselect ∈ 启用选项，改用已停用选项 → 400）
4. richtext：bluemonday（`UGCPolicy` 基础）净化后入库（本阶段引入依赖）
5. 更新只清启用字段的 `entry_values` 行（`field_id IN (enabled=1)`），停用字段的
   存量行永不触碰——停用字段不因编辑历史记录而被静默清值
6. 审计 entry:create/update/delete，detail 含字段数

## 4. 查询 SQL 模式

字段筛选 = EXISTS 子查询，多选按 token：

```sql
AND EXISTS (SELECT 1 FROM entry_values v
            WHERE v.entry_id = e.id AND v.field_id = ?
              AND (v.value = ? OR (',' || v.value || ',') LIKE ('%,' || ? || ',%')))
```

`q` 关键字 = 对本类型 text/textarea/url/email 字段的值做 LIKE，按 entry id IN 命中集合过滤。列表每条后再批量查 entry_values（`WHERE entry_id IN (...)`）聚合为 values map。

## 5. 前端 EntryManagement.vue

- 顶部 t-select 切换信息类型；动态列 t-table（固定：提交人/更新时间/操作 + 按字段顺序生成的动态列）
- 值渲染：upload → 文件卡片（名称+下载链 `/api/uploads/{id}/content`）；richtext → 净化后 HTML（t-popup 简表显示摘要）；user → 姓名（需用户列表反查）；select/multiselect → 反查选项 label 显示（tree 集合显示路径）；date/datetime/number/text 直接显示
- 新增/编辑抽屉：按 field_type 映射控件——
  text/url/email → t-input（url/email 带校验规则）；textarea → t-textarea；
  number → t-input-number（min/max/precision）；date → t-date-picker；datetime → t-date-picker enableTimePicker；
  select → t-select / t-cascader（按选项集 kind，只列启用项）；multiselect → t-tree-select multiple；
  user → t-select（数据源 `GET /api/users/options` 拉 `{id, display_name}`，multiple 按 config）；upload → t-upload 自定义 request 调 `POST /api/uploads`（kind=字段类型，成功回填 upload id 列表）；
  richtext → wangEditor（新增前端依赖 @wangeditor/editor-for-vue@next）。
  2026-11-29 扩编类型的控件映射（time/daterange/timerange/color/switch/phone/landline/idcard）
  以 [field_design.md §11](field_design.md) 为准（TDesign TimePicker/DateRangePicker/TimeRangePicker/ColorPicker/Switch 等）
- 提交体 `{values: {field_id: value}}`；upload 值 = 逗号分隔 upload id
- 附件生命周期：填报值与 uploads 表无外键（只存 id 串），删除/编辑记录不会级联到 uploads。
  服务端在单删/批删记录、编辑移除附件后做孤儿清理——候选 upload id 重新扫描全库
  上传类字段值（仅 image/video/audio/document/archive 类型——注册表 UploadKind()
  非空者，避免误认 user 等同为数字串的字段），
  仍被引用的剔除，其余删行并尽力删盘文件；引用扫描或删行失败整体跳过（宁留孤儿不误删）。
  注意：表单里已上传但未随记录保存的文件不在此清理范围（草稿孤儿）——由系统维护页的
  「孤儿上传清扫」动作治理（`POST /api/maintenance/uploads/purge-orphans`，带年龄护栏
  `older_than_hours` ∈ [1,8760] 缺省 24，见 docs/maintenance_design.md §5.2）
- 选项/人员数据源（`frontend/src/composables/useEntryDisplay.js`）：选项已改走
  `GET /api/registry-types/{id}/options`（按类型 view 作用域收口，一次返回该类型引用的
  全部选项集及其 kind/leaf_only 元信息，`useEntryDisplay.js:23-57`）；人员列表用
  `GET /api/users/options`（只含 id/display_name）。三个选项集管理读端点仍收口在
  `option_admin.admin`，仅字段管理页的管理动作（关联选项集下拉、字段编辑抽屉）还在用。

## 6. 已落地清单（早期「需要新增的东西」）

- 权限种子：无需 bootstrap 权限码——数据面能力统一由权限矩阵 `entries.*` 表达
  （迁移 0017 起，取代早期的 `entry:manage_all` 设想）
- 依赖：Go `github.com/microcosm-cc/bluemonday`（richtext 净化）；前端
  `@wangeditor/editor` + `@wangeditor/editor-for-vue`（富文本）
- client.js：`api.upload(path, formData)`（multipart + CSRF 头，`frontend/src/api/client.js:161`）
