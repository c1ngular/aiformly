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
  editVisible.value = true
}

async function submitEdit() {
  if ((await editFormRef.value.validate()) !== true) return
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
      width="680px"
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
