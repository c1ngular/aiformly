<script setup>
// 数据库备份：手动备份 / 备份列表 / 下载 / 从备份恢复
import { computed, onMounted, ref } from 'vue'
import { MessagePlugin, DialogPlugin } from 'tdesign-vue-next'
import api from '../../api/client'
import { usePermissions } from '../../composables/usePermissions'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../../api/license'
import { fmtBytes } from '../../utils/format'

const loading = ref(false)
const backingUp = ref(false)
const restoringName = ref('')
const items = ref([])

// 备份/恢复后端按矩阵 backups 模块校验（与系统管理其余页签的 system 模块不同）：
// 缺少 backups 权限时写入口灰化并说明原因
const { can } = usePermissions()
const canBackup = computed(() => can('backups'))
const writeBlocked = computed(() => !canBackup.value || licenseReadonly.value)
const writeTip = computed(() => {
  if (licenseReadonly.value) return LICENSE_READONLY_TIP
  return canBackup.value ? '' : '没有备份与恢复权限'
})

const columns = [
  { colKey: 'name', title: '文件名', ellipsis: true },
  { colKey: 'size_bytes', title: '大小', width: 110, cell: 'sizeCell' },
  { colKey: 'mtime', title: '时间', width: 170 },
  { colKey: 'encrypted', title: '加密', width: 80, cell: 'encCell' },
  { colKey: 'op', title: '操作', width: 130, cell: 'opCell' },
]

async function load() {
  loading.value = true
  try {
    const data = await api.get('/api/backups')
    items.value = data.items
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

async function backupNow() {
  if (blockIfReadonly()) return
  backingUp.value = true
  try {
    await api.post('/api/backups', {})
    MessagePlugin.success('备份完成')
    await load()
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    backingUp.value = false
  }
}

function confirmRestore(row) {
  if (blockIfReadonly()) return
  const dialog = DialogPlugin.confirm({
    header: '确认恢复数据库',
    theme: 'warning',
    body: `将用备份「${row.name}」整库覆盖当前数据。系统会先校验快照并自动做一次安全备份，随后关闭数据库连接——恢复完成后所有请求都会失败，必须立即重启服务。此操作影响所有用户数据，确定继续吗？`,
    confirmBtn: { content: '确认恢复', theme: 'danger' },
    cancelBtn: '取消',
    onConfirm: async () => {
      dialog.destroy()
      restoringName.value = row.name
      try {
        const res = await api.post(`/api/backups/${row.name}/restore`, {})
        MessagePlugin.success(res.message || '恢复完成，请重启服务')
        await load()
      } catch (e) {
        MessagePlugin.error(e.message)
      } finally {
        restoringName.value = ''
      }
    },
  })
}

onMounted(load)
</script>

<template>
  <div class="tab-body">
    <div class="toolbar">
      <t-tooltip :content="writeTip" :disabled="!writeBlocked">
        <t-button theme="primary" :loading="backingUp" :disabled="writeBlocked" @click="backupNow">立即备份</t-button>
      </t-tooltip>
    </div>

    <t-table
      row-key="name"
      :data="items"
      :columns="columns"
      :loading="loading"
      hover
      stripe
      size="small"
    >
      <template #sizeCell="{ row }">{{ fmtBytes(row.size_bytes) }}</template>
      <template #encCell="{ row }">
        <t-tag v-if="row.encrypted" theme="success" size="small" variant="light">已加密</t-tag>
        <span v-else>-</span>
      </template>
      <template #opCell="{ row }">
        <t-button variant="link" size="small" tag="a" :href="`/api/backups/${row.name}/download`">
          下载
        </t-button>
        <t-popconfirm
          v-if="!writeBlocked"
          theme="danger"
          content="确定用该备份覆盖当前数据库吗？"
          @confirm="confirmRestore(row)"
        >
          <t-button theme="danger" variant="link" size="small" :loading="restoringName === row.name">
            恢复
          </t-button>
        </t-popconfirm>
        <t-tooltip v-else :content="writeTip">
          <t-button theme="danger" variant="link" size="small" disabled>恢复</t-button>
        </t-tooltip>
      </template>
    </t-table>

    <t-alert theme="warning" :close-btn="false">
      恢复会用所选备份整库覆盖当前数据（恢复前自动做安全备份），并关闭数据库连接：恢复完成后所有请求都会失败，必须立即重启服务。
      下载加密备份（.enc）后需配合原密钥文件才能解密。
    </t-alert>
  </div>
</template>

<style scoped>
.tab-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}
.toolbar {
  display: flex;
  justify-content: flex-start;
}
</style>
