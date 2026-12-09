<script setup>
// 权限矩阵管理页（perm_admin）：模块级「角色 × 模块 × 动作」格子编辑。
//
// 角色行来自 roles 表（GET /api/permissions 的 roles 字段），不再是写死的
// admin/normal 两行；systemadmin 为代码地板，不在矩阵内、页面上不可配置。
// 授权规则只有一条：不能授予自己没有的权限——服务端逐格校验提交值是否被
// 调用者自身生效值覆盖（403 兜底），前端同步禁用更宽的取值；自身角色行不可改。
// 管辖范围：controlled 列表决定可见/可提交的模块（后端 ControlledModules）。
// 类型级填报差异在「类型管理」对应类型的「访问权限」中设置（两层合并
// 优先级：类型覆盖 > 模块矩阵）。
import { computed, onMounted, reactive, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'
import { confirmDiscard } from '../composables/useUnsavedGuard'
import { moduleValue, usePermissions } from '../composables/usePermissions'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'
import { grantableValues } from '../utils/permGrant'
import { roleLabel, setRoles } from '../utils/roles'
import { storedRole } from '../utils/user'

// 当前登录用户（登录时写入 localStorage）
const myRole = storedRole()
// 自身生效值（权限快照）——决定每个格子可选的取值范围
const { state: permState } = usePermissions()

const valueLabels = { allow: '允许', deny: '禁止', own: '仅本人', all: '全部' }

const loading = ref(false)
const saving = ref(false)
const catalog = ref([]) // [{module,label,items:[{action,label,values}]}]
const controlled = ref([]) // 当前登录者可管辖的模块（后端下发）
const roles = ref([]) // [{key,name,builtin,sort_order}]（含 systemadmin）
// matrix[role]["module.action"]；编辑副本与原始快照分离做 dirty 判定
const original = ref({})
const matrix = reactive({})

// 仅显示管辖范围内的模块：不能授权自己没有的权限；systemadmin 全量
const visibleCatalog = computed(() =>
  catalog.value.filter((m) => controlled.value.includes(m.module)),
)

// 矩阵列 = 角色表中拥有矩阵行的角色（systemadmin 为地板，不入矩阵）
const roleCols = computed(() =>
  roles.value
    .filter((r) => Object.prototype.hasOwnProperty.call(matrix, r.key))
    .map((r) => ({
      role: r.key,
      label: r.name || roleLabel(r.key),
      builtin: r.builtin,
      // 不可改自己所属角色行（后端 403：不能修改自己所属角色的权限行）
      editable: r.key !== myRole,
    })),
)

const columns = computed(() => [
  { colKey: 'module', title: '模块 / 动作', width: 220 },
  ...roleCols.value.map((c) => ({ colKey: c.role, title: c.label, width: 240 })),
])

const dirtyRoles = computed(() =>
  roleCols.value
    .filter((c) => c.editable)
    .filter((c) =>
      Object.keys(matrix[c.role] || {}).some(
        (k) => matrix[c.role][k] !== original.value[c.role]?.[k],
      ),
    )
    .map((c) => c.role),
)
const isDirty = computed(() => dirtyRoles.value.length > 0)

// 某格子当前可选取值：按自身生效值过滤（deny 恒可选）。
// 快照未加载时不做过滤（否则只剩 deny 可选），越界提交由后端 403 兜底。
function cellValues(module, action, values) {
  if (!permState.loaded) return values
  return grantableValues(moduleValue(module, action), values)
}

// 格子禁用原因（自身角色行 / 授权只读）
function cellTip(col) {
  if (!col.editable) return '不能修改自己所属角色的权限行'
  return LICENSE_READONLY_TIP
}

async function load() {
  loading.value = true
  try {
    const data = await api.get('/api/permissions')
    catalog.value = data.catalog || []
    controlled.value = data.controlled || []
    roles.value = data.roles || []
    // 同步全局角色表缓存（顶栏/用户管理共用同一份名称）
    setRoles(roles.value)
    Object.keys(matrix).forEach((k) => delete matrix[k])
    for (const [role, cells] of Object.entries(data.matrix || {})) {
      matrix[role] = { ...cells }
    }
    original.value = JSON.parse(JSON.stringify(data.matrix || {}))
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (blockIfReadonly()) return
  saving.value = true
  try {
    for (const role of dirtyRoles.value) {
      // 管辖范围过滤：只提交自己可管辖的模块（未提交模块服务端保留存量行）。
      // 管辖模块内自身取值已是该动作取值域的最大值，故整模块提交不会被 403。
      const cells = { ...matrix[role] }
      for (const k of Object.keys(cells)) {
        if (!controlled.value.includes(k.split('.')[0])) delete cells[k]
      }
      await api.put('/api/permissions', { role, cells })
    }
    MessagePlugin.success('权限矩阵已保存并即时生效')
    // 菜单/按钮按新快照重算（BasicLayout 监听刷新）
    window.dispatchEvent(new CustomEvent('aiformly:permissions-change'))
    await load()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    saving.value = false
  }
}

function resetChanges() {
  for (const [role, cells] of Object.entries(original.value)) {
    Object.assign(matrix[role], cells)
  }
}

// ========== 角色管理（自建角色增删改；内置角色只读） ==========
const ROLE_KEY_RE = /^[a-z][a-z0-9_]{0,31}$/
const roleDialogVisible = ref(false)
const roleSaving = ref(false)
const roleFormRef = ref(null)
const roleForm = reactive({ key: '', name: '', sort_order: 0 })
const roleEditing = ref(null) // null = 新建；否则为被改名的角色 key
const roleRules = {
  key: [
    { required: true, message: '请输入角色标识', trigger: 'blur' },
    {
      pattern: ROLE_KEY_RE,
      message: '小写字母开头，仅含小写字母/数字/下划线，最长 32 位',
      trigger: 'blur',
    },
  ],
  name: [{ required: true, message: '请输入角色名称', trigger: 'blur' }],
}

function openRoleCreate() {
  roleEditing.value = null
  Object.assign(roleForm, { key: '', name: '', sort_order: roles.value.length })
  roleFormRef.value?.clearValidate?.()
  roleDialogVisible.value = true
}

function openRoleRename(row) {
  roleEditing.value = row.key
  Object.assign(roleForm, { key: row.key, name: row.name, sort_order: row.sort_order })
  roleFormRef.value?.clearValidate?.()
  roleDialogVisible.value = true
}

async function submitRole() {
  if (blockIfReadonly()) return
  if ((await roleFormRef.value.validate()) !== true) return
  roleSaving.value = true
  try {
    if (roleEditing.value) {
      await api.put(`/api/roles/${roleEditing.value}`, {
        name: roleForm.name,
        sort_order: roleForm.sort_order,
      })
      MessagePlugin.success('角色已改名')
    } else {
      await api.post('/api/roles', {
        key: roleForm.key,
        name: roleForm.name,
        sort_order: roleForm.sort_order,
      })
      MessagePlugin.success('角色已创建（默认无任何权限，请在下方矩阵逐格授予）')
    }
    roleDialogVisible.value = false
    await load()
  } catch (err) {
    // 409 角色标识已存在 / 403 内置角色不可修改 等服务端文案原样透出
    MessagePlugin.error(err.message)
  } finally {
    roleSaving.value = false
  }
}

async function deleteRole(row) {
  if (blockIfReadonly()) return
  try {
    await api.del(`/api/roles/${row.key}`)
    MessagePlugin.success(`已删除角色「${row.name}」`)
    await load()
  } catch (err) {
    // 409 仍有用户属于该角色：服务端文案已说明需先迁移用户
    MessagePlugin.error(err.message)
  }
}

const roleColumns = [
  { colKey: 'name', title: '角色名称', width: 200 },
  { colKey: 'key', title: '标识', width: 160 },
  { colKey: 'builtin', title: '类型', width: 100 },
  { colKey: 'sort_order', title: '排序', width: 90 },
  { colKey: 'op', title: '操作', width: 140 },
]

// 离开路由前保护未保存的矩阵改动（无改动直接放行）
onBeforeRouteLeave(async () => {
  if (!isDirty.value) return true
  return await confirmDiscard('权限矩阵有未保存的更改，离开将丢失这些修改。确定离开吗？')
})

onMounted(load)
</script>

<template>
  <div class="page-container">
    <t-card title="权限矩阵">
      <template #actions>
        <t-space size="small">
          <t-button variant="outline" :disabled="!isDirty || saving" @click="resetChanges">
            放弃更改
          </t-button>
          <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
            <t-button
              theme="primary"
              :disabled="!isDirty || saving || licenseReadonly"
              :loading="saving"
              @click="save"
            >
              保存{{ isDirty ? `（${dirtyRoles.length} 行）` : '' }}
            </t-button>
          </t-tooltip>
        </t-space>
      </template>

      <t-alert
        class="perm-hint"
        theme="info"
        :close-btn="false"
        message="系统管理员永远拥有全部权限（不可配置）；每个格子可按部署需求调整并即时生效，变更记录审计日志。不能授予自己没有的权限：比自身更宽的取值不可选，自身角色行不可修改。类型级填报差异（按信息类型覆盖）请在「类型管理」对应类型的「访问权限」中设置。"
      />

      <!-- 角色管理：自建角色（审核员等）在此增删改；内置角色不可改名/删除 -->
      <div class="role-section">
        <div class="role-section-head">
          <span class="role-section-title">角色</span>
          <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
            <t-button
              size="small"
              theme="primary"
              variant="outline"
              :disabled="licenseReadonly"
              @click="openRoleCreate"
            >
              <template #icon><AddIcon /></template>
              新增角色
            </t-button>
          </t-tooltip>
        </div>
        <t-table :data="roles" row-key="key" :columns="roleColumns" size="small" bordered>
          <template #name="{ row }">
            <t-space size="small" align="center">
              <span>{{ row.name }}</span>
              <t-tag v-if="row.key === myRole" size="small" theme="primary" variant="outline">
                我的角色
              </t-tag>
            </t-space>
          </template>
          <template #builtin="{ row }">
            <t-tag :theme="row.builtin ? 'warning' : 'default'" variant="light">
              {{ row.builtin ? '内置' : '自建' }}
            </t-tag>
          </template>
          <template #op="{ row }">
            <t-space size="small">
              <t-tooltip
                :content="row.builtin ? '内置角色不可修改' : LICENSE_READONLY_TIP"
                :disabled="!row.builtin && !licenseReadonly"
              >
                <t-link
                  theme="primary"
                  :disabled="row.builtin || licenseReadonly"
                  @click="openRoleRename(row)"
                >改名</t-link>
              </t-tooltip>
              <t-popconfirm
                v-if="!row.builtin && !licenseReadonly"
                theme="danger"
                :content="`确定删除角色「${row.name}」吗？仍有用户属于该角色时会被拒绝。`"
                :confirm-btn="{ content: '删除', theme: 'danger' }"
                @confirm="deleteRole(row)"
              >
                <t-link theme="danger">删除</t-link>
              </t-popconfirm>
              <t-tooltip v-else :content="row.builtin ? '内置角色不可删除' : LICENSE_READONLY_TIP">
                <t-link theme="danger" disabled>删除</t-link>
              </t-tooltip>
            </t-space>
          </template>
        </t-table>
      </div>

      <t-table
        :data="visibleCatalog"
        row-key="module"
        :loading="loading"
        :columns="columns"
        size="medium"
        bordered
        stripe
      >
        <!-- 模块 + 动作列 -->
        <template #module="{ row }">
          <div class="mod-cell">
            <span class="mod-label">{{ row.label }}</span>
            <span class="mod-code">{{ row.module }}</span>
          </div>
        </template>
        <template v-for="col in roleCols" :key="col.role" #[col.role]="{ row }">
          <div class="action-cells">
            <div v-for="a in row.items" :key="a.action" class="action-cell">
              <span class="action-label">{{ a.label }}</span>
              <t-tooltip :content="cellTip(col)" :disabled="col.editable && !licenseReadonly">
                <t-select
                  v-model="matrix[col.role][`${row.module}.${a.action}`]"
                  :disabled="!col.editable || licenseReadonly"
                  size="small"
                  style="width: 120px"
                >
                  <t-option
                    v-for="v in cellValues(row.module, a.action, a.values)"
                    :key="v"
                    :value="v"
                    :label="valueLabels[v] || v"
                  />
                </t-select>
              </t-tooltip>
            </div>
          </div>
        </template>
      </t-table>

      <p class="perm-note">
        表格仅显示你可管辖的模块（自身未被拒绝、且作用域型动作已为「全部」）；比自身更宽的取值不可选。
        新建角色默认没有任何权限，需逐格授予。
      </p>
    </t-card>

    <!-- 新增 / 改名角色 -->
    <t-dialog
      v-model:visible="roleDialogVisible"
      :header="roleEditing ? `改名角色：${roleForm.name}` : '新增角色'"
      mode="modal"
      width="460px"
      :confirm-btn="{ content: roleEditing ? '保存' : '创建', theme: 'primary', loading: roleSaving }"
      @confirm="submitRole"
    >
      <t-form ref="roleFormRef" :data="roleForm" :rules="roleRules" label-width="90px" @submit.prevent>
        <t-form-item label="标识" name="key" :required-mark="!roleEditing">
          <t-input
            v-model="roleForm.key"
            :disabled="!!roleEditing"
            placeholder="如 reviewer（创建后不可修改）"
          />
        </t-form-item>
        <t-form-item label="名称" name="name" required-mark>
          <t-input v-model="roleForm.name" placeholder="如 审核员" />
        </t-form-item>
        <t-form-item label="排序" name="sort_order" help="数值越小越靠前">
          <t-input-number v-model="roleForm.sort_order" :min="0" theme="column" style="width: 140px" />
        </t-form-item>
      </t-form>
    </t-dialog>
  </div>
</template>

<style scoped>
.perm-hint {
  margin-bottom: 16px;
}
.role-section {
  margin-bottom: 16px;
}
.role-section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}
.role-section-title {
  font-weight: 500;
}
.mod-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.mod-label {
  font-weight: 500;
}
.mod-code {
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  font-family: monospace;
}
.action-cells {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 6px 0;
}
/* 单模块多动作时用分隔线区分行内格子 */
.action-cell + .action-cell {
  border-top: 1px dashed var(--td-component-stroke);
  padding-top: 6px;
}
.action-cell {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.action-label {
  font-size: 13px;
  color: var(--td-text-color-secondary);
}
.perm-note {
  margin-top: 12px;
  color: var(--td-text-color-secondary);
  font-size: 13px;
}
</style>
