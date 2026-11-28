<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { SearchIcon, ArrowUpIcon, ArrowDownIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'

const route = useRoute()

// ========== 信息类型 ==========
const registryTypes = ref([])
const selectedTypeId = ref(null)

// ========== 字段列表 ==========
const fields = ref([])
const fieldsLoading = ref(false)

// ========== 选项集 ==========
const optionSets = ref([])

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
  } finally {
    fieldsLoading.value = false
  }
}

async function loadOptionSets() {
  optionSets.value = await api.get('/api/option-sets')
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
  try {
    await api.put(`/api/fields/${row.id}`, {
      key: row.key,
      name: row.name,
      field_type: row.field_type,
      required: row.required,
      unique: row.unique,
      option_set_id: row.option_set_id,
      config: row.config,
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
  if (code === 'select') return '选项的存储值'
  if (code === 'user') return '用户 ID（数字）'
  return ''
}

// parseConfigSafe 字符串形态的 config 兜底解析（对象形态已在 openEdit 直接展开）
function parseConfigSafe(c) {
  try {
    return JSON.parse(c || '{}') || {}
  } catch {
    return {}
  }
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

// 当前类型的配置项 schema
const activeConfigSchema = computed(() => typeDef(form.field_type)?.config_schema || [])

// 按 schema 默认值重置 config
function resetConfig(code) {
  const cfg = {}
  for (const p of typeDef(code)?.config_schema || []) {
    if (p.default !== undefined) cfg[p.key] = p.default
  }
  form.config = cfg
}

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
  formRef.value?.clearValidate?.()
  drawerVisible.value = true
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
  // config 由后端以 json.RawMessage 输出（API 返回即对象；历史数据兼容字符串），
  // 直接 JSON.parse 对象会抛错被吞成 {}，导致编辑保存时把自定义 config 重置为默认
  const parsed =
    row.config && typeof row.config === 'object' ? { ...row.config } : parseConfigSafe(row.config)
  // 存量字段可能早于新增 schema 配置项（如 print_visible）：补齐带默认值的缺失键，
  // 避免 v-model 收到 undefined（t-switch custom-value [1,0] 下开关状态异常）
  for (const p of typeDef(row.field_type)?.config_schema || []) {
    if (p.default !== undefined && parsed[p.key] === undefined) parsed[p.key] = p.default
  }
  form.config = parsed
  formRef.value?.clearValidate?.()
  drawerVisible.value = true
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
  <t-card :title="route.meta.title" hover-shadow>
    <template #actions>
      <t-button theme="primary" :disabled="!selectedTypeId" @click="openCreate">
        新增字段
      </t-button>
    </template>

    <!-- 无信息类型时提示先创建 -->
    <t-empty v-if="registryTypes.length === 0" description="请先创建信息类型" />
    <template v-else>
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
          <t-switch :value="row.enabled" @change="(val) => onEnabledChange(row, val)" />
        </template>
        <template #sort_order="{ row }">
          <!-- 上移/下移独立成列，与操作列分离 -->
          <t-space size="2">
            <t-button
              variant="text"
              shape="square"
              size="small"
              :disabled="!canMove(row, 'up')"
              @click="moveField(row, 'up')"
            >
              <template #icon>
                <ArrowUpIcon />
              </template>
            </t-button>
            <t-button
              variant="text"
              shape="square"
              size="small"
              :disabled="!canMove(row, 'down')"
              @click="moveField(row, 'down')"
            >
              <template #icon>
                <ArrowDownIcon />
              </template>
            </t-button>
          </t-space>
        </template>
        <template #op="{ row }">
          <t-button variant="text" theme="primary" @click="openEdit(row)">编辑</t-button>
          <t-popconfirm
            theme="danger"
            :content="`确定删除「${row.name}」吗？`"
            :confirm-btn="{ content: '删除', theme: 'danger' }"
            @confirm="onDelete(row)"
          >
            <t-button variant="text" theme="danger">删除</t-button>
          </t-popconfirm>
        </template>
      </t-table>
    </template>

    <!-- 新增 / 编辑抽屉 -->
    <t-drawer
      v-model:visible="drawerVisible"
      :header="editingId === null ? '新增字段' : '编辑字段'"
      size="480px"
      size-draggable
      :close-btn="true"
    >
      <t-form ref="formRef" :data="form" :rules="formRules" label-width="90px">
        <t-form-item label="字段名称" name="name" required-mark>
          <t-input v-model="form.name" clearable placeholder="如 填报人 / 负责人" />
        </t-form-item>
        <t-form-item label="字段说明" name="tips">
          <t-input v-model="form.tips" clearable :maxlength="200" placeholder="显示在填报控件下方的说明文字（选填）" />
        </t-form-item>
        <t-form-item label="字段标识" name="key" required-mark>
          <t-input v-model="form.key" clearable placeholder="字母开头，如 contact_person" />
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
        <t-form-item label="必填" name="required">
          <t-switch v-model="form.required" />
        </t-form-item>
        <t-form-item v-if="showUnique" label="唯一" name="unique">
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
            clearable
            :options="optionSets.map((s) => ({ value: s.id, label: s.kind === 'tree' ? `${s.name}（树形）` : s.name }))"
            placeholder="选择选项集"
          />
        </t-form-item>
        <!-- 字段配置：按服务端类型目录的 config schema 动态渲染 -->
        <template v-for="p in activeConfigSchema" :key="p.key">
          <t-form-item v-if="p.control === 'switch'" :label="p.label" name="config">
            <t-switch v-model="form.config[p.key]" :custom-value="[1, 0]" />
          </t-form-item>
          <t-form-item v-else-if="p.control === 'date'" :label="p.label" name="config">
            <t-date-picker v-model="form.config[p.key]" clearable style="width: 100%" />
          </t-form-item>
          <t-form-item v-else-if="p.enum" :label="p.label" name="config">
            <t-select
              v-model="form.config[p.key]"
              :options="p.enum.map((v) => ({ value: v, label: { dropdown: '下拉选择', radio: '平铺单选按钮', checkbox: '平铺多选框' }[v] || v }))"
            />
          </t-form-item>
          <t-form-item v-else-if="p.type === 'number'" :label="p.label" name="config">
            <t-input-number
              v-model="form.config[p.key]"
              :min="p.min"
              :max="p.max"
              theme="column"
              style="width: 100%"
            />
          </t-form-item>
          <t-form-item v-else :label="p.label" name="config">
            <t-input
              v-model="form.config[p.key]"
              clearable
              :placeholder="p.kind === 'regex' ? '正则表达式，如 ^A[0-9]{3}$' : ''"
            />
          </t-form-item>
        </template>
        <t-form-item label="启用" name="enabled">
          <t-switch v-model="form.enabled" />
        </t-form-item>
      </t-form>
      <template #footer>
        <t-space>
          <t-button variant="outline" @click="drawerVisible = false">取消</t-button>
          <!-- 新建用「创建」，编辑用「保存」 -->
          <t-button theme="primary" :loading="saving" @click="onSave">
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

.type-select {
  width: 240px;
}

.search-input {
  width: 240px;
}

.field-key {
  font-family: var(--td-font-family);
}

:deep(.t-table__cell--op .t-button) {
  margin-right: var(--td-comp-margin-xs);
}
</style>
