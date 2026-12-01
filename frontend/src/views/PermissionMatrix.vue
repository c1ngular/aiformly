<script setup>
// 权限矩阵管理页（perm_admin）：模块级「角色 × 模块 × 动作」格子编辑。
// 行级编辑范围：systemadmin 可编辑 admin/user 两行；运营管理员仅可编辑
// user 行（不可改自身角色行——后端 403 兜底，UI 同步锁定）。
// 管辖范围：运营管理员只能看到/配置自身非 deny 的模块（不能授权自己没有
// 的权限；后端 controlled 列表 + 保存越界 403 双重兜底）。
// systemadmin 行为代码地板全量，不在矩阵内、页面上不可配置。
// 类型级填报差异在「类型管理」对应类型的「访问权限」中设置（两层合并
// 优先级：类型覆盖 > 模块矩阵）。
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../api/client'

// 当前登录用户（登录时写入 localStorage）
const myRole = (() => {
  try {
    return JSON.parse(localStorage.getItem('aiformly_user') || '{}').role || 'normal'
  } catch {
    return 'normal'
  }
})()
const isSystemAdmin = myRole === 'systemadmin'

// 角色列定义：normal 行人人（有 perm_admin 者）可编辑；admin 行仅 systemadmin
const roleCols = [
  { role: 'admin', label: '运营管理员', editable: isSystemAdmin },
  { role: 'normal', label: '普通用户', editable: true },
]

const valueLabels = { allow: '允许', deny: '禁止', own: '仅本人', all: '全部' }

const loading = ref(false)
const saving = ref(false)
const catalog = ref([]) // [{module,label,items:[{action,label,values}]}]
const controlled = ref([]) // 当前登录者可管辖的模块（后端下发）
// matrix[role]["module.action"]；编辑副本与原始快照分离做 dirty 判定
const original = ref({})
const matrix = reactive({})
// 仅显示管辖范围内的模块：admin 只能授权自己拥有的权限；systemadmin 全量
const visibleCatalog = computed(() =>
  catalog.value.filter((m) => controlled.value.includes(m.module)),
)
const columns = [
  { colKey: 'module', title: '模块 / 动作', width: 220 },
  ...roleCols.map((c) => ({ colKey: c.role, title: c.label, width: 240 })),
]

const dirtyRoles = computed(() =>
  roleCols
    .filter((c) => c.editable)
    .filter((c) => Object.keys(matrix[c.role] || {}).some(
      (k) => matrix[c.role][k] !== original.value[c.role]?.[k],
    ))
    .map((c) => c.role),
)
const isDirty = computed(() => dirtyRoles.value.length > 0)

async function load() {
  loading.value = true
  try {
    const data = await api.get('/api/permissions')
    catalog.value = data.catalog || []
    controlled.value = data.controlled || []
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
  saving.value = true
  try {
    for (const role of dirtyRoles.value) {
      // 管辖范围过滤：admin 提交的格子仅限自身可管辖的模块（存量越界格子
      // 原样保留在库里，不随提交发送——后端越界 403 兜底）
      const cells = { ...matrix[role] }
      if (!isSystemAdmin) {
        for (const k of Object.keys(cells)) {
          if (!controlled.value.includes(k.split('.')[0])) delete cells[k]
        }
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
          <t-button
            theme="primary"
            :disabled="!isDirty || saving"
            :loading="saving"
            @click="save"
          >
            保存{{ isDirty ? `（${dirtyRoles.length} 行）` : '' }}
          </t-button>
        </t-space>
      </template>

      <t-alert
        class="perm-hint"
        theme="info"
        :close="false"
        message="系统管理员永远拥有全部权限（不可配置）；每个格子可按部署需求调整并即时生效，变更记录审计日志。类型级填报差异（按信息类型覆盖）请在「类型管理」对应类型的「访问权限」中设置。"
      />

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
              <t-select
                v-model="matrix[col.role][`${row.module}.${a.action}`]"
                :disabled="!col.editable"
                size="small"
                style="width: 120px"
              >
                <t-option
                  v-for="v in a.values"
                  :key="v"
                  :value="v"
                  :label="valueLabels[v] || v"
                />
              </t-select>
            </div>
          </div>
        </template>
      </t-table>

      <p v-if="!isSystemAdmin" class="perm-note">
        运营管理员仅可修改「普通用户」行的权限；自身角色行与系统管理员行不可修改。
        表格仅显示你可管辖的模块（自身未被拒绝的模块）——不能授权自己没有的权限。
      </p>
    </t-card>
  </div>
</template>

<style scoped>
.perm-hint {
  margin-bottom: 16px;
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
