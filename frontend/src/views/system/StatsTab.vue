<script setup>
// 状态页签：应用 + 系统两级只读快照（30s 自动刷新，仅页签可见时）
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../../api/client'

const stats = ref(null)
const loading = ref(false)
const autoRefresh = ref(true)
let timer = null

async function load() {
  loading.value = true
  try {
    stats.value = await api.get('/api/system/stats')
  } catch (e) {
    MessagePlugin.error(e.message)
  } finally {
    loading.value = false
  }
}

function fmtBytes(n) {
  if (n == null || n < 0) return '—'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = n
  let i = 0
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(i ? 1 : 0)} ${u[i]}`
}

function fmtDuration(sec) {
  if (sec == null || sec < 0) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d} 天 ${h} 时`
  if (h > 0) return `${h} 时 ${m} 分`
  return `${m} 分`
}

function fmtTime(unix) {
  if (!unix) return '—'
  return new Date(unix * 1000).toLocaleString()
}

function fmtDateTime(iso) {
  if (!iso) return '—'
  return new Date(iso).toLocaleString()
}

function na(v) {
  // null = 平台不支持/无数据；负数 = 后端查询失败的哨兵值 —— 都显示 —
  return v == null || v < 0 ? '—' : v
}

const app = computed(() => stats.value?.app || {})
const sys = computed(() => stats.value?.system || {})
const diskPct = computed(() =>
  sys.value.disk == null ? null : Math.round(sys.value.disk.used_percent),
)
const diskWarn = computed(() => diskPct.value != null && diskPct.value >= 90)

onMounted(() => {
  load()
  timer = setInterval(() => {
    if (autoRefresh.value && document.visibilityState === 'visible') load()
  }, 30000)
})
onUnmounted(() => clearInterval(timer))
</script>

<template>
  <div v-loading="loading" class="stats-body">
    <div class="toolbar">
      <t-checkbox v-model="autoRefresh">30s 自动刷新（仅页签可见时）</t-checkbox>
      <t-button variant="outline" size="small" @click="load">立即刷新</t-button>
    </div>

    <div class="cards" v-if="stats">
      <t-card class="stat-card" hover-shadow :bordered="true">
        <template #header>应用</template>
        <t-descriptions :column="1" size="small" bordered>
          <t-descriptions-item label="应用版本">{{ app.version || '—' }}</t-descriptions-item>
          <t-descriptions-item label="数据库结构">{{ app.db_schema || '—' }}</t-descriptions-item>
          <t-descriptions-item label="平台">{{ app.goos }} / {{ app.goarch }}</t-descriptions-item>
          <t-descriptions-item label="进程运行时长">{{ fmtDuration(app.uptime_sec) }}</t-descriptions-item>
          <t-descriptions-item label="数据库大小">{{ fmtBytes(app.db_size) }}</t-descriptions-item>
          <t-descriptions-item label="WAL 大小">{{ fmtBytes(app.wal_size) }}</t-descriptions-item>
          <t-descriptions-item label="登记条数">{{ na(app.entries_count) }}</t-descriptions-item>
          <t-descriptions-item label="审计条数">{{ na(app.audit_logs_count) }}</t-descriptions-item>
          <t-descriptions-item label="活跃会话">{{ na(app.sessions_active) }}</t-descriptions-item>
          <t-descriptions-item label="24h 失败登录">{{ na(app.failed_logins_24h) }}</t-descriptions-item>
          <t-descriptions-item label="上次备份距今">{{ fmtDuration(app.last_backup_age_sec) }}</t-descriptions-item>
          <t-descriptions-item label="请求总数 / 4xx / 5xx">
            {{ na(app.requests_total) }} / {{ na(app.status_4xx) }} / {{ na(app.status_5xx) }}
          </t-descriptions-item>
          <t-descriptions-item label="最近 5xx">
            <template v-if="app.last_5xx">
              {{ fmtDateTime(app.last_5xx.time) }} ·
              <code class="mono">{{ app.last_5xx.path }}</code>
            </template>
            <template v-else>—</template>
          </t-descriptions-item>
          <t-descriptions-item label="Goroutines / GC">{{ na(app.goroutines) }} / {{ na(app.gc_count) }}</t-descriptions-item>
          <t-descriptions-item label="堆内存">{{ fmtBytes(app.heap_alloc) }}</t-descriptions-item>
        </t-descriptions>
      </t-card>

      <t-card class="stat-card" hover-shadow :bordered="true">
        <template #header>
          系统
          <t-tag v-if="diskWarn" theme="danger" size="small" variant="light">
            磁盘使用率 {{ diskPct }}%，请尽快清理
          </t-tag>
        </template>
        <t-descriptions :column="1" size="small" bordered>
          <t-descriptions-item label="磁盘使用率">
            <template v-if="sys.disk">
              {{ diskPct }}%（{{ fmtBytes(sys.disk.used_percent == null ? null : sys.disk.total_bytes - sys.disk.free_bytes) }}
              / {{ fmtBytes(sys.disk.total_bytes) }})
            </template>
            <template v-else>—</template>
          </t-descriptions-item>
          <t-descriptions-item label="磁盘可用">{{ fmtBytes(sys.disk?.free_bytes) }}</t-descriptions-item>
          <t-descriptions-item label="内存 总量/可用">
            {{ fmtBytes(sys.memory?.total_bytes) }} / {{ fmtBytes(sys.memory?.available_bytes) }}
          </t-descriptions-item>
          <t-descriptions-item label="负载均值（1m）">{{ na(sys.load1) }}</t-descriptions-item>
          <t-descriptions-item label="主机运行时长">{{ fmtDuration(sys.host_uptime_sec) }}</t-descriptions-item>
        </t-descriptions>
        <p class="note">
          系统指标尽力而为：容器内磁盘为数据卷文件系统，内存通常为宿主机数值；
          平台不支持的项显示 —。
        </p>
      </t-card>
    </div>
  </div>
</template>

<style scoped>
.stats-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding-top: 8px;
}
.toolbar {
  display: flex;
  align-items: center;
  gap: 16px;
}
.cards {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 16px;
}
@media (max-width: 900px) {
  .cards {
    grid-template-columns: 1fr;
  }
}
.mono {
  font-family: var(--td-font-family-monospace, monospace);
  font-size: var(--td-font-size-body-small);
}
.note {
  margin: 12px 0 0;
  font-size: var(--td-font-size-body-small);
  color: var(--td-text-color-placeholder);
}
</style>
