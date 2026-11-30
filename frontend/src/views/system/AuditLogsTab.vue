<script setup>
// 审计日志：只读查询 + 筛选（时间范围/操作人/动作/对象类型）
import { computed, onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../../api/client'

const loading = ref(false)
const items = ref([])
const total = ref(0)
const filters = ref({
  dateRange: [],
  username: '',
  action: '',
  object_type: '',
})
const pagination = ref({ current: 1, pageSize: 20, total: 0, showJumper: true })

const columns = [
  { colKey: 'created_at', title: '时间', width: 170 },
  { colKey: 'username', title: '操作人', width: 120 },
  { colKey: 'action', title: '动作', width: 150 },
  { colKey: 'object_type', title: '对象类型', width: 110 },
  { colKey: 'object_id', title: '对象 ID', width: 90 },
  { colKey: 'detail', title: '详情', ellipsis: true },
  { colKey: 'ip', title: 'IP', width: 130 },
  { colKey: 'user_agent', title: 'UA', width: 160, ellipsis: true },
]

const query = computed(() => {
  const [start, end] = filters.value.dateRange || []
  const q = {}
  if (start) q.start = start.replace(' ', 'T') + 'Z'
  if (end) q.end = end.replace(' ', 'T') + 'Z'
  if (filters.value.username) q.username = filters.value.username
  if (filters.value.action) q.action = filters.value.action
  if (filters.value.object_type) q.object_type = filters.value.object_type
  return q
})

async function load() {
  loading.value = true
  try {
    const params = new URLSearchParams({
      page: String(pagination.value.current),
      page_size: String(pagination.value.pageSize),
      ...query.value,
    })
    const data = await api.get(`/api/audit-logs?${params}`)
    items.value = data.items
    total.value = data.total
    pagination.value.total = data.total
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

function search() {
  pagination.value.current = 1
  load()
}

function reset() {
  filters.value = { dateRange: [], username: '', action: '', object_type: '' }
  search()
}

function onPageChange(info) {
  pagination.value.current = info.current
  pagination.value.pageSize = info.pageSize
  load()
}

onMounted(load)
</script>

<template>
  <div class="tab-body">
    <div class="filter-bar">
      <t-date-range-picker
        v-model="filters.dateRange"
        allow-input
        clearable
        :placeholder="['开始时间', '结束时间']"
        enable-time-picker
        style="width: 360px"
      />
      <t-input v-model="filters.username" clearable placeholder="操作人" style="width: 140px" />
      <t-input v-model="filters.action" clearable placeholder="动作，如 entry:update" style="width: 180px" />
      <t-input v-model="filters.object_type" clearable placeholder="对象类型，如 entry" style="width: 150px" />
      <t-button theme="primary" @click="search">查询</t-button>
      <t-button variant="outline" @click="reset">重置</t-button>
    </div>

    <t-table
      row-key="id"
      :data="items"
      :columns="columns"
      :loading="loading"
      :pagination="pagination"
      hover
      stripe
      size="small"
      @page-change="onPageChange"
    />
  </div>
</template>

<style scoped>
.tab-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}
.filter-bar {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
  flex-wrap: wrap;
}
</style>
