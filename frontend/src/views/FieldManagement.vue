<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { SearchIcon, ArrowUpIcon, ArrowDownIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'

const route = useRoute()

// ========== 登记类型 ==========
const registryTypes = ref([])
const selectedTypeId = ref(null)

// ========== 字段列表 ==========
const fields = ref([])
const fieldsLoading = ref(false)

// ========== 选项集 ==========
const optionSets = ref([])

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

// 字段类型中文映射
const FIELD_TYPE_LABELS = {
  text: '文本',
  textarea: '多行文本',
  number: '数字',
  date: '日期',
  select: '单选',
  multiselect: '多选',
}
// 字段类型标签主题色
const FIELD_TYPE_THEMES = {
  text: 'default',
  textarea: 'default',
  number: 'primary',
  date: 'warning',
  select: 'success',
  multiselect: 'success',
}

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
  { colKey: 'sort_order', title: '排序', width: 80 },
  { colKey: 'key', title: '字段标识', width: 180 },
  { colKey: 'name', title: '字段名称', minWidth: 140 },
  { colKey: 'field_type', title: '类型', width: 110 },
  { colKey: 'required', title: '必填', width: 80 },
  { colKey: 'option_set_id', title: '关联选项集', width: 140 },
  { colKey: 'enabled', title: '启用', width: 90 },
  { colKey: 'op', title: '操作', width: 200 },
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

// 切换登记类型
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
      option_set_id: row.option_set_id,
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
  key: '',
  field_type: 'text',
  required: false,
  option_set_id: null,
  enabled: true,
})

// 动态校验规则：单选类型必须关联选项集
const formRules = computed(() => {
  const rules = {
    name: [{ required: true, message: '请输入字段名称', trigger: 'blur' }],
    key: [{ required: true, message: '请输入字段标识', trigger: 'blur' }],
  }
  if (['select', 'multiselect'].includes(form.field_type)) {
    rules.option_set_id = [{ required: true, message: '请选择关联选项集', trigger: 'change' }]
  }
  return rules
})

// 类型选项（六个）
const fieldTypeOptions = Object.entries(FIELD_TYPE_LABELS).map(([value, label]) => ({ value, label }))

// 仅 select/multiselect 显示关联选项集
const showOptionSet = computed(() => ['select', 'multiselect'].includes(form.field_type))

function openCreate() {
  editingId.value = null
  editingSortOrder.value = 0
  Object.assign(form, {
    name: '',
    key: '',
    field_type: 'text',
    required: false,
    option_set_id: null,
    enabled: true,
  })
  formRef.value?.clearValidate?.()
  drawerVisible.value = true
}

function openEdit(row) {
  editingId.value = row.id
  editingSortOrder.value = row.sort_order
  Object.assign(form, {
    name: row.name,
    key: row.key,
    field_type: row.field_type,
    required: row.required,
    option_set_id: row.option_set_id,
    enabled: row.enabled,
  })
  formRef.value?.clearValidate?.()
  drawerVisible.value = true
}

// 类型切换后非选项类型清空关联选项集
function onFieldTypeChange(val) {
  if (!['select', 'multiselect'].includes(val)) {
    form.option_set_id = null
  }
}

async function onSave() {
  const validateResult = await formRef.value.validate()
  if (validateResult !== true) return
  const body = {
    name: form.name,
    key: form.key,
    field_type: form.field_type,
    required: form.required,
    option_set_id: showOptionSet.value ? form.option_set_id : null,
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
    await Promise.all([loadRegistryTypes(), loadOptionSets()])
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

    <!-- 无登记类型时提示先创建 -->
    <t-empty v-if="registryTypes.length === 0" description="请先创建登记类型" />
    <template v-else>
      <!-- 工具栏：登记类型选择 + 搜索 -->
      <div class="toolbar">
        <t-select
          v-model="selectedTypeId"
          class="type-select"
          :options="registryTypes.map((t) => ({ value: t.id, label: t.name }))"
          placeholder="选择登记类型"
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
            {{ FIELD_TYPE_LABELS[row.field_type] || row.field_type }}
          </t-tag>
        </template>
        <template #required="{ row }">
          <t-tag :theme="row.required ? 'warning' : 'default'" variant="light">
            {{ row.required ? '是' : '否' }}
          </t-tag>
        </template>
        <template #option_set_id="{ row }">
          {{ optionSetName(row.option_set_id) }}
        </template>
        <template #enabled="{ row }">
          <t-switch :value="row.enabled" @change="(val) => onEnabledChange(row, val)" />
        </template>
        <template #op="{ row }">
          <t-button
            variant="text"
            shape="square"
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
            :disabled="!canMove(row, 'down')"
            @click="moveField(row, 'down')"
          >
            <template #icon>
              <ArrowDownIcon />
            </template>
          </t-button>
          <t-button variant="text" theme="primary" @click="openEdit(row)">编辑</t-button>
          <t-popconfirm content="确认删除该字段？" theme="danger" @confirm="onDelete(row)">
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
      :close-btn="true"
    >
      <t-form ref="formRef" :data="form" :rules="formRules" label-align="top">
        <t-form-item label="字段名称" name="name">
          <t-input v-model="form.name" clearable placeholder="如 值班人员" />
        </t-form-item>
        <t-form-item label="字段标识" name="key">
          <t-input v-model="form.key" clearable placeholder="如 duty_person" />
        </t-form-item>
        <t-form-item label="类型" name="field_type">
          <t-select
            v-model="form.field_type"
            :options="fieldTypeOptions"
            @change="onFieldTypeChange"
          />
        </t-form-item>
        <t-form-item label="必填" name="required">
          <t-switch v-model="form.required" />
        </t-form-item>
        <t-form-item v-if="showOptionSet" label="关联选项集" name="option_set_id">
          <t-select
            v-model="form.option_set_id"
            clearable
            :options="optionSets.map((s) => ({ value: s.id, label: s.name }))"
            placeholder="选择选项集"
          />
        </t-form-item>
        <t-form-item label="启用" name="enabled">
          <t-switch v-model="form.enabled" />
        </t-form-item>
      </t-form>
      <template #footer>
        <t-space>
          <t-button variant="outline" @click="drawerVisible = false">取消</t-button>
          <t-button theme="primary" :loading="saving" @click="onSave">保存</t-button>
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
