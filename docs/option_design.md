# AIFormly 选项管理设计（Phase 2.5）

> 状态：已实现（2026-11-25）。
> Phase 2（字段类型体系）见 [field_design.md](./field_design.md)，本文档在其上扩展选项集/选项的完整 CRUD。

## 1. 背景与问题

Phase 1 建了 `option_sets`/`options` 表但只有只读端点，字段管理页"关联选项集"下拉是空的，单选/多选字段实际不可用。且存在三个数据完整性缺口：

| 问题 | 后果 |
|---|---|
| value 无唯一约束 | 同集合重复 value 破坏多选去重与筛选语义 |
| value 无格式约束 | value 含逗号会破坏多选逗号分隔存储 |
| 无引用保护 | 删除选项集经 FK CASCADE 连带删掉引用它的字段 |

## 2. 数据模型（迁移 0003）

```sql
ALTER TABLE option_sets ADD COLUMN kind TEXT NOT NULL DEFAULT 'list'
    CHECK (kind IN ('list', 'tree'));
ALTER TABLE options ADD COLUMN parent_id INTEGER REFERENCES options (id) ON DELETE CASCADE;
CREATE UNIQUE INDEX idx_options_set_value ON options (option_set_id, value);
```

## 3. list / tree 双结构

- **list**：平铺，行为与旧版一致；强制所有选项 `parent_id = NULL`。
- **tree**：邻接表层级（`parent_id` 指向同集合选项）；**创建后不可变**（只能挂到已存在节点，天然无环，免去环检测）；层级上限 3。
- `kind` 创建后不可变。
- **`leaf_only`（迁移 0006，默认 1，仅对 tree 生效）**：树形的选取语义开关，由管理员按集合决定。
  - `1`（默认）：填报时只能选末级叶子。推荐理由：统计分组粒度一致（电商类目模式）。
  - `0`：任意层级可选，父节点本身是合法值（ICD"未特指"模式）。
  - 切换语义：放宽随时生效；收紧（1←0）不阻断，存量父节点值按"事实不可变"原则宽容展示，仅约束新提交。

| 规则 | list | tree |
|---|---|---|
| value 唯一/禁逗号/不可变 | ✓ | ✓（全集合内唯一） |
| 排序 | 全列表 | 同级内 sort_order |
| 删除阻断 | 信息数据引用 | 信息数据引用 + 有子节点 |
| 停用 | 自身不可选 | UI 隐藏子树；校验按节点自身 enabled |
| 选取层级 | — | `leaf_only=1` 仅叶子可选（父节点只展开不选中；多选树勾父节点=级联勾选全部叶子，存值仍为叶子）；`leaf_only=0` 任意层级（cascader/tree-select `checkStrictly`，多选逐节点独立勾选、不级联勾子树） |

字段类型侧不变：`select`/`multiselect` 语义仍是单选/多选，**控件形态由集合 kind 决定**（list → t-select，tree → t-cascader/t-tree-select）；字段管理页选项集下拉标注（树形）。

## 4. API（权限：管理读写统一按权限矩阵模块 `option_admin.admin`）

旧 RBAC 四表已由迁移 0004 删除，`option:read/create/update/delete` 权限码不复存在。
现模型为权限矩阵模块 `option_admin` 的 `admin` 动作（`internal/app/routes.go:184-193` 经
`rr.Module(..., "option_admin", "admin", …)` 校验；迁移 0018 从 `field_admin`
拆分，种子值与 `field_admin.admin` 相同）。

**三个管理读端点已收口到 `option_admin.admin`**（列表 / 集合详情 / 集合选项）：
它们是管理视图，对非管理员开放等于给了任意登录用户枚举全部选项集的手段；
而按 id 读取又必须为表单渲染保留，因此只收紧列表端点是安全剧场，故三个一起收口。
填报表单/列表/详情渲染改走下面按类型收口的专用端点。

| 端点 | 权限 | 说明 |
|---|---|---|
| `GET /api/option-sets` | `option_admin.admin` | 列表 + option_count + in_use + leaf_only（被字段引用，删除预判） |
| `GET /api/option-sets/{id}` | `option_admin.admin` | 单个集合元信息（kind/leaf_only 等） |
| `GET /api/option-sets/{id}/options` | `option_admin.admin` | 含停用项，按 sort_order |
| `GET /api/registry-types/{id}/options` | 登录 + 该类型 view 非 deny | **渲染专用**：`{"sets": {"<optionSetID>": {"kind", "leaf_only", "options": [option, ...]}}}`，只返回该类型**启用字段**引用的选项集及其元信息（`internal/api/options_handler.go:34-129`；deny → 403） |
| `POST /api/option-sets` | `option_admin.admin` | `{code,name,description,kind=list\|tree,leaf_only?}`，code 唯一（正则 `^[a-z][a-z0-9_]*$` 前端校验） |
| `PUT /api/option-sets/{id}` | `option_admin.admin` | name/description/leaf_only；code/kind 不可变 |
| `DELETE /api/option-sets/{id}` | `option_admin.admin` | 被字段引用 → 409 |
| `POST /api/option-sets/{id}/options` | `option_admin.admin` | 批量 `{items:[{label,value,parent_id?}]}`，追加到末尾 |
| `PUT /api/options/{id}` | `option_admin.admin` | 仅 label/sort_order/enabled；value/parent 不可变 |
| `DELETE /api/options/{id}` | `option_admin.admin` | 有子节点或被信息数据引用 → 409（建议改停用） |
| `PUT /api/option-sets/{id}/options/sort` | `option_admin.admin` | `{ids:[...]}` 事务内按下标重排 |

> 前端现状：填报列表/详情页已迁移到类型级端点（`frontend/src/composables/useEntryDisplay.js:23-57`
> 一次性拉 `GET /api/registry-types/{id}/options` 并按 `sets` 段读取 kind/leaf_only/options）；
> 字段管理页的类型级选项渲染同样走该端点（`FieldManagement.vue:133-143`）。
> 仍直接调用管理端点的只剩字段管理页的**管理动作**：关联选项集下拉（`GET /api/option-sets`，
> `FieldManagement.vue:145-153`）与字段编辑抽屉的选项集详情（`/api/option-sets/{id}[/options]`，
> `FieldManagement.vue:443-455`）——两者均已做 403 降级（空列表 + 提示），
> 故**只有 `field_admin.admin` 而无 `option_admin.admin` 的角色**在字段管理页拉不到选项集下拉/树形控件
> （种子下 admin/normal 两个内置角色不受影响）。

## 5. 校验规则

- label/value 非空、≤ 100 字符；value 禁止半角/全角逗号
- value 同集合唯一（409：`选项值 x 在该选项集中已存在`）
- tree 新增：parent 存在且属于该集合；`parent 深度 + 1 ≤ 3`
- 提交校验只认 `enabled = 1` 的选项；**编辑记录时与存量值相同的值原样放行**
  （grandfathered，停用选项不追溯历史事实），变更的值必须 ∈ 启用选项
- value 编辑锁死（UpdateOption 只接收 label/sort_order/enabled）

## 6. 删除引用检测（应用层精确匹配）

```sql
SELECT ev.value FROM entry_values ev
JOIN fields f ON f.id = ev.field_id WHERE f.option_set_id = ?
```
取回后 Go 层按逗号拆 token 精确匹配（单选天然单 token），命中即 409。不引入模糊匹配误判。

## 7. 前端 OptionManagement.vue

- 主表：标识/名称/结构标签（平铺·树形）/选项数/引用状态/描述/操作（选项·编辑·删除）
- 集合抽屉：code（编辑禁用）、名称、结构单选（编辑禁用）、描述
- 选项抽屉（680px）：顶部内联添加表单（tree 时带父选项下拉，下拉按层级缩进且过滤会超层的节点；名称/值/颜色）；选项列表树形缩进渲染（`corner-down-right` 图标），行内：色点（有颜色时）+ 名称 ↑↓（list 全列表、tree 同级）/ 启用开关 / 编辑（对话框，value 展示禁用并提示不可变，含颜色取色器）/ 删除（popconfirm 提示改用停用）

## 7.1 选项颜色元数据（迁移 0013，2026-11-29）

- `options.color`（#RRGGBB，可空）：状态类选项的色标方案——比独立 color 字段类型更正确
  （分类是固定集合，颜色属于选项而非填报值）。
- 服务端校验：空或 `#RRGGBB`（创建/更新/启用切换均携带，避免部分更新抹色）。
- 前端：添加/编辑表单 t-color-picker；填报列表 select/multiselect 值渲染色点+label
  （色值二次校验后才可入 style，防样式注入）。

## 8. 已验证

- 迁移 0003 sqlite3 验证：kind 默认 list、tree 插入、重复 value UNIQUE 拒绝、foreign_key_check 干净
- 服务端冒烟与浏览器实测通过（详见实现记录）
