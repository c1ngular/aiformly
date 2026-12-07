<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch, nextTick } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { echarts, chartTheme, axisStyle, tooltipStyle } from '../charts'
import api from '../api/client'
import { usePermissions } from '../composables/usePermissions'
import { fmtShortTime } from '../utils/format'
import { readStoredUser } from '../utils/user'

const router = useRouter()

// 当前登录用户（登录时写入 localStorage）
const currentUser = readStoredUser()
// 用户排行（后端按矩阵 users.view 同步校验）：按权限快照判定显隐
const { can } = usePermissions()
const isAdmin = computed(() => can('users', 'view'))

// ========== 信息类型筛选（全部 + 各启用类型，联动全部统计） ==========
const typeOptions = ref([]) // [{label, value}]
const typeId = ref(null) // null = 全部类型
function typeQuery() {
  return typeId.value ? `&type_id=${typeId.value}` : ''
}

// ========== 统计卡片 ==========
const summary = ref(null)
const summaryLoading = ref(false)
const trendRange = ref('7d') // 7d / 30d / 12m / custom
const customFrom = ref('')
const customTo = ref('')
const trendLoading = ref(false)

async function loadSummary() {
  summaryLoading.value = true
  try {
    summary.value = await api.get(`/api/stats/summary?1=1${typeQuery()}`)
  } finally {
    summaryLoading.value = false
  }
}

// 统计口径：summary/trend 已按 entries.view 作用域收口（all 计全部、own 只计本人、
// deny 类型不计入），global 的含义是「你可见的全部」而非系统全量——文案不得暗示系统总数
const statCards = computed(() => {
  const g = summary.value?.global || {}
  return [
    { label: '可见填报总数', value: g.total ?? 0 },
    { label: '今日可见填报', value: g.today ?? 0 },
    { label: '本周可见填报', value: g.week ?? 0 },
    { label: '本月可见填报', value: g.month ?? 0, ratio: summary.value?.month_ratio ?? null },
    { label: '本月活跃人数', value: summary.value?.active_users ?? 0 },
  ]
})
const mineCards = computed(() => {
  const m = summary.value?.mine || {}
  return [
    { label: '我的提交总数', value: m.total ?? 0 },
    { label: '我今日提交', value: m.today ?? 0 },
    { label: '我本周提交', value: m.week ?? 0 },
    { label: '我本月提交', value: m.month ?? 0 },
  ]
})

// 环比展示：上月为 0 时显示 —；否则带符号百分比
function ratioText(v) {
  if (v === null || v === undefined) return '—'
  return `${v > 0 ? '+' : ''}${v.toFixed(1)}%`
}

// ========== 趋势图 ==========
const trendRef = ref(null)
let trendChart = null
const trendData = ref(null)

async function loadTrend() {
  trendLoading.value = true
  try {
    const params = new URLSearchParams()
    if (trendRange.value === '7d') {
      params.set('granularity', 'day')
    } else if (trendRange.value === '30d') {
      params.set('granularity', 'day')
      const from = new Date(Date.now() - 29 * 86400000)
      params.set('from', formatDate(from))
    } else if (trendRange.value === '12m') {
      params.set('granularity', 'month')
    } else if (customFrom.value && customTo.value) {
      params.set('granularity', 'day')
      params.set('from', customFrom.value)
      params.set('to', customTo.value)
    }
    trendData.value = await api.get(`/api/stats/trend?${params}${typeQuery()}`)
    renderTrend()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    trendLoading.value = false
  }
}

function renderTrend() {
  if (!trendChart || !trendData.value) return
  const t = chartTheme()
  trendChart.setOption({
    color: [t.brand, t.success],
    tooltip: { trigger: 'axis', ...tooltipStyle() },
    legend: { top: 0, right: 0, textStyle: { color: t.textSecondary } },
    grid: { left: 40, right: 16, top: 32, bottom: 24 },
    xAxis: { type: 'category', data: trendData.value.labels, ...axisStyle() },
    yAxis: { type: 'value', minInterval: 1, ...axisStyle() },
    series: [
      {
        name: '可见填报',
        type: 'line',
        smooth: true,
        data: trendData.value.global,
        areaStyle: { opacity: 0.08 },
        symbolSize: 6,
      },
      {
        name: '我的填报',
        type: 'line',
        smooth: true,
        data: trendData.value.mine,
        areaStyle: { opacity: 0.08 },
        symbolSize: 6,
      },
    ],
  })
}

function onTrendRangeChange() {
  if (trendRange.value === 'custom') return // 等用户选好日期点查询
  loadTrend()
}

function applyCustomRange() {
  if (!customFrom.value || !customTo.value) {
    MessagePlugin.warning('请选择起止日期')
    return
  }
  if (customFrom.value > customTo.value) {
    MessagePlugin.warning('起始日期不能晚于截止日期')
    return
  }
  loadTrend()
}

// ========== 选项分布 ==========
const distRef = ref(null)
let distChart = null
const distFields = ref([]) // [{label: "类型/字段", value: fieldId}]
const distFieldId = ref(null)
const distItems = ref([])
const distLoading = ref(false)

async function loadDistFields() {
  const types = (await api.get('/api/registry-types')).filter((t) => t.enabled)
  typeOptions.value = types.map((t) => ({ label: t.name, value: t.id }))
  const opts = []
  for (const t of types) {
    const fields = (await api.get(`/api/registry-types/${t.id}/fields`)).filter(
      (f) => f.enabled && ['select', 'multiselect'].includes(f.field_type),
    )
    for (const f of fields) {
      opts.push({ label: `${t.name} / ${f.name}`, value: f.id, type_id: t.id })
    }
  }
  distFields.value = opts
  if (opts.length) distFieldId.value = opts[0].value
}

async function loadDistribution() {
  if (!distFieldId.value) {
    distItems.value = []
    renderDistribution()
    return
  }
  distLoading.value = true
  try {
    distItems.value = await api.get(
      `/api/stats/distribution?field_id=${distFieldId.value}${typeQuery()}`,
    )
    await nextTick()
    initCharts()
    renderDistribution()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    distLoading.value = false
  }
}

function renderDistribution() {
  if (!distChart) return
  const t = chartTheme()
  if (!distItems.value.length) {
    distChart.clear()
    return
  }
  distChart.setOption({
    color: t.palette,
    tooltip: {
      trigger: 'item',
      formatter: '{b}：{c}（{d}%）',
      ...tooltipStyle(),
    },
    legend: { bottom: 0, type: 'scroll', textStyle: { color: t.textSecondary } },
    series: [
      {
        type: 'pie',
        radius: ['42%', '68%'],
        center: ['50%', '44%'],
        label: { show: false },
        data: distItems.value.map((it) => ({ name: it.label, value: it.count })),
      },
    ],
  })
}

// ========== 用户排行（管理员） ==========
const rankRef = ref(null)
let rankChart = null
const rankItems = ref([])

async function loadRanks() {
  if (!isAdmin.value) return
  try {
    rankItems.value = await api.get(`/api/stats/by-user?1=1${typeQuery()}`)
    await nextTick()
    initCharts()
    renderRanks()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

function renderRanks() {
  if (!rankChart || !rankItems.value.length) return
  const t = chartTheme()
  const items = [...rankItems.value].reverse() // 横向条形图自下而上
  rankChart.setOption({
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' }, ...tooltipStyle() },
    grid: { left: 90, right: 40, top: 8, bottom: 24 },
    xAxis: { type: 'value', minInterval: 1, ...axisStyle() },
    yAxis: {
      type: 'category',
      data: items.map((it) => it.display_name || it.username),
      ...axisStyle(),
      splitLine: { show: false },
    },
    series: [
      {
        type: 'bar',
        data: items.map((it) => it.count),
        barMaxWidth: 18,
        itemStyle: { color: t.brand, borderRadius: [0, 4, 4, 0] },
        label: { show: true, position: 'right', color: t.textSecondary },
      },
    ],
  })
}

// ========== 最近动态 ==========
const recentItems = ref([])

async function loadRecent() {
  recentItems.value = await api.get(`/api/stats/recent?limit=10${typeQuery()}`)
}

// ========== 通用 ==========
// 新增填报：选中类型优先；未选时单类型直达、多类型跳第一个（可在填报页切换）
function onNewEntry() {
  const id = typeId.value || typeOptions.value[0]?.value
  if (!id) {
    MessagePlugin.warning('暂无启用的信息类型，请先在类型管理中创建')
    return
  }
  router.push(`/registry/${id}`)
}

function formatDate(d) {
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

function initCharts() {
  const skin = chartTheme()
  const common = { backgroundColor: 'transparent', textStyle: { color: skin.textPrimary } }
  if (trendRef.value && !trendChart) {
    trendChart = echarts.init(trendRef.value)
    trendChart.setOption(common)
  }
  if (distRef.value && !distChart) {
    distChart = echarts.init(distRef.value)
    distChart.setOption(common)
  }
  if (isAdmin.value && rankRef.value && !rankChart) {
    rankChart = echarts.init(rankRef.value)
    rankChart.setOption(common)
  }
}

function renderAll() {
  renderTrend()
  renderDistribution()
  renderRanks()
}

function onResize() {
  trendChart?.resize()
  distChart?.resize()
  rankChart?.resize()
}

function onThemeChange() {
  // 主题切换后按新配色重渲染
  nextTick(renderAll)
}

// 类型切换：联动统计卡片/趋势/排行/最近动态；分布字段下拉只保留该类型字段
watch(typeId, async () => {
  const f = distFieldId.value
  const keep = distFields.value.find((o) => o.value === f)
  if (typeId.value && keep && keep.type_id !== typeId.value) distFieldId.value = null
  try {
    await Promise.all([loadSummary(), loadTrend(), loadRecent(), loadRanks()])
  } catch (err) {
    MessagePlugin.error(err.message)
  }
})

// 分布字段下拉随类型筛选过滤（全部类型时显示所有）
const distFieldOptions = computed(() =>
  typeId.value ? distFields.value.filter((o) => o.type_id === typeId.value) : distFields.value,
)

onMounted(async () => {
  window.addEventListener('resize', onResize)
  window.addEventListener('aiformly:theme-change', onThemeChange)
  try {
    const tasks = [loadTrend(), loadRecent()]
    if (isAdmin.value) tasks.push(loadRanks())
    await Promise.all([
      loadSummary().catch((e) => MessagePlugin.error(e.message)),
      loadDistFields().catch((e) => MessagePlugin.error(e.message)),
      ...tasks,
    ])
    await nextTick()
    initCharts()
    renderAll()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', onResize)
  window.removeEventListener('aiformly:theme-change', onThemeChange)
  trendChart?.dispose()
  distChart?.dispose()
  rankChart?.dispose()
})

watch(distFieldId, () => loadDistribution())
</script>

<template>
  <div class="page-container">
    <t-card title="数据概览">
      <template #actions>
        <t-space size="small">
          <t-select
            v-model="typeId"
            clearable
            :options="typeOptions"
            :placeholder="typeOptions.length > 1 ? '全部类型' : '类型'"
            :disabled="typeOptions.length <= 1"
            style="width: 150px"
          />
          <t-button theme="primary" @click="onNewEntry">新增填报</t-button>
        </t-space>
      </template>

      <!-- 可见范围统计卡片（口径提示：非系统全量） -->
      <p class="stat-scope-hint">
        统计口径：仅统计你有权查看的信息记录（按「信息填报 → 可见范围」权限，仅本人可见的类型只计本人记录）；停用与归档类型的历史记录仍计入。
      </p>
      <div class="stat-cards">
        <t-card v-for="card in statCards" :key="card.label" class="stat-card" hover-shadow>
          <div class="stat-label-row">
            <span class="stat-label">{{ card.label }}</span>
            <t-tag
              v-if="card.ratio !== undefined"
              :theme="card.ratio === null || card.ratio === 0 ? 'default' : card.ratio > 0 ? 'success' : 'warning'"
              variant="light"
              size="small"
            >
              环比 {{ ratioText(card.ratio) }}
            </t-tag>
          </div>
          <div class="stat-value">
            <!-- 数据未到位前不显示 0（误导），用骨架屏占位 -->
            <t-skeleton v-if="summaryLoading" theme="text" :row-col="[{ width: '60%', height: '28px' }]" />
            <template v-else>{{ card.value }}</template>
          </div>
        </t-card>
      </div>

      <!-- 我的统计 -->
      <div class="stat-cards mine-cards">
        <div v-for="card in mineCards" :key="card.label" class="mine-card">
          <span class="mine-label">{{ card.label }}</span>
          <span class="mine-value">
            <t-skeleton v-if="summaryLoading" theme="text" :row-col="[{ width: '40px', height: '20px' }]" />
            <template v-else>{{ card.value }}</template>
          </span>
        </div>
      </div>

      <!-- 趋势 + 分布 -->
      <t-row :gutter="[16, 16]" class="chart-row">
        <t-col :span="8">
          <t-card title="填报趋势" hover-shadow :loading="trendLoading">
            <template #actions>
              <t-space size="small">
                <t-radio-group
                  v-if="trendRange !== 'custom'"
                  :value="trendRange"
                  variant="default-filled"
                  @change="(v) => { trendRange = v; onTrendRangeChange() }"
                >
                  <t-radio-button value="7d">近7日</t-radio-button>
                  <t-radio-button value="30d">近30日</t-radio-button>
                  <t-radio-button value="12m">近12个月</t-radio-button>
                  <t-radio-button value="custom">自定义</t-radio-button>
                </t-radio-group>
                <template v-else>
                  <t-date-picker v-model="customFrom" clearable placeholder="起始日期" style="width: 130px" />
                  <t-date-picker v-model="customTo" clearable placeholder="截止日期" style="width: 130px" />
                  <t-button variant="outline" size="small" @click="applyCustomRange">查询</t-button>
                  <t-button variant="text" size="small" @click="trendRange = '7d'">返回</t-button>
                </template>
              </t-space>
            </template>
            <div ref="trendRef" class="chart trend-chart"></div>
          </t-card>
        </t-col>
        <t-col :span="4">
          <t-card title="选项分布" hover-shadow :loading="distLoading">
            <template #actions>
              <t-select
                v-model="distFieldId"
                :options="distFieldOptions"
                :placeholder="distFieldOptions.length ? '选择字段' : '暂无选项字段'"
                style="width: 160px"
                size="small"
              />
            </template>
            <div v-if="distFieldOptions.length === 0" class="chart-empty">
              暂无选项类字段
            </div>
            <div v-else-if="distItems.length === 0" class="chart-empty">
              该字段暂无信息数据
            </div>
            <div v-else ref="distRef" class="chart dist-chart"></div>
          </t-card>
        </t-col>
      </t-row>

      <!-- 排行 + 最近动态 -->
      <t-row :gutter="[16, 16]" class="chart-row">
        <t-col v-if="isAdmin" :span="4">
          <t-card title="用户排行（Top 10）" hover-shadow>
            <div v-if="rankItems.length === 0" class="chart-empty">暂无信息数据</div>
            <div v-else ref="rankRef" class="chart rank-chart"></div>
          </t-card>
        </t-col>
        <t-col :span="isAdmin ? 8 : 12">
          <t-card title="最近填报" hover-shadow>
            <t-list v-if="recentItems.length" :split="true">
              <t-list-item v-for="item in recentItems" :key="item.id">
                <div class="recent-row" @click="router.push(`/registry/${item.type_id}`)">
                  <t-tag variant="light" theme="primary" size="small">{{ item.type_name }}</t-tag>
                  <span class="recent-summary" :title="item.summary">
                    {{ item.summary || '（无文本摘要）' }}
                  </span>
                  <span class="recent-meta">
                    {{ item.created_by_name }} · {{ fmtShortTime(item.created_at) }}
                  </span>
                </div>
              </t-list-item>
            </t-list>
            <t-empty v-else title="暂无信息记录" />
          </t-card>
        </t-col>
      </t-row>
    </t-card>
  </div>
</template>

<style scoped>
/* 内容区间距由布局层 page-content 统一提供，页面不再叠加 padding */
.stat-scope-hint {
  margin-bottom: var(--td-comp-margin-s);
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
}
.stat-cards {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  /* 与下方图表行 16px gutter 对齐，卡片不再贴挤 */
  gap: var(--td-comp-margin-m);
}

/* 我的统计：紧凑条 */
.mine-cards {
  margin-top: var(--td-comp-margin-m);
  padding: var(--td-comp-paddingTB-s) var(--td-comp-paddingLR-l);
  background: var(--td-bg-color-secondarycontainer);
  border-radius: var(--td-radius-medium);
}

.mine-card {
  display: flex;
  align-items: baseline;
  justify-content: center;
  gap: var(--td-comp-margin-s);
}

.mine-label {
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
}

.mine-value {
  color: var(--td-text-color-primary);
  font-size: var(--td-font-size-title-medium);
  font-weight: 600;
}

.stat-card :deep(.t-card__body) {
  padding: var(--td-comp-paddingTB-m) var(--td-comp-paddingLR-l);
}

/* 标签行：标签居左、环比标签居右；极窄卡片时允许换行 */
.stat-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--td-comp-margin-xs);
  flex-wrap: wrap;
}

.stat-label {
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
  white-space: nowrap;
}

.stat-value {
  color: var(--td-text-color-primary);
  font-size: var(--td-font-size-headline-medium);
  font-weight: 600;
  margin-top: var(--td-comp-margin-xs);
}

.chart-row {
  margin-top: var(--td-comp-margin-m);
}

/* 窄屏下卡片头放不下标题+操作时整体换行，避免标题被操作区挤压成竖排 */
.chart-row :deep(.t-card__header) {
  flex-wrap: wrap;
  row-gap: var(--td-comp-margin-xs);
}

.chart-row :deep(.t-card__title) {
  white-space: nowrap;
}

.chart {
  width: 100%;
}

.trend-chart {
  height: 300px;
}

.dist-chart {
  height: 300px;
}

.rank-chart {
  height: 300px;
}

.chart-empty {
  height: 300px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--td-text-color-placeholder);
}

.recent-row {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
  width: 100%;
  cursor: pointer;
  min-width: 0;
}

.recent-summary {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--td-text-color-primary);
}

.recent-meta {
  flex-shrink: 0;
  color: var(--td-text-color-secondary);
  font-size: var(--td-font-size-body-small);
}
</style>
