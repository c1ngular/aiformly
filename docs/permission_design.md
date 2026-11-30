# AIFormly 权限设计（角色三分）

> 状态：设计定稿（2026-11-26，迁移 0007）；2026-11-27 增补信息数据可见性运行时开关（迁移 0009）；
> 2026-11-30 角色语义澄清与改名（迁移 0015）：`superadmin` → `systemadmin`（仅改名，权限矩阵不变）。
> 关联：entry_design.md（信息数据）、option_design.md（选项集合）、system-management-design.md（系统管理）。

## 1. 角色定义

三个角色是**层级包含关系**：normal ⊂ admin ⊂ systemadmin。

| 角色 | `users.role` | 定位 | 一句话 |
|---|---|---|---|
| 系统管理员 | `systemadmin` | 系统负责人（全权） | 建模（表单/字段/选项结构）+ 钥匙（用户/系统）+ 一切数据操作 |
| 运营管理员 | `admin` | 数据运营主管（特定权限） | 全部信息数据运营 + 字段/选项日常维护 + 管理普通用户账号；**自身也是普通用户**（可填报、维护本人数据） |
| 普通用户 | `normal` | 填报人 | 填报、维护自己的数据 |

- 语义要点：systemadmin 是**系统管理员**而非"更大的管理员"——它与 admin 是两种性质
  （系统面全权 vs 特定运营权限），只是恰好层级更高；admin 的权限是**叠加**在普通用户
  能力之上的，永不失去填报等参与者身份。
- 角色存 `users.role` 单列（CHECK 约束；0007 重建表引入三分，0015 重建表改名
  `superadmin` → `systemadmin`，存量值自动改写）；无 RBAC 关联表（0004 已删）。
- 内置系统管理员：登录名由 app.yaml `bootstrap.admin.username` 配置（缺省 `admin`，
  创建后即为保留用户名，建号接口拒绝同名），`is_builtin=1`，不可删除/停用/降级，
  由 bootstrap 在无任何管理员时自动创建一次（display_name/email/phone 同段可配；
  初始密码优先级 password_file > password > 随机生成，随机时仅启动日志打印一次）；
  存量 admin 账号在 0007 自动升级 superadmin（0015 改写为 systemadmin）。
  引导完成后调整配置不影响既有账号；此时配置用户名与真实内置用户名可能不一致，
  重名防护由 username 唯一索引兜底。
- 登录响应与 `/api/auth/me` 携带 `role` 字段（值 `systemadmin/admin/normal`），
  前端按角色渲染菜单与按钮（软隐藏），服务端中间件/handler 强制校验（硬边界）。

## 2. 权限矩阵

### 2.1 业务数据（信息记录）

| 操作 | 系统管理员 | 运营管理员 | 普通用户 |
|---|:-:|:-:|:-:|
| 查看信息记录列表/详情 | 全部 | 全部 | 由「数据可见性」设置决定：`all`（缺省）= 全部；`own` = 仅本人创建 |
| 新增填报 / 上传附件 | ✓ | ✓ | ✓ |
| 编辑记录 | 全部 | 全部 | 仅本人创建（不受可见性设置影响） |
| 删除记录 | 全部 | 全部 | 仅本人创建（不受可见性设置影响） |
| 批量删除 | 全部 | 全部 | 仅本人勾选的（整批校验，混入他人记录 → 403） |
| 导出 Excel（selected/filtered） | 全部 | 全部 | 与查看范围同口径（own 模式下 selected 剔除他人、filtered 按创建者过滤） |
| 筛选/搜索 | ✓ | ✓ | ✓（own 模式下仅命中本人记录） |

### 2.2 配置与系统

| 模块 | 系统管理员 | 运营管理员 | 普通用户 |
|---|:-:|:-:|:-:|
| 类型管理（信息类型 CRUD/启停/排序，`/types`） | ✓ | ✗ 403 | ✗ 403 |
| 字段管理（字段 CRUD/排序，写接口） | ✓ | ✓ | ✗ 403 |
| 选项管理（选项集/条目 CRUD/排序） | ✓ | ✓ | ✗ 403 |
| 用户管理 | 全部账号，可分配任意角色 | 仅普通用户账号，仅可分配 normal | ✗ 403 |
| 系统管理（审计/会话/备份/运行配置） | ✓ | ✗ 403 | ✗ 403 |
| 概览统计-用户排行（`/api/stats/by-user`） | ✓ | ✓ | ✗ 403 |

> 读取类端点（类型列表、字段列表、选项读取、字段类型目录、人员选择器数据源、
> 汇总/趋势/分布/最近动态）为登录即可——填报表单渲染与数据展示依赖。

### 2.3 菜单可见性（前端软隐藏）

| 菜单 | 系统管理员 | 运营管理员 | 普通用户 |
|---|:-:|:-:|:-:|
| 数据概览 | ✓ | ✓ | ✓ |
| 各启用类型（独立菜单项，`/registry/:typeId`） | ✓ | ✓ | ✓ |
| 用户管理 | ✓（全账号） | ✓（受限视角：仅普通用户） | ✗ |
| 字段管理 / 选项管理 | ✓ | ✓ | ✗ |
| 类型管理 | ✓ | ✗ | ✗ |
| 系统管理 | ✓ | ✗ | ✗ |

### 2.4 信息数据可见性（运行时设置）

- 设置键 `entries_visibility`（`settings` 表，迁移 0009）：`all`（缺省）/ `own`。
- 仅系统管理员可改：`GET/PUT /api/settings`（系统管理 →「运行配置」页签，2026-11-27
  由原「数据可见性」页签更名），
  保存即时生效（无需重启），写入审计（`settings:update`）。
- **统一口径**：List、按 ID 查看详情、最近动态（`/api/stats/recent`）、
  Excel 导出（selected/filtered）全部以 `canViewAllEntries` 为准——
  「能看多少就能导多少」，own 模式下普通用户访问他人记录详情 → 403。
- **不受影响的口径**：编辑/删除仍按属主校验（本人或管理员）；
  汇总类统计（summary/trend/distribution）保持全局聚合，不泄漏记录内容；
  own 模式下仅「最近动态」列表过滤为本人记录。
- 缺省 `all` 与历史行为一致（升级无感知）；键缺失/值非法/读取失败均回退 `all`。

## 3. 硬边界规则

1. **最后一个系统管理员不可降级/停用/删除**（Update/Delete 时统计 active 系统管理员数量，≤1 → 409）。
2. **运营管理员触达不了系统管理员/其他运营管理员账号**：List 受限视角（仅返回 normal）、
   Update/ResetPassword/Delete 目标非 normal → 403（`actorManagesTarget`）。
3. **运营管理员只能分配 normal 角色**（`validRole`：systemadmin/admin 分配仅限系统管理员）。
4. **配置类接口服务端强制**：`RequireSystemAdmin`（类型 CRUD、系统管理、审计）、
   `RequireAdmin`（用户管理、字段/选项写、用户排行）。
5. **数据属主服务端强制**：entries PUT/DELETE 逐条校验 owner 或管理员；
   batch-delete 整批属主校验；export 按 `canViewAllEntries` 注入 owner 条件
   （own 模式下 filtered SQL 注入 `created_by = ?`、selected 剔除他人记录）。
6. 角色变更/用户增删/密码重置全部写审计日志（`user:create/update/delete/reset_password`）。
7. **可见性切换全部读路径一致**：List/Get/Recent/导出统一走 `canViewAllEntries`
   （`internal/api/settings_handler.go`），新增读取端点必须接入同一判定，防止口径漂移。

## 4. 实现映射

| 层 | 位置 |
|---|---|
| 角色常量 | `internal/middleware/session.go`（`RoleSystemAdmin/RoleAdmin/RoleNormal`、`IsSystemAdmin/IsAdmin`） |
| 中间件 | `internal/middleware/rbac.go`（`RequireAdmin`、`RequireSystemAdmin`） |
| 路由挂载 | `internal/app/routes.go`（`adminOnly`/`systemAdminOnly`） |
| 用户层级校验 | `internal/api/users_handler.go`（`validRole`、`actorManagesTarget`、最后系统管理员保护） |
| 数据属主校验 | `internal/api/entries_handler.go`（`canManageAll`/`entryOr403`）、`export_handler.go`（`filterIDsOwned`、`idsByFilter` owner 条件） |
| 数据可见性设置 | `internal/settings/settings.go`（存取/回退）、`internal/api/settings_handler.go`（`canViewAllEntries`、GET/PUT `/api/settings`） |
| 可见性接入点 | `entries_handler.go`（List/Get）、`export_handler.go`（`scopedOwn`）、`stats_handler.go`（Recent）、前端 `VisibilityTab.vue` |
| 内置账号引导 | `internal/bootstrap/bootstrap.go`（无管理员时创建 systemadmin 内置账号） |
| 前端菜单分段 | `frontend/src/layouts/BasicLayout.vue`（`adminMenus`/`superMenus`/类型动态菜单） |
| 前端角色适配 | `UserManagement.vue`（角色下拉按角色限制）、`RegistryManagement.vue`（`canManageAll`）、`Dashboard.vue`（用户排行） |
| 迁移 | `migrations/0007_superadmin_role.sql`（users 重建 + 存量升级）；`migrations/0015_systemadmin_role.sql`（角色值改名 superadmin → systemadmin） |
