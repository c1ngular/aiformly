<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import { MessagePlugin, DialogPlugin } from 'tdesign-vue-next'
import { AddIcon, SearchIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'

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
const myId = (() => {
  try {
    return JSON.parse(localStorage.getItem('dutymgr_user') || 'null')?.id
  } catch {
    return null
  }
})()

// ========== 新增用户 ==========
const createVisible = ref(false)
const creating = ref(false)
const createForm = reactive({
  username: '',
  password: '',
  display_name: '',
  email: '',
  phone: '',
  role: 'normal',
})
// 创建成功后一次性展示的初始密码
const initialPassword = ref('')
const initialUsername = ref('')

function openCreate() {
  createForm.username = ''
  createForm.password = ''
  createForm.display_name = ''
  createForm.email = ''
  createForm.phone = ''
  createForm.role = 'normal'
  initialPassword.value = ''
  createVisible.value = true
}

async function submitCreate() {
  if (!createForm.username.trim()) {
    MessagePlugin.warning('请输入用户名')
    return
  }
  if (createForm.password && createForm.password.length < 6) {
    MessagePlugin.warning('密码长度至少 6 位（留空则自动生成随机密码）')
    return
  }
  creating.value = true
  try {
    const res = await api.post('/api/users', { ...createForm })
    initialUsername.value = createForm.username
    initialPassword.value = res.initial_password || createForm.password
    createVisible.value = false
    if (initialPassword.value) {
      DialogPlugin.alert({
        header: '创建成功',
        body: `用户 ${initialUsername.value} 的初始密码为：${initialPassword.value}。请立即告知用户并提醒其登录后修改密码，此密码仅展示一次。`,
        confirmBtn: '知道了',
      })
    } else {
      MessagePlugin.success('创建成功')
    }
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
const resetForm = reactive({ id: null, username: '', new_password: '' })
const resetting = ref(false)

function openReset(row) {
  resetForm.id = row.id
  resetForm.username = row.username
  resetForm.new_password = ''
  resetVisible.value = true
}

async function submitReset() {
  if (resetForm.new_password.length < 6) {
    MessagePlugin.warning('密码长度至少 6 位')
    return
  }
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
function confirmDelete(row) {
  const dialog = DialogPlugin.confirm({
    header: '删除确认',
    body: `确定删除用户「${row.username}」吗？删除后无法恢复。`,
    confirmBtn: { content: '删除', theme: 'danger' },
    cancelBtn: '取消',
    onConfirm: async () => {
      try {
        await api.del(`/api/users/${row.id}`)
        MessagePlugin.success('删除成功')
        loadUsers()
      } catch (err) {
        MessagePlugin.error(err.message)
      } finally {
        dialog.destroy()
      }
    },
  })
}

// ========== 展示辅助 ==========
const columns = [
  { colKey: 'username', title: '用户名', width: 160 },
  { colKey: 'display_name', title: '姓名', width: 140 },
  { colKey: 'email', title: '邮箱', minWidth: 180 },
  { colKey: 'phone', title: '手机号', width: 130 },
  { colKey: 'role', title: '角色', width: 100 },
  { colKey: 'status', title: '状态', width: 90 },
  { colKey: 'last_login_at', title: '最后登录', width: 170 },
  { colKey: 'op', title: '操作', width: 240 },
]

const roleText = (r) => (r === 'admin' ? '管理员' : '普通用户')
const roleTheme = (r) => (r === 'admin' ? 'warning' : 'default')
const statusText = (s) => (s === 'active' ? '启用' : '停用')
const statusTheme = (s) => (s === 'active' ? 'success' : 'danger')
</script>

<template>
  <t-card :title="route.meta.title" hover-shadow>
    <template #actions>
      <t-space>
        <t-input
          v-model="keyword"
          placeholder="搜索用户名/姓名"
          clearable
          style="width: 200px"
        >
          <template #suffixIcon>
            <SearchIcon />
          </template>
        </t-input>
        <t-button theme="primary" @click="openCreate">
          <template #icon>
            <AddIcon />
          </template>
          新增用户
        </t-button>
      </t-space>
    </template>

    <t-table
      row-key="id"
      :columns="columns"
      :data="filtered"
      :loading="loading"
      hover-shadow
    >
      <template #role="{ row }">
        <t-tag :theme="roleTheme(row.role)" variant="light">
          {{ roleText(row.role) }}
        </t-tag>
        <t-tag v-if="row.is_builtin" theme="primary" variant="outline">
          内置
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
          <t-link theme="primary" @click="openEdit(row)">编辑</t-link>
          <t-link theme="warning" @click="openReset(row)">重置密码</t-link>
          <t-link
            v-if="!row.is_builtin"
            :theme="row.status === 'active' ? 'danger' : 'success'"
            @click="toggleStatus(row)"
          >
            {{ row.status === 'active' ? '停用' : '启用' }}
          </t-link>
          <t-link
            v-if="!row.is_builtin && row.id !== myId"
            theme="danger"
            @click="confirmDelete(row)"
          >
            删除
          </t-link>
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
      <t-form label-width="90px" @submit.prevent>
        <t-form-item label="用户名" required-mark>
          <t-input v-model="createForm.username" placeholder="中文/字母/数字/_-." />
        </t-form-item>
        <t-form-item label="密码">
          <t-input
            v-model="createForm.password"
            type="password"
            placeholder="留空自动生成随机密码"
          />
        </t-form-item>
        <t-form-item label="角色">
          <t-select v-model="createForm.role">
            <t-option value="normal" label="普通用户" />
            <t-option value="admin" label="管理员" />
          </t-select>
        </t-form-item>
        <t-form-item label="姓名">
          <t-input v-model="createForm.display_name" />
        </t-form-item>
        <t-form-item label="邮箱">
          <t-input v-model="createForm.email" />
        </t-form-item>
        <t-form-item label="手机号">
          <t-input v-model="createForm.phone" />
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
      <t-form label-width="90px" @submit.prevent>
        <t-form-item label="角色">
          <t-select v-model="editForm.role" :disabled="editForm.is_builtin">
            <t-option value="normal" label="普通用户" />
            <t-option value="admin" label="管理员" />
          </t-select>
        </t-form-item>
        <t-form-item label="状态">
          <t-select v-model="editForm.status" :disabled="editForm.is_builtin">
            <t-option value="active" label="启用" />
            <t-option value="disabled" label="停用" />
          </t-select>
        </t-form-item>
        <t-form-item label="姓名">
          <t-input v-model="editForm.display_name" />
        </t-form-item>
        <t-form-item label="邮箱">
          <t-input v-model="editForm.email" />
        </t-form-item>
        <t-form-item label="手机号">
          <t-input v-model="editForm.phone" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 重置密码 -->
    <t-dialog
      v-model:visible="resetVisible"
      :header="`重置密码：${resetForm.username}`"
      mode="modal"
      width="420px"
      :confirm-btn="{ content: '重置', theme: 'warning', loading: resetting }"
      @confirm="submitReset"
    >
      <t-form label-width="90px" @submit.prevent>
        <t-form-item label="新密码" required-mark>
          <t-input
            v-model="resetForm.new_password"
            type="password"
            placeholder="至少 6 位，重置后该用户将被强制下线"
          />
        </t-form-item>
      </t-form>
    </t-dialog>
  </t-card>
</template>
