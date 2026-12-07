# 信息记录工作流状态设计（workflow）

按信息类型配置流转状态（如 草稿 → 已提交 → 已通过），记录在状态间显式流转。
不引入流程引擎：无会签、无并行分支、无 SLA、无通知——这些留待真实需求出现。

## 1. 模型

### 1.1 配置位置

与类型级权限覆盖同模式：存 `registry_types.config` JSON 的 `workflow` 键
（`internal/workflow` 解析/校验/合并，保留其余配置键）。**无 workflow 键 =
现行为完全不变**（存量部署升级零变化；已有多地部署不受影响）。

```json
{
  "workflow": {
    "states": [
      {"key": "draft",     "label": "草稿",   "initial": true},
      {"key": "submitted", "label": "已提交"},
      {"key": "approved",  "label": "已通过", "terminal": true, "locked": true}
    ],
    "transitions": [
      {"from": "draft",     "to": "submitted", "roles": ["normal", "admin"]},
      {"from": "submitted", "to": "approved",  "roles": ["admin"]}
    ]
  }
}
```

### 1.2 字段语义

| 字段 | 语义 |
|---|---|
| `key` | 状态稳定标识（入库值），`^[a-z][a-z0-9_]{0,31}$`，类型内唯一；label 可随时改，key 不改 |
| `label` | 展示名（≤50 字） |
| `initial` | 新建记录的初始状态；**全配置必须恰好一个** |
| `terminal` | 终态：不允许作为 transition 的 from（校验层强制，消除死路） |
| `locked` | 锁定态：记录的 values 不可编辑、记录不可删除（流转不受限）；systemadmin 地板不受限 |
| `transitions[].roles` | 可执行该流转的角色集合，取值为 `roles` 表中已定义的角色 key（内置 `admin`/`normal` 或部署自建角色，如「审核员」）；**systemadmin 为地板隐含放行，不得列入**；须非空且不重复 |

### 1.3 校验规则（严格模式，`internal/workflow.Validate(roleExists)`）

- states 1–20 个；key 合法且唯一；label 非空；恰好一个 initial
- transitions：from/to 必须是已定义状态；from ≠ to；(from,to) 不重复；
  terminal 状态不得作为 from；roles 非空、无重复、每个角色必须已定义（`roleExists` 由调用方注入，
  类型编辑入口传 `permissions.Manager.RoleExists`），且不得为 `systemadmin`
  （`internal/workflow/workflow.go:63-131`）

### 1.4 编辑护栏（类型 Update 时）

- 配置**随时可改**（不限于创建时）——创建期锁死只会推迟不可避免的需求
- 删除状态时若该类型下仍有记录处于该状态 → 409 并带计数，先迁移再删
- initial 状态不可删除（先指定别的 initial）

## 2. 数据模型（迁移 0023）

```sql
ALTER TABLE entries ADD COLUMN state TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_entries_type_state ON entries (registry_type_id, state);
```

- `state = ''` 表示该类型未启用工作流（历史数据/无 workflow 配置的类型）
- 创建记录时若类型启用 workflow，写入 initial 状态的 key

## 3. 权限模型（三层，沿用既有优先级 类型覆盖 > 模块矩阵 > 地板）

| 层 | 格子 | 缺省 | 语义 |
|---|---|---|---|
| systemadmin 地板 | — | 代码级全量 | 一切流转放行，locked 不受限 |
| 模块级矩阵 | `workflow.transition` | admin=allow / normal=allow | 粗粒度总闸（缺省放行，细粒度在类型级 roles；整站禁流转时才关此格） |
| 类型级 | `transitions[].roles` | 无（未列入即拒绝） | 每条流转细粒度：哪个角色可推哪一步 |

流转前置链（`POST /api/entries/{id}/transition`，服务端逐条判定）：

1. view 作用域非 deny（看不到的记录谈不上流转）
2. **类型未归档**（`policy.IsArchived`；归档类型的历史数据只读，流转会改写记录状态，
   属写操作）。**不能拿 `update` 作用域当代理**——那会把「归档」与「该角色本来就没有
   编辑权」混为一谈，导致 `entries.update=deny` 的审核员被误判成归档而无法流转
   （`internal/api/entries_handler.go:705-716`）
3. 矩阵 `workflow.transition` 非 deny（systemadmin 直通）
4. 目标 (from=当前态, to) 的 transition 存在且 actor 角色 ∈ roles
5. `to` 必须是合法目标（from/to 白名单由配置决定，不接受任意改状态）

**归属不做要求**：流转授权是类型级能力（如审核员处理他人提交），
与 entries.update 的 own/all 作用域正交——这正是 roles 列表存在的意义，
部署方按需勾选。自定义角色（迁移 0026）让「能流转状态、不能编辑记录」的审核员
第一次可以被表达：建一个角色、矩阵里只给 `workflow.transition=allow`、
`entries.update=deny`，再把它勾进对应流转的 roles。

**locked 的作用边界**：仅拦截 Update（values 编辑）与 Delete（含批量删除）；
流转不受 locked 拦截（如「驳回」把 locked 记录退回草稿是正当操作）。

## 4. API

| 端点 | 权限 | 说明 |
|---|---|---|
| `GET /api/registry-types/{id}/workflow` | 登录 + view 非 deny | 返回 `{enabled, states, transitions:[{from,to,allowed}]}`；`allowed` 已按当前用户角色算好，前端只查不算（与快照原则一致） |
| `POST /api/entries/{id}/transition` body `{"to":"..."}` | §3 五步链 | 更新 state/updated_by/updated_at；审计 `entry:transition` detail=`from=x,to=y` |
| `GET /api/registry-types/{id}/entries?state=key` | — | 列表按状态筛选；类型未启用 workflow 时忽略该参数；非法值 400 |
| 导出 Excel | — | 类型启用 workflow 时自动加「状态」列（label），位于字段列之后 |

- Create：启用 workflow 的类型写入 initial
- Update/Delete/批量删除：命中 locked 状态（且非 systemadmin）→ 403
- 列表/详情响应的 `entryRow` 新增 `state` 字段（未启用时为 `""`）

## 5. 前端

- **类型管理**：编辑弹窗新增「流程配置」分组——状态行（key/label/initial/
  terminal/locked）与流转行（from/to/roles 勾选），编辑期校验同 §1.3；
  删除有记录的状态由服务端 409 兜底提示。
  角色勾选框已消费 `GET /api/roles`（`TypeManagement.vue:68-85`，经 `useRoles()` 共享层），
  自建角色可直接勾进流转白名单；无 `users.admin`/`perm_admin.admin` 而 403 时
  回退内置 `admin`/`normal` 两项（此时自建角色不可见，保存时其既有值原样保留）。
  `systemadmin` 不出现在勾选框里（地板隐含放行，后端拒绝列入）。
- **列表页**（RegistryManagement）：类型启用 workflow 时加「状态」列（徽标）+
  状态筛选下拉；操作列按 workflow 接口的 `allowed` 渲染流转按钮
- **详情页**（EntryDetail）：状态徽标 + 流转按钮；locked 状态隐藏编辑/删除
- 状态 label 取自 `GET /api/registry-types` 返回的 `config.workflow`
  （对象直取，勿 JSON.parse——json.RawMessage 惯例）

## 6. 实现映射

| 落点 | 内容 |
|---|---|
| `migrations/0023_entry_workflow_state.sql` | entries.state + 索引 |
| `internal/workflow/workflow.go` | Config 类型/Parse/`Validate(roleExists)`/MergeTypeConfig/`Label`（状态 key → 展示名）/`findTransition`/`CanTransition` |
| `internal/permissions/permissions.go` | Catalog + seeds 增 `workflow.transition`（admin=allow / normal=allow，总闸缺省放行；代码种子即缺省，另有迁移 0025 的 DB 种子） |
| `internal/api/registry_handler.go` | Create/Update 接收 workflow 键（注入 `pm.RoleExists` 校验角色、含 409 护栏）+ GET workflow 端点 |
| `internal/api/entries_handler.go` | state 进 entryRow/查询/创建/更新删除锁定；Transition handler（含归档拦截） |
| `internal/api/export_handler.go` | 状态列 + 批量删除锁定校验 |
| `internal/app/routes.go` | 路由注册 |
| 前端 `TypeManagement.vue` / `RegistryManagement.vue` / `EntryDetail.vue` | §5 |

## 7. 明确不做

流程引擎/会签/并行分支/SLA/通知/流转历史表（audit_logs 已覆盖一段时间的
追溯需求）/按状态控制字段可见性（0021 字段显示条件已覆盖录入侧）。
