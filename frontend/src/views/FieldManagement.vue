<script setup>
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { SearchIcon, ArrowUpIcon, ArrowDownIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'
import FieldValueView from '../components/FieldValueView.vue'
import { inferSetKind } from '../composables/useEntryDisplay'
import { useCloseGuard } from '../composables/useUnsavedGuard'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'

const route = useRoute()

// ========== 信息类型 ==========
const registryTypes = ref([])
const selectedTypeId = ref(null)

// ========== 字段列表 ==========
const fields = ref([])
const fieldsLoading = ref(false)

// ========== 选项集 ==========
// 关联选项集下拉是管理动作（要能选到任意选项集），走 GET /api/option-sets；
// 该端点已收口到 option_admin.admin，仅有字段管理权的用户拿不到——
// 降级为空列表并提示（关联选项集列显示 -，新建/编辑抽屉无法选择选项集）。
const optionSets = ref([])
const optionSetsOk = ref(false)

// 类型级选项（GET /api/registry-types/{id}/options）：仅含该类型启用字段引用的
// 选项集，用于默认值选择器与显示条件取值的渲染（无需 option_admin）
const typeOptions = reactive({}) // setId -> 选项数组

// ========== 字段类型目录（服务端注册表驱动） ==========
const fieldTypes = ref([])

function typeDef(code) {
  return fieldTypes.value.find((t) => t.code === code) || null
}

function typeLabel(code) {
  const def = typeDef(code)
  return def ? def.name : code
}

const FIELD_TYPE_THEMES = {
  text: 'default',
  textarea: 'default',
  number: 'primary',
  date: 'warning',
  datetime: 'warning',
  select: 'success',
  multiselect: 'success',
  user: 'primary',
  url: 'default',
  email: 'default',
  richtext: 'warning',
  image: 'success',
  video: 'success',
  audio: 'success',
  file: 'success',
}

// ========== 搜索 ==========
const searchKeyword = ref('')

// 前端按 name/key 过滤
const filteredFields = computed(() => {
  const kw = searchKeyword.value.trim().toLowerCase()
  if (!kw) return fields.value
  return fields.value.filter(
    (f) => f.name.toLowerCase().includes(kw) || f.key.toLowerCase().includes(kw),
  )
})

// 字段类型标签主题色（上传等其余类型见 FIELD_TYPE_THEMES）

// 选项集 id → name
const optionSetMap = computed(() => {
  const map = {}
  optionSets.value.forEach((s) => {
    map[s.id] = s.name
  })
  return map
})

function optionSetName(id) {
  return optionSetMap.value[id] || '-'
}

// 表格列定义
const columns = [
  { colKey: 'sort_order', title: '排序', width: 90 },
  { colKey: 'key', title: '字段标识', width: 180 },
  { colKey: 'name', title: '字段名称', minWidth: 140 },
  { colKey: 'field_type', title: '类型', width: 110 },
  { colKey: 'required', title: '必填', width: 80 },
  { colKey: 'unique', title: '唯一', width: 80 },
  { colKey: 'option_set_id', title: '关联选项集', width: 140 },
  { colKey: 'enabled', title: '启用', width: 90 },
  { colKey: 'op', title: '操作', width: 130 },
]

// 是否允许上移/下移（基于完整字段列表的顺序）
function canMove(row, direction) {
  const idx = fields.value.findIndex((f) => f.id === row.id)
  if (idx < 0) return false
  return direction === 'up' ? idx > 0 : idx < fields.value.length - 1
}

// ========== 数据加载 ==========
async function loadRegistryTypes() {
  const list = await api.get('/api/registry-types')
  registryTypes.value = list
  if (list.length > 0) {
    // 默认选中第一个启用类型；无启用类型则取第一个
    const firstEnabled = list.find((t) => t.enabled)
    selectedTypeId.value = (firstEnabled || list[0]).id
    await loadFields()
  }
}

async function loadFields() {
  if (!selectedTypeId.value) return
  fieldsLoading.value = true
  try {
    fields.value = await api.get(`/api/registry-types/${selectedTypeId.value}/fields`)
    await loadTypeOptions()
  } finally {
    fieldsLoading.value = false
  }
}

// 类型级选项：仅返回该类型启用字段引用的选项集（按类型 view 作用域收口）
async function loadTypeOptions() {
  for (const k of Object.keys(typeOptions)) delete typeOptions[k]
  if (!selectedTypeId.value) return
  try {
    const bySet = await api.get(`/api/registry-types/${selectedTypeId.value}/options`)
    for (const [id, meta] of Object.entries(bySet?.sets || {})) typeOptions[id] = meta.options || []
  } catch {
    // 无该类型查看权等：选项渲染降级为空
  }
}

async function loadOptionSets() {
  try {
    optionSets.value = await api.get('/api/option-sets')
    optionSetsOk.value = true
  } catch {
    optionSets.value = []
    optionSetsOk.value = false
  }
}

async function loadFieldTypes() {
  fieldTypes.value = await api.get('/api/field-types')
  // 抽屉内容随页面挂载，schema 到位后须立即补齐 form.config 的开关默认值：
  // 否则 t-switch custom-value [1,0] 收到 undefined，setup 抛错并连锁打断整页渲染
  resetConfig(form.field_type)
}

// 切换信息类型
async function onTypeChange() {
  searchKeyword.value = ''
  await loadFields()
}

// ========== 启用开关 ==========
async function onEnabledChange(row, val) {
  if (blockIfReadonly()) return
  try {
    await api.put(`/api/fields/${row.id}`, {
      key: row.key,
      name: row.name,
      field_type: row.field_type,
      required: row.required,
      unique: row.unique,
      option_set_id: row.option_set_id,
      config: row.config,
      visibility: row.visibility || null,
      sort_order: row.sort_order,
      enabled: val,
    })
    row.enabled = val
    MessagePlugin.success('已更新')
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 上移 / 下移 ==========
async function moveField(row, direction) {
  if (blockIfReadonly()) return
  const idx = fields.value.findIndex((f) => f.id === row.id)
  const target = idx + (direction === 'up' ? -1 : 1)
  if (idx < 0 || target < 0 || target >= fields.value.length) return
  const arr = [...fields.value]
  const [item] = arr.splice(idx, 1)
  arr.splice(target, 0, item)
  try {
    await api.put(`/api/registry-types/${selectedTypeId.value}/fields/sort`, {
      ids: arr.map((f) => f.id),
    })
    await loadFields()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 删除 ==========
async function onDelete(row) {
  if (blockIfReadonly()) return
  try {
    await api.del(`/api/fields/${row.id}`)
    MessagePlugin.success('删除成功')
    await loadFields()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 新增 / 编辑抽屉 ==========
const drawerVisible = ref(false)
const editingId = ref(null) // null 表示新增
const editingSortOrder = ref(0)
const saving = ref(false)
const formRef = ref(null)

const form = reactive({
  name: '',
  tips: '',
  default_value: '',
  key: '',
  field_type: 'text',
  required: false,
  unique: false,
  option_set_id: null,
  config: {},
  enabled: true,
})

// 未保存更改守卫：打开抽屉后记表单（含显示条件）快照，关闭前比对
const formSnapshot = ref('')
const draftState = () => ({
  form,
  visEnabled: visEnabled.value,
  visSourceId: visSourceId.value,
  visValues: visValues.value,
})
const formDirty = computed(() => JSON.stringify(draftState()) !== formSnapshot.value)
const { onVisibleChange: onDrawerVisibleChange } = useCloseGuard(drawerVisible, formDirty)
function markFormClean() {
  formSnapshot.value = JSON.stringify(draftState())
}

// 动态校验规则：需要选项集的类型必须关联选项集
// 字段标识：字母开头，仅字母/数字/_，最长 64（与服务端一致）
const FIELD_KEY_RE = /^[a-zA-Z][a-zA-Z0-9_]{0,63}$/

const formRules = computed(() => {
  const rules = {
    name: [{ required: true, message: '请输入字段名称', trigger: 'blur' }],
    key: [
      { required: true, message: '请输入字段标识', trigger: 'blur' },
      {
        pattern: FIELD_KEY_RE,
        message: '字母开头，仅字母/数字/_，最长 64 位',
        trigger: 'blur',
      },
    ],
    field_type: [{ required: true, message: '请选择类型', trigger: 'change' }],
  }
  if (needsOptionSet(form.field_type)) {
    rules.option_set_id = [{ required: true, message: '请选择关联选项集', trigger: 'change' }]
  }
  return rules
})

// 类型选项（由服务端类型目录驱动）
const fieldTypeOptions = computed(() =>
  fieldTypes.value.map((t) => ({ value: t.code, label: t.name })),
)

// 仅需要选项集的类型显示关联选项集
const showOptionSet = computed(() => needsOptionSet(form.field_type))

// 默认值：单值类型支持（上传/多选/区间不支持，与服务端一致）；user 仅单选；
// 配置校验（如 select 值 ∈ 启用选项）由服务端在字段保存时执行
const showDefault = computed(() => defaultAllowed(form.field_type))

function defaultAllowed(code) {
  const def = typeDef(code)
  if (!def || def.storage === 'file') return false
  if (['multiselect', 'daterange', 'timerange'].includes(code)) return false
  if (code === 'user') return Number(form.config.multiple || 0) === 0
  return true
}

function defaultPlaceholder(code) {
  if (code === 'color') return '#RRGGBB'
  return ''
}

// 唯一开关：类型支持（supports_unique）才显示；user 类型还需单选（multiple=0）
const showUnique = computed(() => uniqueSupported(form.field_type))

function uniqueSupported(code) {
  const def = typeDef(code)
  if (!def?.supports_unique) return false
  if (code === 'user') {
    return Number(form.config.multiple || 0) === 0
  }
  return true
}

// user 类型切到允许多选时，自动关闭唯一开关（与服务端白名单一致）；
// 换到不支持唯一的类型（区间/switch/上传/多选等）时同样复位，
// 避免开关随类型隐藏后残留 true，提交时被服务端 400
watch(
  () => [form.field_type, form.config.multiple],
  ([type, multiple]) => {
    if (!uniqueSupported(type) || (type === 'user' && Number(multiple) === 1)) {
      form.unique = false
    }
  },
)

// 当前类型的配置项 schema：Group 分组渲染（空 = 基础配置；list/print/export = 独立设置卡）。
// config 由服务端 NormalizeConfig 按 schema 规范化补全（迁移 0014/0016 保证存量一致），
// 前端不做缺键兜底。
const activeConfigSchema = computed(() => typeDef(form.field_type)?.config_schema || [])
const baseConfigSchema = computed(() => activeConfigSchema.value.filter((p) => !p.group))
const listConfigSchema = computed(() => activeConfigSchema.value.filter((p) => p.group === 'list'))
const printConfigSchema = computed(() => activeConfigSchema.value.filter((p) => p.group === 'print'))
const exportConfigSchema = computed(() => activeConfigSchema.value.filter((p) => p.group === 'export'))

// 枚举下拉选项：标签取 schema 的 enum_labels（缺省显示原始值）；
// 数字型配置项的枚举值转为 Number，保证 config 存数值而非字符串
function enumOptions(p) {
  return p.enum.map((v) => ({
    value: p.type === 'number' ? Number(v) : v,
    label: p.enum_labels?.[v] || v,
  }))
}

// ========== 设置卡渲染示例（FieldValueView 预览） ==========
// 各类型的示意存储值（覆盖呈现分支：多值/开关/区间/富文本/颜色）
const SAMPLE_VALUES = {
  text: '示例文本',
  textarea: '第一行\n第二行',
  richtext: '<p>示例<strong>富文本</strong>内容</p>',
  number: '88',
  date: '2026-11-30',
  datetime: '2026-11-30 09:30:00',
  time: '09:30',
  daterange: '2026-11-01,2026-11-30',
  timerange: '09:00,18:00',
  select: 'opt1',
  multiselect: 'opt1,opt2',
  user: '1,2',
  url: 'https://example.com/aiformly',
  email: 'user@example.com',
  phone: '13800000000',
  landline: '0571-88888888',
  idcard: '330102199001010011',
  color: '#0052d9',
  switch: '1',
  rate: '4',
  image: '1,2',
  video: '1',
  audio: '1',
  document: '1',
  archive: '1',
}

// 预览字段：实时绑定当前表单的类型与 config（呈现选项变化时示例即时反映）
const previewField = computed(() => ({
  id: 0,
  field_type: form.field_type,
  config: form.config,
  option_set_id: form.option_set_id,
}))

// 示意解析器：预览不依赖真实选项/人员/上传数据；上传文件用内嵌占位图（不发网络请求）
const PREVIEW_UPLOAD_NAMES = {
  image: '示例图片.png',
  video: '示例视频.mp4',
  audio: '示例音频.mp3',
  document: '示例文档.pdf',
  archive: '示例压缩包.zip',
}
const PREVIEW_PLACEHOLDER =
  "data:image/svg+xml;charset=utf-8,%3Csvg xmlns='http://www.w3.org/2000/svg' width='96' height='96'%3E%3Crect width='96' height='96' rx='8' fill='%23e7e7e7'/%3E%3C/svg%3E"
const previewResolvers = {
  optionLabel: () => '选项一',
  optionLabelPath: () => '分类 / 选项一',
  userName: () => '张三',
  uploadName: () => PREVIEW_UPLOAD_NAMES[form.field_type] || '示例文件',
  uploadUrl: () => PREVIEW_PLACEHOLDER,
  isTreeSet: () => false,
  optionColor: () => '#0052d9',
}

// 按 schema 默认值重置 config（类型切换/新建时的初始化）
function resetConfig(code) {
  const cfg = {}
  for (const p of typeDef(code)?.config_schema || []) {
    if (p.default !== undefined) cfg[p.key] = p.default
  }
  form.config = cfg
}

// 数字配置项清空 = 移除该键：后端缺键即「不限制」（min/max 等 nil-Default 键不会回填 0）
function clearConfigParam(key, v) {
  if (v === undefined || v === null || v === '') delete form.config[key]
}

// ========== 默认值选择器数据 ==========
// 默认值控件与填报表单同源：单选用选项集真实选项（平铺=下拉/树形=级联），
// 人员用真实用户列表，杜绝「盲打存储值」。选项取类型级端点（无需 option_admin）；
// 集合尚未被本类型启用字段引用时（新建字段选了新集合）退回管理端点——
// 仅在选项集列表拉取成功（有 option_admin）时才尝试，避免无谓 403。
const draftOptionSet = ref(null) // { kind: 'list'|'tree', leafOnly, list }
const draftUserOptions = ref([]) // [{ id, display_name }]

watch(
  () => [form.field_type, form.option_set_id],
  async ([ft, sid]) => {
    if (ft !== 'select' || !sid) {
      draftOptionSet.value = null
      return
    }
    const list = typeOptions[sid]
    if (list) {
      // 类型级端点不下发集合元信息：结构由 parent_id 推断，选取层级按「仅叶子」
      draftOptionSet.value = { kind: inferSetKind(list), leafOnly: true, list }
      return
    }
    if (!optionSetsOk.value) {
      draftOptionSet.value = null
      return
    }
    try {
      const [opts, setInfo] = await Promise.all([
        api.get(`/api/option-sets/${sid}/options`),
        api.get(`/api/option-sets/${sid}`),
      ])
      draftOptionSet.value = {
        kind: setInfo?.kind === 'tree' ? 'tree' : 'list',
        leafOnly: setInfo?.leaf_only !== false,
        list: opts,
      }
    } catch {
      draftOptionSet.value = null
    }
  },
  { immediate: true },
)

watch(
  () => form.field_type,
  async (ft) => {
    if (ft === 'user' && !draftUserOptions.value.length) {
      draftUserOptions.value = await api.get('/api/users/options')
    }
  },
  { immediate: true },
)

// 平铺集合的默认值选项（仅启用项）
const draftFlatChoices = computed(() =>
  (draftOptionSet.value?.list || [])
    .filter((o) => o.enabled)
    .map((o) => ({ value: o.value, label: o.label })),
)

// 树形集合的默认值级联数据（与填报表单 treeChoices 同构：启用项按 parent_id 组树）
const draftTreeChoices = computed(() => {
  const s = draftOptionSet.value
  if (!s || s.kind !== 'tree') return []
  const enabled = s.list.filter((o) => o.enabled)
  const nodes = new Map(enabled.map((o) => [o.id, { label: o.label, value: o.value, children: [] }]))
  const roots = []
  for (const o of enabled) {
    const node = nodes.get(o.id)
    const parent = o.parent_id ? nodes.get(o.parent_id) : null
    if (parent) parent.children.push(node)
    else roots.push(node)
  }
  const finalize = (n) => {
    if (n.children.length === 0) delete n.children
    else n.children.forEach(finalize)
    return n
  }
  return roots.map(finalize)
})

const draftUserChoices = computed(() =>
  draftUserOptions.value.map((u) => ({ value: String(u.id), label: u.display_name || `#${u.id}` })),
)

function needsOptionSet(code) {
  return typeDef(code)?.needs_option_set || false
}

function openCreate() {
  editingId.value = null
  editingSortOrder.value = 0
  Object.assign(form, {
    name: '',
    tips: '',
    default_value: '',
    key: '',
    field_type: 'text',
    required: false,
    unique: false,
    option_set_id: null,
    enabled: true,
  })
  resetConfig('text')
  resetVisibility()
  formRef.value?.clearValidate?.()
  drawerVisible.value = true
  nextTick(markFormClean)
}

function openEdit(row) {
  editingId.value = row.id
  editingSortOrder.value = row.sort_order
  Object.assign(form, {
    name: row.name,
    tips: row.tips || '',
    default_value: row.default_value || '',
    key: row.key,
    field_type: row.field_type,
    required: row.required,
    unique: !!row.unique,
    option_set_id: row.option_set_id,
    enabled: row.enabled,
  })
  // config 由后端以 json.RawMessage 输出（API 返回即对象），
  // 且迁移 0014 + NormalizeConfig 保证与 schema 键集一致，直接展开严格读值
  form.config = { ...row.config }
  loadVisibility(row)
  formRef.value?.clearValidate?.()
  drawerVisible.value = true
  nextTick(markFormClean)
}

// 类型切换后清空关联选项集、重置配置为默认值；不支持唯一的类型关闭唯一开关
function onFieldTypeChange(val) {
  if (!needsOptionSet(val)) {
    form.option_set_id = null
  }
  resetConfig(val)
  if (!uniqueSupported(val)) {
    form.unique = false
  }
}

async function onSave() {
  if (blockIfReadonly()) return
  const validateResult = await formRef.value.validate()
  if (validateResult !== true) return
  const body = {
    name: form.name,
    tips: form.tips,
    default_value: form.default_value,
    key: form.key,
    field_type: form.field_type,
    required: form.required,
    unique: showUnique.value ? form.unique : false,
    option_set_id: showOptionSet.value ? form.option_set_id : null,
    config: form.config,
    visibility: buildVisibility(),
    enabled: form.enabled,
  }
  saving.value = true
  try {
    if (editingId.value === null) {
      await api.post(`/api/registry-types/${selectedTypeId.value}/fields`, body)
      MessagePlugin.success('新增成功')
    } else {
      await api.put(`/api/fields/${editingId.value}`, {
        ...body,
        sort_order: editingSortOrder.value,
      })
      MessagePlugin.success('保存成功')
    }
    drawerVisible.value = false
    await loadFields()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    saving.value = false
  }
}

// ========== 显示条件（fields.visibility，迁移 0021） ==========
// 条件字段仅当源字段（同类型、启用、select/multiselect/switch）的值命中
// 勾选取值时显示；源字段自身不得再配置条件（禁链式，与服务端校验一致）。
const visEnabled = ref(false)
const visSourceId = ref(null)
const visValues = ref([])
const visChoices = ref([]) // 条件取值可选项 [{value,label}]

const SWITCH_VIS_CHOICES = [
  { value: '1', label: '是' },
  { value: '0', label: '否' },
]

// 合法源字段：非自身、启用、可选值类型、自身无条件、select/multiselect 挂了选项集
const visSourceOptions = computed(() =>
  fields.value
    .filter(
      (f) =>
        f.id !== editingId.value &&
        f.enabled &&
        ['select', 'multiselect', 'switch'].includes(f.field_type) &&
        !f.visibility?.source_field_id &&
        (f.field_type === 'switch' || f.option_set_id != null),
    )
    .map((f) => ({ value: f.id, label: `${f.name}（${typeLabel(f.field_type)}）` })),
)

// 源字段 → 取值候选：是否=固定两项；单选/多选取类型级选项（源字段启用，其选项集必在返回内）
function syncVisChoices() {
  const id = visSourceId.value
  if (!id) {
    visChoices.value = []
    return
  }
  const src = fields.value.find((f) => f.id === id)
  if (!src) {
    visChoices.value = []
    return
  }
  if (src.field_type === 'switch') {
    visChoices.value = SWITCH_VIS_CHOICES
    return
  }
  const list = typeOptions[src.option_set_id] || []
  visChoices.value = list
    .filter((o) => o.enabled)
    .map((o) => ({ value: o.value, label: o.label }))
}

watch(visSourceId, () => {
  visValues.value = []
  syncVisChoices()
})

function resetVisibility() {
  visEnabled.value = false
  visSourceId.value = null
  visValues.value = []
  visChoices.value = []
}

// 编辑回显：条件对象 → 表单状态（取值候选按需异步拉取）
function loadVisibility(row) {
  resetVisibility()
  const cond = row.visibility
  if (!cond?.source_field_id) return
  visEnabled.value = true
  visSourceId.value = cond.source_field_id
  visValues.value = [...(cond.values || [])]
  syncVisChoices()
}

function buildVisibility() {
  if (visEnabled.value && visSourceId.value && visValues.value.length) {
    return { source_field_id: visSourceId.value, values: [...visValues.value] }
  }
  return null
}

// ========== 初始化 ==========
onMounted(async () => {
  try {
    await Promise.all([loadRegistryTypes(), loadOptionSets(), loadFieldTypes()])
  } catch (err) {
    MessagePlugin.error(err.message)
  }
})
</script>

<template>
  <t-card :title="route.meta.title">
    <template #actions>
      <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
        <t-button theme="primary" :disabled="!selectedTypeId || licenseReadonly" @click="openCreate">
          新增字段
        </t-button>
      </t-tooltip>
    </template>

    <!-- 无信息类型时提示先创建 -->
    <t-empty v-if="registryTypes.length === 0" title="请先创建信息类型" />
    <template v-else>
      <!-- 选项集列表需选项管理权限：仅有字段管理权时降级提示（选项集下拉不可用） -->
      <t-alert
        v-if="!optionSetsOk"
        theme="warning"
        :close-btn="false"
        style="margin-bottom: 12px"
        message="未获取到选项集列表（需要「选项管理」权限）：可查看与编辑字段，但无法为单选/多选字段选择关联选项集。"
      />
      <!-- 工具栏：信息类型选择 + 搜索 -->
      <div class="toolbar">
        <t-select
          v-model="selectedTypeId"
          class="type-select"
          :options="registryTypes.map((t) => ({ value: t.id, label: t.name }))"
          placeholder="选择信息类型"
          @change="onTypeChange"
        />
        <t-input
          v-model="searchKeyword"
          class="search-input"
          clearable
          placeholder="搜索字段名称 / 标识"
        >
          <template #prefix-icon>
            <SearchIcon />
          </template>
        </t-input>
      </div>

      <t-table
        row-key="id"
        :columns="columns"
        :data="filteredFields"
        :loading="fieldsLoading"
        hover
      >
        <template #key="{ row }">
          <span class="field-key">{{ row.key }}</span>
        </template>
        <template #field_type="{ row }">
          <t-tag :theme="FIELD_TYPE_THEMES[row.field_type] || 'default'" variant="light">
            {{ typeLabel(row.field_type) }}
          </t-tag>
        </template>
        <template #required="{ row }">
          <t-tag :theme="row.required ? 'warning' : 'default'" variant="light">
            {{ row.required ? '是' : '否' }}
          </t-tag>
        </template>
        <template #unique="{ row }">
          <t-tag :theme="row.unique ? 'success' : 'default'" variant="light">
            {{ row.unique ? '是' : '否' }}
          </t-tag>
        </template>
        <template #option_set_id="{ row }">
          {{ optionSetName(row.option_set_id) }}
        </template>
        <template #enabled="{ row }">
          <t-switch
            :value="row.enabled"
            :disabled="licenseReadonly"
            @change="(val) => onEnabledChange(row, val)"
          />
        </template>
        <template #sort_order="{ row }">
          <!-- 上移/下移独立成列，与操作列分离 -->
          <t-space size="2">
            <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
              <t-button
                variant="text"
                shape="square"
                size="small"
                :disabled="licenseReadonly || !canMove(row, 'up')"
                @click="moveField(row, 'up')"
              >
                <template #icon>
                  <ArrowUpIcon />
                </template>
              </t-button>
            </t-tooltip>
            <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
              <t-button
                variant="text"
                shape="square"
                size="small"
                :disabled="licenseReadonly || !canMove(row, 'down')"
                @click="moveField(row, 'down')"
              >
                <template #icon>
                  <ArrowDownIcon />
                </template>
              </t-button>
            </t-tooltip>
          </t-space>
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
              <t-link theme="primary" :disabled="licenseReadonly" @click="openEdit(row)">编辑</t-link>
            </t-tooltip>
            <t-popconfirm
              v-if="!licenseReadonly"
              theme="danger"
              :content="`确定删除「${row.name}」吗？仅无数据的字段可删除；已有数据的字段请改用停用。`"
              :confirm-btn="{ content: '删除', theme: 'danger' }"
              @confirm="onDelete(row)"
            >
              <t-link theme="danger">删除</t-link>
            </t-popconfirm>
            <t-tooltip v-else :content="LICENSE_READONLY_TIP">
              <t-link theme="danger" disabled>删除</t-link>
            </t-tooltip>
          </t-space>
        </template>
      </t-table>
    </template>

    <!-- 新增 / 编辑抽屉 -->
    <t-drawer
      :visible="drawerVisible"
      :header="editingId === null ? '新增字段' : '编辑字段'"
      size="480px"
      size-draggable
      :close-btn="true"
      @update:visible="onDrawerVisibleChange"
    >
      <t-form ref="formRef" :data="form" :rules="formRules" label-width="90px">
        <t-form-item label="字段名称" name="name" required-mark>
          <t-input v-model="form.name" clearable placeholder="如 填报人 / 负责人" />
        </t-form-item>
        <t-form-item label="字段说明" name="tips">
          <t-input v-model="form.tips" clearable :maxlength="200" placeholder="显示在填报控件下方的说明文字（选填）" />
        </t-form-item>
        <t-form-item label="字段标识" name="key" required-mark>
          <t-input
            v-model="form.key"
            clearable
            :disabled="editingId !== null"
            :tips="editingId !== null ? '标识创建后不可修改' : undefined"
            placeholder="字母开头，如 contact_person"
          />
        </t-form-item>
        <t-form-item label="类型" name="field_type" required-mark>
          <t-select
            v-model="form.field_type"
            :options="fieldTypeOptions"
            @change="onFieldTypeChange"
          />
        </t-form-item>
        <t-form-item v-if="showDefault" label="默认值" name="default_value">
          <t-switch
            v-if="form.field_type === 'switch'"
            :value="form.default_value === '1'"
            @change="(v) => (form.default_value = v ? '1' : '0')"
          />
          <!-- 单选/人员默认值与填报控件同源：平铺=下拉、树形=级联、人员=真实用户列表 -->
          <t-select
            v-else-if="form.field_type === 'select' && draftOptionSet?.kind !== 'tree'"
            v-model="form.default_value"
            clearable
            :options="draftFlatChoices"
            placeholder="选择默认选项"
          />
          <t-cascader
            v-else-if="form.field_type === 'select'"
            v-model="form.default_value"
            clearable
            :check-strictly="draftOptionSet?.leafOnly === false"
            :options="draftTreeChoices"
            placeholder="选择默认选项"
          />
          <t-select
            v-else-if="form.field_type === 'user'"
            v-model="form.default_value"
            clearable
            filterable
            :options="draftUserChoices"
            placeholder="选择默认人员"
          />
          <t-date-picker
            v-else-if="form.field_type === 'date'"
            v-model="form.default_value"
            clearable
            style="width: 100%"
          />
          <t-date-picker
            v-else-if="form.field_type === 'datetime'"
            v-model="form.default_value"
            clearable
            enable-time-picker
            format="YYYY-MM-DD HH:mm:ss"
            style="width: 100%"
          />
          <t-time-picker
            v-else-if="form.field_type === 'time'"
            v-model="form.default_value"
            clearable
            :format="form.config.with_seconds === 1 ? 'HH:mm:ss' : 'HH:mm'"
            style="width: 100%"
          />
          <t-input
            v-else
            v-model="form.default_value"
            clearable
            :placeholder="defaultPlaceholder(form.field_type)"
          />
        </t-form-item>
        <!-- 必填/唯一各自独立成行；唯一仅支持唯一的类型显示 -->
        <t-form-item label="必填" name="required" help="开启后填报时该项必须填写">
          <t-switch v-model="form.required" />
        </t-form-item>
        <t-form-item
          v-if="showUnique"
          label="唯一"
          name="unique"
          help="开启将校验存量数据与新值，重复值会被拒绝"
        >
          <t-switch v-model="form.unique" />
        </t-form-item>
        <t-form-item
          v-if="showOptionSet"
          label="关联选项集"
          name="option_set_id"
          :required-mark="true"
        >
          <t-select
            v-model="form.option_set_id"
            :options="optionSets.map((s) => ({ value: s.id, label: s.kind === 'tree' ? `${s.name}（树形）` : s.name }))"
            placeholder="选择选项集"
          />
        </t-form-item>
        <!-- 字段配置：按服务端类型目录的 config schema 动态渲染；
             Group 分组（list/print/export）渲染为独立设置卡，其余为基础配置 -->
        <template v-for="p in baseConfigSchema" :key="p.key">
          <t-form-item v-if="p.control === 'switch'" :label="p.label" name="config" :help="p.hint || undefined">
            <t-switch v-model="form.config[p.key]" :custom-value="[1, 0]" />
          </t-form-item>
          <t-form-item v-else-if="p.control === 'date'" :label="p.label" name="config" :help="p.hint || undefined">
            <t-date-picker v-model="form.config[p.key]" clearable style="width: 100%" />
          </t-form-item>
          <t-form-item v-else-if="p.enum" :label="p.label" name="config" :help="p.hint || undefined">
            <t-select
              v-model="form.config[p.key]"
              :options="enumOptions(p)"
            />
          </t-form-item>
          <t-form-item v-else-if="p.type === 'number'" :label="p.label" name="config" :help="p.hint || undefined">
            <t-input-number
              v-model="form.config[p.key]"
              :min="p.min"
              :max="p.max"
              theme="column"
              clearable
              :placeholder="p.default === undefined || p.default === null ? '不限制' : ''"
              style="width: 100%"
              @change="(v) => clearConfigParam(p.key, v)"
            />
          </t-form-item>
          <t-form-item v-else :label="p.label" name="config" :help="p.hint || undefined">
            <t-input
              v-model="form.config[p.key]"
              clearable
              :placeholder="p.kind === 'regex' ? '正则表达式，如 ^A[0-9]{3}$' : ''"
            />
          </t-form-item>
        </template>

        <!-- 列表设置卡：数据填报列表列头的排序开关（实际排序在服务端 SQL 完成） -->
        <div v-if="listConfigSchema.length" class="config-card">
          <div class="config-card-title">列表设置</div>
          <div class="config-card-hint">
            「列表可排序」决定数据填报列表该列是否显示排序箭头；单值有序类型默认开启，长文/多选/人员/富文本/上传默认关闭。「列表可筛选」决定数据列表筛选栏是否显示该字段，仅单选/多选类型支持，默认开启
          </div>
          <template v-for="p in listConfigSchema" :key="p.key">
            <t-form-item v-if="p.control === 'switch'" :label="p.label" name="config" :help="p.hint || undefined">
              <t-switch v-model="form.config[p.key]" :custom-value="[1, 0]" />
            </t-form-item>
          </template>
        </div>

        <!-- 打印设置卡：可见性/独占整行/类型级呈现形态 + 渲染示例（打印态） -->
        <div class="config-card">
          <div class="config-card-title">打印设置</div>
          <div class="config-card-hint">
            作用于详情页双列网格与打印/PDF（所见即所得）；「独占整行」为卡片式布局统一语义，Excel 列式表格不适用
          </div>
          <template v-for="p in printConfigSchema" :key="p.key">
            <t-form-item v-if="p.control === 'switch'" :label="p.label" name="config">
              <t-switch v-model="form.config[p.key]" :custom-value="[1, 0]" />
            </t-form-item>
            <t-form-item v-else-if="p.enum" :label="p.label" name="config">
              <t-select v-model="form.config[p.key]" :options="enumOptions(p)" />
            </t-form-item>
          </template>
          <div class="config-preview">
            <span class="config-preview-label">打印呈现示例</span>
            <FieldValueView
              :field="previewField"
              :value="SAMPLE_VALUES[form.field_type]"
              mode="print"
              :resolvers="previewResolvers"
            />
          </div>
        </div>

        <!-- 导出设置卡：导出可见性/类型级呈现形态 + 渲染示例（Excel 单元格口径） -->
        <div class="config-card">
          <div class="config-card-title">导出设置</div>
          <div class="config-card-hint">
            「导出时可见」为导出对话框「导出字段」的默认预选（导出时可手动增删）；呈现示例为 Excel 单元格文本形态
          </div>
          <template v-for="p in exportConfigSchema" :key="p.key">
            <t-form-item v-if="p.control === 'switch'" :label="p.label" name="config">
              <t-switch v-model="form.config[p.key]" :custom-value="[1, 0]" />
            </t-form-item>
            <t-form-item v-else-if="p.enum" :label="p.label" name="config">
              <t-select v-model="form.config[p.key]" :options="enumOptions(p)" />
            </t-form-item>
          </template>
          <div class="config-preview">
            <span class="config-preview-label">导出呈现示例</span>
            <FieldValueView
              :field="previewField"
              :value="SAMPLE_VALUES[form.field_type]"
              mode="export"
              :resolvers="previewResolvers"
            />
          </div>
        </div>
        <!-- 显示条件卡：条件字段仅当源字段值命中时显示（迁移 0021） -->
        <div class="config-card">
          <div class="config-card-title">显示条件</div>
          <div class="config-card-hint">
            配置后本字段仅当所选源字段（单选/多选/是否）的值命中勾选项时显示；隐藏时不参与必填校验，详情/打印/导出仍展示存量值
          </div>
          <t-form-item label="启用条件" name="visibility">
            <t-switch v-model="visEnabled" />
          </t-form-item>
          <template v-if="visEnabled">
            <t-form-item label="源字段">
              <t-select
                v-model="visSourceId"
                :options="visSourceOptions"
                placeholder="选择源字段"
              />
            </t-form-item>
            <t-form-item v-if="visSourceId" label="命中取值">
              <t-checkbox-group v-model="visValues">
                <t-checkbox v-for="c in visChoices" :key="c.value" :value="c.value">
                  {{ c.label }}
                </t-checkbox>
              </t-checkbox-group>
            </t-form-item>
          </template>
        </div>
        <t-form-item label="启用" name="enabled">
          <t-switch v-model="form.enabled" />
        </t-form-item>
      </t-form>
      <template #footer>
        <t-space>
          <t-button variant="outline" @click="onDrawerVisibleChange(false)">取消</t-button>
          <!-- 新建用「创建」，编辑用「保存」；只读态禁用（API 层同样拦截） -->
          <t-button theme="primary" :loading="saving" :disabled="licenseReadonly" @click="onSave">
            {{ editingId === null ? '创建' : '保存' }}
          </t-button>
        </t-space>
      </template>
    </t-drawer>
  </t-card>
</template>

<style scoped>
.toolbar {
  display: flex;
  gap: var(--td-comp-margin-s);
  margin-bottom: var(--td-comp-margin-l);
}
/* 打印/导出设置卡：区块化排布 */
.config-card {
  border: 1px solid var(--td-component-border);
  border-radius: var(--td-radius-medium);
  padding: var(--td-comp-paddingTB-l) var(--td-comp-paddingLR-l);
  margin-bottom: var(--td-comp-margin-l);
  background: var(--td-bg-color-secondarycontainer);
}
.config-card-title {
  font: var(--td-font-body-medium);
  font-weight: 600;
  color: var(--td-text-color-primary);
  margin-bottom: var(--td-comp-margin-xs);
}
.config-card-hint {
  font: var(--td-font-body-small);
  color: var(--td-text-color-secondary);
  margin-bottom: var(--td-comp-margin-m);
}
.config-preview {
  margin-top: var(--td-comp-margin-s);
  padding: var(--td-comp-paddingTB-s) var(--td-comp-paddingLR-s);
  border: 1px dashed var(--td-component-stroke);
  border-radius: var(--td-radius-small);
  background: var(--td-bg-color-container);
  display: flex;
  flex-direction: column;
  gap: var(--td-comp-margin-xs);
}
.config-preview-label {
  font: var(--td-font-body-small);
  color: var(--td-text-color-secondary);
  user-select: none;
}

.type-select {
  width: 240px;
}

.search-input {
  width: 220px;
}

.field-key {
  font-family: var(--td-font-family);
}
</style>
