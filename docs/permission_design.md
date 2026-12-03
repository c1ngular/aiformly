# AIFormly 权限设计（角色三分 + 可配置权限矩阵）

> 状态：设计定稿（2026-12-01），已实施（迁移 0017、0018、0019）。
> 演进：0007 角色三分引入；0009 信息数据可见性运行时开关（0019 废弃，折叠进矩阵）；
> 0015 角色改名 `superadmin` → `systemadmin`；
> 0017 权限矩阵（模块级「角色×模块×动作」+ 类型级填报动作覆盖）；0018 字段/选项管理拆分为两个独立模块；
> 0019 entries.view 同域化（deny/own/all），可见性设置折叠进矩阵。
> 关联：entry_design.md（信息数据）、field_design.md（字段）、license_design.md（授权降级）。

## 1. 目标与原则

三个角色固定不变，权限内容**可配置**：部署现场按需调整每个角色对每个功能模块的能力，默认行为与历史版本完全一致（升级零变化）。

- **角色 fixed、权限可配**：角色改动牵扯用户数据迁移；权限只是配置。不引入自定义角色/policy 引擎。
- **服务端唯一真相**：前端菜单/按钮显隐只是 UX 软约束，拦截永远在后端（中间件 + handler 403 兜底）。
- **Deny by default**：未声明的格子一律拒绝；未来新增模块/动作时老部署自动拿到代码里的合理缺省，不会「漏配全员不可用」。
- **地板不可配置**：systemadmin 全量是代码常量，不进数据库——任何部署永远不会被配置错误锁死在门外。
- **覆盖式配置**：数据库只存部署做过的改动，未配置的格子回退代码种子；配置面最小（模块级 ~13 格 + 类型级按需）。
- **变更可审计**：矩阵/类型权限变更写审计日志，保存即时生效（内存快照 Reload，无需重启）。

## 2. 角色定义（不变）

| 角色 | `users.role` | 定位 | 一句话 |
|---|---|---|---|
| 系统管理员 | `systemadmin` | 系统负责人（全权） | 建模 + 钥匙（用户/系统）+ 一切数据操作；**代码地板** |
| 运营管理员 | `admin` | 数据运营主管 | 全部信息数据运营 + 字段/选项维护 + 管理普通用户；自身也是普通用户 |
| 普通用户 | `normal` | 填报人 | 填报、维护自己的数据 |

- 层级包含：normal ⊂ admin ⊂ systemadmin；admin 永不失去填报等参与者身份。
- 角色存 `users.role` 单列（0015 改名）；`is_builtin=1` 内置系统管理员不可删除/停用/降级。
- **role 仅保留身份语义**（顶栏标签、用户管理角色分配规则）；**能力判断一律走权限快照**。

## 3. 权限模型：两层矩阵

```
有效权限 = systemadmin 地板（代码全量）
         > 类型级覆盖（registry_types.config permissions，仅填报类动作）
         > 模块级矩阵（role_module_permissions 表）
```

### 3.1 模块目录与动作（`internal/permissions` Catalog）

| 模块 | 动作 | 取值域 |
|---|---|---|
| `entries` 信息填报 | view 可见范围 / create 填报 / update 编辑 / delete 删除 / export 导出 | view/update/delete：deny-own-all；create/export：allow-deny |
| `type_admin` 信息类型管理 | admin | allow-deny |
| `field_admin` 字段管理（字段 CRUD/排序） | admin | allow-deny |
| `option_admin` 选项管理（选项集/选项 CRUD/排序，0018 由 field_admin 拆分） | admin | allow-deny |
| `workflow` 流程流转（状态流转总闸，0023；细粒度在类型级 config.workflow 的 transitions.roles） | transition | allow-deny |
| `users` 用户管理 | view 查看 / admin 管理 | allow-deny |
| `system` 系统管理（审计/会话/备份/设置/状态/维护） | admin | allow-deny |
| `license` 授权管理（续期上传） | admin | allow-deny |
| `backups` 备份恢复 | admin | allow-deny |
| `perm_admin` 权限矩阵编辑 | admin | allow-deny |

取值语义：`allow/deny` 能力开关；`own/all` 作用域（仅本人记录 / 全部记录），用于 entries 的 update/delete；entries.view 在矩阵层是开关，作用域解析见 §3.4。

### 3.2 种子 = 历史行为（迁移 0017 自动写入；`DefaultValue` 缺省回退同值）

| 模块.动作 | 运营管理员 admin | 普通用户 user | 历史语义 |
|---|:-:|:-:|---|
| entries.view | all | all | 登录即可看全部（原 entries_visibility 缺省；0019 同域化） |
| entries.create | allow | allow | 人人可填报 |
| entries.update | **all** | **own** | 管理员改任意 / 用户改本人 |
| entries.delete | **all** | **own** | 同上（含批量删除整批校验） |
| entries.export | allow | allow | 与可见范围同口径 |
| type_admin.admin | deny | deny | 原 systemAdminOnly |
| field_admin.admin | **allow** | deny | 原 adminOnly |
| option_admin.admin | **allow** | deny | 原 adminOnly（0018 拆分，种子与 field_admin 同值） |
| workflow.transition | **allow** | **allow** | 总闸缺省放行（0023；谁可推哪一步由各类型的 transitions.roles 控制，整站禁流转才关此格） |
| users.view / users.admin | **allow / allow** | deny / deny | 原 adminOnly |
| system.admin | deny | deny | 原 systemAdminOnly |
| license.admin | **allow** | deny | 原 adminOnly（续期通道） |
| backups.admin | deny | deny | 原 systemAdminOnly |
| perm_admin.admin | **allow（仅可写 user 行）** | deny | 矩阵页入口 |

- 表结构：`role_module_permissions(role, module, action, value)`，主键 (role, module, action)；role 仅 `admin`/`normal`（systemadmin 不入库；表名带 module 以区分 0004 已删的旧 RBAC 表）。
- 管理员的 type_admin/system/backups 为 deny：与原「类型/系统类接口仅系统管理员」一致；需要时可在矩阵页为 admin 放开（如让运营管理员管理类型）。
- 未知格子（未来新模块未配种子）按 deny 兜底。

### 3.3 类型级覆盖（registry_types.config 的 `permissions` 键）

- 仅开放填报类 5 动作：view/update/delete ∈ deny-own-all；create/export ∈ deny-allow；角色仅 admin/normal。严格校验，未知键报错。
- 同列还存 `workflow` 键（状态/流转定义，含每条流转的 roles 白名单——它是比矩阵更细的第三层），由类型管理入口编辑，见 docs/workflow_design.md。
- 存储：`registry_types.config`（0017 新增 JSON 列，`{"permissions": {...}}`，保留其余扩展键）；类型不存在/配置非法 → 无覆盖，回退模块级。
- 类型覆盖**双向生效**（可更宽或更窄）：例如某类型 `user.view=own` 收窄、`admin.view=deny` 拒绝管理员。
- 编辑入口：类型管理 → 编辑对话框「访问权限（类型级覆盖）」分组；留空 = 继承模块级默认。
- `admin` 类动作（类型/字段/用户/系统管理等）**不支持类型级**——防止「几十个类型 × 全动作」配置爆炸。

### 3.4 view 可见范围解析（信息填报，0019 起）

> 术语约定：`view` 统一称「**可见范围**」（scope 动作，回答「能不能看 + 能看多少」），
> 不再使用「可见性」指代权限格子；其余动作（create/update/delete/export）回答「能不能做」。

`entries.view` 与 update/delete **同域**（deny/own/all），解析链统一为两层：

```
view 生效作用域 = 类型级 view 覆盖（deny/own/all，优先）
                > 模块级矩阵 entries.view（deny/own/all，种子 all）
```

- **`entries_visibility` 运行时设置已废弃（0019）**：其「全局缺省作用域」职责由矩阵
  `entries.view` 格子承担；迁移 0019 将存量设置值转写为矩阵格子（INSERT OR IGNORE
  尊重已配置值）并删除该键；系统管理 →「运行配置」页签不再提供可见范围开关。
- 示例（模块默认 own 时）：周报未覆盖 → own；公告覆盖 all → all；薪酬覆盖 deny → deny。
- update/delete 作用域：类型覆盖 > 矩阵取值。
- 快照（§5）中 view 输出即矩阵解析后的作用域（deny/own/all），前端不再自行推断。

## 4. 执行链与硬边界

```
请求 → ① Session（认证）→ ② RequireModule 矩阵查表（路由层）
     → ③ handler 作用域/归属校验（entries viewScope/entryWithScope；users 层级规则）
     → ④ 字段级展示配置（print/export_visible 等，非安全层）
```

硬边界规则（全部服务端强制）：

1. **systemadmin 地板**：`Access()` 对 systemadmin 直接返回全量（作用域型动作=all，开关型=allow）；`RequireModule` 永远放行。
2. **矩阵编辑行级层级**：`PUT /api/permissions` 运营管理员仅可提交 `role=normal`（提交 admin 行 → 403）；systemadmin 可写 admin/user 两行；systemadmin 行永远不在矩阵内。被显式授予 `perm_admin` 的用户同样只能写 user 行——地板规则不依赖操作者角色。
3. **管辖范围（不能授权自己没有的权限）**：运营管理员在矩阵页只能看到/配置**自身非 deny 的模块**（`ControlledModules`：该模块全部动作上 admin 自身均非 deny）；保存越界格子 → 403。systemadmin 全量管辖。例：admin 自身 `system=deny`，看不到也无法给普通用户开系统管理权限。
4. **用户管理身份规则不变**：受限视角（admin 仅见 normal）、`validRole` 角色分配限制、最后系统管理员保护、内置账号保护——这些是**身份规则**，不在矩阵里。
5. **数据属主**：entries update/delete 按 own 作用域逐条/整批校验 `created_by`；export 与可见范围同口径（「能看多少就能导多少」）。
6. **授权降级优先级高于矩阵**：license 只读模式下写操作灰化/403，即使矩阵允许。
7. **Authorization.Enabled=false（关闭鉴权）**：中间件层放行（历史语义）；entries handler 内的属主校验仍按登录用户角色生效（该行为与旧版一致）。
8. 角色变更/用户增删/密码重置/矩阵保存/类型权限保存全部写审计日志。

## 5. API 与快照

| 接口 | 说明 |
|---|---|
| `GET /api/me/permissions` | 当前用户有效权限快照（登录响应与 `/api/auth/me` 已内联同构数据，此为兜底/刷新路径） |
| `GET /api/registry-types` | 类型列表**按视角下发**：类型管理视角（systemadmin 或 type_admin 非 deny）返回全部（含停用）；其余角色仅返回启用且可见范围非 deny 的类型——菜单/数据页与 view 作用域同口径，deny 类型不出现在菜单 |
| `GET /api/permissions` | 矩阵全量（含种子缺省补全）+ 动作目录；需 `perm_admin` |
| `PUT /api/permissions` | `{"role","cells"}` 整行替换 + 校验 + 审计 + Reload；需 `perm_admin` + 行级层级规则 |
| 类型级 | 随类型 Create/Update（`permissions` 字段；Update 未提供 = 保持存量） |

快照形态（后端已合并两层，前端只查不做优先级运算）：

```json
{
  "modules": {
    "entries": {"view": "own", "create": "allow", "update": "own", "delete": "own", "export": "allow"},
    "users": {"view": "deny", "admin": "deny"},
    "type_admin": "deny", "field_admin": "deny", "option_admin": "deny", "system": "deny",
    "license": "deny", "backups": "deny", "perm_admin": "deny"
  },
  "types": {"3": {"view": "own", "export": "deny"}}
}
```

- 单动作模块输出字符串；多动作模块（entries/users）输出对象。
- view 是作用域（deny/own/all）；其余动作按矩阵取值（update/delete 同域，create/export 开关）。
- `types` 段仅含对该角色有覆盖的类型；无覆盖类型前端回落模块级。

## 6. 前端接入（`frontend/src/composables/usePermissions.js`）

- 数据流：登录响应/`me` 内联快照 → `setPermissions` 写入模块级 reactive 单例；缺失时 `refreshPermissions()` 兜底拉取；登出/401 清空。路由守卫首次导航 `ensurePermissions()`（深链直开不闪跳）。
- 判断 API：`can(module, action?)` 模块能力；`canOnType(typeId, action)` / `scopeOnType` 类型维度；`isOwnAction(typeId, action, createdBy, myId)` 记录级编辑/删除显隐。
- 路由：`meta.perm`（`"module"` 或 `"module.action"`，如 `users.view`）→ 守卫查快照，不满足回数据概览。
- 菜单：BasicLayout 每个管理菜单声明权限格子，按快照过滤（授权管理菜单仍受 license 启停约束）。
- 按钮灰化：新增填报/导出/批量删除/编辑/删除按 `canOnType`/`isOwnAction`，与 license 只读灰化叠加（tooltip 区分原因）。
- 失效传播：矩阵保存/类型权限保存后 `window.dispatchEvent('aiformly:permissions-change')` → BasicLayout 重拉快照重算菜单；其他用户下次刷新页面/重新登录生效（服务端即时，前端滞后一个刷新周期，可接受）。
- 实现映射：`PermissionMatrix.vue`（矩阵编辑页，systemadmin 双列可编辑 / admin 仅 user 列）、`TypeManagement.vue`（访问权限分组）、`router/index.js`（meta.perm）、`BasicLayout.vue`（菜单）、`RegistryManagement.vue`/`EntryDetail.vue`/`Dashboard.vue`（记录级显隐）。

## 7. 实现映射

| 层 | 位置 |
|---|---|
| 目录/种子/取值域 | `internal/permissions/permissions.go`（Catalog、seeds、DefaultValue、ValidValue） |
| 矩阵存取 | `internal/permissions/manager.go`（SaveRole 事务替换、Reload 内存快照、Access、地板） |
| 类型级覆盖 | `internal/permissions/typeperms.go`（ParseTypeConfig/ValidateTypePerms/MergeTypeConfig/EntryScope） |
| 快照 | `internal/permissions/snapshot.go`（Snapshot：模块级 + 类型覆盖合并 + view 作用域解析） |
| 中间件 | `internal/middleware/rbac.go`（`RequireModule`）；路由挂载 `internal/app/routes.go`（`moduleOnly`） |
| 数据作用域 | `internal/api/entries_handler.go`（`viewScope`/`entryScope`/`entryWithScope`/`typePerms`）、`export_handler.go`、`stats_handler.go`（Recent） |
| 矩阵 API | `internal/api/permissions_handler.go`（GET/PUT + 行级层级 + 审计） |
| 快照注入 | `internal/api/auth_handler.go`（login/me 内联 + `MyPermissions` 兜底端点） |
| 类型 config | `internal/api/registry_handler.go`（config 列读写 + permissions 校验） |
| 前端权限源 | `frontend/src/composables/usePermissions.js`（唯一 store） |
| 迁移 | `migrations/0017_permission_matrix.sql`（矩阵表+种子、registry_types.config 列）；`migrations/0018_option_admin_module.sql`（option_admin 模块拆分种子）；`migrations/0019_view_scope_matrix.sql`（view 同域化 + 废弃 entries_visibility） |
| 历史迁移 | 0007 角色三分、0009 可见性开关、0015 角色改名 |
