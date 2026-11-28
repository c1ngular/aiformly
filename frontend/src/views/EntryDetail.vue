<template>
  <div class="entry-detail">
    <t-loading :loading="loading" show-overlay>
      <t-card v-if="entry" class="detail-card" :bordered="true">
        <template #header>
          <div class="detail-header">
            <div v-if="showTitle || showMeta">
              <div v-if="showTitle" class="detail-title">{{ typeName }} · 记录 #{{ entry.id }}</div>
              <div v-if="showMeta" class="detail-meta">
                提交人：{{ entry.created_by_name }}　提交时间：{{ entry.created_at }}　
                更新人：{{ entry.updated_by_name }}　更新时间：{{ entry.updated_at }}
              </div>
            </div>
            <!-- 头部操作区：开关与按钮同行等高（均 medium），整体固定右侧；打印时隐藏 -->
            <div class="detail-side">
              <t-space size="small" align="center" class="detail-actions">
                <span class="toggle-item">
                  <t-switch v-model="showTitle"></t-switch>
                  <span class="toggle-label">标题</span>
                </span>
                <span class="toggle-item">
                  <t-switch v-model="showMeta"></t-switch>
                  <span class="toggle-label">提交信息</span>
                </span>
                <span class="toggle-item">
                  <t-switch v-model="twoColumns" :custom-value="[2, 1]"></t-switch>
                  <span class="toggle-label">双列</span>
                </span>
                <t-divider layout="vertical"></t-divider>
                <t-button variant="outline" @click="goBack">返回</t-button>
                <t-tooltip
                  v-if="canEdit"
                  content="授权已过期，系统为只读模式"
                  :disabled="!licenseReadonly"
                >
                  <t-button
                    theme="primary"
                    variant="outline"
                    :disabled="licenseReadonly"
                    @click="goEdit"
                  >编辑</t-button>
                </t-tooltip>
                <t-button variant="outline" @click="printView">打印</t-button>
              </t-space>
            </div>
          </div>
        </template>

        <!-- 列数可选（双列开启时空洞由宽字段 span 补齐；打印固定单列）；
             固定布局 + 固定标签列宽保证各行列宽一致 -->
        <t-descriptions
          :column="printing ? 1 : twoColumns"
          bordered
          table-layout="fixed"
          :label-style="{ width: '160px' }"
        >
          <t-descriptions-item
            v-for="f in printFields"
            :key="f.id"
            :label="f.name"
            :span="detailSpan(f)"
          >
            <!-- 空值统一占位 -->
            <span v-if="isEmpty(f)">—</span>

            <!-- 是否：打印用纯文本（标签边框在纸面上是噪声） -->
            <span v-else-if="f.field_type === 'switch' && printing">{{ rawVal(f) === '1' ? '是' : '否' }}</span>
            <t-tag
              v-else-if="f.field_type === 'switch'"
              :theme="rawVal(f) === '1' ? 'success' : 'default'"
              variant="light"
            >{{ rawVal(f) === '1' ? '是' : '否' }}</t-tag>

            <!-- 评分：打印用文本（灰色半星打印失真且丢精度） -->
            <span v-else-if="f.field_type === 'rate' && printing">{{ rateText(f) }}</span>
            <!-- 评分（组件无 readonly，disabled 呈现只读态） -->
            <t-rate
              v-else-if="f.field_type === 'rate'"
              :value="Number(rawVal(f))"
              :count="Number(configOf(f).max) || 5"
              :allow-half="configOf(f).allow_half === 1"
              disabled
            />

            <!-- 颜色（数据色：仅渲染经 #RRGGBB 校验的值） -->
            <span v-else-if="f.field_type === 'color'" class="color-cell">
              <i class="color-swatch" :style="{ background: safeColor(rawVal(f)) || 'var(--td-bg-color-component-disabled)' }"></i>
              {{ rawVal(f) }}
            </span>

            <!-- 单选（选项集 kind 决定标签/路径） -->
            <span v-else-if="f.field_type === 'select' && !isTreeSet(f)" class="opt-cell">
              <i
                v-if="optionColor(f, rawVal(f))"
                class="opt-dot"
                :style="{ background: optionColor(f, rawVal(f)) }"
              ></i>{{ optionLabel(f.option_set_id, rawVal(f)) }}
            </span>
            <span v-else-if="f.field_type === 'select'">{{ optionLabelPath(f.option_set_id, rawVal(f)) }}</span>

            <!-- 多选 -->
            <template v-else-if="f.field_type === 'multiselect' && !isTreeSet(f)">
              <span v-for="v in splitVal(f)" :key="v" class="opt-cell opt-cell-inline">
                <i
                  v-if="optionColor(f, v)"
                  class="opt-dot"
                  :style="{ background: optionColor(f, v) }"
                ></i>{{ optionLabel(f.option_set_id, v) }}
              </span>
            </template>
            <span v-else-if="f.field_type === 'multiselect'">
              {{ splitVal(f).map((v) => optionLabelPath(f.option_set_id, v)).join('、') }}
            </span>

            <!-- 人员 -->
            <span v-else-if="f.field_type === 'user'">
              {{ splitVal(f).map(userName).join('、') }}
            </span>

            <!-- 链接（仅放行 http/https，防 javascript: 注入） -->
            <t-link
              v-else-if="f.field_type === 'url' && safeUrl(rawVal(f))"
              :href="safeUrl(rawVal(f))"
              target="_blank"
              rel="noopener noreferrer"
              hover="color"
            >{{ rawVal(f) }}</t-link>
            <span v-else-if="f.field_type === 'url'">{{ rawVal(f) }}</span>
            <t-link
              v-else-if="f.field_type === 'email'"
              :href="`mailto:${rawVal(f)}`"
              hover="color"
            >{{ rawVal(f) }}</t-link>

            <!-- 图片（缩略图 + 单图预览大图） -->
            <div v-else-if="f.field_type === 'image'" class="img-grid">
              <span
                v-for="id in uploadIds(f)"
                :key="id"
                class="img-thumb"
                @click="openPreview(uploadUrl(id))"
              >
                <t-image :src="uploadUrl(id)" fit="cover" shape="round"></t-image>
              </span>
            </div>

            <!-- 上传类打印统一退化为文件名链接（播放器在纸面无意义；图片保留缩略图） -->
            <div v-else-if="printing && isUpload(f)" class="file-list">
              <t-link
                v-for="id in uploadIds(f)"
                :key="id"
                :href="uploadUrl(id)"
                target="_blank"
                rel="noopener"
                hover="color"
              >{{ uploadName(id) }}</t-link>
            </div>

            <!-- 视频 / 音频 -->
            <div v-else-if="f.field_type === 'video'" class="media-list">
              <video
                v-for="id in uploadIds(f)"
                :key="id"
                :src="uploadUrl(id)"
                controls
                preload="metadata"
                class="video-item"
              ></video>
            </div>
            <div v-else-if="f.field_type === 'audio'" class="audio-list">
              <div v-for="id in uploadIds(f)" :key="id" class="audio-item">
                <span class="audio-name">{{ uploadName(id) }}</span>
                <audio :src="uploadUrl(id)" controls preload="metadata"></audio>
              </div>
            </div>

            <!-- 文档 / 压缩包 -->
            <div v-else-if="isUpload(f)" class="file-list">
              <t-link
                v-for="id in uploadIds(f)"
                :key="id"
                :href="uploadUrl(id)"
                target="_blank"
                rel="noopener"
                hover="color"
              >{{ uploadName(id) }}</t-link>
            </div>

            <!-- 富文本（入库时经服务端 bluemonday 净化，可直接渲染） -->
            <div v-else-if="f.field_type === 'richtext'" class="richtext-view" v-html="rawVal(f)"></div>

            <!-- 多行文本 -->
            <div v-else-if="f.field_type === 'textarea'" class="prewrap">{{ rawVal(f) }}</div>

            <!-- 其余文本类 -->
            <span v-else>{{ rawVal(f) }}</span>
          </t-descriptions-item>
        </t-descriptions>
        <t-empty v-if="!fields.length" description="该信息类型暂无启用字段"></t-empty>
      </t-card>
    </t-loading>

    <!-- 图片大图预览（单图打开，避免受控 index 与内部翻页互抢状态） -->
    <t-image-viewer v-model:visible="previewVisible" :images="previewImages"></t-image-viewer>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import api from '../api/client'
import { licenseReadonly } from '../api/license'
import { useEntryDisplay } from '../composables/useEntryDisplay'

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
  isUpload,
} = useEntryDisplay()

// 当前登录用户（与列表页同口径；仅用于编辑按钮显隐，查看范围由服务端强制）
const myRole = (() => {
  try {
    return JSON.parse(localStorage.getItem('aiformly_user') || '{}').role || 'normal'
  } catch {
    return 'normal'
  }
})()
const myId = (() => {
  try {
    return JSON.parse(localStorage.getItem('aiformly_user') || '{}').id
  } catch {
    return null
  }
})()
const canManageAll = computed(() => myRole === 'admin' || myRole === 'superadmin')

const loading = ref(false)
const entry = ref(null)
const typeName = ref('')
let loadedTypeId = null

const canEdit = computed(() => !!entry.value && (canManageAll.value || entry.value.created_by === myId))

// ========== 取值辅助 ==========
const rawVal = (f) => (entry.value?.values || {})[String(f.id)]
const isEmpty = (f) => rawVal(f) == null || rawVal(f) === ''
const splitVal = (f) => String(rawVal(f)).split(',').filter((v) => v !== '')
const uploadIds = (f) => splitVal(f)
const uploadUrl = (id) => `/api/uploads/${id}/content`

// ========== 头部显示开关（localStorage 持久化，标题/提交信息独立控制） ==========
const pref = (key, fallback) => {
  try {
    const v = localStorage.getItem(key)
    return v == null ? fallback : v === '1'
  } catch {
    return fallback
  }
}
const showTitle = ref(pref('aiformly_detail_show_title', true))
const showMeta = ref(pref('aiformly_detail_show_meta', true))
watch(showTitle, (v) => localStorage.setItem('aiformly_detail_show_title', v ? '1' : '0'))
watch(showMeta, (v) => localStorage.setItem('aiformly_detail_show_meta', v ? '1' : '0'))
// 网格双列开关（custom-value [2,1]，值本身即列数 2/1；打印固定单列）
const twoColumns = ref(pref('aiformly_detail_columns', false) ? 2 : 1)
watch(twoColumns, (v) => localStorage.setItem('aiformly_detail_columns', v === 2 ? '1' : '0'))

// 双列整行宽度：字段配置 full_width 优先（存量字段缺省时按类型默认适配，
// 与后端 wideByDefault 一致）；单列/打印一律 1
const TYPE_FULL_WIDTH = ['richtext', 'textarea', 'image', 'video', 'audio', 'document', 'archive']
const detailSpan = (f) => {
  if (printing.value || twoColumns.value === 1) return 1
  const cfg = configOf(f)
  const fw =
    cfg.full_width !== undefined ? cfg.full_width === 1 : TYPE_FULL_WIDTH.includes(f.field_type)
  return fw ? 2 : 1
}

// 选项颜色点（服务端 #RRGGBB 校验，此处二次防御后才可入 style）
function optionColor(f, value) {
  const opt = optionsBySet[f.option_set_id]?.byValue[value]
  return opt?.color && /^#[0-9a-fA-F]{6}$/.test(opt.color) ? opt.color : ''
}

const safeColor = (c) => (/^#[0-9a-fA-F]{6}$/.test(String(c)) ? c : '')
const safeUrl = (u) => (/^https?:\/\//i.test(String(u)) ? String(u) : '')

// ========== 图片预览 ==========
const previewVisible = ref(false)
const previewImages = ref([])
const openPreview = (url) => {
  previewImages.value = [url]
  previewVisible.value = true
}

// ========== 打印（打印=PDF：浏览器对话框内「另存为 PDF」） ==========
// beforeprint 进入打印态（字段过滤/媒体退化；网格本就单列）；打印样式见文件末尾全局 @media print
const printing = ref(false)
const onBeforePrint = () => (printing.value = true)
const onAfterPrint = () => (printing.value = false)
const printView = () => window.print()

// 打印字段集：仅含「打印时可见」开启的字段（字段配置 print_visible，缺省视为可见）；
// Web 视图始终展示全部字段
const printVisible = (f) => configOf(f).print_visible !== 0
const printFields = computed(() =>
  printing.value ? fields.value.filter(printVisible) : fields.value,
)
// 评分打印文本（灰色半星在纸面失真且丢精度）
const rateText = (f) => `${Number(rawVal(f))} / ${Number(configOf(f).max) || 5}`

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
      typeName.value = types.find((t) => t.id === typeId)?.name || `类型#${typeId}`
      loadedTypeId = typeId
    }
    entry.value = detail
    await loadUploadNames([detail])
  } catch (err) {
    // 404（记录不存在）/ 403（entries_visibility=own 非本人记录）→ 提示后回列表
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
    if (typeId !== oldTypeId) loadedTypeId = null
    if (typeId && id) load()
  },
)

onBeforeUnmount(() => {
  window.removeEventListener('beforeprint', onBeforePrint)
  window.removeEventListener('afterprint', onAfterPrint)
})
</script>

<style scoped>
/* 自定义样式一律使用 TDesign 主题变量，浅色/深色模式自动跟随 */
.entry-detail {
  min-height: 200px;
}
.detail-card {
  max-width: 1100px;
  margin: 0 auto;
}
.detail-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--td-comp-margin-l);
}
.detail-side {
  display: flex;
  align-items: center;
  flex-shrink: 0;
}
.toggle-item {
  display: inline-flex;
  align-items: center;
  gap: var(--td-comp-margin-xs);
}
.toggle-label {
  font: var(--td-font-body-small);
  color: var(--td-text-color-secondary);
  user-select: none;
}
.detail-title {
  font: var(--td-font-body-large);
  font-weight: 600;
  color: var(--td-text-color-primary);
}
.detail-meta {
  margin-top: var(--td-comp-margin-s);
  font: var(--td-font-body-small);
  color: var(--td-text-color-secondary);
}
.opt-cell {
  display: inline-flex;
  align-items: center;
  gap: var(--td-comp-margin-xs);
  margin-right: var(--td-comp-margin-s);
}
.opt-cell:last-child {
  margin-right: 0;
}
.opt-dot {
  display: inline-block;
  width: 10px;
  height: 10px;
  border-radius: var(--radius-small);
  border: 1px solid var(--td-component-stroke);
}
.color-cell {
  display: inline-flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
}
.color-swatch {
  display: inline-block;
  width: 14px;
  height: 14px;
  border-radius: var(--radius-small);
  border: 1px solid var(--td-component-stroke);
}
.img-grid {
  display: flex;
  flex-wrap: wrap;
  gap: var(--td-comp-margin-s);
}
.img-thumb {
  width: 96px;
  height: 96px;
  cursor: zoom-in;
  display: inline-block;
}
.media-list {
  display: flex;
  flex-direction: column;
  gap: var(--td-comp-margin-s);
}
.video-item {
  max-width: 480px;
  width: 100%;
  border-radius: var(--radius-medium);
}
.audio-list {
  display: flex;
  flex-direction: column;
  gap: var(--td-comp-margin-s);
}
.audio-item {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
  flex-wrap: wrap;
}
.audio-name {
  min-width: 120px;
  color: var(--td-text-color-primary);
}
.file-list {
  display: flex;
  flex-direction: column;
  gap: var(--td-comp-margin-xs);
  align-items: flex-start;
}
.richtext-view {
  border: 1px solid var(--td-component-stroke);
  border-radius: var(--radius-medium);
  padding: var(--td-comp-paddingTB-s) var(--td-comp-paddingLR-s);
  background: var(--td-bg-color-container);
}
/* 富文本内容样式继承正文排版 */
.richtext-view :deep(p) {
  margin: 0 0 var(--td-comp-margin-s);
}
.richtext-view :deep(p:last-child) {
  margin-bottom: 0;
}
.richtext-view :deep(img) {
  max-width: 100%;
}
.prewrap {
  white-space: pre-wrap;
  word-break: break-word;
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
  .entry-detail .detail-side {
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
