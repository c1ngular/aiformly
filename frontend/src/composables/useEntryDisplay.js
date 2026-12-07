// 信息记录展示共用层：字段/选项集/人员/上传文件名的加载与取值，
// 供数据填报列表页与信息详情页复用（展示逻辑各自实现，列表用 innerHTML、详情用组件）。
import { reactive, ref } from 'vue'
import api from '../api/client'

// inferSetKind 由选项列表推断选项集结构（kind）。
//
// 填报表单渲染改走 GET /api/registry-types/{id}/options 后不再下发选项集元信息
// （GET /api/option-sets/{id} 已收口到 option_admin），只能从选项自身推断：
// 任一选项带 parent_id 即为树形。全部为根节点的树形集合会被当作平铺渲染
// （取值不变，仅控件形态与层级选择差异）。
export function inferSetKind(list) {
  return (list || []).some((o) => o.parent_id) ? 'tree' : 'list'
}

export function useEntryDisplay() {
  const fields = ref([])
  const usersList = ref([])
  const optionsBySet = reactive({}) // setId -> { kind, list, byValue, byId }
  const uploadNamesMap = reactive({}) // upload id -> 原始文件名

  // 字段定义按后端排序返回（sort_order, id），仅保留启用字段；
  // 选项按「类型 → 其启用字段引用的选项集」一次性拉取（GET /api/registry-types/{id}/options，
  // 按该类型 view 作用域收口），按需缓存
  async function loadFields(typeId) {
    if (!typeId) {
      fields.value = []
      return
    }
    fields.value = await api.get(`/api/registry-types/${typeId}/fields`)
    fields.value = fields.value.filter((f) => f.enabled)
    const setIds = [...new Set(fields.value.map((f) => f.option_set_id).filter(Boolean))]
    if (!setIds.length) return
    // 已缓存的集合不再重复请求（字段列表每次重拉，选项集走缓存）
    if (setIds.every((id) => optionsBySet[id])) return
    const bySet = await api.get(`/api/registry-types/${typeId}/options`)
    const sets = bySet?.sets || {}
    for (const id of setIds) {
      const meta = sets[String(id)]
      const list = meta?.options || []
      const byValue = {}
      const byId = {}
      for (const o of list) {
        byValue[o.value] = o
        byId[o.id] = o
      }
      optionsBySet[id] = {
        // 集合元信息（kind / leaf_only）由后端下发：leaf_only=false 的树形集合
        // 允许选择任意层级，缺了元信息会被误渲染成「仅叶子可选」
        kind: meta?.kind || inferSetKind(list),
        leafOnly: meta?.leaf_only ?? true,
        list,
        byValue,
        byId,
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

  // 人员选项只返回 id/display_name（username 是登录标识，不再下发）
  function userName(id) {
    const u = usersList.value.find((x) => String(x.id) === String(id))
    return u ? u.display_name || `#${id}` : `#${id}`
  }

  function uploadName(id) {
    return uploadNamesMap[id] || `文件#${id}`
  }

  // config 由后端以 json.RawMessage 输出（API 返回即对象），
  // 且迁移 0014 + NormalizeConfig 保证与 schema 键集一致，直接严格读值
  function configOf(f) {
    return f.config || {}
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
