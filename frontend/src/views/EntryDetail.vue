<template>
  <div class="entry-detail">
    <t-loading :loading="loading" show-overlay>
      <t-card v-if="entry" class="detail-card" :bordered="true">
        <!-- 标题栏（打印隐藏）：左=标题+提交/更新信息一行；右=返回/编辑/打印（卡片操作区）。
             按钮与视图控制项分层：按钮是页面级操作放标题栏，控制项是视图开关独立成行 -->
        <template #title>
          <div class="detail-headline">
            <div class="detail-title">
              {{ typeName }} · 序号 #{{ entry.id }}
              <span v-if="workflow" class="state-badge">{{ stateLabel(entry.state) }}</span>
              <!-- 停用/归档类型仍可查看历史记录；归档为只读 -->
              <t-tag
                v-if="typeInfo && !typeInfo.enabled"
                :theme="lifecycleTheme(typeInfo)"
                variant="light"
                size="small"
                style="margin-left: 8px"
              >
                {{ lifecycleLabel(typeInfo) }}
              </t-tag>
            </div>
            <div class="detail-meta">
              <span>提交人：{{ entry.created_by_name }}</span>
              <span>提交时间：{{ entry.created_at }}</span>
              <span>更新人：{{ entry.updated_by_name }}</span>
              <span>更新时间：{{ entry.updated_at }}</span>
            </div>
          </div>
        </template>
        <template #actions>
          <t-space size="small">
            <t-button variant="outline" @click="goBack">返回</t-button>
            <!-- 流转按钮：allowed 已由后端按当前角色算好；终态无出边自然不渲染；
                 授权只读态灰化（流转是写操作） -->
            <t-tooltip
              v-for="tr in transitionsOf"
              :key="tr.to"
              :content="LICENSE_READONLY_TIP"
              :disabled="!licenseReadonly"
            >
              <t-button
                variant="outline"
                theme="primary"
                :disabled="licenseReadonly"
                @click="doTransition(tr)"
              >转{{ stateLabel(tr.to) }}</t-button>
            </t-tooltip>
            <t-tooltip
              v-if="canEdit"
              :content="LICENSE_READONLY_TIP"
              :disabled="!licenseReadonly"
            >
              <t-button
                theme="primary"
                variant="outline"
                :disabled="licenseReadonly"
                @click="goEdit"
              >编辑</t-button>
            </t-tooltip>
            <t-tooltip v-else-if="typeArchived" :content="ARCHIVED_TIP">
              <t-button theme="primary" variant="outline" disabled>编辑</t-button>
            </t-tooltip>
            <t-button variant="outline" @click="printView">打印</t-button>
            <t-tooltip content="遵循打印可见字段与呈现形态；提交/更新信息、隐藏空字段、列数/独占整行跟随当前视图设置">
              <t-button variant="outline" :loading="exporting" @click="exportDoc">导出 Word</t-button>
            </t-tooltip>
          </t-space>
        </template>

        <!-- 表格工具栏（打印隐藏）：右对齐，视图选项 + 列数，控制下方表格的呈现方式 -->
        <div class="detail-controls">
          <t-space size="small" align="center">
            <t-checkbox v-model="showSubmitMeta">显示提交信息</t-checkbox>
            <t-checkbox v-model="showUpdateMeta">显示更新信息</t-checkbox>
            <t-checkbox v-model="hideEmpty">不显示空字段</t-checkbox>
            <t-divider layout="vertical"></t-divider>
            <t-radio-group v-model="columns" variant="default-filled" size="small">
              <t-radio-button :value="1">1 列</t-radio-button>
              <t-radio-button :value="2">2 列</t-radio-button>
              <t-radio-button :value="3">3 列</t-radio-button>
              <t-radio-button :value="4">4 列</t-radio-button>
            </t-radio-group>
          </t-space>
        </div>

        <!-- 列数可选（1-4，双列以上时空洞由独占整行字段 span 补齐）；
             打印所见即所得：列数/独占整行/呈现形态与 Web 一致；
             固定布局 + 固定标签列宽保证各行列宽一致 -->
        <t-descriptions
          :column="columns"
          bordered
          table-layout="fixed"
          :label-style="{ width: '160px' }"
        >
          <t-descriptions-item
            v-for="item in displayItems"
            :key="item.kind === 'field' ? item.field.id : item.kind"
            :label="itemLabel(item)"
            :span="item.kind === 'field' ? detailSpan(item.field) : columns"
          >
            <!-- 提交/更新信息：打印态以表格行输出（非标题/副标题） -->
            <span v-if="item.kind === 'submit'">
              提交人：{{ entry.created_by_name }}　提交时间：{{ entry.created_at }}
            </span>
            <span v-else-if="item.kind === 'update'">
              更新人：{{ entry.updated_by_name }}　更新时间：{{ entry.updated_at }}
            </span>
            <FieldValueView
              v-else
              :field="item.field"
              :value="rawVal(item.field)"
              :mode="printing ? 'print' : 'web'"
              :resolvers="displayResolvers"
              @preview="openPreview"
            />
          </t-descriptions-item>
        </t-descriptions>
        <t-empty
          v-if="!displayItems.length"
          title="该信息类型暂无启用字段"
        ></t-empty>
      </t-card>
    </t-loading>

    <!-- 图片大图预览（单图打开，避免受控 index 与内部翻页互抢状态）。
         viewer 仅由 openPreview 编程式打开，trigger 槽给空占位，
         防止 TDesign 默认触发器在页面底部渲染「图片无法显示/预览」残留 -->
    <t-image-viewer v-model:visible="previewVisible" :images="previewImages">
      <template #trigger>
        <span style="display: none"></span>
      </template>
    </t-image-viewer>
  </div>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../api/client'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'
import { useEntryDisplay } from '../composables/useEntryDisplay'
import { usePermissions } from '../composables/usePermissions'
import { isArchived, lifecycleLabel, lifecycleTheme } from '../utils/typeLifecycle'
import { storedUserId } from '../utils/user'
import FieldValueView from '../components/FieldValueView.vue'

const route = useRoute()
const router = useRouter()

const {
  fields,
  optionsBySet,
  loadFields,
  loadUsers,
  loadUploadNames,
  optionLabel,
  optionLabelPath,
  userName,
  uploadName,
  configOf,
  isTreeSet,
} = useEntryDisplay()

// 当前登录用户 ID（与列表页同口径；编辑按钮按 update 作用域+归属判定，
// 查看范围由服务端强制）
const myId = storedUserId()
const { isOwnAction } = usePermissions()

const loading = ref(false)
const entry = ref(null)
const typeName = ref('')
// 所属信息类型（生命周期：停用仍可编辑历史记录，归档为只读）
const typeInfo = ref(null)
let loadedTypeId = null

const typeArchived = computed(() => isArchived(typeInfo.value))
const ARCHIVED_TIP = '该信息类型已归档，历史记录只读（可查询与导出）'

const canEdit = computed(() =>
  !!entry.value &&
  !typeArchived.value &&
  isOwnAction(entry.value.registry_type_id, 'update', entry.value.created_by, myId))

// ========== 工作流（状态徽标 + 流转按钮） ==========
// transitions 的 allowed 已由后端按当前角色算好（前端只查不算）；
// 归档类型只读，流转同为写操作故不提供入口
const workflow = ref(null)

const stateLabel = (key) =>
  workflow.value?.states.find((s) => s.key === key)?.label || key || ''

const transitionsOf = computed(() => {
  if (!workflow.value || !entry.value || typeArchived.value) return []
  const st = workflow.value.states.find((s) => s.key === entry.value.state)
  if (!st || st.terminal) return []
  return workflow.value.transitions.filter((t) => t.from === entry.value.state && t.allowed)
})

async function doTransition(tr) {
  if (blockIfReadonly()) return
  try {
    await api.post(`/api/entries/${entry.value.id}/transition`, { to: tr.to })
    MessagePlugin.success(`已转至「${stateLabel(tr.to)}」`)
    await load()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 取值辅助 ==========
const rawVal = (f) => (entry.value?.values || {})[String(f.id)]
const isEmptyField = (f) => rawVal(f) == null || rawVal(f) === ''

// ========== 头部显示开关（localStorage 持久化） ==========
const prefBool = (key, fallback) => {
  try {
    const v = localStorage.getItem(key)
    return v == null ? fallback : v === '1'
  } catch {
    return fallback
  }
}
// 提交/更新信息开关：控制「提交信息」「更新信息」是否在 Web 与打印的表格中成行
// （Web 头部信息行常显，不受开关影响；打印态头部不渲染，仅靠表格行输出）
const showSubmitMeta = ref(prefBool('aiformly_detail_show_submit', true))
const showUpdateMeta = ref(prefBool('aiformly_detail_show_update', true))
const hideEmpty = ref(prefBool('aiformly_detail_hide_empty', false))
watch(showSubmitMeta, (v) => localStorage.setItem('aiformly_detail_show_submit', v ? '1' : '0'))
watch(showUpdateMeta, (v) => localStorage.setItem('aiformly_detail_show_update', v ? '1' : '0'))
watch(hideEmpty, (v) => localStorage.setItem('aiformly_detail_hide_empty', v ? '1' : '0'))

// 网格列数（1-4）；旧偏好值为 '1'/'0'，数值化后非法值回退 1
const MAX_COLUMNS = 4
const prefColumns = () => {
  try {
    const n = Number(localStorage.getItem('aiformly_detail_columns'))
    return Number.isInteger(n) && n >= 1 && n <= MAX_COLUMNS ? n : 1
  } catch {
    return 1
  }
}
const columns = ref(prefColumns())
watch(columns, (v) => localStorage.setItem('aiformly_detail_columns', String(v)))

// 独占整行（full_width）：跨满全部列数；config 由服务端规范化补全，严格读值
const detailSpan = (f) =>
  columns.value === 1 ? 1 : configOf(f).full_width === 1 ? columns.value : 1

// ========== 渲染解析器（注入 FieldValueView，共享本页加载的缓存） ==========
// 选项颜色点（服务端 #RRGGBB 校验，此处二次防御后才可入 style）
function optionColor(f, value) {
  const opt = optionsBySet[f.option_set_id]?.byValue[value]
  return opt?.color && /^#[0-9a-fA-F]{6}$/.test(opt.color) ? opt.color : ''
}
const displayResolvers = {
  optionLabel,
  optionLabelPath,
  userName,
  uploadName,
  isTreeSet,
  optionColor,
}

// ========== 图片预览 ==========
const previewVisible = ref(false)
const previewImages = ref([])
const openPreview = (url) => {
  previewImages.value = [url]
  previewVisible.value = true
}

// ========== 打印（打印=PDF：浏览器对话框内「另存为 PDF」） ==========
// beforeprint 进入打印态（标题/头部隐藏，提交·更新信息转表格行，字段过滤/媒体退化）；
// 网格与 Web 一致；打印样式见文件末尾全局 @media print
const printing = ref(false)
const onBeforePrint = () => (printing.value = true)
const onAfterPrint = () => (printing.value = false)
// 打印按钮路径：先同步进入打印态并等重渲染/布局完成，再打开打印对话框。
// 直接 window.print() 时 beforeprint+Vue 异步重渲染存在时序竞态，
// 打印快照可能取到 Web 形态（如视频仍是播放器而非文件名链接）
async function printView() {
  printing.value = true
  await nextTick()
  await new Promise((r) => requestAnimationFrame(r))
  window.print()
}

// ========== 导出 Word（服务端渲染 .doc，打印口径所见即所得） ==========
// 字段集/呈现形态由服务端按 print_visible/print_style 决定；
// 提交/更新信息行、「不显示空字段」、列数跟随当前视图开关与网格设置
const exporting = ref(false)
async function exportDoc() {
  exporting.value = true
  try {
    const meta = [
      showSubmitMeta.value && 'submitted',
      showUpdateMeta.value && 'updated',
    ].filter(Boolean).join(',')
    const params = new URLSearchParams({
      meta,
      empty: hideEmpty.value ? 'hide' : 'show',
      col: String(columns.value),
    })
    const res = await fetch(`/api/entries/${entry.value.id}/export/doc?${params}`, {
      credentials: 'same-origin',
    })
    if (!res.ok) {
      const data = await res.json().catch(() => ({}))
      throw new Error(data.error || '导出失败')
    }
    // 文件名以后端 Content-Disposition 为唯一真源
    const cd = res.headers.get('Content-Disposition') || ''
    const m = cd.match(/filename\*=UTF-8''([^;\s]+)/)
    const name = m ? decodeURIComponent(m[1]) : `${typeName.value}_序号${entry.value.id}.doc`
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = name
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
    MessagePlugin.success('导出成功')
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    exporting.value = false
  }
}

// 展示字段集：打印态仅含 print_visible=1 的字段；「不显示空字段」对 Web/打印统一生效
const displayFields = computed(() => {
  const base = printing.value
    ? fields.value.filter((f) => configOf(f).print_visible === 1)
    : fields.value
  return hideEmpty.value ? base.filter((f) => !isEmptyField(f)) : base
})

// 展示条目：字段行在前，「提交信息」「更新信息」行置底且独占整行（Web 与打印一致）；
// 打印态字段仅含 print_visible=1，「不显示空字段」对两者统一生效
const displayItems = computed(() => {
  const meta = []
  if (showSubmitMeta.value && entry.value) meta.push({ kind: 'submit' })
  if (showUpdateMeta.value && entry.value) meta.push({ kind: 'update' })
  return [...displayFields.value.map((f) => ({ kind: 'field', field: f })), ...meta]
})
const itemLabel = (item) =>
  item.kind === 'field' ? item.field.name : item.kind === 'submit' ? '提交信息' : '更新信息'

// ========== 数据加载 ==========
async function load() {
  const typeId = Number(route.params.typeId)
  const id = Number(route.params.id)
  loading.value = true
  try {
    // 先取记录：URL 类型与记录实际类型不符（如手改链接/类型不存在）→ 重定向到正确类型
    const detail = await api.get(`/api/entries/${id}`)
    if (detail.registry_type_id !== typeId) {
      router.replace(`/registry/${detail.registry_type_id}/entry/${detail.id}`)
      return
    }
    if (loadedTypeId !== typeId) {
      const [, , types] = await Promise.all([loadFields(typeId), loadUsers(), api.get('/api/registry-types')])
      typeInfo.value = types.find((t) => t.id === typeId) || null
      typeName.value = typeInfo.value?.name || `类型#${typeId}`
      loadedTypeId = typeId
    }
    entry.value = detail
    // 工作流定义与记录无关（按类型加载）；类型复用但记录切换时也要刷新（新记录状态可能不同）
    if (!workflow.value) {
      try {
        workflow.value = await api.get(`/api/registry-types/${typeId}/workflow`)
      } catch {
        workflow.value = null // 未启用工作流（404）
      }
    }
    await loadUploadNames([detail])
  } catch (err) {
    // 404（记录不存在）/ 403（view 作用域 own 且非本人记录）→ 提示后回列表
    MessagePlugin.error(err.message)
    router.replace(`/registry/${typeId}`)
  } finally {
    loading.value = false
  }
}

const goBack = () => router.push(`/registry/${route.params.typeId}`)
const goEdit = () => router.push({ path: `/registry/${route.params.typeId}`, query: { edit: entry.value.id } })

onMounted(() => {
  load()
  window.addEventListener('beforeprint', onBeforePrint)
  window.addEventListener('afterprint', onAfterPrint)
})

// 详情页间跳转（类型纠正 replace、上下条切换）时组件复用，按路由参数重载
watch(
  () => [route.params.typeId, route.params.id],
  ([typeId, id], [oldTypeId]) => {
    if (typeId !== oldTypeId) {
      loadedTypeId = null
      workflow.value = null // 类型变更后重载工作流定义
    }
    if (typeId && id) load()
  },
)

onBeforeUnmount(() => {
  window.removeEventListener('beforeprint', onBeforePrint)
  window.removeEventListener('afterprint', onAfterPrint)
})
</script>

<style scoped>
/* 自定义样式一律使用 TDesign 主题变量，浅色/深色模式自动跟随；
   字段值渲染样式在 FieldValueView 组件内 */
.entry-detail {
  min-height: 200px;
}
.detail-card {
  max-width: 1100px;
  margin: 0 auto;
}
.detail-headline {
  min-width: 0;
}
.detail-controls {
  display: flex;
  justify-content: flex-end;
  margin-bottom: var(--td-comp-margin-s);
}
.detail-title {
  font: var(--td-font-body-large);
  font-weight: 600;
  color: var(--td-text-color-primary);
}
/* 工作流状态徽标（标题行内联）：软色底主色字，打印隐藏 */
.state-badge {
  display: inline-block;
  margin-left: var(--td-comp-margin-s);
  padding: 1px 10px;
  border-radius: var(--td-radius-medium);
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
  font: var(--td-font-body-small);
  font-weight: 400;
  vertical-align: 2px;
}
.detail-meta {
  margin-top: var(--td-comp-margin-xs);
  font: var(--td-font-body-small);
  color: var(--td-text-color-secondary);
  /* 分段 flex 排布：窄屏整段换行，不再把「更新时间」等标签折断 */
  display: flex;
  flex-wrap: wrap;
  column-gap: var(--td-comp-margin-l);
  row-gap: 2px;
}
</style>

<!-- 打印样式必须全局（需隐藏布局层 chrome），固定白底黑字：纸面/PDF 是固定白色介质 -->
<style>
@media print {
  /* 只打印信息数据：整树不可见，仅详情卡片子树可见（不受布局结构/主题影响）；
     布局 chrome 再叠加 display:none 移出排版流，避免产生空白页 */
  body * {
    visibility: hidden !important;
  }
  .entry-detail,
  .entry-detail * {
    visibility: visible !important;
  }
  .t-header,
  .t-aside,
  .t-footer,
  .page-footer,
  .license-banner,
  .t-image-viewer,
  .entry-detail .t-card__header,
  .entry-detail .detail-controls {
    display: none !important;
  }
  .entry-detail {
    position: absolute;
    left: 0;
    top: 0;
    width: 100%;
    background: #fff;
  }
  body {
    background: #fff !important;
  }
  .detail-card {
    max-width: none !important;
    border: none !important;
    box-shadow: none !important;
  }
  /* 详情页子树内重置为浅色（深色模式打印仍白底黑字），仅覆盖页面所用的 TDesign 变量 */
  .entry-detail {
    --td-text-color-primary: #171717;
    --td-text-color-secondary: #444;
    --td-text-color-placeholder: #888;
    --td-text-color-anti: #fff;
    --td-bg-color-container: #fff;
    --td-bg-color-container-hover: #f5f5f5;
    --td-bg-color-page: #fff;
    --td-bg-color-secondarycontainer: #fafafa;
    --td-component-stroke: #d9d9d9;
    --td-component-border: #dcdcdc;
    --td-border-level-1-color: #e7e7e7;
    --td-brand-color: #0052d9;
    --td-success-color: #2ba471;
    --td-success-color-2: #e3f9e9;
  }
}
</style>
