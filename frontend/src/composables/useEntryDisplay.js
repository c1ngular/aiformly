// 信息记录展示共用层：字段/选项集/人员/上传文件名的加载与取值，
// 供数据填报列表页与信息详情页复用（展示逻辑各自实现，列表用 innerHTML、详情用组件）。
import { reactive, ref } from 'vue'
import api from '../api/client'

export function useEntryDisplay() {
  const fields = ref([])
  const usersList = ref([])
  const optionsBySet = reactive({}) // setId -> { kind, list, byValue, byId }
  const uploadNamesMap = reactive({}) // upload id -> 原始文件名

  // 字段定义按后端排序返回（sort_order, id），仅保留启用字段；
  // 关联选项集（含 kind/leafOnly 元信息）按需拉取并缓存
  async function loadFields(typeId) {
    if (!typeId) {
      fields.value = []
      return
    }
    fields.value = await api.get(`/api/registry-types/${typeId}/fields`)
    fields.value = fields.value.filter((f) => f.enabled)
    for (const f of fields.value) {
      if (f.option_set_id && !optionsBySet[f.option_set_id]) {
        // 选项与集合元信息（kind）并行拉取；kind 必须取真实值，不能靠首条选项的 parent_id 推断
        const [list, setInfo] = await Promise.all([
          api.get(`/api/option-sets/${f.option_set_id}/options`),
          api.get(`/api/option-sets/${f.option_set_id}`),
        ])
        const byValue = {}
        const byId = {}
        for (const o of list) {
          byValue[o.value] = o
          byId[o.id] = o
        }
        optionsBySet[f.option_set_id] = {
          kind: setInfo?.kind === 'tree' ? 'tree' : 'list',
          leafOnly: setInfo?.leaf_only !== false,
          list,
          byValue,
          byId,
        }
      }
    }
  }

  async function loadUsers() {
    usersList.value = await api.get('/api/users/options')
  }

  // 上传类字段显示原始文件名（批量补齐缓存；详情页传 [entry]，列表页传当页行集）
  async function loadUploadNames(rows) {
    const ids = new Set()
    for (const f of fields.value) {
      if (!isUpload(f)) continue
      for (const row of rows) {
        const raw = (row.values || {})[String(f.id)]
        if (!raw) continue
        for (const id of String(raw).split(',')) {
          if (id.trim() && !uploadNamesMap[id]) ids.add(id.trim())
        }
      }
    }
    if (!ids.size) return
    const metas = await api.get(`/api/uploads/batch-meta?ids=${[...ids].join(',')}`)
    for (const m of metas) uploadNamesMap[m.id] = m.name
  }

  function optionLabel(setId, value) {
    const set = optionsBySet[setId]
    if (!set) return value
    const opt = set.byValue[value]
    return opt ? `${opt.label}` : value
  }

  // 树形选项展示完整路径「父 / 子」
  function optionLabelPath(setId, value) {
    const set = optionsBySet[setId]
    if (!set) return value
    let opt = set.byValue[value]
    if (!opt) return value
    const parts = [opt.label]
    while (opt && opt.parent_id) {
      opt = set.byId[opt.parent_id]
      if (opt) parts.unshift(opt.label)
    }
    return parts.join(' / ')
  }

  function userName(id) {
    const u = usersList.value.find((x) => String(x.id) === String(id))
    return u ? u.display_name || u.username : `#${id}`
  }

  function uploadName(id) {
    return uploadNamesMap[id] || `文件#${id}`
  }

  // config 由后端以 json.RawMessage 输出（API 返回即对象；历史数据兼容字符串），
  // JSON.parse 直接作用于对象会抛错被吞成 {}，导致所有 config 行为失效
  function configOf(f) {
    const c = f.config
    if (c && typeof c === 'object') return c
    try {
      return JSON.parse(c || '{}') || {}
    } catch {
      return {}
    }
  }

  const isTreeSet = (f) => optionsBySet[f.option_set_id]?.kind === 'tree'
  const isUpload = (f) => ['image', 'video', 'audio', 'document', 'archive'].includes(f.field_type)

  return {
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
  }
}
