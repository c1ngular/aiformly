// usePermissions：有效权限快照 store（模块级矩阵 + 类型级覆盖已由后端合并）。
// 数据源：登录响应 / /api/auth/me 内联的 permissions 字段，缺失时由
// refreshPermissions() 兜底拉取 GET /api/me/permissions。
// 原则：前端权限判断仅是 UX 软约束，后端矩阵才是硬约束（403 兜底）。
import { reactive } from 'vue'
import api from '../api/client'

const state = reactive({
  loaded: false,
  // modules: { entries: {view,create,update,delete,export}, users: {view,admin},
  //            type_admin/field_admin/option_admin/system/license/backups/perm_admin: 'allow'|'deny' }
  modules: {},
  // types: { [typeId]: {view,create,update,delete,export} }（已按类型覆盖>模块默认合并）
  types: {},
})

// setPermissions 写入快照（登录响应 / me 响应 / 兜底拉取共用）
export function setPermissions(data) {
  if (!data || typeof data !== 'object') return
  state.modules = data.modules || {}
  state.types = data.types || {}
  state.loaded = true
}

export function clearPermissions() {
  state.modules = {}
  state.types = {}
  state.loaded = false
}

// 未加载时兜底拉取（深链直开/旧版本登录缓存无 permissions 字段）
export async function ensurePermissions() {
  if (state.loaded) return
  await refreshPermissions()
}

export async function refreshPermissions() {
  try {
    setPermissions(await api.get('/api/me/permissions'))
  } catch {
    // 会话失效等场景由接口层 401 处理；此处保持未加载态
  }
}

// 单动作模块（type_admin/system/workflow/...）：快照值为 'allow'|'deny' 字符串；
// 多动作模块（entries/users）为 {action: value} 对象。
// 单动作模块的动作名不一定是 admin（workflow 是 transition），故字符串模块
// 一律按「该模块唯一动作」取值——快照里它只可能有一个动作，问哪个动作都指它。
export function moduleValue(module, action) {
  const m = state.modules[module]
  if (m == null) return 'deny'
  if (typeof m === 'string') return m
  return m[action] || 'deny'
}

export function usePermissions() {
  // can(module, action?) 能力判断（默认 admin 动作）
  const can = (module, action = 'admin') =>
    state.loaded && ['allow', 'all', 'own'].includes(moduleValue(module, action))

  // canOnType(typeId, action) 类型维度填报动作（后端已合并两层）
  const canOnType = (typeId, action) => {
    if (!state.loaded) return false
    const t = state.types[String(typeId)]
    const v = t && t[action] ? t[action] : moduleValue('entries', action)
    return v === 'allow' || v === 'all' || v === 'own'
  }

  // scopeOnType(typeId, action) 类型维度作用域取值（deny/own/all/allow）
  const scopeOnType = (typeId, action) => {
    if (!state.loaded) return 'deny'
    const t = state.types[String(typeId)]
    return (t && t[action]) || moduleValue('entries', action)
  }

  // isOwnAction(typeId, action, createdBy, myId) 记录级编辑/删除按钮显隐：
  // all → 可操作；own → 仅本人记录；deny → 不可
  const isOwnAction = (typeId, action, createdBy, myId) => {
    const scope = scopeOnType(typeId, action)
    if (scope === 'all') return true
    if (scope === 'own') return createdBy === myId
    return false
  }

  return { can, canOnType, scopeOnType, isOwnAction, state }
}
