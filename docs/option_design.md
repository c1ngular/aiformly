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

## 4. API（权限：option:read/create/update/delete，bootstrap 已种子）

| 端点 | 说明 |
|---|---|
| `GET /api/option-sets` | 列表 + option_count + in_use + leaf_only（被字段引用，删除预判） |
| `GET /api/option-sets/{id}` | 单个集合元信息（登录可读，非 admin；填报页渲染树形控件需要 kind/leaf_only） |
| `POST /api/option-sets` | `{code,name,description,kind=list\|tree,leaf_only?}`，code 唯一（正则 `^[a-z][a-z0-9_]*$` 前端校验） |
| `PUT /api/option-sets/{id}` | name/description/leaf_only；code/kind 不可变 |
| `DELETE /api/option-sets/{id}` | 被字段引用 → 409 |
| `GET /api/option-sets/{id}/options` | 含停用项，按 sort_order |
| `POST /api/option-sets/{id}/options` | 批量 `{items:[{label,value,parent_id?}]}`，追加到末尾 |
| `PUT /api/options/{id}` | 仅 label/sort_order/enabled；value/parent 不可变 |
| `DELETE /api/options/{id}` | 有子节点或被信息数据引用 → 409（建议改停用） |
| `PUT /api/option-sets/{id}/options/sort` | `{ids:[...]}` 事务内按下标重排 |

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
