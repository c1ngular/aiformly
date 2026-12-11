<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon, SearchIcon } from 'tdesign-icons-vue-next'
import api, { getPasswordMinLength } from '../api/client'
import { usePermissions } from '../composables/usePermissions'
import { useRoles } from '../composables/useRoles'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'
import { roleLabel, roleTheme } from '../utils/roles'
import { readStoredUser } from '../utils/user'
import { PHONE_RE } from '../utils/validators'

const route = useRoute()

// ========== 列表 ==========
const users = ref([])
const loading = ref(false)
const keyword = ref('')

const filtered = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return users.value
  return users.value.filter(
    (u) =>
      u.username.toLowerCase().includes(q) ||
      (u.display_name || '').toLowerCase().includes(q),
  )
})

async function loadUsers() {
  loading.value = true
  try {
    const data = await api.get('/api/users')
    users.value = data.items || []
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    loading.value = false
  }
}

onMounted(loadUsers)

// 当前登录用户（不能删除自己）
const me = readStoredUser()
const myId = me.id

// 写操作（新增/编辑/重置密码/停用/删除）后端按 users.admin 校验，列表本身只需 users.view：
// 只有查看权的用户保留列表，写入口灰化并说明原因（后端 403 兜底）
const { can } = usePermissions()
const canManage = computed(() => can('users', 'admin'))

// 角色下拉来自 GET /api/roles（服务端要求 users.admin 或 perm_admin.admin 之一）：
// 角色可由部署自建，不再是写死的三选一。列表本身已按读侧收口下发（可见 =
// 自己 ∪ 可授予者），下拉再按 grantable 过滤——自己所属/同级/越宽的角色
// 不可分配（与服务端 CanGrantRole 门禁同源，403 兜底）。
const { roles, loadRoles } = useRoles()
const roleOptions = computed(() =>
  roles.value.filter((r) => r.grantable).map((r) => ({ value: r.key, label: r.name })),
)
const roleTip = computed(() =>
  roleOptions.value.length ? '' : '无法获取角色列表（需要用户管理或权限管理权限）',
)

onMounted(async () => {
  if (!canManage.value) return
  try {
    await loadRoles()
  } catch (err) {
    MessagePlugin.warning(err.message)
  }
})

const writeBlocked = computed(() => !canManage.value || licenseReadonly.value)
const writeTip = computed(() => {
  if (licenseReadonly.value) return LICENSE_READONLY_TIP
  return canManage.value ? '' : '没有用户管理（新增/编辑/删除）权限'
})

// 写操作前置拦截：授权只读态或缺少 users.admin 时直接返回 true，调用方应立即 return
function blockWrite() {
  if (blockIfReadonly()) return true
  if (!canManage.value) {
    MessagePlugin.warning('没有用户管理（新增/编辑/删除）权限')
    return true
  }
  return false
}

// ========== 新增用户 ==========
const createVisible = ref(false)
const creating = ref(false)
const createForm = reactive({
  username: '',
  password: '',
  confirm_password: '',
  display_name: '',
  email: '',
  phone: '',
  role: 'normal',
})

// 校验正则：email/phone 允许为空，填了必须合法（手机号与服务端同口径）
const EMAIL_RE = /^[\w.+-]+@[\w-]+(\.[\w-]+)+$/
// 用户名：字母/数字/_-.（不含汉字，与服务端 validUsername 一致）
const USERNAME_RE = /^[A-Za-z0-9._-]+$/

const createFormRef = ref(null)
const createRules = {
  username: [
    { required: true, message: '请输入用户名', trigger: 'blur' },
    { pattern: USERNAME_RE, message: '仅支持字母/数字/_-.（不含汉字）', trigger: 'blur' },
  ],
  password: [
    { required: true, message: '请输入密码', trigger: 'blur' },
    {
      // validator 返回 {result, message}：文案校验时求值（password_min_length
      // 由 /api/app-config 下发）；TDesign 不支持函数型 message，会原样渲染
      validator: (v) => ({
        result: !v || v.length >= getPasswordMinLength(),
        message: `密码长度至少 ${getPasswordMinLength()} 位`,
      }),
      trigger: 'blur',
    },
  ],
  confirm_password: [
    { required: true, message: '请再次输入密码', trigger: 'blur' },
    {
      validator: (v) => v === createForm.password,
      message: '两次输入的密码不一致',
      trigger: 'blur',
    },
  ],
  display_name: [{ required: true, message: '请输入姓名', trigger: 'blur' }],
  phone: [
    { required: true, message: '请输入手机号', trigger: 'blur' },
    { pattern: PHONE_RE, message: '手机号格式不正确（1 开头的 11 位数字）', trigger: 'blur' },
  ],
  email: [
    { validator: (v) => !v || EMAIL_RE.test(v), message: '邮箱格式不正确', trigger: 'blur' },
  ],
}

// 新建默认角色：优先普通用户（内置角色始终存在），否则取列表首项
function defaultRole() {
  const opts = roleOptions.value
  return opts.some((o) => o.value === 'normal') ? 'normal' : opts[0]?.value || 'normal'
}

function openCreate() {
  createForm.username = ''
  createForm.password = ''
  createForm.confirm_password = ''
  createForm.display_name = ''
  createForm.email = ''
  createForm.phone = ''
  createForm.role = defaultRole()
  createVisible.value = true
}

async function submitCreate() {
  if (blockWrite()) return
  // 提交前统一走表单校验
  if ((await createFormRef.value.validate()) !== true) return
  creating.value = true
  try {
    await api.post('/api/users', {
      ...createForm,
      confirm_password: undefined,
    })
    createVisible.value = false
    MessagePlugin.success('创建成功')
    loadUsers()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    creating.value = false
  }
}

// ========== 编辑用户（资料/角色/状态） ==========
const editVisible = ref(false)
const editing = ref(false)
const editForm = reactive({
  id: null,
  username: '',
  display_name: '',
  email: '',
  phone: '',
  role: 'normal',
  status: 'active',
  is_builtin: false,
})

const editFormRef = ref(null)
const editRules = {
  display_name: [{ required: true, message: '请输入姓名', trigger: 'blur' }],
  phone: [
    { required: true, message: '请输入手机号', trigger: 'blur' },
    { pattern: PHONE_RE, message: '手机号格式不正确（1 开头的 11 位数字）', trigger: 'blur' },
  ],
  email: [
    { validator: (v) => !v || EMAIL_RE.test(v), message: '邮箱格式不正确', trigger: 'blur' },
  ],
}

function openEdit(row) {
  editForm.id = row.id
  editForm.username = row.username
  editForm.display_name = row.display_name
  editForm.email = row.email
  editForm.phone = row.phone
  editForm.role = row.role
  editForm.status = row.status
  editForm.is_builtin = row.is_builtin
  editVisible.value = true
}

async function submitEdit() {
  if (blockWrite()) return
  // 提交前统一走表单校验
  if ((await editFormRef.value.validate()) !== true) return
  editing.value = true
  try {
    await api.put(`/api/users/${editForm.id}`, {
      display_name: editForm.display_name,
      email: editForm.email,
      phone: editForm.phone,
      role: editForm.role,
      status: editForm.status,
    })
    MessagePlugin.success('保存成功')
    editVisible.value = false
    loadUsers()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    editing.value = false
  }
}

// ========== 重置密码 ==========
const resetVisible = ref(false)
const resetForm = reactive({ id: null, username: '', new_password: '', confirm_password: '' })
const resetting = ref(false)
const resetFormRef = ref(null)
const resetRules = {
  new_password: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    {
      // 同上：{result, message} 形式，文案校验时求值
      validator: (v) => ({
        result: !v || v.length >= getPasswordMinLength(),
        message: `密码长度至少 ${getPasswordMinLength()} 位`,
      }),
      trigger: 'blur',
    },
  ],
  confirm_password: [
    {
      validator: (v) => v === resetForm.new_password,
      message: '两次输入的密码不一致',
      trigger: 'blur',
    },
  ],
}

function openReset(row) {
  resetForm.id = row.id
  resetForm.username = row.username
  resetForm.new_password = ''
  resetForm.confirm_password = ''
  resetVisible.value = true
}

// 密码变更后清除确认框的过期报错（两次输入是否一致已失效），下次 blur/提交时重校验
watch(
  () => createForm.password,
  () => {
    if (createForm.confirm_password) createFormRef.value?.clearValidate('confirm_password')
  },
)
watch(
  () => resetForm.new_password,
  () => {
    if (resetForm.confirm_password) resetFormRef.value?.clearValidate('confirm_password')
  },
)

async function submitReset() {
  if (blockWrite()) return
  // 提交前统一走表单校验
  if ((await resetFormRef.value.validate()) !== true) return
  resetting.value = true
  try {
    await api.put(`/api/users/${resetForm.id}/password`, {
      new_password: resetForm.new_password,
    })
    MessagePlugin.success(`已重置 ${resetForm.username} 的密码`)
    resetVisible.value = false
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    resetting.value = false
  }
}

// ========== 启用/停用 ==========
async function toggleStatus(row) {
  if (blockWrite()) return
  const target = row.status === 'active' ? 'disabled' : 'active'
  try {
    await api.put(`/api/users/${row.id}`, {
      display_name: row.display_name,
      email: row.email,
      phone: row.phone,
      role: row.role,
      status: target,
    })
    MessagePlugin.success(target === 'disabled' ? '已停用' : '已启用')
    loadUsers()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 删除 ==========
async function deleteRow(row) {
  if (blockWrite()) return
  try {
    await api.del(`/api/users/${row.id}`)
    MessagePlugin.success('删除成功')
    loadUsers()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 展示辅助 ==========
const columns = [
  { colKey: 'username', title: '用户名', width: 180 },
  { colKey: 'display_name', title: '姓名', width: 140 },
  { colKey: 'email', title: '邮箱', minWidth: 180 },
  { colKey: 'phone', title: '手机号', width: 130 },
  { colKey: 'role', title: '角色', width: 100 },
  { colKey: 'status', title: '状态', width: 90 },
  { colKey: 'last_login_at', title: '最后登录', width: 170 },
  { colKey: 'op', title: '操作', width: 240 },
]

const statusText = (s) => (s === 'active' ? '启用' : '停用')
const statusTheme = (s) => (s === 'active' ? 'success' : 'danger')
</script>

<template>
  <t-card :title="route.meta.title">
    <template #actions>
      <t-space>
        <t-input
          v-model="keyword"
          placeholder="搜索用户名/姓名"
          clearable
          style="width: 220px"
        >
          <template #suffixIcon>
            <SearchIcon />
          </template>
        </t-input>
        <t-tooltip :content="writeTip" :disabled="!writeBlocked">
          <t-button theme="primary" :disabled="writeBlocked" @click="openCreate">
            <template #icon>
              <AddIcon />
            </template>
            新增用户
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
      <!-- 用户名列：用户名文本 + 内置标识 -->
      <template #username="{ row }">
        <t-space size="small" align="center">
          <span>{{ row.username }}</span>
          <t-tag v-if="row.is_builtin" size="small" theme="primary" variant="outline">
            内置
          </t-tag>
        </t-space>
      </template>
      <!-- 角色列：仅展示角色 -->
      <template #role="{ row }">
        <t-tag :theme="roleTheme(row.role)" variant="light">
          {{ roleLabel(row.role) }}
        </t-tag>
      </template>
      <template #status="{ row }">
        <t-tag :theme="statusTheme(row.status)" variant="light">
          {{ statusText(row.status) }}
        </t-tag>
      </template>
      <template #last_login_at="{ row }">
        {{ row.last_login_at || '从未登录' }}
      </template>
      <template #op="{ row }">
        <t-space size="small">
          <t-tooltip :content="writeTip" :disabled="!writeBlocked">
            <t-link theme="primary" :disabled="writeBlocked" @click="openEdit(row)">编辑</t-link>
          </t-tooltip>
          <t-tooltip :content="writeTip" :disabled="!writeBlocked">
            <t-link theme="warning" :disabled="writeBlocked" @click="openReset(row)">重置密码</t-link>
          </t-tooltip>
          <!-- 停用/启用走 popconfirm 二次确认；无写权限/只读态退化为灰化链接 -->
          <t-popconfirm
            v-if="!row.is_builtin && !writeBlocked"
            theme="danger"
            :content="row.status === 'active'
              ? `确定停用「${row.username}」吗？停用后该用户将无法登录。`
              : `确定启用「${row.username}」吗？`"
            @confirm="toggleStatus(row)"
          >
            <t-link :theme="row.status === 'active' ? 'danger' : 'success'">
              {{ row.status === 'active' ? '停用' : '启用' }}
            </t-link>
          </t-popconfirm>
          <t-tooltip v-else-if="!row.is_builtin" :content="writeTip">
            <t-link :theme="row.status === 'active' ? 'danger' : 'success'" disabled>
              {{ row.status === 'active' ? '停用' : '启用' }}
            </t-link>
          </t-tooltip>
          <!-- 删除走 popconfirm 二次确认 -->
          <t-popconfirm
            v-if="!row.is_builtin && row.id !== myId && !writeBlocked"
            theme="danger"
            :content="`确定删除「${row.username}」吗？`"
            :confirm-btn="{ content: '删除', theme: 'danger' }"
            @confirm="deleteRow(row)"
          >
            <t-link theme="danger">删除</t-link>
          </t-popconfirm>
          <t-tooltip v-else-if="!row.is_builtin && row.id !== myId" :content="writeTip">
            <t-link theme="danger" disabled>删除</t-link>
          </t-tooltip>
        </t-space>
      </template>
    </t-table>

    <!-- 新增用户 -->
    <t-dialog
      v-model:visible="createVisible"
      header="新增用户"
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
        <t-form-item label="用户名" name="username" required-mark>
          <t-input v-model="createForm.username" placeholder="字母/数字/_-." />
        </t-form-item>
        <t-form-item label="密码" name="password" required-mark>
          <t-input
            v-model="createForm.password"
            type="password"
            :placeholder="`至少 ${getPasswordMinLength()} 位`"
          />
        </t-form-item>
        <t-form-item label="确认密码" name="confirm_password" required-mark>
          <t-input
            v-model="createForm.confirm_password"
            type="password"
            placeholder="再次输入密码"
          />
        </t-form-item>
        <t-form-item label="角色" name="role" required-mark>
          <t-tooltip :content="roleTip" :disabled="!roleTip">
            <t-select v-model="createForm.role" :disabled="!roleOptions.length">
              <t-option v-for="o in roleOptions" :key="o.value" :value="o.value" :label="o.label" />
            </t-select>
          </t-tooltip>
        </t-form-item>
        <t-form-item label="姓名" name="display_name" required-mark>
          <t-input v-model="createForm.display_name" placeholder="如 张三" />
        </t-form-item>
        <t-form-item label="邮箱" name="email">
          <t-input v-model="createForm.email" placeholder="选填" />
        </t-form-item>
        <t-form-item label="手机号" name="phone" required-mark>
          <t-input v-model="createForm.phone" placeholder="1 开头的 11 位数字" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 编辑用户 -->
    <t-dialog
      v-model:visible="editVisible"
      :header="`编辑用户：${editForm.username}`"
      mode="modal"
      width="520px"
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
        <t-form-item label="角色" name="role" required-mark>
          <!-- 内置管理员不可降级（服务端 403）；其余账号能否改成某角色由服务端按授权规则判定 -->
          <t-tooltip :content="roleTip" :disabled="!roleTip">
            <t-select
              v-model="editForm.role"
              :disabled="editForm.is_builtin || !roleOptions.length"
            >
              <t-option v-for="o in roleOptions" :key="o.value" :value="o.value" :label="o.label" />
            </t-select>
          </t-tooltip>
        </t-form-item>
        <t-form-item label="状态" name="status" required-mark>
          <t-select v-model="editForm.status" :disabled="editForm.is_builtin">
            <t-option value="active" label="启用" />
            <t-option value="disabled" label="停用" />
          </t-select>
        </t-form-item>
        <t-form-item label="姓名" name="display_name" required-mark>
          <t-input v-model="editForm.display_name" placeholder="如 张三" />
        </t-form-item>
        <t-form-item label="邮箱" name="email">
          <t-input v-model="editForm.email" placeholder="选填" />
        </t-form-item>
        <t-form-item label="手机号" name="phone" required-mark>
          <t-input v-model="editForm.phone" placeholder="1 开头的 11 位数字" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 重置密码 -->
    <t-dialog
      v-model:visible="resetVisible"
      :header="`重置密码：${resetForm.username}`"
      mode="modal"
      width="420px"
      :confirm-btn="{ content: '保存', theme: 'primary', loading: resetting }"
      @confirm="submitReset"
    >
      <t-form
        ref="resetFormRef"
        :data="resetForm"
        :rules="resetRules"
        label-width="90px"
        @submit.prevent
      >
        <t-form-item label="新密码" name="new_password" required-mark>
          <t-input
            v-model="resetForm.new_password"
            type="password"
            :placeholder="`至少 ${getPasswordMinLength()} 位，重置后该用户将被强制下线`"
          />
        </t-form-item>
        <t-form-item label="确认密码" name="confirm_password" required-mark>
          <t-input
            v-model="resetForm.confirm_password"
            type="password"
            placeholder="再次输入新密码"
          />
        </t-form-item>
      </t-form>
    </t-dialog>
  </t-card>
</template>
