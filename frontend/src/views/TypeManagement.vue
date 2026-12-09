<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon, SearchIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'
import { useRoles } from '../composables/useRoles'
import { BUILTIN_ROLE_LABELS } from '../utils/roles'
import { lifecycleError, lifecycleLabel, lifecycleTheme } from '../utils/typeLifecycle'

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

// 启用/停用 = 右侧菜单显示开关（归档类型必须先取消归档才能重新启用）
async function toggleEnabled(row) {
  if (blockIfReadonly()) return
  if (row.archived) {
    MessagePlugin.warning('已归档的信息类型为只读，请先在「编辑」中取消归档')
    return
  }
  try {
    await api.put(`/api/registry-types/${row.id}`, {
      name: row.name,
      description: row.description,
      sort_order: row.sort_order,
      enabled: !row.enabled,
      archived: !!row.archived,
    })
    MessagePlugin.success(row.enabled ? `「${row.name}」已停用（菜单隐藏，历史记录仍可查看与编辑）` : `「${row.name}」已启用`)
    loadTypes()
    notifyTypesChanged()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 角色（类型级权限覆盖与流转白名单的取值域） ==========
// GET /api/roles 需 users.admin 或 perm_admin.admin；仅有 type_admin 的角色会 403，
// 此时回退内置两角色（自建角色不可见，保存时其既有覆盖值原样保留）。
const { roles, loadRoles } = useRoles()
const roleLoadFailed = ref(false)
onMounted(async () => {
  try {
    await loadRoles()
  } catch {
    roleLoadFailed.value = true
  }
})
// systemadmin 为代码地板：类型级覆盖对它无效，流转白名单也不允许列入（后端 400）
const knownRoles = computed(() => {
  const list = roles.value.filter((r) => r.key !== 'systemadmin')
  if (list.length) return list
  return ['admin', 'normal'].map((key) => ({ key, name: BUILTIN_ROLE_LABELS[key], builtin: true }))
})

// ========== 新增类型 ==========
const createVisible = ref(false)
const creating = ref(false)
const createFormRef = ref(null)
const createForm = reactive({
  code: '',
  name: '',
  description: '',
  sort_order: 0,
  enabled: true,
  archived: false,
})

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
  createForm.archived = false
  createVisible.value = true
}

async function submitCreate() {
  if (blockIfReadonly()) return
  if ((await createFormRef.value.validate()) !== true) return
  const lifeError = lifecycleError(createForm)
  if (lifeError) {
    MessagePlugin.error(lifeError)
    return
  }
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
const editForm = reactive({
  id: null,
  code: '',
  name: '',
  description: '',
  sort_order: 0,
  enabled: true,
  archived: false,
})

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
// 存量的类型级覆盖（提交时以此为底，未知角色的覆盖原样保留，避免静默丢配置）
const savedPermissions = ref({})
const editPermissions = reactive({})
// 权限表列：已知角色 + 存量里引用了已删除角色的键（后者可在此清掉，否则保存会被后端 400）
const permRoles = computed(() => {
  const known = knownRoles.value.map((r) => ({ role: r.key, label: r.name, missing: false }))
  const knownKeys = new Set(known.map((r) => r.role))
  const missing = Object.keys(savedPermissions.value)
    .filter((k) => !knownKeys.has(k) && k !== 'systemadmin')
    .map((k) => ({ role: k, label: `${k}（角色已删除）`, missing: true }))
  return [...known, ...missing]
})
// permRoles 晚于编辑对话框首次渲染时（/api/roles 异步返回或 403 回退前），
// 模板里 editPermissions[r.role][a.action] 的 v-model 求值会因格子缺失抛
// TypeError（TDialog 非 destroyOnClose 时关闭态也渲染内容）。这里保证
// 「已知角色 × 动作」格子始终就绪；openEdit 打开时仍全量重建。
watch(
  permRoles,
  (roles) => {
    for (const r of roles) {
      if (!editPermissions[r.role]) {
        editPermissions[r.role] = {}
        for (const a of TYPE_PERM_ACTIONS) {
          editPermissions[r.role][a.action] = savedPermissions.value[r.role]?.[a.action] || ''
        }
      }
    }
  },
  { immediate: true },
)

// 流转白名单可选角色：已知角色 + 该流转已引用但角色已删除的键
function transitionRoleChoices(t) {
  const known = knownRoles.value.map((r) => ({ role: r.key, label: r.name, missing: false }))
  const knownKeys = new Set(known.map((r) => r.role))
  const missing = (t.roles || [])
    .filter((k) => !knownKeys.has(k))
    .map((k) => ({ role: k, label: `${k}（角色已删除）`, missing: true }))
  return [...known, ...missing]
}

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
  editForm.archived = !!row.archived
  // config.permissions 直出对象（后端 json.RawMessage），不 JSON.parse
  savedPermissions.value = row.config?.permissions || {}
  for (const k of Object.keys(editPermissions)) delete editPermissions[k]
  for (const r of permRoles.value) {
    editPermissions[r.role] = {}
    for (const a of TYPE_PERM_ACTIONS) {
      editPermissions[r.role][a.action] = savedPermissions.value[r.role]?.[a.action] || ''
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
  if (blockIfReadonly()) return
  if ((await editFormRef.value.validate()) !== true) return
  const lifeError = lifecycleError(editForm)
  if (lifeError) {
    MessagePlugin.error(lifeError)
    return
  }
  const wfError = wfValid()
  if (wfError) {
    MessagePlugin.error(wfError)
    return
  }
  editing.value = true
  try {
    // 以存量覆盖为底叠加本次编辑（空 = 继承模块级矩阵默认，即删除该覆盖项）
    const permissions = JSON.parse(JSON.stringify(savedPermissions.value || {}))
    for (const r of permRoles.value) {
      const row = editPermissions[r.role] || {}
      for (const a of TYPE_PERM_ACTIONS) {
        const v = row[a.action]
        if (v) {
          if (!permissions[r.role]) permissions[r.role] = {}
          permissions[r.role][a.action] = v
        } else if (permissions[r.role]) {
          delete permissions[r.role][a.action]
        }
      }
      if (permissions[r.role] && !Object.keys(permissions[r.role]).length) {
        delete permissions[r.role]
      }
    }
    await api.put(`/api/registry-types/${editForm.id}`, {
      name: editForm.name,
      description: editForm.description,
      sort_order: editForm.sort_order,
      enabled: editForm.enabled,
      archived: editForm.archived,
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
  if (blockIfReadonly()) return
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
  { colKey: 'lifecycle', title: '状态', width: 100 },
  { colKey: 'enabled', title: '菜单显示', width: 130 },
  { colKey: 'op', title: '操作', width: 130 },
]

// 启用与归档互斥：勾归档即停用，重新启用即取消归档（提交前 lifecycleError 兜底校验）
watch(
  () => createForm.archived,
  (v) => {
    if (v) createForm.enabled = false
  },
)
watch(
  () => createForm.enabled,
  (v) => {
    if (v) createForm.archived = false
  },
)
watch(
  () => editForm.archived,
  (v) => {
    if (v) editForm.enabled = false
  },
)
watch(
  () => editForm.enabled,
  (v) => {
    if (v) editForm.archived = false
  },
)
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
          :content="LICENSE_READONLY_TIP"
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
      <!-- 生命周期状态：启用中 / 已停用（历史可改）/ 已归档（历史只读） -->
      <template #lifecycle="{ row }">
        <t-tag :theme="lifecycleTheme(row)" variant="light">
          {{ lifecycleLabel(row) }}
        </t-tag>
      </template>
      <!-- 菜单显示开关：启用中的类型出现在右侧菜单；归档类型须先取消归档 -->
      <template #enabled="{ row }">
        <t-tooltip
          :content="row.archived ? '已归档的信息类型为只读，请先在「编辑」中取消归档' : LICENSE_READONLY_TIP"
          :disabled="!row.archived && !licenseReadonly"
        >
          <t-switch
            :value="row.enabled"
            :label="['显示', '隐藏']"
            :disabled="licenseReadonly || row.archived"
            @change="toggleEnabled(row)"
          />
        </t-tooltip>
      </template>
      <template #op="{ row }">
        <t-space size="small">
          <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
            <t-link theme="primary" :disabled="licenseReadonly" @click="openEdit(row)">编辑</t-link>
          </t-tooltip>
          <t-popconfirm
            v-if="!licenseReadonly"
            theme="danger"
            :content="`确定删除「${row.name}」吗？已有信息数据的类型无法删除（可停用）。`"
            :confirm-btn="{ content: '删除', theme: 'danger' }"
            @confirm="deleteRow(row)"
          >
            <t-link theme="danger">删除</t-link>
          </t-popconfirm>
          <t-tooltip v-else :content="LICENSE_READONLY_TIP">
            <t-link theme="danger" disabled>删除</t-link>
          </t-tooltip>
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
      :confirm-btn="{ content: '创建', theme: 'primary', loading: creating, disabled: licenseReadonly }"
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
        <t-form-item label="归档" name="archived" help="归档后历史记录只读（可查询与导出，不可新增/修改/删除）；归档与启用互斥">
          <t-switch v-model="createForm.archived" :label="['已归档', '未归档']" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 编辑类型 -->
    <t-dialog
      v-model:visible="editVisible"
      :header="`编辑类型：${editForm.name}`"
      mode="modal"
      width="760px"
      :confirm-btn="{ content: '保存', theme: 'primary', loading: editing, disabled: licenseReadonly }"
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
        <t-form-item label="归档" name="archived" help="归档后历史记录只读（可查询与导出，不可新增/修改/删除）；归档与启用互斥">
          <t-switch v-model="editForm.archived" :label="['已归档', '未归档']" />
        </t-form-item>

        <!-- 访问权限（类型级覆盖；空 = 继承权限矩阵的模块级默认） -->
        <div class="perm-group">
          <div class="perm-group-title">访问权限（类型级覆盖）</div>
          <p class="perm-group-hint">
            仅对该信息类型生效，优先于「权限管理」中的模块级默认；留空表示继承默认
          </p>
          <t-alert
            v-if="roleLoadFailed"
            theme="warning"
            :close-btn="false"
            message="未能获取角色列表（需要用户管理或权限管理权限），仅显示内置角色；自建角色的既有覆盖值会原样保留。"
            style="margin-bottom: 8px"
          />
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
                    <!-- 可执行角色来自角色表（自建角色同样可流转）；systemadmin 为地板无需列入 -->
                    <t-checkbox-group v-model="t.roles">
                      <t-checkbox
                        v-for="r in transitionRoleChoices(t)"
                        :key="r.role"
                        :value="r.role"
                      >{{ r.label }}</t-checkbox>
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
