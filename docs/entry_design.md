# DutyMgr 登记管理设计（Phase 3）

> 状态：设计定稿（2026-11-25），实现进行中。
> 依赖：Phase 2 字段类型体系（internal/fields 值校验）、Phase 2.5 选项管理（list/tree）。

## 1. 权限模型（用户决策，2026-11-25 RBAC 简化后）

彻底移除角色管理/权限管理（RBAC 四表已删除，迁移 0004）。用户只分两级角色
（`users.role`）：**admin（管理员）/ normal（普通用户）**，另有内置管理员
`admin`（`users.is_builtin = 1`，不可删除/停用/降级，由 bootstrap 在无任何
管理员时自动创建；登录名保留字，display_name 为"系统管理员"）。用户名规则：
字母/数字/`_-./`，不含汉字。用户无法自助注册，全部由管理员创建；管理员可随时
升级/降级普通用户与管理员。

| 操作 | 普通用户 | 管理员 |
|---|---|---|
| 登记列表/详情 | 全部记录（只读他人） | 全部记录 |
| 新增登记 | ✓ | ✓ |
| 编辑/删除登记 | 仅本人创建的 | 任何记录 |
| 用户/字段/选项/登记类型/系统等配置 | 不可见（菜单隐藏 + 服务端 403） | ✓ |
| 修改个人信息/改密 | 仅本人 | 仅本人 |

- 服务端：`RequireAdmin` 中间件（配置类端点 + 用户管理）与登录即可（entries/auth/me/uploads）
- entries：GET 全员可见；PUT/DELETE 由 `entryOr403` 校验 owner 或 admin
- 前端软隐藏：登录响应含 role，无 admin 角色时菜单只显示 仪表盘/值班登记管理，
  行操作按钮按 canManageAll（role==='admin'）或属主渲染

## 2. API

| 端点 | 权限 | 说明 |
|---|---|---|
| `GET /api/registry-types/{id}/entries` | 登录 | 分页列表。query：`page`/`page_size`（默认 1/20，≤100）、`from`/`to`（created_at 范围）、`f_{field_id}={value}`（字段筛选）、`q`（text/textarea/url/email LIKE） |
| `POST /api/registry-types/{id}/entries` | 登录 | `{values: {field_id: value}}` |
| `GET /api/entries/{id}` | 登录 | 详情含 created_by_name/updated_by_name |
| `PUT /api/entries/{id}` | owner/admin | 全量更新启用字段的 values；停用字段存量值保留；未变更值原样放行（grandfathered），updated_by 刷新 |
| `DELETE /api/entries/{id}` | owner/admin | values 随 CASCADE |

用户管理（仅管理员）：`GET/POST /api/users`、`PUT /api/users/{id}`（资料/角色/状态）、
`PUT /api/users/{id}/password`（重置并强制下线）、`DELETE /api/users/{id}`（内置管理员
与本人不可删；名下有登记记录时拒绝）。本人端点：`PUT /api/me`（姓名/邮箱/手机）、
`PUT /api/me/password`（需旧密码）。登录与 `/api/auth/me` 返回 `role` 字段。

列表返回：`{total, items: [{id, values, created_by_name, updated_by_name, created_at, updated_at}]}`，values 键为 field_id（数字转字符串）。

## 3. 写入校验（复用 internal/fields）

1. 加载该登记类型 enabled 字段；body 中未知 field_id → 400
2. required 空值 → 400；非必填空 → **不写 entry_values 行**（缺失即空）
3. **编辑时与存量值相同的字段原样放行**（grandfathered：定义层演进如停用选项不追溯
   历史事实；多选按逗号 token 集合比较忽略顺序）；**变更的值**走 `fields.ValidateValueFull`
   （select/multiselect ∈ 启用选项，改用已停用选项 → 400）
4. richtext：bluemonday（`UGCPolicy` 基础）净化后入库（本阶段引入依赖）
5. 更新只清启用字段的 `entry_values` 行（`field_id IN (enabled=1)`），停用字段的
   存量行永不触碰——停用字段不因编辑历史登记而被静默清值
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

- 顶部 t-select 切换登记类型；动态列 t-table（固定：提交人/更新时间/操作 + 按字段顺序生成的动态列）
- 值渲染：upload → 文件卡片（名称+下载链 `/api/uploads/{id}/content`）；richtext → 净化后 HTML（t-popup 简表显示摘要）；user → 姓名（需用户列表反查）；select/multiselect → 反查选项 label 显示（tree 集合显示路径）；date/datetime/number/text 直接显示
- 新增/编辑抽屉：按 field_type 映射控件——
  text/url/email → t-input（url/email 带校验规则）；textarea → t-textarea；
  number → t-input-number（min/max/precision）；date → t-date-picker；datetime → t-date-picker enableTimePicker；
  select → t-select / t-cascader（按选项集 kind，只列启用项）；multiselect → t-tree-select multiple；
  user → t-select（数据源 `GET /api/users` 拉姓名，multiple 按 config）；upload → t-upload 自定义 request 调 `POST /api/uploads`（kind=字段类型，成功回填 upload id 列表）；
  richtext → wangEditor（新增前端依赖 @wangeditor/editor-for-vue@next）
- 提交体 `{values: {field_id: value}}`；upload 值 = 逗号分隔 upload id

## 6. 需要新增的东西

- bootstrap：`entry:manage_all` 权限种子
- 依赖：Go `bluemonday`；前端 `@wangeditor/editor` + `@wangeditor/editor-for-vue@next`
- client.js：`api.upload(path, formData)`（multipart + CSRF 头）
