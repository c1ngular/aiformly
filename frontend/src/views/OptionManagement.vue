<template>
  <div class="page-container">
    <t-card title="选项管理">
      <template #actions>
        <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
          <t-button theme="primary" :disabled="licenseReadonly || !!loadError" @click="openSetCreate">
            <template #icon><AddIcon /></template>
            新增选项集
          </t-button>
        </t-tooltip>
      </template>

      <!-- 管理读端点需 option_admin.admin：无权限时说明原因而非空白页 -->
      <t-alert
        v-if="loadError"
        theme="error"
        :close-btn="false"
        style="margin-bottom: 12px"
        :message="`无法读取选项集：${loadError}`"
      />

      <t-table
        :data="sets"
        :columns="setColumns"
        row-key="id"
        :loading="loading"
        hover
      >
        <template #kind="{ row }">
          <t-tag :theme="row.kind === 'tree' ? 'warning' : 'default'" variant="light">
            {{ row.kind === 'tree' ? '树形' : '平铺' }}
          </t-tag>
        </template>
        <template #in_use="{ row }">
          <t-tag :theme="row.in_use ? 'success' : 'default'" variant="light">
            {{ row.in_use ? '被引用' : '未引用' }}
          </t-tag>
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-link theme="primary" hover="color" @click="openOptions(row)">选项</t-link>
            <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
              <t-link theme="primary" hover="color" :disabled="licenseReadonly" @click="openSetEdit(row)">编辑</t-link>
            </t-tooltip>
            <t-popconfirm
              v-if="!licenseReadonly"
              theme="danger"
              :content="row.in_use
                ? `确定删除「${row.name}」吗？该选项集被字段引用，删除将被拒绝。`
                : `确定删除「${row.name}」吗？`"
              :confirm-btn="{ content: '删除', theme: 'danger' }"
              @confirm="deleteSet(row)"
            >
              <t-link theme="danger" hover="color">删除</t-link>
            </t-popconfirm>
            <t-tooltip v-else :content="LICENSE_READONLY_TIP">
              <t-link theme="danger" hover="color" disabled>删除</t-link>
            </t-tooltip>
          </t-space>
        </template>
        <template #empty>
          <t-empty title="暂无选项集，点击右上角新增" />
        </template>
      </t-table>
    </t-card>

    <!-- 选项集 新增/编辑 -->
    <t-drawer
      :visible="setDrawerVisible"
      :header="editingSetId ? '编辑选项集' : '新增选项集'"
      size="420px"
      size-draggable
      :footer="true"
      @update:visible="onSetDrawerVisibleChange"
    >
      <t-form ref="setFormRef" :data="setForm" :rules="setFormRules" label-width="90px">
        <t-form-item label="标识" name="code" required-mark>
          <t-input v-model="setForm.code" :disabled="!!editingSetId" placeholder="如 shift、dept" />
        </t-form-item>
        <t-form-item label="名称" name="name" required-mark>
          <t-input v-model="setForm.name" placeholder="如 班次、部门" />
        </t-form-item>
        <t-form-item label="结构" name="kind">
          <t-radio-group v-model="setForm.kind" :disabled="!!editingSetId">
            <t-radio value="list">平铺</t-radio>
            <t-radio value="tree">树形（最多 3 层）</t-radio>
          </t-radio-group>
        </t-form-item>
        <t-form-item v-if="setForm.kind === 'tree'" label="选取层级" name="leaf_only">
          <t-space direction="vertical" size="4">
            <t-switch v-model="setForm.leafOnly" :label="['仅叶子', '任意层级']" />
            <span class="set-kind-tip">
              {{ setForm.leafOnly ? '填报时只能选择末级节点（推荐：保证统计分组粒度一致）' : '填报时可选任意层级节点，父节点本身可作为合法值' }}
            </span>
          </t-space>
        </t-form-item>
        <t-form-item label="描述" name="description">
          <t-textarea v-model="setForm.description" :autosize="{ minRows: 2 }" placeholder="用途说明（可选）" />
        </t-form-item>
      </t-form>
      <template #footer>
        <t-space>
          <t-button variant="outline" @click="onSetDrawerVisibleChange(false)">取消</t-button>
          <!-- 新建用「创建」，编辑用「保存」；只读态禁用（API 层同样拦截） -->
          <t-button theme="primary" :loading="saving" :disabled="licenseReadonly" @click="saveSet">
            {{ editingSetId ? '保存' : '创建' }}
          </t-button>
        </t-space>
      </template>
    </t-drawer>

    <!-- 选项管理抽屉 -->
    <t-drawer
      v-model:visible="optionsDrawerVisible"
      :header="`选项管理 — ${activeSet?.name || ''}（${activeSet?.kind === 'tree' ? '树形' : '平铺'}）`"
      size="680px"
      size-draggable
      :footer="false"
    >
      <div class="option-add-form">
        <t-form ref="addFormRef" :data="addForm" :rules="addFormRules" layout="inline" label-width="90px">
          <t-form-item v-if="activeSet?.kind === 'tree'" label="父选项" name="parent_id">
            <t-select
              v-model="addForm.parent_id"
              clearable
              :options="parentChoices"
              placeholder="留空为根节点"
              style="width: 150px"
            />
          </t-form-item>
          <t-form-item label="名称" name="label" required-mark>
            <t-input v-model="addForm.label" placeholder="展示名" style="width: 140px" />
          </t-form-item>
          <t-form-item label="值" name="value" required-mark>
            <t-input v-model="addForm.value" placeholder="存储值，不可含逗号" style="width: 140px" />
          </t-form-item>
          <t-form-item label="颜色" name="color">
            <t-color-picker
              v-model="addForm.color"
              clearable
              format="HEX"
              :enable-alpha="false"
              size="small"
              style="width: 120px"
            />
          </t-form-item>
          <t-form-item>
            <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
              <t-button theme="primary" :loading="adding" :disabled="licenseReadonly" @click="addOptions">添加</t-button>
            </t-tooltip>
          </t-form-item>
        </t-form>
      </div>

      <t-list v-loading="optionsLoading" :split="true">
        <t-list-item v-for="item in displayOptions" :key="item.id">
          <div class="option-row" :style="{ paddingLeft: item.depth * 28 + 'px' }">
            <t-icon v-if="item.depth > 0" name="corner-down-right" class="option-branch-icon" />
            <span class="option-label">
              <i
                v-if="item.color"
                class="option-color-dot"
                :style="{ background: item.color }"
              />
              {{ item.label }}
            </span>
            <t-tag size="small" variant="outline">{{ item.value }}</t-tag>
            <t-space size="small" class="option-ops">
              <t-button size="small" variant="text" shape="square" :disabled="licenseReadonly || !canUp(item)" @click="moveOption(item, -1)">
                <template #icon><ArrowUpIcon /></template>
              </t-button>
              <t-button size="small" variant="text" shape="square" :disabled="licenseReadonly || !canDown(item)" @click="moveOption(item, 1)">
                <template #icon><ArrowDownIcon /></template>
              </t-button>
              <t-switch
                size="small"
                :value="item.enabled"
                :disabled="licenseReadonly"
                @change="(val) => toggleOption(item, val)"
              />
              <t-tooltip :content="LICENSE_READONLY_TIP" :disabled="!licenseReadonly">
                <t-link theme="primary" hover="color" size="small" :disabled="licenseReadonly" @click="openOptionEdit(item)">编辑</t-link>
              </t-tooltip>
              <t-popconfirm
                v-if="!licenseReadonly"
                theme="danger"
                :content="`确定删除「${item.label}」吗？删除后引用它的信息数据将失效，建议改用停用。`"
                :confirm-btn="{ content: '删除', theme: 'danger' }"
                @confirm="deleteOption(item)"
              >
                <t-link theme="danger" hover="color" size="small">删除</t-link>
              </t-popconfirm>
              <t-tooltip v-else :content="LICENSE_READONLY_TIP">
                <t-link theme="danger" hover="color" size="small" disabled>删除</t-link>
              </t-tooltip>
            </t-space>
          </div>
        </t-list-item>
        <t-list-item v-if="displayOptions.length === 0">
          <span class="option-empty">暂无选项，上方表单添加</span>
        </t-list-item>
      </t-list>
    </t-drawer>

    <!-- 选项编辑 -->
    <t-dialog
      v-model:visible="optionEditVisible"
      header="编辑选项"
      :confirm-btn="{ content: '保存', loading: saving, disabled: licenseReadonly }"
      @confirm="saveOption"
    >
      <t-form ref="optionEditRef" :data="optionEditForm" :rules="optionEditRules" label-width="90px">
        <t-form-item label="值" name="value">
          <t-input :value="editingOption?.value" disabled tips="选项值创建后不可修改" />
        </t-form-item>
        <t-form-item label="名称" name="label" required-mark>
          <t-input v-model="optionEditForm.label" />
        </t-form-item>
        <t-form-item label="颜色" name="color">
          <t-color-picker v-model="optionEditForm.color" clearable format="HEX" :enable-alpha="false" />
        </t-form-item>
        <t-form-item label="启用" name="enabled">
          <t-switch v-model="optionEditForm.enabled" />
        </t-form-item>
      </t-form>
    </t-dialog>
  </div>
</template>

<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { AddIcon, ArrowDownIcon, ArrowUpIcon } from 'tdesign-icons-vue-next'
import api from '../api/client'
import { useCloseGuard } from '../composables/useUnsavedGuard'
import { LICENSE_READONLY_TIP, blockIfReadonly, licenseReadonly } from '../api/license'

// ========== 选项集 ==========
const sets = ref([])
const loading = ref(false)
const setDrawerVisible = ref(false)
const editingSetId = ref(null)
const saving = ref(false)
const setFormRef = ref(null)

const setColumns = [
  { colKey: 'code', title: '标识', width: 140 },
  { colKey: 'name', title: '名称', width: 160 },
  { colKey: 'kind', title: '结构', width: 90 },
  { colKey: 'option_count', title: '选项数', width: 90, align: 'center' },
  { colKey: 'in_use', title: '引用状态', width: 100 },
  { colKey: 'description', title: '描述', ellipsis: true },
  { colKey: 'op', title: '操作', width: 180 },
]

const setForm = reactive({
  code: '',
  name: '',
  kind: 'list',
  leafOnly: true,
  description: '',
})

// 未保存更改守卫：选项集抽屉打开后记快照，关闭前比对（有改动才二次确认）
const setFormSnapshot = ref('')
const setFormDirty = computed(() => JSON.stringify(setForm) !== setFormSnapshot.value)
const { onVisibleChange: onSetDrawerVisibleChange } = useCloseGuard(setDrawerVisible, setFormDirty)
function markSetFormClean() {
  setFormSnapshot.value = JSON.stringify(setForm)
}

const setFormRules = {
  code: [
    { required: true, message: '请输入标识', trigger: 'blur' },
    { pattern: /^[a-z][a-z0-9_]*$/, message: '小写字母开头，仅含小写字母/数字/下划线', trigger: 'change' },
  ],
  name: [{ required: true, message: '请输入名称', trigger: 'blur' }],
}
// 三个管理读端点已收口到 option_admin.admin：权限被收回或深链直开时 403，
// 页面不能静默空白——提示原因并渲染空态，写入口同步灰化。
const loadError = ref('')

async function loadSets() {
  try {
    sets.value = await api.get('/api/option-sets')
    loadError.value = ''
  } catch (err) {
    sets.value = []
    loadError.value = err.message
  }
}

function openSetCreate() {
  editingSetId.value = null
  Object.assign(setForm, { code: '', name: '', kind: 'list', leafOnly: true, description: '' })
  setFormRef.value?.clearValidate?.()
  setDrawerVisible.value = true
  nextTick(markSetFormClean)
}

function openSetEdit(row) {
  editingSetId.value = row.id
  Object.assign(setForm, {
    code: row.code,
    name: row.name,
    kind: row.kind,
    leafOnly: row.leaf_only !== false,
    description: row.description || '',
  })
  setFormRef.value?.clearValidate?.()
  setDrawerVisible.value = true
  nextTick(markSetFormClean)
}

async function saveSet() {
  if (blockIfReadonly()) return
  // 提交前统一走表单校验
  if ((await setFormRef.value.validate()) !== true) return
  saving.value = true
  try {
    if (editingSetId.value) {
      await api.put(`/api/option-sets/${editingSetId.value}`, {
        name: setForm.name,
        description: setForm.description,
        leaf_only: setForm.kind === 'tree' ? setForm.leafOnly : true,
      })
    } else {
      await api.post('/api/option-sets', {
        code: setForm.code,
        name: setForm.name,
        kind: setForm.kind,
        leaf_only: setForm.kind === 'tree' ? setForm.leafOnly : true,
        description: setForm.description,
      })
    }
    MessagePlugin.success('保存成功')
    setDrawerVisible.value = false
    await loadSets()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    saving.value = false
  }
}

async function deleteSet(row) {
  if (blockIfReadonly()) return
  try {
    await api.del(`/api/option-sets/${row.id}`)
    MessagePlugin.success('已删除')
    await loadSets()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// ========== 选项 ==========
const optionsDrawerVisible = ref(false)
const activeSet = ref(null)
const options = ref([]) // 扁平原始列表
const optionsLoading = ref(false) // 选项抽屉列表加载态
const adding = ref(false)
const addForm = reactive({ label: '', value: '', color: '', parent_id: null })
const addFormRef = ref(null)
// 添加选项行内表单校验：名称/值必填，值不可含逗号
const addFormRules = {
  label: [{ required: true, message: '请输入名称', trigger: 'blur' }],
  value: [
    { required: true, message: '请输入值', trigger: 'blur' },
    { pattern: /^[^,，]*$/, message: '值不可包含逗号', trigger: 'blur' },
  ],
}

const optionEditVisible = ref(false)
const editingOption = ref(null)
const optionEditForm = reactive({ label: '', color: '', enabled: false })
const optionEditRef = ref(null)
const optionEditRules = {
  label: [{ required: true, message: '请输入名称', trigger: 'blur' }],
}

// 树形展开：按层级缩进的展示列表（depth 0 为根）
const displayOptions = computed(() => {
  if (!activeSet.value || activeSet.value.kind !== 'tree') {
    return options.value.map((o) => ({ ...o, depth: 0 }))
  }
  const byParent = new Map()
  for (const o of options.value) {
    const key = o.parent_id || 0
    if (!byParent.has(key)) byParent.set(key, [])
    byParent.get(key).push(o)
  }
  const out = []
  const walk = (parentId, depth) => {
    for (const o of byParent.get(parentId) || []) {
      out.push({ ...o, depth })
      walk(o.id, depth + 1)
    }
  }
  walk(0, 0)
  return out
})

// 父选项下拉：树形集合内已存在选项（展示缩进）
const parentChoices = computed(() =>
  displayOptions.value
    .filter((o) => o.depth < 2) // 挂到第 2 层节点下会超出 3 层上限
    .map((o) => ({ value: o.id, label: '　'.repeat(o.depth) + o.label })),
)

function siblingsOf(item) {
  if (activeSet.value?.kind !== 'tree') {
    return displayOptions.value
  }
  return displayOptions.value.filter((o) => (o.parent_id || 0) === (item.parent_id || 0))
}

function canUp(item) {
  const siblings = siblingsOf(item)
  return siblings.findIndex((o) => o.id === item.id) > 0
}

function canDown(item) {
  const siblings = siblingsOf(item)
  const idx = siblings.findIndex((o) => o.id === item.id)
  return idx >= 0 && idx < siblings.length - 1
}

async function loadOptions() {
  optionsLoading.value = true
  try {
    options.value = await api.get(`/api/option-sets/${activeSet.value.id}/options`)
  } catch (err) {
    // 拉取失败不能让抽屉静默空白：提示并清空，列表显示空态
    options.value = []
    MessagePlugin.error(err.message)
  } finally {
    optionsLoading.value = false
  }
}

async function openOptions(row) {
  activeSet.value = row
  optionsDrawerVisible.value = true
  await loadOptions()
}

async function addOptions() {
  if (blockIfReadonly()) return
  // 提交前统一走表单校验
  if ((await addFormRef.value.validate()) !== true) return
  adding.value = true
  try {
    await api.post(`/api/option-sets/${activeSet.value.id}/options`, {
      items: [
        {
          label: addForm.label,
          value: addForm.value,
          color: addForm.color || '',
          parent_id: activeSet.value.kind === 'tree' ? addForm.parent_id : null,
        },
      ],
    })
    Object.assign(addForm, { label: '', value: '', color: '', parent_id: null })
    addFormRef.value?.clearValidate?.()
    await loadOptions()
    await loadSets() // 刷新选项数
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    adding.value = false
  }
}

function openOptionEdit(item) {
  editingOption.value = item
  Object.assign(optionEditForm, { label: item.label, color: item.color || '', enabled: item.enabled })
  optionEditVisible.value = true
}

async function saveOption() {
  if (blockIfReadonly()) return
  // 提交前统一走表单校验
  if ((await optionEditRef.value.validate()) !== true) return
  saving.value = true
  try {
    await api.put(`/api/options/${editingOption.value.id}`, {
      label: optionEditForm.label,
      color: optionEditForm.color || '',
      sort_order: editingOption.value.sort_order,
      enabled: optionEditForm.enabled,
    })
    MessagePlugin.success('已保存')
    optionEditVisible.value = false
    await loadOptions()
    await loadSets()
  } catch (err) {
    MessagePlugin.error(err.message)
  } finally {
    saving.value = false
  }
}

async function toggleOption(item, val) {
  if (blockIfReadonly()) return
  try {
    await api.put(`/api/options/${item.id}`, {
      label: item.label,
      color: item.color || '',
      sort_order: item.sort_order,
      enabled: val,
    })
    await loadOptions()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

async function deleteOption(item) {
  if (blockIfReadonly()) return
  try {
    await api.del(`/api/options/${item.id}`)
    MessagePlugin.success('已删除')
    await loadOptions()
    await loadSets()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

// 排序：list 全列表交换；tree 同级交换后按新顺序提交该范围 id
async function moveOption(item, delta) {
  if (blockIfReadonly()) return
  const siblings = siblingsOf(item)
  const idx = siblings.findIndex((o) => o.id === item.id)
  const target = siblings[idx + delta]
  if (!target) return
  const swapped = [...siblings]
  ;[swapped[idx], swapped[idx + delta]] = [swapped[idx + delta], swapped[idx]]

  const ids = activeSet.value.kind === 'tree'
    ? swapped.map((o) => o.id)
    : displayOptions.value.map((o) => o.id)
  try {
    await api.put(`/api/option-sets/${activeSet.value.id}/options/sort`, { ids })
    await loadOptions()
  } catch (err) {
    MessagePlugin.error(err.message)
  }
}

onMounted(async () => {
  loading.value = true
  try {
    await loadSets()
  } finally {
    loading.value = false
  }
})
</script>

<style scoped>
/* 内容区间距由布局层 page-content 统一提供，页面不再叠加 padding */
.option-add-form {
  margin-bottom: var(--td-comp-margin-m);
  padding: var(--td-comp-paddingTB-s) var(--td-comp-paddingLR-s);
  background-color: var(--td-bg-color-container);
  border-radius: var(--td-radius-medium);
}
.option-row {
  display: flex;
  align-items: center;
  gap: var(--td-comp-margin-s);
  width: 100%;
}
.option-branch-icon {
  color: var(--td-text-color-placeholder);
  flex-shrink: 0;
}
.option-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-weight: 500;
  white-space: nowrap;
}

.option-color-dot {
  display: inline-block;
  width: 12px;
  height: 12px;
  border-radius: 2px;
  border: 1px solid var(--td-component-stroke);
  flex-shrink: 0;
}

.option-ops {
  margin-left: auto;
  flex-shrink: 0;
}
.option-empty {
  color: var(--td-text-color-placeholder);
}

.set-kind-tip {
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  line-height: 1.4;
}
</style>
