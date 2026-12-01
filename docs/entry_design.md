# AIFormly 填报模块设计（Phase 3）

> 状态：设计定稿（2026-11-25），实现进行中。
> 依赖：Phase 2 字段类型体系（internal/fields 值校验）、Phase 2.5 选项管理（list/tree）。

## 1. 权限模型（用户决策，2026-11-26 角色三分，迁移 0007）

RBAC 四表已删除（迁移 0004）。用户分三级角色（`users.role`，迁移 0007 重建表）：
**systemadmin（系统管理员，全权）/ admin（运营管理员，特定权限，自身也是普通用户）/
normal（普通用户）**，另有内置系统管理员
（`users.is_builtin = 1`，不可删除/停用/降级，由 bootstrap 在无任何管理员时自动创建
一次；登录名由 app.yaml `bootstrap.admin.username` 配置，缺省 `admin`，创建后即为
保留用户名，display_name 缺省"系统管理员"；存量 admin 自动升级 systemadmin，
2026-11-30 迁移 0015 将角色值 `superadmin` 改名为 `systemadmin`）。
用户名规则：字母/数字/`_-./`，不含汉字。用户无法自助注册，全部由管理员创建。

层级委派：系统管理员管理全部账号并可分配任意角色；**运营管理员仅能管理普通用户账号、
只能分配普通用户角色**（触达系统管理员/其他运营管理员账号 → 403）；最后一个系统管理员不可
降级/停用/删除。

| 操作 | 普通用户 | 运营管理员 | 系统管理员 |
|---|---|---|---|
| 信息记录列表/详情 | 全部记录（只读他人） | 全部记录 | 全部记录 |
| 新增填报 / 附件 | ✓ | ✓ | ✓ |
| 编辑/删除/批量删除记录 | 仅本人创建的 | 任何记录 | 任何记录 |
| 导出 Excel | 仅本人记录 | 全部 | 全部 |
| 类型管理（类型 CRUD/启停） | ✗ | ✗ | ✓ |
| 字段/选项管理 | ✗ | ✓ | ✓ |
| 用户管理 | ✗ | 仅普通用户账号 | 全部 + 全角色分配 |
| 系统管理 | ✗ | ✗ | ✓ |
| 修改个人信息/改密 | 仅本人 | 仅本人 | 仅本人 |

> 上表为**种子默认值**（= 历史行为，升级零变化）；每个格子均可配置并支持类型级覆盖，
> 详见 permission_design.md。导出与可见范围同口径（「能看多少就能导多少」）。

- 服务端：路由层按权限矩阵模块动作校验（`RequireModule`，`users.view/admin`、
  `type_admin`、`field_admin`、`option_admin`、`system` 等，种子=历史行为，详见 permission_design.md），
  handler 内再做层级校验；entries 登录即可 + 矩阵作用域（own/all）+ 属主校验
- 前端：菜单按权限快照分段（全员：数据概览 + 每个启用类型的独立菜单项；其余菜单按
  快照格子显隐），行操作按 `isOwnAction`（update/delete 作用域 + 属主）渲染

## 2. API

| 端点 | 权限 | 说明 |
|---|---|---|
| `GET /api/registry-types/{id}/entries` | 登录 | 分页列表。query：`page`/`page_size`（默认 1/20，≤100）、`from`/`to`（created_at 范围）、`f_{field_id}={value}`（字段筛选）、`q`（text/textarea/url/email LIKE）、`sort`/`order`（列排序，见下） |
| `POST /api/registry-types/{id}/entries` | 登录 | `{values: {field_id: value}}` |
| `GET /api/entries/{id}` | 登录 | 详情含 created_by_name/updated_by_name |
| `PUT /api/entries/{id}` | update 作用域（own=owner / all） | 全量更新启用字段的 values；停用字段存量值保留；未变更值原样放行（grandfathered），updated_by 刷新 |
| `DELETE /api/entries/{id}` | delete 作用域（own=owner / all） | values 随 CASCADE |

用户管理（管理员及以上，层级受限）：`GET/POST /api/users`、`PUT /api/users/{id}`（资料/角色/状态）、
`PUT /api/users/{id}/password`（重置并强制下线）、`DELETE /api/users/{id}`（内置管理员
与本人不可删；名下有信息记录时拒绝；最后系统管理员不可删）。信息类型 CRUD（仅系统管理员）：
`POST/PUT/DELETE /api/registry-types`（List 登录可读）。本人端点：`PUT /api/me`
（姓名/邮箱/手机）、`PUT /api/me/password`（需旧密码）。登录与 `/api/auth/me` 返回 `role` 字段。

列表返回：`{total, items: [{id, values, created_by_name, updated_by_name, created_at, updated_at}]}`，values 键为 field_id（数字转字符串）。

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
  user → t-select（数据源 `GET /api/users` 拉姓名，multiple 按 config）；upload → t-upload 自定义 request 调 `POST /api/uploads`（kind=字段类型，成功回填 upload id 列表）；
  richtext → wangEditor（新增前端依赖 @wangeditor/editor-for-vue@next）。
  2026-11-29 扩编类型的控件映射（time/daterange/timerange/color/switch/phone/landline/idcard）
  以 [field_design.md §11](field_design.md) 为准（TDesign TimePicker/DateRangePicker/TimeRangePicker/ColorPicker/Switch 等）
- 提交体 `{values: {field_id: value}}`；upload 值 = 逗号分隔 upload id
- 附件生命周期：填报值与 uploads 表无外键（只存 id 串），删除/编辑记录不会级联到 uploads。
  服务端在单删/批删记录、编辑移除附件后做孤儿清理——候选 upload id 重新扫描全库
  上传类字段值（仅 image/video/audio/document/archive 类型——注册表 UploadKind()
  非空者，避免误认 user 等同为数字串的字段），
  仍被引用的剔除，其余删行并尽力删盘文件；引用扫描或删行失败整体跳过（宁留孤儿不误删）。
  注意：表单里已上传但未随记录保存的文件不在此清理范围（草稿孤儿），如需治理可加周期清扫

## 6. 需要新增的东西

- bootstrap：`entry:manage_all` 权限种子
- 依赖：Go `bluemonday`；前端 `@wangeditor/editor` + `@wangeditor/editor-for-vue@next`
- client.js：`api.upload(path, formData)`（multipart + CSRF 头）
