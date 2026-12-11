<template>
  <div class="page-container">
    <t-card>
      <template #title>
        <t-space size="small" align="center">
          <span>{{ activeTypeName }}</span>
          <t-tag v-if="activeType && !activeType.enabled" :theme="lifecycleTheme(activeType)" variant="light">
            {{ lifecycleLabel(activeType) }}
          </t-tag>
        </t-space>
      </template>
      <template #actions>
        <t-space size="small">
          <t-tooltip
            :content="licenseReadonly ? LICENSE_READONLY_TIP : typeArchived ? ARCHIVED_TIP : '没有删除该类型信息数据的权限'"
            :disabled="!licenseReadonly && !typeArchived && canOnType(activeTypeId, 'delete')"
          >
            <t-button
              variant="outline"
              theme="danger"
              :disabled="licenseReadonly || typeArchived || !canOnType(activeTypeId, 'delete') || !selectedRowKeys.length"
              @click="batchDeleteVisible = true"
            >
              <template #icon><DeleteIcon /></template>
              批量删除{{ selectedRowKeys.length ? `（${selectedRowKeys.length}）` : '' }}
            </t-button>
          </t-tooltip>
          <t-tooltip
            content="没有导出该类型信息数据的权限"
            :disabled="canOnType(activeTypeId, 'export')"
          >
            <t-button
              variant="outline"
              :disabled="!canOnType(activeTypeId, 'export')"
              @click="openExport"
            >
              <template #icon><DownloadIcon /></template>
              导出 Excel
            </t-button>
          </t-tooltip>
          <t-tooltip
            :content="licenseReadonly
              ? LICENSE_READONLY_TIP
              : typeArchived
                ? ARCHIVED_TIP
                : !typeCreatable
                  ? '该信息类型已停用，不能新增填报（历史记录仍可查看与编辑）'
                  : '没有填报该类型信息数据的权限'"
            :disabled="!licenseReadonly && !typeArchived && typeCreatable && canOnType(activeTypeId, 'create')"
          >
            <t-button
              theme="primary"
              :disabled="licenseReadonly || typeArchived || !typeCreatable || !canOnType(activeTypeId, 'create')"
              @click="openCreate"
            >
              <template #icon><AddIcon /></template>
              新增填报
            </t-button>
          </t-tooltip>
        </t-space>
      </template>

      <!-- 筛选栏 -->
      <div class="filter-bar">
        <t-input v-model="filters.q" clearable placeholder="关键字（文本类字段）" style="width: 220px" />
        <t-date-picker v-model="filters.from" clearable placeholder="起始日期" style="width: 150px" />
        <t-date-picker v-model="filters.to" clearable placeholder="截止日期" style="width: 150px" />
        <t-select
          v-if="canFilterByCreator"
          v-model="filters.created_by"
          clearable
          filterable
          :options="userChoices"
          placeholder="创建者"
          style="width: 150px"
        />
        <t-select
          v-if="activeWorkflow"
          v-model="filters.state"
          clearable
          :options="stateChoices"
          placeholder="状态"
          style="width: 130px"
        />
        <template v-for="f in filterableFields" :key="f.id">
          <!-- 平铺集合 → 普通下拉；树形集合 → 级联/树选择（仅叶子可选，与填报输入语义一致） -->
          <t-select
            v-if="f.field_type === 'select' && !isTreeSet(f)"
            v-model="filters.fields[f.id]"
            clearable
            :options="enabledOptionChoices(f)"
            :placeholder="f.name"
            style="width: 150px"
          />
          <t-cascader
            v-else-if="f.field_type === 'select'"
            v-model="filters.fields[f.id]"
            clearable
            :check-strictly="anyNodeSelectable(f)"
            :options="treeChoices(f)"
            :placeholder="f.name"
            style="width: 150px"
          />
          <t-select
            v-else-if="f.field_type === 'multiselect' && !isTreeSet(f)"
            v-model="filters.fields[f.id]"
            clearable
            multiple
            :min-collapsed-num="2"
            :options="enabledOptionChoices(f)"
            :placeholder="f.name"
            style="width: 200px"
          />
          <t-tree-select
            v-else
            v-model="filters.fields[f.id]"
            clearable
            multiple
            :min-collapsed-num="2"
            :data="treeChoices(f)"
            :tree-props="{ keys: { label: 'label', value: 'value', children: 'children' }, checkStrictly: anyNodeSelectable(f) }"
            :placeholder="f.name"
            style="width: 200px"
          />
        </template>
        <t-button variant="outline" @click="resetFilters">重置</t-button>
      </div>

      <t-table
        :data="entries"
        :columns="columns"
        row-key="id"
        :loading="loading"
        :pagination="pagination"
        :selected-row-keys="selectedRowKeys"
        :sort="sortState"
        @select-change="(keys) => (selectedRowKeys = keys)"
        @sort-change="onSortChange"
        hover
        stripe
        max-height="600"
      >
        <template #op="{ row }">
          <t-space size="small">
            <t-link theme="default" hover="color" @click="goDetail(row)">详情</t-link>
            <t-tooltip
              v-for="tr in transitionsFrom(row)"
              :key="tr.to"
              :content="LICENSE_READONLY_TIP"
              :disabled="!licenseReadonly"
            >
              <t-link
                theme="primary"
                hover="color"
                :disabled="licenseReadonly"
                @click="doTransition(row, tr)"
              >{{ tr.label }}</t-link>
            </t-tooltip>
            <t-tooltip
              v-if="rowEditable(row)"
              :content="LICENSE_READONLY_TIP"
              :disabled="!licenseReadonly"
            >
              <t-link
                theme="primary"
                hover="color"
                :disabled="licenseReadonly"
                @click="openEdit(row)"
              >编辑</t-link>
            </t-tooltip>
            <t-popconfirm
              v-if="rowDeletable(row) && !licenseReadonly"
              theme="danger"
              :content="`确定删除「${entryLabel(row)}」吗？删除后不可恢复。`"
              :confirm-btn="{ content: '删除', theme: 'danger' }"
              @confirm="deleteEntry(row)"
            >
              <t-link theme="danger" hover="color">删除</t-link>
            </t-popconfirm>
            <t-tooltip v-else-if="rowDeletable(row)" :content="LICENSE_READONLY_TIP">
              <t-link theme="danger" hover="color" disabled>删除</t-link>
            </t-tooltip>
          </t-space>
        </template>
        <template #empty>
          <t-empty :title="activeTypeId ? '暂无信息记录' : '请先在「信息类型」中创建类型'" />
        </template>
      </t-table>
    </t-card>

    <!-- 导出 Excel 对话框 -->
    <t-dialog
      v-model:visible="exportVisible"
      header="导出 Excel"
      width="520px"
      :confirm-btn="{ content: '导出', theme: 'primary', loading: exporting }"
      :cancel-btn="{ content: '取消' }"
      @confirm="doExport"
    >
      <t-form label-width="90px">
        <t-form-item label="导出范围">
          <t-radio-group v-model="exportForm.scope">
            <t-tooltip content="先在列表中勾选记录" :disabled="selectedRowKeys.length > 0">
              <t-radio value="selected" :disabled="!selectedRowKeys.length">
                勾选的记录（{{ selectedRowKeys.length }} 条）
              </t-radio>
            </t-tooltip>
            <t-radio value="filtered">当前筛选结果全部（{{ total }} 条）</t-radio>
          </t-radio-group>
        </t-form-item>
        <t-form-item label="导出字段">
          <t-select
            v-model="exportForm.fields"
            :options="fields.map((f) => ({ value: f.id, label: f.name }))"
            multiple
            :min-collapsed-num="4"
            placeholder="选择要导出的字段"
          />
          <span class="export-fields-hint">默认按字段导出设置（导出时可见）预选，可手动调整</span>
        </t-form-item>
        <t-form-item label="序号列">
          <t-switch v-model="exportForm.include_id" :label="['包含', '不包含']" />
          <span class="export-system-hint">首列输出记录序号，可回溯详情</span>
        </t-form-item>
        <t-form-item label="提交信息">
          <t-switch v-model="exportForm.include_created" :label="['包含', '不包含']" />
          <span class="export-system-hint">提交人、提交时间</span>
        </t-form-item>
        <t-form-item label="更新信息">
          <t-switch v-model="exportForm.include_updated" :label="['包含', '不包含']" />
          <span class="export-system-hint">更新人、更新时间</span>
        </t-form-item>
        <t-form-item label="文件名">
          <t-input v-model="exportForm.filename" clearable placeholder="默认按类型名 + 时间生成" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 批量删除确认 -->
    <t-dialog
      v-model:visible="batchDeleteVisible"
      header="批量删除确认"
      theme="danger"
      :confirm-btn="{ content: '删除', theme: 'danger', loading: batchDeleting }"
      :cancel-btn="{ content: '取消' }"
      @confirm="doBatchDelete"
    >
      <span>
        将删除勾选的 {{ selectedRowKeys.length }} 条信息记录，删除后不可恢复，确定继续吗？
      </span>
    </t-dialog>

    <!-- 新增/编辑抽屉 -->
    <t-drawer
      :visible="drawerVisible"
      attach="body"
      :header="editingId ? '编辑记录' : '新增填报'"
      size="680px"
      size-draggable
      destroy-on-close
      :footer="true"
      @update:visible="onDrawerVisibleChange"
    >
      <t-form ref="formRef" :data="formModel" :rules="formRules" label-width="90px">
        <t-form-item
          v-for="f in fields"
          :key="f.id"
          v-show="fieldVisible(f)"
          :label="f.name"
          :name="String(f.id)"
          :required-mark="f.required && fieldVisible(f)"
          :help="f.tips || undefined"
        >
          <!-- 文本类 -->
          <t-input
            v-if="['text', 'url', 'email', 'phone', 'landline', 'idcard'].includes(f.field_type)"
            v-model="formModel[f.id]"
            clearable
            :maxlength="Number(configOf(f).max_length) || undefined"
            :placeholder="configOf(f).placeholder || ''"
          />
          <t-textarea
            v-else-if="f.field_type === 'textarea'"
            v-model="formModel[f.id]"
            :autosize="{
              minRows: Number(configOf(f).min_rows) || 3,
              maxRows: Number(configOf(f).max_rows) > 0 ? Number(configOf(f).max_rows) : undefined,
            }"
            :maxlength="Number(configOf(f).max_length) || undefined"
            :placeholder="configOf(f).placeholder || ''"
          />
          <!-- 数字 -->
          <t-input-number
            v-else-if="f.field_type === 'number'"
            v-model="formModel[f.id]"
            :min="configOf(f).min ?? undefined"
            :max="configOf(f).max ?? undefined"
            :precision="configOf(f).decimal_places ?? undefined"
            :step="configOf(f).step || undefined"
            :suffix="configOf(f).suffix || undefined"
            theme="column"
            style="width: 200px"
          />
          <!-- 日期/日期时间 -->
          <t-date-picker
            v-else-if="f.field_type === 'date'"
            v-model="formModel[f.id]"
            clearable
            :presets="presetsOf(f, false)"
            :first-day-of-week="getFirstDayOfWeek()"
            style="width: 200px"
          />
          <t-date-picker
            v-else-if="f.field_type === 'datetime'"
            v-model="formModel[f.id]"
            clearable
            enable-time-picker
            format="YYYY-MM-DD HH:mm:ss"
            :presets="presetsOf(f, false)"
            :first-day-of-week="getFirstDayOfWeek()"
            style="width: 240px"
          />
          <!-- 时间 -->
          <t-time-picker
            v-else-if="f.field_type === 'time'"
            v-model="formModel[f.id]"
            clearable
            :format="configOf(f).with_seconds === 1 ? 'HH:mm:ss' : 'HH:mm'"
            style="width: 160px"
          />
          <!-- 起止区间：值存 "start,end"，双端选择器经 rangeValueOf/setRangeValue 转换 -->
          <t-date-range-picker
            v-else-if="f.field_type === 'daterange'"
            clearable
            :presets="presetsOf(f, true)"
            :first-day-of-week="getFirstDayOfWeek()"
            :value="rangeValueOf(f)"
            @change="(v) => setRangeValue(f, v)"
            style="width: 280px"
          />
          <t-time-range-picker
            v-else-if="f.field_type === 'timerange'"
            clearable
            :format="configOf(f).with_seconds === 1 ? 'HH:mm:ss' : 'HH:mm'"
            :value="rangeValueOf(f)"
            @change="(v) => setRangeValue(f, v)"
            style="width: 240px"
          />
          <!-- 是否 -->
          <t-switch
            v-else-if="f.field_type === 'switch'"
            :value="formModel[f.id] === '1'"
            @change="(v) => (formModel[f.id] = v ? '1' : '0')"
          />
          <!-- 评分 -->
          <t-rate
            v-else-if="f.field_type === 'rate'"
            v-model="formModel[f.id]"
            clearable
            :count="Number(configOf(f).max) || 5"
            :allow-half="configOf(f).allow_half === 1"
          />
          <!-- 颜色 -->
          <t-color-picker
            v-else-if="f.field_type === 'color'"
            v-model="formModel[f.id]"
            clearable
            format="HEX"
            :enable-alpha="false"
          />
          <!-- 单选（选项集 kind 决定平铺/级联；layout=radio 时平铺单选按钮组） -->
          <t-radio-group
            v-else-if="f.field_type === 'select' && !isTreeSet(f) && configOf(f).layout === 'radio'"
            v-model="formModel[f.id]"
          >
            <t-radio v-for="o in enabledOptionChoices(f)" :key="o.value" :value="o.value">{{ o.label }}</t-radio>
          </t-radio-group>
          <t-select
            v-else-if="f.field_type === 'select' && !isTreeSet(f)"
            v-model="formModel[f.id]"
            clearable
            :options="enabledOptionChoices(f)"
          />
          <t-cascader
            v-else-if="f.field_type === 'select'"
            v-model="formModel[f.id]"
            clearable
            :check-strictly="anyNodeSelectable(f)"
            :options="treeChoices(f)"
          />
          <!-- 多选（layout=checkbox 时平铺多选框） -->
          <t-checkbox-group
            v-else-if="f.field_type === 'multiselect' && !isTreeSet(f) && configOf(f).layout === 'checkbox'"
            v-model="formModel[f.id]"
          >
            <t-checkbox v-for="o in enabledOptionChoices(f)" :key="o.value" :value="o.value">{{ o.label }}</t-checkbox>
          </t-checkbox-group>
          <t-select
            v-else-if="f.field_type === 'multiselect' && !isTreeSet(f)"
            v-model="formModel[f.id]"
            clearable
            multiple
            :min-collapsed-num="3"
            :options="enabledOptionChoices(f)"
          />
          <t-tree-select
            v-else-if="f.field_type === 'multiselect'"
            v-model="formModel[f.id]"
            clearable
            multiple
            :min-collapsed-num="3"
            :data="treeChoices(f)"
            :tree-props="{ keys: { label: 'label', value: 'value', children: 'children' }, checkStrictly: anyNodeSelectable(f), expandLevel: Number(configOf(f).expand_level) || 0 }"
          />
          <!-- 人员 -->
          <t-select
            v-else-if="f.field_type === 'user'"
            v-model="formModel[f.id]"
            clearable
            filterable
            :multiple="configOf(f).multiple === 1"
            :min-collapsed-num="3"
            :options="userChoices"
          />
          <!-- 上传：受控文件列表；image 类用 image-flow 缩略图墙，其余文件列表（文档/压缩包支持拖拽） -->
          <t-upload
            v-else-if="isUpload(f)"
            :accept="acceptOf(f)"
            :request-method="uploadRequest(f)"
            :max="Number(configOf(f).max_count) || 5"
            :theme="f.field_type === 'image' ? 'image-flow' : 'file'"
            :draggable="configOf(f).draggable === 1"
            :files="uploadFilesOf(f)"
            @change="(ctx) => onUploadChange(f, ctx)"
            tips="上传成功后自动入库，可多次添加"
          />
          <!-- 富文本 -->
          <div v-else-if="f.field_type === 'richtext'" class="richtext-area">
            <Toolbar class="richtext-toolbar" :editor="editorOf(f)" :default-config="toolbarConfigOf(f)" />
            <Editor
              v-model="formModel[f.id]"
              class="richtext-editor"
              :default-config="editorConfig(f)"
              :style="{ height: (Number(configOf(f).height) || 300) + 'px', overflowY: 'hidden' }"
              @on-created="(editor) => onEditorCreated(f, editor)"
            />
          </div>
        </t-form-item>
        <t-empty v-if="fields.length === 0" title="该信息类型暂无启用字段，请先在字段管理中配置" />
      </t-form>
      <template #footer>
        <t-space>
          <t-button variant="outline" @click="onDrawerVisibleChange(false)">取消</t-button>
          <!-- 新建用「创建」，编辑用「保存」；只读态禁用（API 层同样拦截） -->
          <t-button theme="primary" :loading="saving" :disabled="licenseReadonly" @click="save">
            {{ editingId ? '保存' : '创建' }}
          </t-button>
        </t-space>
      </template>
    </t-drawer>
  </div>
</template>

<script setup>
import '@wangeditor/editor/dist/css/style.css'
import { computed, h, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Editor, Toolbar } from '@wangeditor/editor-for-vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon, DeleteIcon, DownloadIcon } from 'tdesign-icons-vue-next'
import api, { getCookie, getFirstDayOfWeek } from '../api/client'
import { useEntryDisplay } from '../composables/useEntryDisplay'
import { useFieldVisibility } from '../composables/useFieldVisibility'
import { usePermissions } from '../composables/usePermissions'
import { useCloseGuard } from '../composables/useUnsavedGuard'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'
import { esc, safeUrl } from '../utils/html'
import { storedUserId } from '../utils/user'
import { canCreateOnType, isArchived, lifecycleLabel, lifecycleTheme } from '../utils/typeLifecycle'
import { themeMode } from '../theme'

const route = useRoute()
const router = useRouter()

// 归档类型历史只读：写入口统一灰化并说明原因（后端 create/update/delete 一律 403）
const ARCHIVED_TIP = '该信息类型已归档，历史记录只读（可查询与导出）'

// 字段/选项集/人员/上传文件名 加载与展示辅助（与信息详情页共用）
const {
  fields,
  usersList,
  optionsBySet,
  uploadNamesMap,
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

const UPLOAD_ACCEPT = {
  image: '.png,.jpg,.jpeg,.gif,.webp',
  video: '.mp4,.webm',
  audio: '.mp3,.wav,.ogg,.m4a',
  document: '.pdf,.doc,.docx,.xls,.xlsx,.ppt,.pptx,.txt,.csv,.md',
  archive: '.zip,.7z,.rar,.tar,.gz,.tgz,.bz2,.xz',
}

// 当前登录用户 ID（登录时写入 localStorage）；能力判断一律走权限快照
const myId = storedUserId()
const { canOnType, scopeOnType, isOwnAction } = usePermissions()
// 创建者筛选下拉仅对拥有全部查看作用域的人展示（own 作用域下后端强制本人过滤）
const canFilterByCreator = computed(() =>
  activeTypeId.value ? scopeOnType(activeTypeId.value, 'view') === 'all' : false)

// ========== 基础数据 ==========
const registryTypes = ref([])
const activeTypeId = ref(null)

// 当前类型生命周期（停用：不可新增、历史可改；归档：历史只读）。
// 非类型管理视角下后端列表已剔除停用/归档类型，此时取不到对象，按「不拦截」处理，
// 写操作由后端 403 兜底。
const activeType = computed(() =>
  registryTypes.value.find((t) => t.id === activeTypeId.value) || null,
)
const typeArchived = computed(() => isArchived(activeType.value))
const typeCreatable = computed(() =>
  activeType.value ? canCreateOnType(activeType.value) : true,
)

// ========== 列表 ==========
const entries = ref([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const loading = ref(false)
const filters = reactive({ q: '', from: '', to: '', created_by: '', state: '', fields: {} })

// 当前类型的工作流配置（GET /api/registry-types/{id}/workflow；transitions
// 的 allowed 已由后端按当前角色算好，前端只查不算。null = 未启用）
const activeWorkflow = ref(null)

const stateChoices = computed(() =>
  (activeWorkflow.value?.states || []).map((s) => ({ value: s.key, label: s.label })),
)

function stateLabel(key) {
  return activeWorkflow.value?.states.find((s) => s.key === key)?.label || key || ''
}

// 行内流转按钮：from = 当前状态、allowed = 当前角色可执行；终态无出边。
// 归档类型历史只读：流转也是写操作，页面不再提供入口（后端未拦截时由提示兜底）
function transitionsFrom(row) {
  if (!activeWorkflow.value || typeArchived.value) return []
  const st = activeWorkflow.value.states.find((s) => s.key === row.state)
  if (!st || st.terminal) return []
  return activeWorkflow.value.transitions
    .filter((t) => t.from === row.state && t.allowed)
    .map((t) => ({ to: t.to, label: `转${stateLabel(t.to)}` }))
}

async function doTransition(row, tr) {
  if (blockIfReadonly()) return
  try {
    await api.post(`/api/entries/${row.id}/transition`, { to: tr.to })
    MessagePlugin.success(`已转至「${stateLabel(tr.to)}」`)
    await loadEntries()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

async function loadWorkflow(typeId) {
  activeWorkflow.value = null
  try {
    activeWorkflow.value = await api.get(`/api/registry-types/${typeId}/workflow`)
  } catch {
    // 未启用工作流（404）→ 保持 null；权限不足等由列表页口径兜底
  }
}

// 筛选栏字段：按 config.filterable 开关（迁移 0027 + NormalizeConfig 保证
// 可筛选类型 config 含该键，能力注册在服务端字段类型目录 filterableByDefault）；
// 控件形态仍按 field_type 分派（下拉/级联/树选择是实现细节）
const filterableFields = computed(() =>
  fields.value.filter((f) => configOf(f).filterable === 1),
)

// 筛选条件变更自动查询：下拉/日期点选即触发，关键字输入走同一防抖；
// 统一 400ms 防抖可把连续变更（含重置清空）合并为一次请求
let searchTimer = null
watch(filters, () => {
  page.value = 1
  clearTimeout(searchTimer)
  searchTimer = setTimeout(loadEntries, 400)
})
onBeforeUnmount(() => clearTimeout(searchTimer))

const pagination = computed(() => ({
  current: page.value,
  pageSize,
  total: total.value,
  showJumper: true,
  onChange(current) {
    page.value = current
    loadEntries()
  },
}))

// ========== 列排序 ==========
// 排序完全由服务端完成（sorter: true 仅上报 @sort-change，本地不排当页）；
// 字段列按 config.sortable 开关（迁移 0016 + NormalizeConfig 保证键集一致，
// 直接严格读值），系统列（序号/提交人/提交时间）始终可排序。
const sortState = ref({}) // 受控 SortInfo：{ sortBy, descending }；空 = 未排序（服务端默认）

// colKey → API sort 参数：f{id} → f_{id}，created_by_name → created_by，其余原样
function sortParamKey(colKey) {
  if (/^f\d+$/.test(colKey)) return `f_${colKey.slice(1)}`
  if (colKey === 'created_by_name') return 'created_by'
  return colKey
}

// 点击列头：升序 → 降序 → 取消；取消态（descending 缺省）回退服务端默认排序
function onSortChange(info) {
  sortState.value = info || {}
  page.value = 1
  loadEntries()
}

const sortQuery = computed(() => {
  const { sortBy, descending } = sortState.value
  if (!sortBy || descending === undefined) return {}
  return { sort: sortParamKey(sortBy), order: descending ? 'desc' : 'asc' }
})

// 删除确认的业务标识：优先第一个启用文本字段的值（截断 20 字），回退记录 ID
function entryLabel(row) {
  const tf = fields.value.find((f) =>
    ['text', 'url', 'email', 'phone', 'landline', 'idcard'].includes(f.field_type),
  )
  const raw = tf ? (row.values || {})[String(tf.id)] : ''
  const s = String(raw || '').trim()
  if (!s) return `记录 #${row.id}`
  return s.length > 20 ? `${s.slice(0, 20)}…` : s
}

const columns = computed(() => {
  const cols = [
    { colKey: 'row-select', type: 'multiple', width: 46, fixed: 'left' },
    // 序号（记录 ID）：与 Excel 导出「序号列」默认包含、详情页「序号 #N」同口径，可回溯详情
    {
      colKey: 'id',
      title: '序号',
      width: 72,
      fixed: 'left',
      sorter: true,
      cell: (_h, { row }) => h('span', { class: 'entry-id' }, String(row.id)),
    },
    ...fields.value.map((f, i) => ({
      colKey: `f${f.id}`,
      title: f.name,
      minWidth: 130,
      // 省略号提示气泡跟随主题（TDesign 'default' 主题本身就是暗色样式，浅色模式须显式 'light'）
      ellipsis: { theme: themeMode.value === 'dark' ? 'dark' : 'light' },
      fixed: i === 0 ? 'left' : undefined,
      sorter: configOf(f).sortable === 1 ? true : undefined,
      cell: (_h, { row }) =>
        h('span', { innerHTML: formatCell(f, (row.values || {})[String(f.id)]) }),
    })),
  ]
  // 工作流类型追加「状态」列（字段列之后、提交人之前）
  if (activeWorkflow.value) {
    cols.push({
      colKey: 'state',
      title: '状态',
      width: 100,
      fixed: 'right',
      cell: (_h, { row }) =>
        h('span', { class: 'state-badge' }, stateLabel(row.state)),
    })
  }
  cols.push(
    { colKey: 'created_by_name', title: '提交人', minWidth: 120, fixed: 'right', sorter: true },
    { colKey: 'created_at', title: '提交时间', width: 170, fixed: 'right', sorter: true },
    { colKey: 'op', title: '操作', width: activeWorkflow.value ? 200 : 150, fixed: 'right' },
  )
  return cols
})

// 行操作按权限/属主显示（服务端同样硬校验）
// 行内编辑/删除链接显隐：按类型级 update/delete 作用域（all → 可操作；
// own → 仅本人记录；deny → 隐藏，后端同样 403 兜底）；归档类型历史只读，一律隐藏
const rowEditable = (row) =>
  !typeArchived.value && isOwnAction(activeTypeId.value, 'update', row.created_by, myId)
const rowDeletable = (row) =>
  !typeArchived.value && isOwnAction(activeTypeId.value, 'delete', row.created_by, myId)

// 跳转信息详情页（所有可见该记录的用户均可查看）
const goDetail = (row) => router.push(`/registry/${activeTypeId.value}/entry/${row.id}`)

// ========== 值展示 ==========
// 选项标签取值（optionLabel/optionLabelPath）与人员/上传名称展示
// 已上移至 useEntryDisplay 组合式函数，与信息详情页共用

// esc / safeUrl 来自共享模块（src/utils/html.js）：拼接 HTML 前必须过 esc，
// 链接必须过 safeUrl（仅放行 http/https，阻断 javascript: 等伪协议注入）
function optionLabelHtml(field, value) {
  const set = optionsBySet[field.option_set_id]
  const opt = set?.byValue[value]
  const label = opt ? opt.label : value
  // 选项颜色色点（color 经服务端 #RRGGBB 校验，此处二次防御后才可入 style）
  const dot =
    opt?.color && /^#[0-9a-fA-F]{6}$/.test(opt.color)
      ? `<i style="display:inline-block;width:10px;height:10px;border-radius:2px;background:${esc(opt.color)};border:1px solid var(--td-component-stroke);margin-right:5px;vertical-align:-1px"></i>`
      : ''
  return dot + esc(label)
}

function stripHtml(html) {
  return String(html).replace(/<[^>]*>/g, '').trim() || '（富文本）'
}

function formatCell(field, raw) {
  if (!raw) return '—'
  switch (field.field_type) {
    case 'select':
      if (isTreeSet(field)) return esc(optionLabelPath(field.option_set_id, raw))
      return optionLabelHtml(field, raw)
    case 'multiselect':
      return raw.split(',').map((v) => optionLabelHtml(field, v)).join('、')
    case 'user':
      return esc(raw.split(',').map((id) => userName(id)).join('、'))
    case 'richtext':
      // 富文本入库已过服务端 bluemonday 净化；列表只展示去标签后的纯文本
      return esc(stripHtml(raw).slice(0, 40))
    case 'image':
    case 'video':
    case 'audio':
    case 'document':
    case 'archive': {
      const ids = raw.split(',')
      return ids
        .map((id, i) => {
          const name = esc(uploadName(id))
          // 仅纯数字 upload id 生成链接（存储值不可信，防路径/属性注入）
          return /^\d+$/.test(id.trim())
            ? `<a href="/api/uploads/${esc(id.trim())}/content" target="_blank" rel="noopener">${name}</a>`
            : name
        })
        .join(' ')
    }
    case 'daterange':
    case 'timerange':
      return esc(raw.split(',').join(' ~ '))
    case 'switch':
      return esc(raw === '1' ? '是' : '否')
    case 'color': {
      // 颜色小样 + 色值文本（c 已按 #RRGGBB 校验后才用于 style，防样式注入）
      const c = /^#[0-9a-fA-F]{6}$/.test(raw) ? raw : '#999999'
      return `<span style="display:inline-flex;align-items:center;gap:6px"><i style="width:12px;height:12px;border-radius:2px;background:${esc(c)};border:1px solid var(--td-component-stroke)"></i>${esc(raw)}</span>`
    }
    case 'url': {
      // 链接仅在协议为 http/https 时可点击，否则降级为纯文本（存储型 XSS 防护）
      const url = safeUrl(raw)
      const text = esc(raw.slice(0, 40))
      return url
        ? `<a href="${esc(url)}" target="_blank" rel="noopener noreferrer">${text}</a>`
        : text
    }
    default:
      return esc(raw)
  }
}

// 上传 id -> 原始文件名（useEntryDisplay 批量拉取缓存）

// ========== 数据加载 ==========
// 类型由路由参数决定（/registry/:typeId，动态菜单每类型一项）；
// 无参数时（/registry）重定向到第一个启用类型。
async function loadRegistryTypes() {
  registryTypes.value = await api.get('/api/registry-types')
  const fromRoute = Number(route.params.typeId)
  if (fromRoute) {
    if (fromRoute !== activeTypeId.value) {
      activeTypeId.value = fromRoute
    }
    return
  }
  const enabled = registryTypes.value.filter((t) => t.enabled)
  if (enabled.length) {
    router.replace(`/registry/${enabled[0].id}`)
  }
}

// 字段定义/选项集/人员加载已上移至 useEntryDisplay（loadFields(typeId)/loadUsers）

// 请求序号守卫：筛选快速连续变更时只采纳最后一次响应，防止乱序覆盖
let searchSeq = 0

async function loadEntries() {
  if (!activeTypeId.value) return
  const seq = ++searchSeq
  loading.value = true
  try {
    const params = new URLSearchParams()
    params.set('page', page.value)
    params.set('page_size', pageSize)
    if (filters.q) params.set('q', filters.q)
    if (filters.from) params.set('from', filters.from)
    if (filters.to) params.set('to', filters.to)
    if (filters.created_by) params.set('created_by', filters.created_by)
    if (filters.state && activeWorkflow.value) params.set('state', filters.state)
    for (const [fid, val] of Object.entries(filters.fields)) {
      if (val != null && val !== '') params.set(`f_${fid}`, String(val))
    }
    for (const [k, v] of Object.entries(sortQuery.value)) params.set(k, v)
    const res = await api.get(`/api/registry-types/${activeTypeId.value}/entries?${params}`)
    if (seq !== searchSeq) return
    entries.value = res.items
    total.value = res.total
    selectedRowKeys.value = [] // 翻页/重查后清空勾选
    // 上传类字段显示原始文件名（异步补齐，表格响应式刷新）
    await loadUploadNames(res.items)
  } finally {
    if (seq === searchSeq) loading.value = false
  }
}

function resetFilters() {
  // 清空条件即可：watch 会自动触发防抖查询并回到第 1 页
  Object.assign(filters, { q: '', from: '', to: '', created_by: '', state: '', fields: {} })
}

// ========== 表单 ==========
const drawerVisible = ref(false)
const editingId = ref(null)
const saving = ref(false)
const formRef = ref(null)
const formModel = reactive({}) // fieldId -> 表单值（类型各异：string/array/number）
const uploadNames = reactive({}) // uploadId -> 原始文件名（表单标签展示用；编辑回显时拿不到名字则回退 文件 #id）

// 未保存更改守卫：打开抽屉后（等条件字段可见性 watcher 落定）记表单快照，
// 关闭前比对（有改动才二次确认）
const formSnapshot = ref('')
const formDirty = computed(() => JSON.stringify(formModel) !== formSnapshot.value)
const { onVisibleChange: onDrawerVisibleChange } = useCloseGuard(drawerVisible, formDirty)
function markFormClean() {
  formSnapshot.value = JSON.stringify(formModel)
}

// 条件字段可见性（fields.visibility，迁移 0021）：字段仅在源字段值命中条件
// 时渲染；由可见转隐藏即清空表单值（类型感知），保证陈旧值不随表单提交、
// 与服务端「隐藏字段空值跳过」的校验口径一致。
const { isVisible: fieldVisible } = useFieldVisibility(
  fields,
  (id) => formModel[id],
  (id) => {
    const f = fields.value.find((x) => x.id === id)
    if (!f) return
    if (isUpload(f) || f.field_type === 'multiselect' || (f.field_type === 'user' && configOf(f).multiple === 1)) {
      formModel[id] = []
    } else if (f.field_type === 'richtext') {
      formModel[id] = ''
    } else {
      formModel[id] = undefined
    }
  },
)

// 值是否非空（数组取长度，数字 0 视为有效值）
function hasValue(v) {
  if (Array.isArray(v)) return v.length > 0
  return v !== null && v !== undefined && String(v).trim() !== ''
}

// 即时格式校验正则由服务端类型目录下发（/api/field-types 的 instant_re，
// RE2 子集 JS 可用）：新增格式类类型只改服务端，前端正则零硬编码。
// 目录未加载完成前不生成格式规则（必填规则不受影响，格式由服务端兜底）。
const fieldTypeCatalog = ref([])

async function loadFieldTypeCatalog() {
  fieldTypeCatalog.value = await api.get('/api/field-types')
}

const instantREs = computed(() => {
  const map = {}
  for (const t of fieldTypeCatalog.value) {
    if (t.instant_re) map[t.code] = new RegExp(t.instant_re)
  }
  return map
})

// 格式报错文案：UI 措辞不属于漂移面，留在本文件；目录新出现的类型回退通用文案
const formatMsg = {
  url: '链接须以 http:// 或 https:// 开头',
  email: '邮箱格式不正确',
  phone: '手机号格式不正确',
  landline: '固定电话格式不正确',
  idcard: '身份证号应为 18 位',
  color: '颜色格式应为 #RRGGBB',
}

// 动态校验规则：必填字段按字段定义生成；格式类字段（email/phone/landline/
// idcard/color/url）允许为空但填了必须合法——正则来自服务端 instant_re，
// 与服务端校验同源；pattern/区间先后等复杂校验交给服务端（单一事实来源）。
// 隐藏的条件字段不生成规则（required 仅在可见时生效，与服务端口径一致）
const formRules = computed(() => {
  const rules = {}
  for (const f of fields.value) {
    if (!fieldVisible(f)) continue
    const list = []
    if (f.required) {
      list.push({
        validator: hasValue,
        message: `请填写${f.name}`,
        trigger: ['text', 'textarea', 'url', 'email', 'number', 'phone', 'landline', 'idcard'].includes(f.field_type)
          ? 'blur'
          : 'change',
      })
    }
    const re = instantREs.value[f.field_type]
    if (re) {
      list.push({
        validator: (v) => !hasValue(v) || re.test(v),
        message: formatMsg[f.field_type] || `${f.name}格式不正确`,
        trigger: 'blur',
      })
    }
    if (list.length) rules[String(f.id)] = list
  }
  return rules
})

const editors = reactive({}) // fieldId -> editor 实例（富文本销毁用）

// 工具栏预设：full 全功能（仅排除视频）；simple 精简（去图片/视频/表格/代码块等）
const SIMPLE_TOOLBAR_EXCLUDE = ['group-image', 'group-video', 'group-table', 'codeBlock', 'todo', 'emotion', 'fullScreen']

function toolbarConfigOf(f) {
  const simple = configOf(f).toolbar === 'simple'
  return { excludeKeys: simple ? SIMPLE_TOOLBAR_EXCLUDE : ['group-video'] }
}

// 抽屉关闭时销毁富文本实例（destroy-on-close 卸载内容，vue 组件自行 destroy），
// 清空映射避免残留已销毁实例被 toolbar/modal 引用（"Cannot find textarea instance"）
watch(drawerVisible, (v) => {
  if (!v) {
    for (const k of Object.keys(editors)) delete editors[k]
  }
})

// 区间字段值转换：存储为 "start,end"，双端选择器消费 [start, end]
const rangeValueOf = (f) => {
  const raw = formModel[f.id]
  if (!raw) return undefined
  const parts = String(raw).split(',')
  return parts.length === 2 ? parts : undefined
}
const setRangeValue = (f, v) => {
  formModel[f.id] = Array.isArray(v) && v.length === 2 ? `${v[0]},${v[1]}` : ''
}

// 日期快捷项：presets 配置（逗号分隔 token，词表与服务端一致）→ TDesign presets
const PRESET_LABELS = {
  today: '今天',
  yesterday: '昨天',
  this_week: '本周',
  last_week: '上周',
  this_month: '本月',
  last_month: '上月',
}

function presetValue(token, isRange) {
  const now = new Date()
  const yday = new Date(now)
  yday.setDate(now.getDate() - 1)
  const mondayOffset = now.getDay() === 0 ? 6 : now.getDay() - 1
  const weekStart = new Date(now)
  weekStart.setDate(now.getDate() - mondayOffset)
  const lastWeekStart = new Date(weekStart)
  lastWeekStart.setDate(weekStart.getDate() - 7)
  const lastWeekEnd = new Date(lastWeekStart)
  lastWeekEnd.setDate(lastWeekStart.getDate() + 6)
  const monthStart = new Date(now.getFullYear(), now.getMonth(), 1)
  const lastMonthStart = new Date(now.getFullYear(), now.getMonth() - 1, 1)
  const lastMonthEnd = new Date(now.getFullYear(), now.getMonth(), 0)
  let s = now
  let e = now
  switch (token) {
    case 'today': break
    case 'yesterday': s = e = yday; break
    case 'this_week': s = weekStart; e = now; break
    case 'last_week': s = lastWeekStart; e = lastWeekEnd; break
    case 'this_month': s = monthStart; e = now; break
    case 'last_month': s = lastMonthStart; e = lastMonthEnd; break
    default: return undefined
  }
  return isRange ? [s, e] : s
}

function presetsOf(f, isRange) {
  const raw = String(configOf(f).presets || '').trim()
  if (!raw) return undefined
  const out = {}
  for (const tok of raw.split(',')) {
    const t = tok.trim()
    if (!PRESET_LABELS[t]) continue
    out[PRESET_LABELS[t]] = () => presetValue(t, isRange)
  }
  return Object.keys(out).length ? out : undefined
}

function acceptOf(f) {
  return UPLOAD_ACCEPT[f.field_type] || ''
}

// 启用选项（表单选择用）
function enabledOptionChoices(f) {
  const set = optionsBySet[f.option_set_id]
  if (!set) return []
  return set.list.filter((o) => o.enabled).map((o) => ({ value: o.value, label: o.label }))
}

// 树形集合 → 级联/树选择数据（仅启用节点）。
// leaf_only=1：不加 disabled —— cascader 默认行为即"父节点仅展开、仅叶子可选中"，
// tree-select 勾父节点会级联勾选全部叶子（存值仍是叶子，统计粒度不破）。
// leaf_only=0：组件 checkStrictly 放开任意层级直接选中。
function treeChoices(f) {
  const set = optionsBySet[f.option_set_id]
  if (!set) return []
  const enabled = set.list.filter((o) => o.enabled)
  const nodes = new Map(enabled.map((o) => [o.id, { label: o.label, value: o.value, children: [] }]))
  const roots = []
  for (const o of enabled) {
    const node = nodes.get(o.id)
    const parent = o.parent_id ? nodes.get(o.parent_id) : null
    if (parent) parent.children.push(node)
    else roots.push(node)
  }
  const finalize = (n) => {
    if (n.children.length === 0) {
      delete n.children
    } else {
      n.children.forEach(finalize)
    }
    return n
  }
  return roots.map(finalize)
}

// 树形集合是否放开任意层级选取（leaf_only=0）
const anyNodeSelectable = (f) => isTreeSet(f) && optionsBySet[f.option_set_id]?.leafOnly === false

// 人员选项（GET /api/users/options 只返回 id/display_name，username 已不再下发）
const userChoices = computed(() =>
  usersList.value.map((u) => ({ value: u.id, label: u.display_name || `#${u.id}` })),
)

function onEditorCreated(f, editor) {
  editors[f.id] = editor
}

function editorOf(f) {
  return editors[f.id] || null
}

function editorConfig(f) {
  const cfg = configOf(f)
  // wangEditor 要求每个编辑器实例拥有独立的 config 对象（共享引用会导致
  // 多编辑器场景下 modal/hoverbar 状态串扰，报 "Cannot find textarea instance"）
  return {
    placeholder: cfg.placeholder || '输入富文本内容',
    MENU_CONF: {
      // 内置"上传图片"走我们自己的 /api/uploads（否则报"没有配置上传地址"）
      uploadImage: {
        async customUpload(file, insertFn) {
          const fd = new FormData()
          fd.append('kind', 'image')
          fd.append('file', file)
          try {
            const res = await api.upload('/api/uploads', fd)
            insertFn(res.url || `/api/uploads/${res.id}/content`, res.name || file.name)
          } catch (e) {
            MessagePlugin.error(e.message || '图片上传失败')
          }
        },
      },
    },
  }
}

// 上传：kind 按字段类型，成功回填 upload id。
// TDesign requestMethod 契约：返回 Promise<{status:'success'|'fail',...}>，没有 ctx.onSuccess 回调。
// formModel 由 onUploadChange 统一同步（受控 files），此处不做双写。
function uploadRequest(field) {
  return async function (ctx) {
    const fd = new FormData()
    fd.append('kind', field.field_type)
    fd.append('file', ctx.raw)
    try {
      const res = await api.upload('/api/uploads', fd)
      uploadNames[res.id] = res.name || ''
      return { status: 'success', response: res }
    } catch (e) {
      MessagePlugin.error(e.message)
      return { status: 'fail', error: { message: e.message } }
    }
  }
}

// 受控文件列表：__fid 关联 upload id，供 onChange 反推 formModel；
// 编辑回显项带 url 供 image-flow 缩略图与文件名展示。
const uploadFilesOf = (f) =>
  (formModel[f.id] || []).map((fid) => ({
    __fid: fid,
    name: uploadNames[fid] || `文件 #${fid}`,
    url: `/api/uploads/${fid}/content`,
    status: 'success',
  }))

// 组件文件列表变化（新增/删除）→ 以携带 upload id 的项重建 formModel。
function onUploadChange(f, ctx) {
  const files = Array.isArray(ctx?.files) ? ctx.files : []
  formModel[f.id] = files
    .map((item) => item.__fid ?? item.response?.id)
    .filter((id) => id != null)
}

function resetForm(useDefaults = true) {
  for (const k of Object.keys(formModel)) delete formModel[k]
  for (const f of fields.value) {
    if (isUpload(f) || f.field_type === 'multiselect') formModel[f.id] = []
    else if (f.field_type === 'user' && configOf(f).multiple === 1) formModel[f.id] = []
    else if (f.field_type === 'richtext') formModel[f.id] = ''
    else formModel[f.id] = undefined
    // 默认值预填（仅新建生效；openEdit 传 false，随后按存量覆盖）
    const dv = f.default_value
    if (useDefaults && dv) {
      formModel[f.id] = f.field_type === 'number' || f.field_type === 'rate' ? Number(dv) : dv
    }
  }
}

function openCreate() {
  editingId.value = null
  resetForm()
  drawerVisible.value = true
  nextTick(markFormClean)
}

async function openEdit(row) {
  // 归档类型历史只读：抽屉入口一律不打开（后端 update 同样 403）
  if (typeArchived.value) {
    MessagePlugin.warning(ARCHIVED_TIP)
    return
  }
  const detail = await api.get(`/api/entries/${row.id}`)
  // 深链直达时（详情页跳回），列表行可能不在当前页——按记录归属校验
  if (!rowEditable(row) && detail.created_by !== myId) {
    MessagePlugin.error('只能编辑本人创建的信息记录')
    return
  }
  editingId.value = row.id
  resetForm(false)
  for (const f of fields.value) {
    const raw = detail.values[String(f.id)]
    if (raw == null || raw === '') continue
    if (isUpload(f) || f.field_type === 'multiselect') {
      // 多选存字符串 id，上传类存数字 id
      formModel[f.id] = f.field_type === 'multiselect' ? raw.split(',') : raw.split(',').map(Number)
    } else if (f.field_type === 'user' && configOf(f).multiple === 1) {
      formModel[f.id] = raw.split(',').map(Number)
    } else if (f.field_type === 'number' || f.field_type === 'rate') {
      formModel[f.id] = Number(raw)
    } else {
      formModel[f.id] = raw
    }
  }
  drawerVisible.value = true
  nextTick(markFormClean)
}

// 表单值 → 提交值（统一字符串）。隐藏的条件字段跳过：值已在转隐藏时清空，
// 此处兜底保证与服务端「隐藏字段空值跳过」口径一致
function serializeForm() {
  const values = {}
  for (const f of fields.value) {
    if (!fieldVisible(f)) continue
    const v = formModel[f.id]
    if (v == null || v === '' || (Array.isArray(v) && v.length === 0)) continue
    if (Array.isArray(v)) values[String(f.id)] = v.join(',')
    else if (typeof v === 'number') values[String(f.id)] = String(v)
    else values[String(f.id)] = v
  }
  return values
}

async function save() {
  if (blockIfReadonly()) return
  // 提交前统一走表单校验（含动态必填字段）
  if ((await formRef.value.validate()) !== true) return
  saving.value = true
  try {
    const values = serializeForm()
    if (editingId.value) {
      await api.put(`/api/entries/${editingId.value}`, { values })
    } else {
      await api.post(`/api/registry-types/${activeTypeId.value}/entries`, { values })
    }
    MessagePlugin.success('保存成功')
    drawerVisible.value = false
    // 深链编辑（?edit=）保存后清掉查询参数，避免刷新重复打开抽屉
    if (route.query.edit) router.replace({ query: {} })
    await loadEntries()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    saving.value = false
  }
}

async function deleteEntry(row) {
  if (blockIfReadonly()) return
  try {
    await api.del(`/api/entries/${row.id}`)
    MessagePlugin.success('已删除')
    await loadEntries()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 行选择 / 导出 / 批量删除 ==========
const selectedRowKeys = ref([])

const exportVisible = ref(false)
const exporting = ref(false)
const exportForm = reactive({
  scope: 'selected',
  fields: [],
  include_id: true,
  include_created: true,
  include_updated: true,
  filename: '',
})
const batchDeleteVisible = ref(false)
const batchDeleting = ref(false)

const activeTypeName = computed(
  () => registryTypes.value.find((t) => t.id === activeTypeId.value)?.name || "填报",
)

function openExport() {
  exportForm.scope = selectedRowKeys.value.length ? 'selected' : 'filtered'
  // 默认预选「导出时可见」开启的字段（export_visible=1），导出时可手动增删
  exportForm.fields = fields.value
    .filter((f) => configOf(f).export_visible === 1)
    .map((f) => f.id)
  exportForm.include_id = true
  exportForm.include_created = true
  exportForm.include_updated = true
  const d = new Date()
  const p = (n) => String(n).padStart(2, '0')
  exportForm.filename = `${activeTypeName.value}_${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}_${p(d.getHours())}${p(d.getMinutes())}`
  exportVisible.value = true
}

// 与 loadEntries 相同口径的筛选/排序参数（不含分页），供导出复用
function exportFilterParams() {
  const params = new URLSearchParams()
  if (filters.q) params.set('q', filters.q)
  if (filters.from) params.set('from', filters.from)
  if (filters.to) params.set('to', filters.to)
  if (filters.created_by) params.set('created_by', filters.created_by)
  if (filters.state && activeWorkflow.value) params.set('state', filters.state)
  for (const [fid, val] of Object.entries(filters.fields)) {
    if (val != null && val !== '') params.set(`f_${fid}`, String(val))
  }
  // 「当前筛选结果全部」范围按列表当前排序输出
  for (const [k, v] of Object.entries(sortQuery.value)) params.set(k, v)
  return params
}

async function doExport() {
  if (!exportForm.fields.length) {
    MessagePlugin.warning('请至少选择一个要导出的字段')
    return
  }
  if (exportForm.scope === 'selected' && !selectedRowKeys.value.length) {
    MessagePlugin.warning('请先勾选要导出的记录')
    return
  }
  exporting.value = true
  try {
    const res = await fetch(
      `/api/registry-types/${activeTypeId.value}/entries/export?${exportFilterParams()}`,
      {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': getCookie('aiformly_session_csrf'),
        },
        credentials: 'same-origin',
        body: JSON.stringify({
          mode: exportForm.scope,
          ids: selectedRowKeys.value,
          fields: exportForm.fields,
          include_id: exportForm.include_id,
          include_created: exportForm.include_created,
          include_updated: exportForm.include_updated,
          filename: exportForm.filename,
        }),
      },
    )
    if (!res.ok) {
      const data = await res.json().catch(() => ({}))
      throw new Error(data.error || '导出失败')
    }
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = exportForm.filename.replace(/\.xlsx$/, '') + '.xlsx'
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
    MessagePlugin.success('导出成功')
    exportVisible.value = false
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    exporting.value = false
  }
}

async function doBatchDelete() {
  if (blockIfReadonly()) return
  if (!selectedRowKeys.value.length) {
    MessagePlugin.warning('请先勾选要删除的记录')
    return
  }
  batchDeleting.value = true
  try {
    const data = await api.post(
      `/api/registry-types/${activeTypeId.value}/entries/batch-delete`,
      { ids: selectedRowKeys.value },
    )
    MessagePlugin.success(`已删除 ${data.deleted} 条记录`)
    batchDeleteVisible.value = false
    selectedRowKeys.value = []
    await loadEntries()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    batchDeleting.value = false
  }
}

onMounted(async () => {
  // 即时校验正则目录：加载失败不阻塞页面（失去即时反馈，服务端兜底仍在）
  loadFieldTypeCatalog().catch(() => {})
  try {
    await Promise.all([loadRegistryTypes(), loadUsers()])
    applyMineFilter()
    if (activeTypeId.value) {
      await Promise.all([loadFields(activeTypeId.value), loadWorkflow(activeTypeId.value)])
      await loadEntries()
      tryOpenEditFromQuery()
    }
  } catch (err) {
    MessagePlugin.error(err.message)
  }
})

// 「我的填报」页「查看全部」跳转：/registry/:typeId?mine=1 自动带上
// 「只看我的」筛选（all 作用域显示创建者下拉；own 作用域后端本就强制本人）
function applyMineFilter() {
  if (route.query.mine === '1' && myId) {
    filters.created_by = myId
  }
}

// 从详情页「编辑」跳回：/registry/:typeId?edit=<id> 自动打开编辑抽屉；
// openEdit 自行拉取 /api/entries/{id} 并做归属校验，无需记录在当前页
function tryOpenEditFromQuery() {
  const id = Number(route.query.edit)
  if (!id || !activeTypeId.value || !fields.value.length) return
  openEdit({ id })
}

watch(
  () => route.query.edit,
  (v) => {
    if (v && activeTypeId.value && fields.value.length) tryOpenEditFromQuery()
  },
)

// 动态菜单切换类型：路由参数变化时重载字段与数据
watch(
  () => route.params.typeId,
  async (typeId, old) => {
    if (!typeId || typeId === old) return
    const id = Number(typeId)
    if (id === activeTypeId.value) return
    activeTypeId.value = id
    // 切类型后筛选条件与排序失效，重置；mine=1 深链保持「只看我的」
    Object.assign(filters, { q: '', from: '', to: '', created_by: '', state: '', fields: {} })
    applyMineFilter()
    sortState.value = {}
    page.value = 1
    selectedRowKeys.value = []
    try {
      await Promise.all([loadFields(activeTypeId.value), loadWorkflow(activeTypeId.value)])
      await loadEntries()
    } catch (err) {
      MessagePlugin.error(err.message)
    }
  },
)

onBeforeUnmount(() => {
  for (const editor of Object.values(editors)) editor?.destroy?.()
})
</script>

<style scoped>
/* 内容区间距由布局层 page-content 统一提供，页面不再叠加 padding */

/* 序号列（记录 ID）：辅助定位信息，次要色 + 等宽数字 */
.entry-id {
  font: var(--td-font-body-small);
  color: var(--td-text-color-secondary);
  font-variant-numeric: tabular-nums;
}

/* 工作流状态徽标：软色底 + 主色文字，与 TDesign tag 视觉近似的轻量样式 */
.state-badge {
  display: inline-block;
  padding: 1px 10px;
  border-radius: var(--td-radius-medium);
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
  font: var(--td-font-body-small);
  white-space: nowrap;
}

.export-system-hint {
  margin-left: var(--td-comp-margin-s);
  color: var(--td-text-color-placeholder);
  font-size: var(--td-font-size-body-small);
}
.export-fields-hint {
  width: 100%;
  color: var(--td-text-color-placeholder);
  font-size: var(--td-font-size-body-small);
}
.filter-bar {
  display: flex;
  flex-wrap: wrap;
  gap: var(--td-comp-margin-s);
  margin-bottom: var(--td-comp-margin-l);
  align-items: center;
}
.richtext-area {
  width: 100%;
  border: 1px solid var(--td-component-border);
  border-radius: var(--td-radius-medium);
  z-index: 2;
}
.richtext-toolbar {
  border-bottom: 1px solid var(--td-component-border);
}
.richtext-editor {
  height: 320px;
  overflow-y: hidden;
}
</style>
