<template>
  <span v-if="isEmpty">—</span>

  <!-- 导出（Excel 单元格文本口径，与后端 labeler.display 同规则） -->
  <template v-else-if="mode === 'export'">
    <span
      v-if="field.field_type === 'color' && cfg.export_style === 'fill'"
      class="color-cell"
    >
      <i class="color-swatch" :style="{ background: safeColor(raw) || 'var(--td-bg-color-component-disabled)' }"></i>
      {{ raw }}
    </span>
    <span v-else>{{ exportText }}</span>
  </template>

  <!-- Web 详情 / 打印 PDF（打印态按 print_style 退化） -->
  <template v-else>
    <!-- 是否：打印用纯文本（标签边框在纸面上是噪声） -->
    <span v-if="field.field_type === 'switch' && mode === 'print'">{{ raw === '1' ? '是' : '否' }}</span>
    <t-tag
      v-else-if="field.field_type === 'switch'"
      :theme="raw === '1' ? 'success' : 'default'"
      variant="light"
    >{{ raw === '1' ? '是' : '否' }}</t-tag>

    <!-- 评分：文本（默认，纸面不失真）或星级 -->
    <span v-else-if="field.field_type === 'rate' && mode === 'print' && cfg.print_style === 'text'">{{ rateText }}</span>
    <t-rate
      v-else-if="field.field_type === 'rate'"
      :value="Number(raw)"
      :count="Number(cfg.max) || 5"
      :allow-half="cfg.allow_half === 1"
      disabled
    />

    <!-- 颜色：打印纯 HEX（省墨）或色块 + HEX -->
    <span v-else-if="field.field_type === 'color' && mode === 'print' && cfg.print_style === 'text'">{{ raw }}</span>
    <span v-else-if="field.field_type === 'color'" class="color-cell">
      <i class="color-swatch" :style="{ background: safeColor(raw) || 'var(--td-bg-color-component-disabled)' }"></i>
      {{ raw }}
    </span>

    <!-- 单选（选项集 kind 决定标签/路径） -->
    <span v-else-if="field.field_type === 'select' && !R.isTreeSet(field)" class="opt-cell">
      <i
        v-if="R.optionColor(field, raw)"
        class="opt-dot"
        :style="{ background: R.optionColor(field, raw) }"
      ></i>{{ R.optionLabel(field.option_set_id, raw) }}
    </span>
    <span v-else-if="field.field_type === 'select'">{{ R.optionLabelPath(field.option_set_id, raw) }}</span>

    <!-- 多选 -->
    <template v-else-if="field.field_type === 'multiselect' && !R.isTreeSet(field)">
      <span v-for="v in splitVal" :key="v" class="opt-cell opt-cell-inline">
        <i
          v-if="R.optionColor(field, v)"
          class="opt-dot"
          :style="{ background: R.optionColor(field, v) }"
        ></i>{{ R.optionLabel(field.option_set_id, v) }}
      </span>
    </template>
    <span v-else-if="field.field_type === 'multiselect'">
      {{ splitVal.map((v) => R.optionLabelPath(field.option_set_id, v)).join('、') }}
    </span>

    <!-- 人员 -->
    <span v-else-if="field.field_type === 'user'">
      {{ splitVal.map(R.userName).join('、') }}
    </span>

    <!-- 链接（仅放行 http/https，防 javascript: 注入；打印纯文本形态除外） -->
    <t-link
      v-else-if="field.field_type === 'url' && !(mode === 'print' && cfg.print_style === 'text') && safeUrl(raw)"
      class="breakable-link"
      :href="safeUrl(raw)"
      target="_blank"
      rel="noopener noreferrer"
      hover="color"
    >{{ raw }}</t-link>
    <span v-else-if="field.field_type === 'url'" class="breakable-link">{{ raw }}</span>
    <t-link
      v-else-if="field.field_type === 'email'"
      class="breakable-link"
      :href="`mailto:${raw}`"
      hover="color"
    >{{ raw }}</t-link>

    <!-- 图片：打印文件名链接形态 -->
    <div v-else-if="field.field_type === 'image' && mode === 'print' && cfg.print_style === 'link'" class="file-list">
      <t-link
        v-for="id in splitVal"
        :key="id"
        :href="R.uploadUrl(id)"
        target="_blank"
        rel="noopener"
        hover="color"
      >{{ R.uploadName(id) }}</t-link>
    </div>
    <!-- 图片（缩略图；仅 Web 可点击预览大图） -->
    <div v-else-if="field.field_type === 'image'" class="img-grid">
      <span
        v-for="id in splitVal"
        :key="id"
        class="img-thumb"
        :style="mode === 'print' ? { cursor: 'default' } : undefined"
        @click="mode === 'web' && emit('preview', R.uploadUrl(id))"
      >
        <t-image :src="R.uploadUrl(id)" fit="cover" shape="round"></t-image>
      </span>
    </div>

    <!-- 上传类打印统一退化为文件名链接（播放器在纸面无意义） -->
    <div v-else-if="mode === 'print' && isUpload" class="file-list">
      <t-link
        v-for="id in splitVal"
        :key="id"
        :href="R.uploadUrl(id)"
        target="_blank"
        rel="noopener"
        hover="color"
      >{{ R.uploadName(id) }}</t-link>
    </div>

    <!-- 视频 / 音频（Web） -->
    <div v-else-if="field.field_type === 'video'" class="media-list">
      <video
        v-for="id in splitVal"
        :key="id"
        :src="R.uploadUrl(id)"
        controls
        preload="metadata"
        class="video-item"
      ></video>
    </div>
    <div v-else-if="field.field_type === 'audio'" class="audio-list">
      <div v-for="id in splitVal" :key="id" class="audio-item">
        <span class="audio-name">{{ R.uploadName(id) }}</span>
        <audio :src="R.uploadUrl(id)" controls preload="metadata"></audio>
      </div>
    </div>

    <!-- 文档 / 压缩包 -->
    <div v-else-if="isUpload" class="file-list">
      <t-link
        v-for="id in splitVal"
        :key="id"
        :href="R.uploadUrl(id)"
        target="_blank"
        rel="noopener"
        hover="color"
      >{{ R.uploadName(id) }}</t-link>
    </div>

    <!-- 富文本（入库时经服务端 bluemonday 净化，可直接渲染；打印可选纯文本） -->
    <div v-else-if="field.field_type === 'richtext' && mode === 'print' && cfg.print_style === 'plain'" class="prewrap">
      {{ plainText }}
    </div>
    <div v-else-if="field.field_type === 'richtext'" class="richtext-view" v-html="raw"></div>

    <!-- 多行文本 -->
    <div v-else-if="field.field_type === 'textarea'" class="prewrap">{{ raw }}</div>

    <!-- 其余文本类 -->
    <span v-else>{{ raw }}</span>
  </template>
</template>

<script setup>
import { computed } from 'vue'

// 字段值展示共享组件：Web 详情页、打印/PDF、导出预览三态同源渲染。
// 打印/导出形态由字段 config（print_style/export_style）驱动，与后端口径一致。
const props = defineProps({
  // 字段定义（至少含 id/field_type/config/option_set_id）
  field: { type: Object, required: true },
  // 存储值（entry_values.value 原文）
  value: { type: [String, Number], default: '' },
  // web：交互态；print：打印/PDF 退化态；export：Excel 单元格文本态
  mode: { type: String, default: 'web' },
  // 展示解析器（选项/人员/上传名/地址）；父组件注入自身缓存实例，
  // 预览场景注入示意值。未注入的键用兜底实现。
  resolvers: { type: Object, default: () => ({}) },
})

const emit = defineEmits(['preview'])

const R = computed(() => ({
  optionLabel: (setId, v) => v,
  optionLabelPath: (setId, v) => v,
  userName: (id) => `#${id}`,
  uploadName: (id) => `文件#${id}`,
  uploadUrl: (id) => `/api/uploads/${id}/content`,
  isTreeSet: () => false,
  optionColor: () => '',
  ...props.resolvers,
}))

const raw = computed(() => (props.value == null ? '' : String(props.value)))
const cfg = computed(() => props.field.config || {})
const isEmpty = computed(() => props.value == null || props.value === '')
const splitVal = computed(() =>
  String(props.value ?? '').split(',').filter((v) => v !== ''),
)
const UPLOAD_TYPES = ['image', 'video', 'audio', 'document', 'archive']
const isUpload = computed(() => UPLOAD_TYPES.includes(props.field.field_type))

const safeColor = (c) => (/^#[0-9a-fA-F]{6}$/.test(String(c)) ? c : '')
const safeUrl = (u) => (/^https?:\/\//i.test(String(u)) ? String(u) : '')

const rateText = computed(
  () => `${Number(props.value)} / ${Number(cfg.value.max) || 5}`,
)

// 去标签纯文本（富文本打印纯文本/导出口径，与后端 labeler 一致）
const plainText = computed(() => {
  const text = raw.value.replace(/<[^>]*>/g, ' ')
  return text.trim().replace(/\s+/g, ' ')
})

// 导出单元格文本（labeler.display 口径）
const exportText = computed(() => {
  if (isEmpty.value) return ''
  const f = props.field
  switch (true) {
    case f.field_type === 'user':
      return splitVal.value.map((id) => R.value.userName(id)).join('、')
    case isUpload.value:
      return splitVal.value.map((id) => R.value.uploadName(id)).join('、')
    case !!f.option_set_id:
      return splitVal.value
        .map((v) =>
          R.value.isTreeSet(f)
            ? R.value.optionLabelPath(f.option_set_id, v)
            : R.value.optionLabel(f.option_set_id, v),
        )
        .join('、')
    case f.field_type === 'switch':
      return raw.value === '1' ? '是' : '否'
    case f.field_type === 'daterange' || f.field_type === 'timerange': {
      const parts = raw.value.split(',')
      return parts.length === 2 ? `${parts[0]} ~ ${parts[1]}` : raw.value
    }
    default:
      return raw.value
  }
})
</script>

<style scoped>
/* 自定义样式一律使用 TDesign 主题变量，浅色/深色模式自动跟随 */
/* 长 URL/邮箱在描述表格窄单元格内断行，不顶出边缘 */
.breakable-link {
  word-break: break-all;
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
