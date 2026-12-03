<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon, SearchIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'
import { licenseReadonly } from '../api/license'

// ========== 列表 ==========
const types = ref([])
const loading = ref(false)
const keyword = ref('')

async function loadTypes() {
  loading.value = true
  try {
    types.value = await api.get('/api/registry-types')
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadTypes)

const filtered = computed(() => {
  const k = keyword.value.trim().toLowerCase()
  if (!k) return types.value
  return types.value.filter(
    (t) =>
      t.name.toLowerCase().includes(k) ||
      t.code.toLowerCase().includes(k) ||
      (t.description || '').toLowerCase().includes(k),
  )
})

// 类型增删/启停后广播，侧边栏动态菜单监听刷新
function notifyTypesChanged() {
  window.dispatchEvent(new CustomEvent('aiformly:types-change'))
}

// 启用/停用 = 右侧菜单显示开关
async function toggleEnabled(row) {
  try {
    await api.put(`/api/registry-types/${row.id}`, {
      name: row.name,
      description: row.description,
      sort_order: row.sort_order,
      enabled: !row.enabled,
    })
    MessagePlugin.success(row.enabled ? `「${row.name}」已停用（菜单隐藏）` : `「${row.name}」已启用`)
    loadTypes()
    notifyTypesChanged()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 新增类型 ==========
const createVisible = ref(false)
const creating = ref(false)
const createFormRef = ref(null)
const createForm = reactive({ code: '', name: '', description: '', sort_order: 0, enabled: true })

// 编码：小写字母/数字/_-，服务端 code 唯一
const CODE_RE = /^[a-z][a-z0-9_-]*$/
const createRules = {
  code: [
    { required: true, message: '请输入编码', trigger: 'blur' },
    { pattern: CODE_RE, message: '小写字母开头，仅含小写字母/数字/_-（创建后不可改）', trigger: 'blur' },
  ],
  name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
}

function openCreate() {
  createForm.code = ''
  createForm.name = ''
  createForm.description = ''
  createForm.sort_order = 0
  createForm.enabled = true
  createVisible.value = true
}

async function submitCreate() {
  if ((await createFormRef.value.validate()) !== true) return
  creating.value = true
  try {
    await api.post('/api/registry-types', { ...createForm })
    createVisible.value = false
    MessagePlugin.success('创建成功，可在字段管理中为该类型配置字段')
    loadTypes()
    notifyTypesChanged()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    creating.value = false
  }
}

// ========== 编辑类型 ==========
const editVisible = ref(false)
const editing = ref(false)
const editFormRef = ref(null)
const editForm = reactive({ id: null, code: '', name: '', description: '', sort_order: 0, enabled: true })

// ========== 类型级访问权限（permissions 键；空 = 继承模块级矩阵默认） ==========
// 取值域与后端 permissions.ConfigurableActions 保持一致（仅填报类动作）
const TYPE_PERM_ACTIONS = [
  { action: 'view', label: '可见范围', values: ['deny', 'own', 'all'] },
  { action: 'create', label: '填报', values: ['deny', 'allow'] },
  { action: 'update', label: '编辑', values: ['deny', 'own', 'all'] },
  { action: 'delete', label: '删除', values: ['deny', 'own', 'all'] },
  { action: 'export', label: '导出', values: ['deny', 'allow'] },
]
const permValueLabels = { allow: '允许', deny: '禁止', own: '仅本人', all: '全部' }
const permRoles = [
  { role: 'admin', label: '运营管理员' },
  { role: 'normal', label: '普通用户' },
]
const editPermissions = reactive({ admin: {}, normal: {} })

// ========== 流程配置（workflow 键；null = 未启用） ==========
// 数据结构与后端 internal/workflow.Config 一致；key 为入库稳定标识
const editWorkflow = reactive({ enabled: false, states: [], transitions: [] })

const WF_KEY_RE = /^[a-z][a-z0-9_]{0,31}$/

function wfValid() {
  if (!editWorkflow.enabled) return ''
  if (!editWorkflow.states.length) return '请至少定义一个状态'
  const keys = new Set()
  let initials = 0
  for (const s of editWorkflow.states) {
    if (!WF_KEY_RE.test(s.key || '')) return `状态标识「${s.key || '空'}」不合法（小写字母开头，仅含小写字母/数字/_）`
    if (keys.has(s.key)) return `状态标识重复：${s.key}`
    keys.add(s.key)
    if (!s.label || !s.label.trim()) return `状态 ${s.key} 缺少展示名`
    if (s.initial) initials++
  }
  if (initials !== 1) return '须恰好指定一个初始状态'
  for (const t of editWorkflow.transitions) {
    if (!keys.has(t.from) || !keys.has(t.to)) return '流转的起始/目标状态不存在（请先在上方定义）'
    if (t.from === t.to) return '流转的起始与目标状态不能相同'
    const from = editWorkflow.states.find((s) => s.key === t.from)
    if (from?.terminal) return `终态 ${t.from} 不允许作为流转起始`
    if (!t.roles.length) return `流转 ${t.from} → ${t.to} 须至少勾选一个角色`
  }
  return ''
}

function wfAddState() {
  editWorkflow.states.push({ key: '', label: '', initial: false, terminal: false, locked: false })
}

function wfRemoveState(idx) {
  const key = editWorkflow.states[idx].key
  editWorkflow.states.splice(idx, 1)
  editWorkflow.transitions = editWorkflow.transitions.filter((t) => t.from !== key && t.to !== key)
}

function wfAddTransition() {
  editWorkflow.transitions.push({ from: '', to: '', roles: [] })
}

// 提交体：未启用 → null（后端删除 workflow 键）；启用 → 过滤空行
function wfPayload() {
  if (!editWorkflow.enabled) return null
  const states = editWorkflow.states.filter((s) => s.key && s.label)
  const transitions = editWorkflow.transitions
    .filter((t) => t.from && t.to && t.roles.length)
    .map((t) => ({ from: t.from, to: t.to, roles: [...t.roles] }))
  return { states, transitions }
}

const editRules = {
  name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
}

function openEdit(row) {
  editForm.id = row.id
  editForm.code = row.code
  editForm.name = row.name
  editForm.description = row.description
  editForm.sort_order = row.sort_order
  editForm.enabled = row.enabled
  // config.permissions 直出对象（后端 json.RawMessage），不 JSON.parse
  const saved = row.config?.permissions || {}
  for (const r of permRoles) {
    for (const a of TYPE_PERM_ACTIONS) {
      editPermissions[r.role][a.action] = saved[r.role]?.[a.action] || ''
    }
  }
  // config.workflow 同样对象直取；未配置 = 未启用
  const savedWf = row.config?.workflow
  editWorkflow.enabled = !!savedWf
  editWorkflow.states = savedWf
    ? savedWf.states.map((s) => ({ ...s }))
    : [{ key: 'draft', label: '草稿', initial: true, terminal: false, locked: false }]
  editWorkflow.transitions = savedWf
    ? savedWf.transitions.map((t) => ({ ...t, roles: [...t.roles] }))
    : []
  editVisible.value = true
}

async function submitEdit() {
  if ((await editFormRef.value.validate()) !== true) return
  const wfError = wfValid()
  if (wfError) {
    MessagePlugin.error(wfError)
    return
  }
  editing.value = true
  try {
    // 仅提交显式设置的覆盖项（空 = 继承模块级矩阵默认）
    const permissions = {}
    for (const r of permRoles) {
      for (const a of TYPE_PERM_ACTIONS) {
        const v = editPermissions[r.role][a.action]
        if (v) {
          if (!permissions[r.role]) permissions[r.role] = {}
          permissions[r.role][a.action] = v
        }
      }
    }
    await api.put(`/api/registry-types/${editForm.id}`, {
      name: editForm.name,
      description: editForm.description,
      sort_order: editForm.sort_order,
      enabled: editForm.enabled,
      permissions,
      workflow: wfPayload(),
    })
    editVisible.value = false
    MessagePlugin.success('保存成功')
    loadTypes()
    notifyTypesChanged()
    // 类型级权限影响权限快照（/api/me/permissions 的 types 段）
    window.dispatchEvent(new CustomEvent('aiformly:permissions-change'))
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    editing.value = false
  }
}

// ========== 删除 ==========
async function deleteRow(row) {
  try {
    await api.del(`/api/registry-types/${row.id}`)
    MessagePlugin.success(`已删除「${row.name}」`)
    loadTypes()
    notifyTypesChanged()
  } catch (err) {
    // 有信息数据时服务端 409：引导用停用代替删除
    MessagePlugin.warning(err.message + '；可改用「停用」隐藏该类型的菜单入口')
  }
}

// ========== 展示辅助 ==========
const columns = [
  { colKey: 'name', title: '名称', width: 160 },
  { colKey: 'code', title: '编码', width: 140 },
  { colKey: 'description', title: '描述', minWidth: 200, ellipsis: true },
  { colKey: 'fields_count', title: '字段数', width: 90 },
  { colKey: 'sort_order', title: '排序', width: 80 },
  { colKey: 'enabled', title: '菜单显示', width: 130 },
  { colKey: 'op', title: '操作', width: 130 },
]
</script>

<template>
  <t-card :title="$route.meta.title">
    <template #actions>
      <t-space>
        <t-input
          v-model="keyword"
          placeholder="搜索名称/编码"
          clearable
          style="width: 220px"
        >
          <template #suffixIcon>
            <SearchIcon />
          </template>
        </t-input>
        <t-tooltip
          :content="licenseReadonly ? '授权已过期，系统为只读模式' : ''"
          :disabled="!licenseReadonly"
        >
          <t-button theme="primary" :disabled="licenseReadonly" @click="openCreate">
            <template #icon>
              <AddIcon />
            </template>
            新增类型
          </t-button>
        </t-tooltip>
      </t-space>
    </template>

    <t-table
      row-key="id"
      :columns="columns"
      :data="filtered"
      :loading="loading"
      hover-shadow
    >
      <!-- 菜单显示开关：启用中的类型出现在右侧菜单 -->
      <template #enabled="{ row }">
        <t-switch
          :value="row.enabled"
          :label="['显示', '隐藏']"
          @change="toggleEnabled(row)"
        />
      </template>
      <template #op="{ row }">
        <t-space size="small">
          <t-link theme="primary" @click="openEdit(row)">编辑</t-link>
          <t-popconfirm
            theme="danger"
            :content="`确定删除「${row.name}」吗？已有信息数据的类型无法删除（可停用）。`"
            :confirm-btn="{ content: '删除', theme: 'danger' }"
            @confirm="deleteRow(row)"
          >
            <t-link theme="danger">删除</t-link>
          </t-popconfirm>
        </t-space>
      </template>
      <template #empty>
        <!-- title 而非 description：t-empty 默认 type=empty 会渲染「暂无数据」标题，description 会与之叠加 -->
        <t-empty title="暂无类型，点击右上角「新增类型」创建" />
      </template>
    </t-table>

    <!-- 新增类型 -->
    <t-dialog
      v-model:visible="createVisible"
      header="新增类型"
      mode="modal"
      width="520px"
      :confirm-btn="{ content: '创建', theme: 'primary', loading: creating }"
      @confirm="submitCreate"
    >
      <t-form
        ref="createFormRef"
        :data="createForm"
        :rules="createRules"
        label-width="90px"
        @submit.prevent
      >
        <t-form-item label="名称" name="name" required-mark>
          <t-input v-model="createForm.name" placeholder="如：事件上报 / 周报" />
        </t-form-item>
        <t-form-item label="编码" name="code" required-mark>
          <t-input v-model="createForm.code" placeholder="小写字母开头，创建后不可修改" />
        </t-form-item>
        <t-form-item label="描述" name="description">
          <t-textarea v-model="createForm.description" :autosize="{ minRows: 2 }" placeholder="选填" />
        </t-form-item>
        <t-form-item label="排序" name="sort_order" help="数值越小越靠前">
          <t-input-number v-model="createForm.sort_order" :min="0" theme="column" style="width: 140px" />
        </t-form-item>
        <t-form-item label="菜单显示" name="enabled">
          <t-switch v-model="createForm.enabled" :label="['显示', '隐藏']" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 编辑类型 -->
    <t-dialog
      v-model:visible="editVisible"
      :header="`编辑类型：${editForm.name}`"
      mode="modal"
      width="760px"
      :confirm-btn="{ content: '保存', theme: 'primary', loading: editing }"
      @confirm="submitEdit"
    >
      <t-form
        ref="editFormRef"
        :data="editForm"
        :rules="editRules"
        label-width="90px"
        @submit.prevent
      >
        <t-form-item label="编码">
          <t-input :value="editForm.code" disabled tips="编码创建后不可修改" />
        </t-form-item>
        <t-form-item label="名称" name="name" required-mark>
          <t-input v-model="editForm.name" placeholder="如：事件上报 / 周报" />
        </t-form-item>
        <t-form-item label="描述" name="description">
          <t-textarea v-model="editForm.description" :autosize="{ minRows: 2 }" />
        </t-form-item>
        <t-form-item label="排序" name="sort_order" help="数值越小越靠前">
          <t-input-number v-model="editForm.sort_order" :min="0" theme="column" style="width: 140px" />
        </t-form-item>
        <t-form-item label="菜单显示" name="enabled">
          <t-switch v-model="editForm.enabled" :label="['显示', '隐藏']" />
        </t-form-item>

        <!-- 访问权限（类型级覆盖；空 = 继承权限矩阵的模块级默认） -->
        <div class="perm-group">
          <div class="perm-group-title">访问权限（类型级覆盖）</div>
          <p class="perm-group-hint">
            仅对该信息类型生效，优先于「权限管理」中的模块级默认；留空表示继承默认
          </p>
          <table class="perm-table">
            <thead>
              <tr>
                <th>动作</th>
                <th v-for="r in permRoles" :key="r.role">{{ r.label }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="a in TYPE_PERM_ACTIONS" :key="a.action">
                <td class="perm-action-label">{{ a.label }}</td>
                <td v-for="r in permRoles" :key="r.role">
                  <t-select
                    v-model="editPermissions[r.role][a.action]"
                    size="small"
                    clearable
                    style="width: 120px"
                  >
                    <t-option
                      v-for="v in a.values"
                      :key="v"
                      :value="v"
                      :label="permValueLabels[v] || v"
                    />
                  </t-select>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 流程配置（workflow 键；关闭 = 不启用，行为与升级前一致） -->
        <div class="perm-group">
          <div class="perm-group-title">
            流程配置
            <t-switch v-model="editWorkflow.enabled" size="small" style="margin-left: 8px" :label="['启用', '停用']" />
          </div>
          <p class="perm-group-hint">
            定义状态与流转（如 草稿 → 已提交 → 已通过）；终态不可再流转，锁定状态不可编辑/删除记录
          </p>
          <template v-if="editWorkflow.enabled">
            <table class="perm-table">
              <thead>
                <tr>
                  <th style="width: 130px">标识（入库）</th>
                  <th>展示名</th>
                  <th style="width: 70px">初始</th>
                  <th style="width: 70px">终态</th>
                  <th style="width: 70px">锁定</th>
                  <th style="width: 50px"></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(s, i) in editWorkflow.states" :key="i">
                  <td>
                    <t-input v-model="s.key" size="small" placeholder="如 draft" />
                  </td>
                  <td><t-input v-model="s.label" size="small" placeholder="如 草稿" /></td>
                  <td>
                    <t-radio
                      :checked="s.initial"
                      @change="editWorkflow.states.forEach((x) => (x.initial = false)); s.initial = true"
                    />
                  </td>
                  <td><t-checkbox v-model="s.terminal" /></td>
                  <td><t-checkbox v-model="s.locked" /></td>
                  <td>
                    <t-link theme="danger" size="small" @click="wfRemoveState(i)">移除</t-link>
                  </td>
                </tr>
              </tbody>
            </table>
            <t-button variant="text" theme="primary" size="small" @click="wfAddState">+ 添加状态</t-button>

            <table class="perm-table" style="margin-top: 12px">
              <thead>
                <tr>
                  <th style="width: 150px">从</th>
                  <th style="width: 150px">到</th>
                  <th>可执行角色</th>
                  <th style="width: 50px"></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(t, i) in editWorkflow.transitions" :key="i">
                  <td>
                    <t-select v-model="t.from" size="small" clearable>
                      <t-option v-for="s in editWorkflow.states" :key="s.key" :value="s.key" :label="s.label || s.key" />
                    </t-select>
                  </td>
                  <td>
                    <t-select v-model="t.to" size="small" clearable>
                      <t-option v-for="s in editWorkflow.states" :key="s.key" :value="s.key" :label="s.label || s.key" />
                    </t-select>
                  </td>
                  <td>
                    <t-checkbox-group v-model="t.roles">
                      <t-checkbox value="normal">普通用户</t-checkbox>
                      <t-checkbox value="admin">运营管理员</t-checkbox>
                    </t-checkbox-group>
                  </td>
                  <td>
                    <t-link theme="danger" size="small" @click="editWorkflow.transitions.splice(i, 1)">移除</t-link>
                  </td>
                </tr>
              </tbody>
            </table>
            <t-button variant="text" theme="primary" size="small" @click="wfAddTransition">+ 添加流转</t-button>
          </template>
        </div>
      </t-form>
    </t-dialog>
  </t-card>
</template>

<style scoped>
.perm-group {
  margin-top: 8px;
  padding: 12px 16px;
  border: 1px solid var(--td-component-border);
  border-radius: 6px;
}
.perm-group-title {
  font-weight: 500;
  margin-bottom: 4px;
}
.perm-group-hint {
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  margin-bottom: 10px;
}
.perm-table {
  width: 100%;
  border-collapse: collapse;
}
.perm-table th {
  text-align: left;
  font-size: 12px;
  color: var(--td-text-color-secondary);
  padding: 6px 8px;
}
.perm-table td {
  padding: 4px 8px;
}
.perm-action-label {
  font-size: 13px;
  color: var(--td-text-color-secondary);
}
</style>
