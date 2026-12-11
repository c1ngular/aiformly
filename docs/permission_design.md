# AIFormly 权限设计（自定义角色 + 可配置权限矩阵）

> 状态：已实施（迁移 0017、0018、0019、0025、0026）。
> 演进：0007 角色三分引入；0009 信息数据可见性运行时开关（0019 废弃，折叠进矩阵）；
> 0015 角色改名 `superadmin` → `systemadmin`；
> 0017 权限矩阵（模块级「角色×模块×动作」+ 类型级填报动作覆盖）；0018 字段/选项管理拆分为两个独立模块；
> 0019 entries.view 同域化（deny/own/all），可见性设置折叠进矩阵；
> 0025 工作流权限种子；**0026 自定义角色（roles 表）+ 信息类型归档标志**。
> 关联：entry_design.md（信息数据）、field_design.md（字段）、workflow_design.md（流转）、
> license_design.md（授权降级）。

## 1. 目标与原则

角色**可扩展**、权限内容**可配置**：部署现场可自建角色（如「审核员」：能流转工作流状态、
不能编辑记录），并按需调整每个角色对每个功能模块的能力；三个内置角色的默认行为与历史版本
完全一致（升级零变化）。

- **角色可扩展、权限可配**：固定三角色模型无法表达「能流转状态但不能改记录」这类身份，
  而工作流状态流转是核心功能（0026 迁移注释即以此为动机）。
- **服务端唯一真相**：前端菜单/按钮显隐只是 UX 软约束，拦截永远在后端（中间件 + handler 403 兜底）。
- **Deny by default**：未声明的格子一律拒绝；新建自定义角色不携带任何权限。
- **地板不可配置**：systemadmin 全量是代码常量，不进数据库——任何部署永远不会被配置错误锁死在门外。
- **唯一授权规则**：**不能授予自己没有的权限**（且不能授予与自己同级的权限），
  取代角色固定时期的「admin 只能编辑 normal 行」特例。
- **覆盖式配置**：数据库只存部署做过的改动，未配置的格子回退代码种子。
- **变更可审计**：角色/矩阵/类型权限变更写审计日志，保存即时生效（内存快照 Reload，无需重启）。

## 2. 角色模型（roles 表，迁移 0026）

`roles(key PK, name, builtin, sort_order, created_at)`；`users.role`、
`role_module_permissions.role`、类型级 `config.permissions` 的角色键、
`workflow.transitions[].roles` 四处统一引用 `roles.key`（不建外键，合法性由应用层校验，
见 `migrations/0026_custom_roles_and_archive.sql:23-43`）。

| 角色 | key | builtin | 定位 |
|---|---|:-:|---|
| 系统管理员 | `systemadmin` | 1 | 系统负责人（全权）；**代码地板**：不入矩阵、不可配置、不可列入 `transitions[].roles` |
| 运营管理员 | `admin` | 1 | 数据运营主管：全部信息数据运营 + 字段/选项维护 + 管理普通用户 |
| 普通用户 | `normal` | 1 | 填报人：填报、维护自己的数据 |
| 自定义角色 | 部署自建 | 0 | 如「审核员」；**deny-by-default**，权限逐格授予 |

- **内置角色（builtin=1）不可修改、不可删除**（`internal/api/roles_handler.go:146-149`、`:202-205` → 403）；
  代码与前端对这三个 key 有固定语义（地板、默认种子、角色标签）。
- **自定义角色 key 规则**：`^[a-z][a-z0-9_]{0,31}$`（`internal/permissions/permissions.go:50`，
  ASCII 约束避免 shell/URL/日志里的编码歧义）；名称非空；key 重复 → 409。
- **新建角色不携带任何权限**：`DefaultValue` 只对 admin/normal 有种子，其余一律 `deny`
  （`internal/permissions/permissions.go:179-184`），必须经矩阵逐格授予。
- **删除保护**：仍有用户属于该角色 → 409（避免留下角色悬空的账号——那种账号会因矩阵查不到行
  而回退 deny-by-default，等于静默降权）；任一信息类型的 `config.permissions` 或
  `workflow.transitions[].roles` 仍引用该角色 → 409（避免这些类型下次保存时因
  「引用未定义角色」而 400，属静默埋雷）；删除时同事务清掉该角色的矩阵行
  （`internal/api/roles_handler.go:206-267`）。
- 角色集合不再是「层级包含 normal ⊂ admin ⊂ systemadmin」这种固定链，**宽窄关系由权限集合决定**
  （见 §4）。
- `users.is_builtin=1` 的内置系统管理员仍不可删除/停用/降级；最后一个活跃 systemadmin 不可降级/停用/删除。

## 3. 权限模型：两层矩阵

```
有效权限 = systemadmin 地板（代码全量）
         > 类型级覆盖（registry_types.config permissions，仅填报类动作）
         > 模块级矩阵（role_module_permissions 表）
         > 代码种子缺省（DefaultValue；无种子 → deny）
```

### 3.1 模块目录与动作（`internal/permissions` Catalog）

| 模块 | 动作 | 取值域 |
|---|---|---|
| `entries` 信息填报 | view 可见范围 / create 填报 / update 编辑 / delete 删除 / export 导出 | view/update/delete：deny-own-all；create/export：allow-deny |
| `type_admin` 信息类型管理 | admin | allow-deny |
| `field_admin` 字段管理（字段 CRUD/排序） | admin | allow-deny |
| `option_admin` 选项管理（选项集/选项 CRUD/排序 **与三个管理读端点**） | admin | allow-deny |
| `workflow` 流程流转（状态流转总闸；细粒度在类型级 `config.workflow` 的 `transitions.roles`） | transition | allow-deny |
| `users` 用户管理 | view 查看 / admin 管理 | allow-deny |
| `system` 系统管理（审计/会话/备份/设置/状态/维护） | admin | allow-deny |
| `license` 授权管理（续期上传） | admin | allow-deny |
| `backups` 备份恢复 | admin | allow-deny |
| `perm_admin` 权限矩阵编辑 | admin | allow-deny |

取值语义：`allow/deny` 能力开关；`own/all` 作用域（仅本人记录 / 全部记录），用于 entries 的
view/update/delete。目录定义见 `internal/permissions/permissions.go:98-134`。

### 3.2 种子 = 历史行为（`seeds`；`DefaultValue` 缺省回退同值）

| 模块.动作 | admin | normal | 历史语义 |
|---|:-:|:-:|---|
| entries.view | all | all | 登录即可看全部（原 entries_visibility 缺省；0019 同域化） |
| entries.create | allow | allow | 人人可填报 |
| entries.update | **all** | **own** | 管理员改任意 / 用户改本人 |
| entries.delete | **all** | **own** | 同上（含批量删除整批校验） |
| entries.export | allow | allow | 与可见范围同口径 |
| type_admin.admin | deny | deny | 原 systemAdminOnly |
| field_admin.admin | **allow** | deny | 原 adminOnly |
| option_admin.admin | **allow** | deny | 原 adminOnly（0018 拆分） |
| workflow.transition | **allow** | **allow** | 总闸缺省放行（谁可推哪一步由各类型 `transitions.roles` 控制） |
| users.view / users.admin | **allow / allow** | deny / deny | 原 adminOnly |
| system.admin | deny | deny | 原 systemAdminOnly |
| license.admin | **allow** | deny | 原 adminOnly（续期通道） |
| backups.admin | deny | deny | 原 systemAdminOnly |
| perm_admin.admin | **allow** | deny | 矩阵页入口（可编辑范围见 §4） |

- 表结构：`role_module_permissions(role, module, action, value)`，主键 (role, module, action)；
  role 引用 `roles.key`（0026 去掉了写死的角色 CHECK）；systemadmin 不入库。
- **自定义角色无种子** → 全部格子 `deny`。
- 未知格子（未来新模块未配种子）按 deny 兜底；库里取值非法的格子在 Reload 时忽略并回退缺省
  （`internal/permissions/manager.go:78-80`）。
- `Manager.Matrix()`（`manager.go:203-228`）：**行集合来自 roles 表**（每个可配置角色一行，
  不含 systemadmin 地板），先按 Catalog 用 `DefaultValue` 补全每个格子再叠加库中实际值；
  已删除角色的孤儿行不暴露。

### 3.3 类型级覆盖（registry_types.config 的 `permissions` 键）

- 仅开放填报类 5 动作：view/update/delete ∈ deny-own-all；create/export ∈ deny-allow。
  严格校验，未知角色/动作/取值即报错（`ValidateTypePerms`，`internal/permissions/typeperms.go:56-90`）。
- **角色键不再做白名单过滤**：自定义角色与内置角色一视同仁（`ParseTypeConfig`，
  `typeperms.go:13-19`）；角色是否已定义由 `Manager.RoleExists` 在类型编辑入口校验
  （未定义角色 → 400「类型权限引用了未定义的角色」）。
- **类型级覆盖的写入同样做授权校验**：`ValidateTypePerms(perms, roleExists, covers)` 的
  `covers` 闭包由类型编辑入口注入（`internal/api/registry_handler.go`），要求提交值被
  调用者自身的**生效值**覆盖（类型覆盖 > 模块矩阵，见 `EntryScope`）。只按模块矩阵判会让
  「模块级 all、类型级 own」的调用者把自己从 own 放宽回 all——`type_admin` 是配置能力，
  不应隐含数据面提权。systemadmin 为地板全量，恒通过。
- **提交结果不得让调用者自身变宽**（`noSelfEscalation`）：`permissions` 是整体替换语义
  （`MergeTypeConfig` 整键覆盖），省略自己的角色或清空整键都会让自己的类型级收窄消失、
  回落到更宽的模块矩阵——逐格 `covers` 只校验「写了什么」，覆盖不了「没写什么」。
- **清空必须显式**：`permissions: {}`（或省略）等于清空该类型全部覆盖，须带
  `clear_permissions: true`；与 `clear_permissions` 同传非空 `permissions` 报 400。
- 同列还存 `workflow` 键（状态/流转定义，含每条流转的 roles 白名单——它是比矩阵更细的第三层），
  由类型管理入口编辑，见 docs/workflow_design.md。
- 类型覆盖**双向生效**（可更宽或更窄）：例如某类型 `normal.view=own` 收窄、`admin.view=deny` 拒绝管理员。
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
  `entries.view` 格子承担；迁移 0019 将存量设置值转写为矩阵格子并删除该键。
- 生命周期（停用/归档）叠加在作用域之上，见 §5。
- 快照（§6）中 view 输出即矩阵解析后的作用域（deny/own/all），前端不再自行推断。

## 4. 授权规则：不能授予自己没有的权限（唯一规则）

角色固定时期需要「admin 只能编辑 normal 行」这条特例；角色可扩展后**统一为一条规则**：

> **不能授予自己没有的权限，且不能授予与自己同级的权限。**

### 4.1 覆盖判定 `Covers`

`internal/permissions/permissions.go:186-203`：同一动作内比较「宽窄」——
作用域型 `{deny, own, all}` → rank `{0, 1, 2}`；开关型 `{deny, allow}` → `{0, 2}`。
`Covers(actor, target) = rank(actor) >= rank(target)`，即：

| 授予 target | 调用者自身需持有 |
|---|---|
| `deny` | 任意（恒被覆盖） |
| `own` | `own` 或 `all` |
| `all` | `all` |
| `allow` | `allow` |

### 4.2 矩阵保存 `PUT /api/permissions`（`internal/api/permissions_handler.go:61-146`）

| 校验 | 结果 |
|---|---|
| `role` 为空 | 400 |
| 角色未定义（`Manager.RoleExists`） | 400「角色不存在」 |
| `role = systemadmin`（`IsConfigurableRole`） | 403「系统管理员为代码地板，不可配置」 |
| `role` = 调用者自己的角色 | 403「不能修改自己所属角色的权限行」（无收益的误操作面） |
| 目标角色对调用者不可授予（`CanGrantRole`，systemadmin 豁免） | 403「无权配置角色 …：不能授予自己没有或与自己同级的权限」——与读侧 `VisibleRoles` 同口径，否则可以改写读侧看不到的角色行 |
| `cells` 为空 | 400 |
| 格子所属模块不在 `ControlledModules(u.Role)`（systemadmin 豁免） | 403「无权配置模块 …：不能配置自己没有的模块」 |
| 任一格子不被调用者自身生效值覆盖（systemadmin 豁免） | 403「无权授予 …：不能授予自己没有的权限」 |
| 格子键/取值非法 | 400（`SaveRole` 前置全量校验） |

- 管辖范围这条是完整性防线：只做逐格 `Covers` 会放行「收窄」提交（deny 恒被覆盖），
  于是持有 `perm_admin` 的角色可以剥夺任意角色（含内置 admin）在任意模块的权限。
- `SaveRole`（`manager.go:230-279`）**只替换本次提交的格子**（module+action 粒度），未提交的
  格子保留存量行——管辖范围过滤会让提交方只发自己管辖的模块，整行或整模块 DELETE 会静默
  清空上级先前授予的格子；逐格替换还避免自定义角色（无种子）被整模块清空成 deny。
- 保存成功后 `Reload()`（内存快照即时生效）并写审计 `permissions:update`
  （需 `audit.enabled` 且 `audit.record_data_changes`）。

### 4.3 角色授予 `CanGrantRole`（`internal/permissions/manager.go:114-147`）

- systemadmin → 恒可授予。
- 逐格要求：target 为 `deny` 的格子无需授予；其余格子要求 `Covers(actor, target)`。
- **同级授予被拒**：两者在 Catalog 全部格子上取值完全相同 → false。按**权限集合**而非角色名判定，
  故自建的等价角色也无法绕过（防账号自我复制/横向扩散）。
- 推论：`admin` 仍不能创建另一个 `admin`——同样的安全属性，但由一条规则导出而非硬编码特例。

### 4.4 用户管理（`internal/api/users_handler.go`）

| 路径 | 规则 |
|---|---|
| `POST /api/users` | 角色未定义 → 400；`CanGrantRole` 不通过 → 403「无权分配该角色：不能授予自己没有的权限」（`:185-191`） |
| `PUT /api/users/{id}` | 先校验目标用户**现有**角色可授予（否则 403「无权管理该用户：不能管理权限高于自己的账号」，`:280-283`），再校验新角色（`:284-290`） |
| `GET /api/users` | 非 systemadmin 只返回**调用者可授予其角色**的账号（`CanGrantRole` 过滤角色集合，`:98-146`）；一个都不可授予时返回空列表 |
| `PUT /api/users/{id}/password`、`DELETE /api/users/{id}` | 走 `actorManagesTarget`（`:467-495`）：目标账号的角色必须可被调用者授予，否则 403 |
| 内置账号 | `is_builtin=1` 不可停用/降级（403）；最后一个活跃 systemadmin 不可降级/停用/删除（409） |

以上全部统一走 `CanGrantRole`——**不再有任何按角色名硬编码 `role = 'normal'` 的限制**。
自定义角色被授予 `users.admin=allow` 后，即可看到并管理其权限可授予的账号。

### 4.5 管辖范围 `ControlledModules`（`manager.go:165-197`）

矩阵页可见/可配置下级角色行的模块：

- systemadmin → 全部模块。
- 其余角色：该模块**每个动作**上都「不低于」自身权限——
  开关型动作（allow/deny）自身非 deny 即可管辖；
  **作用域型动作（deny/own/all）自身必须已是 `all` 才能管辖**。
- 第二条是提权防线：若只判「非 deny」，持有 `perm_admin` 且自身 `entries.view=own` 的用户
  即可把下级行从 own 放宽到 all，变相扩大自己的可见范围。

## 5. 信息类型生命周期：停用 vs 归档（迁移 0026）

`registry_types` 新增 `archived INTEGER NOT NULL DEFAULT 0`。原先单一 `enabled` 同时承担
「不再接受新填报」与「隐藏全部历史数据」两种语义，「停用但仍要查/导出历史」无法表达。

| 组合 | 语义 | 菜单 | 新增 | 历史读 | 历史改/删 | 导出 |
|---|---|---|:-:|:-:|:-:|:-:|
| `enabled=1, archived=0` | 正常 | 显示 | ✓ | ✓ | ✓ | ✓ |
| `enabled=0, archived=0` | **停用** | 隐藏 | ✗ | ✓ | ✓ | ✓ |
| `enabled=0, archived=1` | **归档** | 隐藏 | ✗ | ✓ | ✗ | ✓ |
| `enabled=1, archived=1` | 非法组合（应用层创建/更新均返回 400） | — | — | — | — | — |

- 收口在 `internal/policy.EntryScopeForType`（`internal/policy/policy.go:72-108`）：
  非 systemadmin 时 `enabled != 1 && action == "create"` → deny；`archived != 0` 时
  `create/update/delete` → deny；`view`/`export` 不受影响。类型不存在 → deny。
- **systemadmin 不受生命周期限制**（地板语义：运维不会被自己的数据锁在门外，
  否则导出归档类型的历史必须先解除归档）。
- `internal/policy.VisibleTypes`（`policy.go:40-70`）**不再按 `enabled` 过滤**：
  停用与归档类型的历史数据仍可检索与导出。菜单是否展示由类型列表接口决定，
  两者是不同问题。
- **各入口的实际口径（务必区分）**：

| 入口 | 停用/归档类型 |
|---|---|
| 类型列表/菜单 `GET /api/registry-types` | 非类型管理视角剔除（`registry_handler.go:112-120`）；类型管理视角（systemadmin 或 `type_admin` 非 deny）返回全部 |
| 记录列表/详情/编辑/删除/导出/流转 | 经 `policy`（`entries_handler.go:594-611`、`export_handler.go` 复用同口径）——停用可读可改可导，归档只读可导 |
| 概览统计 `summary`/`trend`/`recent`/`distribution`/`by-user` | 经 `policy.VisibleTypes` / `EntryScopeForType`（`stats_handler.go:73-129`）→ **含**停用与归档类型的历史 |
| 全局搜索 `GET /api/search` | 经 `policy.VisibleTypes`（`search_handler.go:108-121`）→ 含停用/归档类型 |
| 我的填报 `GET /api/me/entries/summary` | 经 `policy.EntryScopeForType`（`me_handler.go:43-99`）→ 含停用/归档类型 |
| 字段定义 `GET /api/registry-types/{id}/fields` | 经 `policy.CanViewType`（`fields_handler.go:73`）→ 停用/归档类型仍可读 |
| 表单选项 `GET /api/registry-types/{id}/options` | 经 `policy.CanViewType`（`options_handler.go:54`）→ 停用/归档类型仍可读 |
| 附件下载 | 经 `policy.CanAccessUpload`（`policy.go:150-214`）→ 引用记录可见即可下载 |

- **归档的「只读」边界**：`EntryScopeForType` 对 `create`/`update`/`delete` 拒绝，
  `view`/`export` 放行。**工作流流转同样被拒**：`POST /api/entries/{id}/transition`
  在可见性校验后用 `policy.IsArchived` 显式判定生命周期并 403（`entries_handler.go:705-716`），
  归档类型的记录无法流转状态（流转会改写记录状态，属写操作）。**刻意不用 `update` 作用域当
  代理**——那会把「归档」与「该角色本来就没有编辑权」混为一谈，导致 `entries.update=deny`
  的自定义角色（审核员：能流转、不能编辑）被误判成归档而无法流转。
  批量删除走 `delete` 作用域，同样被拒。
- **归档标志可读写**：`POST`/`PUT /api/registry-types` 的 body 接受 `archived`
  （`registry_handler.go:138`、`:228`），SQL 写入该列；`enabled=1 && archived=1`
  的非法组合在创建与更新两处均返回 400（`:161-164`、`:314-317`）——归档是停用的强化态，
  两者同时为真语义矛盾。

## 6. 执行链与硬边界

```
请求 → ① Session（认证）→ ② RequireModule 矩阵查表（路由层，internal/middleware/rbac.go）
     → ③ handler 作用域/归属校验（internal/policy 统一收口；users 角色授予规则）
     → ④ 字段级展示配置（print/export_visible 等，非安全层）
```

硬边界规则（全部服务端强制）：

1. **systemadmin 地板**：`Access()` 对 systemadmin 直接返回全量（作用域型动作=all，开关型=allow）；
   `RequireModule` 走同一 `Access`，故永远放行。
2. **授权规则只有一条**：见 §4（矩阵逐格 `Covers` + 角色授予 `CanGrantRole` + 同级拒绝）。
3. **管辖范围**：`ControlledModules`（§4.5），保存越界格子由 §4.2 的逐格校验 403 兜底。
4. **用户管理身份规则**：内置账号保护、最后一个 systemadmin 保护；列表/重置密码/删除
   统一按 `CanGrantRole` 判定（列表过滤出调用者可授予的角色集合，
   `users_handler.go:98-146`、`:467-495`），不再硬编码 `role = 'normal'`。
5. **数据属主**：entries update/delete 按 own 作用域逐条/整批校验 `created_by`；
   export 与可见范围同口径（「能看多少就能导多少」）。
6. **附件**：`CanAccessUpload` = 上传者本人 OR 存在对该用户可见的引用记录；无权一律 404
   （不成为 id 枚举探针）。
7. **概览统计无特例**：`summary`/`trend` 与其他入口同口径按 view 作用域收口
   （`internal/api/stats_handler.go:73-102`）；`type_id` 指向不可见类型 → 403
   （而非 200 带 0，避免成为存在性探针）。
8. **授权降级优先级高于矩阵**：license 只读模式下写操作灰化/403，即使矩阵允许。
9. **Authorization.Enabled=false（关闭鉴权）**：中间件层放行（历史语义）；handler 内的
   作用域/属主校验仍按登录用户角色生效。**缺省为开启**（未写 `authorization` 段或未写
   `enabled` 时为 true，fail-closed），只有显式 `enabled: false` 才关闭，启动时打印醒目告警。
10. 角色增删改、用户增删、密码重置、矩阵保存、类型权限保存全部写审计日志。

## 7. API 与快照

| 接口 | 权限 | 说明 |
|---|---|---|
| `GET /api/me/permissions` | 登录 | 当前用户有效权限快照（登录响应与 `/api/auth/me` 已内联同构数据） |
| `GET /api/registry-types` | 登录 | 类型列表**按视角下发**：类型管理视角返回全部（含停用/归档）；其余角色仅返回启用且可见范围非 deny 的类型 |
| `GET /api/permissions` | `perm_admin.admin` | `{catalog, matrix, roles, controlled}`：矩阵全量（含种子缺省补全）+ 动作目录 + **角色表** + 调用者可管辖模块 |
| `PUT /api/permissions` | `perm_admin.admin` | `{"role","cells"}`；只替换提交的格子（module+action）+ 目标角色须可授予（`CanGrantRole`）+ 管辖范围与逐格授权校验 + 审计 + Reload |
| 类型级 | 随类型 Create/Update（`permissions` 字段；Update 未提供 = 保持存量） | 角色必须已定义，否则 400；提交值必须被调用者自身**生效值**覆盖（`covers`），否则 400；提交结果不得让调用者自身变宽（403）；清空须显式 `clear_permissions: true` |
| `GET /api/roles` | 登录 + handler 内校验 `users.admin` 或 `perm_admin.admin` 之一（systemadmin 恒可） | 全部角色（含 systemadmin），按 `sort_order`；仅暴露 key/name/builtin/sort_order |
| `POST /api/roles` | `perm_admin.admin` | `{key,name,sort_order?}`；key 规则见 §2，重复 409；新角色 deny-by-default |
| `PUT /api/roles/{key}` | `perm_admin.admin` | 改 `name`/`sort_order`；内置角色 403；不存在 404 |
| `DELETE /api/roles/{key}` | `perm_admin.admin` | 内置角色 403；仍有用户属于该角色 409；类型的 `config.permissions` / `workflow.transitions[].roles` 仍引用该角色 409；同事务清矩阵行 |

快照形态（后端已合并两层，前端只查不做优先级运算）：

```json
{
  "modules": {
    "entries": {"view": "own", "create": "allow", "update": "own", "delete": "own", "export": "allow"},
    "users": {"view": "deny", "admin": "deny"},
    "type_admin": "deny", "field_admin": "deny", "option_admin": "deny", "workflow": "allow",
    "system": "deny", "license": "deny", "backups": "deny", "perm_admin": "deny"
  },
  "types": {"3": {"view": "own", "export": "deny"}}
}
```

- 单动作模块输出字符串；多动作模块（entries/users）输出对象（`internal/permissions/snapshot.go:20-64`）。
- view 是作用域（deny/own/all）；其余动作按矩阵取值。
- `types` 段仅含对该角色有覆盖的类型；**不过滤 `enabled`**（`snapshot.go:38-41`）——
  停用与归档类型的类型级覆盖仍需下发前端，否则前端回落模块级（偏宽），与服务端按覆盖
  拦截不一致。
- 快照形状自 0017 起未变；`GET /api/permissions` 额外返回 `roles`。

## 8. 前端接入

### 8.1 权限快照（`frontend/src/composables/usePermissions.js`）

- 数据流：登录响应/`me` 内联快照 → `setPermissions` 写入模块级 reactive 单例；缺失时
  `refreshPermissions()` 兜底拉取；登出/401 清空。路由守卫首次导航 `ensurePermissions()`。
- 判断 API：`can(module, action?)` 模块能力；`canOnType(typeId, action)` / `scopeOnType` 类型维度；
  `isOwnAction(typeId, action, createdBy, myId)` 记录级编辑/删除显隐。
- 路由：`meta.perm`（`"module"` 或 `"module.action"`）→ 守卫查快照，不满足回数据概览。
- 菜单：BasicLayout 每个管理菜单声明权限格子，按快照过滤（授权管理菜单仍受 license 启停约束）。
- 失效传播：矩阵保存/类型权限保存后 `window.dispatchEvent('aiformly:permissions-change')`
  → BasicLayout 重拉快照重算菜单；其他用户下次刷新页面/重新登录生效（服务端即时，前端滞后一个刷新周期）。

### 8.2 自定义角色（已接入）

- **角色表共享层**：`frontend/src/composables/useRoles.js` 调 `GET /api/roles`（并发去重、
  失败保持空列表），写入 `utils/roles.js` 的 `rolesState`；`roleLabel`/`roleTheme`/`isBuiltinRole`
  按服务端名称渲染，未拉到列表时回退内置三角色（`BUILTIN_ROLE_LABELS`/`BUILTIN_ROLE_THEMES`），
  自建角色退化为原样显示 key。无 `users.admin`/`perm_admin.admin` 的用户调该端点会 403，
  调用方须先按快照判断是否发起请求。
- **权限矩阵页**（`PermissionMatrix.vue`）：列集合来自 `GET /api/permissions` 的 `roles`
  （systemadmin 为地板不入列），自身角色行与越权取值前端同步禁用（服务端 403 兜底）；
  同页含**角色管理**（新建/改名排序/删除，调 `POST`/`PUT`/`DELETE /api/roles[/{key}]`，
  内置角色只读）。
- **用户管理页**（`UserManagement.vue`）：角色下拉来自角色表。
- **类型管理页**（`TypeManagement.vue`）：类型级权限覆盖的角色列与流转白名单角色勾选框
  来自角色表（`systemadmin` 剔除；403 时回退内置 `admin`/`normal`，此时自建角色不可见，
  保存时其既有值原样保留）。
- **顶栏**（`BasicLayout.vue`）：角色名称来自角色表。

## 9. 实现映射

| 层 | 位置 |
|---|---|
| 目录/种子/取值域/覆盖判定 | `internal/permissions/permissions.go`（Catalog、seeds、DefaultValue、ValidValue、`Covers`、`ValidRoleKey`、`IsBuiltinRole`、`IsConfigurableRole`） |
| 角色表 + 矩阵存取 | `internal/permissions/manager.go`（`Roles`/`RoleExists`/`CanGrantRole`/`ControlledModules`/`Matrix`/`SaveRole`/`Reload`/`Access`/地板） |
| 类型级覆盖 | `internal/permissions/typeperms.go`（`ParseTypeConfig`/`ValidateTypePerms(perms, roleExists, covers)`/`MergeTypeConfig`/`EntryScope`） |
| 快照 | `internal/permissions/snapshot.go` |
| 生命周期与作用域收口 | `internal/policy/policy.go`（`EntryScopeForType`/`VisibleTypes`/`CanViewType`/`IsArchived`/`CanAccessUpload`） |
| 中间件 | `internal/middleware/rbac.go`（`RequireModule`）；路由声明 `internal/app/routes.go`（`Module`/`Session`/`Public` + `routes_guard_test.go` 逐条核对） |
| 矩阵 API | `internal/api/permissions_handler.go`（GET/PUT + 管辖范围与逐格授权校验 + 审计） |
| 角色 API | `internal/api/roles_handler.go`（GET/POST/PUT/DELETE + 引用检查 + 审计 `role:create/update/delete`） |
| 用户 API | `internal/api/users_handler.go`（`canAssignRole`、`actorManagesTarget`、内置/最后超管保护） |
| 类型 config / 生命周期 | `internal/api/registry_handler.go`（config 列读写、permissions/workflow 校验、`coversFor`、类型列表视角） |
| 工作流校验 | `internal/workflow/workflow.go`（`Validate(roleExists)`；拒绝 `systemadmin` 入 `transitions[].roles`） |
| 统计 | `internal/api/stats_handler.go`（`scopeClause`/`typeFilter`/Summary/Trend/Recent/Distribution/ByUser） |
| 快照注入 | `internal/api/auth_handler.go`（login/me 内联 + `MyPermissions` 兜底端点） |
| 前端权限源 | `frontend/src/composables/usePermissions.js`（权限快照唯一 store） |
| 前端角色源 | `frontend/src/composables/useRoles.js` + `frontend/src/utils/roles.js`（角色表缓存与标签/主题）；`PermissionMatrix.vue` 含角色管理 UI |
| 迁移 | `0017`（矩阵表+种子、config 列）、`0018`（option_admin 拆分）、`0019`（view 同域化）、`0025`（工作流种子）、`0026`（roles 表 + `registry_types.archived`） |
| 历史迁移 | 0007 角色三分、0009 可见性开关、0015 角色改名 |

## 10. 已知缺口（代码现状，非设计意图）

1. `internal/permissions/errors.go:5` 的 `errInvalidRole` **错误文案**仍写「矩阵仅支持 admin / user」
   ——那是运行时返回给调用方的字符串（不是注释），角色可扩展后已与实现不符，需改代码而非文档。
2. `internal/middleware/session.go` 的 `User.IsAdmin()` 保留「运营管理员及以上」的固定三角色语义，
   已无生产调用方（仅 `rbac_test.go` 在用）；新增代码应走权限矩阵而非该方法。
3. `.gitignore` 的 `ops/*/keys/`、`ops/*/artifacts/`、`ops/*/certs/` 只匹配一层目录，
   覆盖不到实际路径 `ops/sites/<站点>/keys|artifacts/`（站点密钥与分发产物有入库风险）。
