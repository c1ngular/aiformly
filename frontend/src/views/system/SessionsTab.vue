<script setup>
// 在线会话：查看活跃会话 + 强制下线（不能下线自己）
import { onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../../api/client'

const loading = ref(false)
const items = ref([])
const killingId = ref('')

const columns = [
  { colKey: 'display_name', title: '用户', width: 130, cell: 'userCell' },
  { colKey: 'ip', title: 'IP', width: 140 },
  { colKey: 'user_agent', title: '设备标识 (UA)', ellipsis: true },
  { colKey: 'created_at', title: '登录时间', width: 170 },
  { colKey: 'last_seen_at', title: '最后活跃', width: 170 },
  { colKey: 'expires_at', title: '过期时间', width: 170 },
  { colKey: 'op', title: '操作', width: 110, cell: 'opCell' },
]

function fmtTime(v) {
  if (!v) return '-'
  return String(v).replace('T', ' ').slice(0, 19)
}

async function load() {
  loading.value = true
  try {
    const data = await api.get('/api/sessions')
    items.value = data.items
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

async function kill(row) {
  killingId.value = row.id
  try {
    await api.del(`/api/sessions/${row.id}`)
    MessagePlugin.success(`已强制下线 ${row.display_name || row.username}`)
    await load()
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    killingId.value = ''
  }
}

onMounted(load)
</script>

<template>
  <div class="tab-body">
    <t-table
      row-key="id"
      :data="items"
      :columns="columns"
      :loading="loading"
      hover
      stripe
      size="small"
    >
      <template #userCell="{ row }">
        <span>{{ row.display_name || row.username }}</span>
        <t-tag size="small" variant="light" style="margin-left: 6px">{{ row.username }}</t-tag>
      </template>
      <template #opCell="{ row }">
        <t-popconfirm
          theme="danger"
          content="确定强制下线该用户吗？其所有活跃会话中的这一个会话将被退出。"
          @confirm="kill(row)"
        >
          <t-button theme="danger" variant="link" size="small" :loading="killingId === row.id">
            强制下线
          </t-button>
        </t-popconfirm>
      </template>
    </t-table>
    <t-alert theme="info" :close="false">
      说明：列表为当前未过期的会话；不能强制下线自己的会话。恢复备份后所有会话需重新登录。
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
</style>
