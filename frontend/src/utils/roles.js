// 角色展示口径：标签文案与标签主题（用户管理/类型管理/权限矩阵/顶栏共用）。
//
// 角色不再只有 systemadmin/admin/normal 三个：部署可自建角色（GET /api/roles
// 下发 [{key, name, builtin, sort_order}]）。本模块是那份列表的前端缓存——
// setRoles 写入后 roleLabel/roleTheme 即按服务端名称渲染；未拉取到列表时
// （无 users.admin / perm_admin.admin 的用户调 GET /api/roles 会 403）回退
// 内置三角色文案，自建角色退化为原样显示 key，不会渲染成空白。
import { reactive } from 'vue'

// 内置角色兜底文案（角色表未加载时使用；服务端名称优先于这里）
export const BUILTIN_ROLE_LABELS = {
  systemadmin: '系统管理员',
  admin: '运营管理员',
  normal: '普通用户',
}

export const BUILTIN_ROLE_THEMES = {
  systemadmin: 'danger',
  admin: 'warning',
  normal: 'default',
}

// 角色表缓存（按 sort_order 升序，服务端已排序；setRoles 保持原顺序）
export const rolesState = reactive({ list: [] })

// setRoles 写入角色表（GET /api/roles 或 GET /api/permissions 的 roles 字段）。
// grantable = 服务端「可授予」标记（CanGrantRole 镜像）：用户管理下拉据此过滤；
// 未下发该字段的旧响应按 false 处理（标签渲染不受影响）。
export function setRoles(list) {
  rolesState.list = Array.isArray(list)
    ? list
        .filter((r) => r && typeof r.key === 'string' && r.key)
        .map((r) => ({
          key: r.key,
          name: r.name || r.key,
          builtin: !!r.builtin,
          sort_order: Number(r.sort_order) || 0,
          grantable: !!r.grantable,
        }))
    : []
  return rolesState.list
}

// roleLabel 角色 → 中文名称；未知角色原样返回 key，缺省按普通用户
export function roleLabel(role) {
  if (!role) return BUILTIN_ROLE_LABELS.normal
  const hit = rolesState.list.find((r) => r.key === role)
  if (hit) return hit.name
  return BUILTIN_ROLE_LABELS[role] || role
}

// roleTheme 角色 → TDesign 标签主题（自建角色统一 default）
export function roleTheme(role) {
  return BUILTIN_ROLE_THEMES[role] || 'default'
}

// isBuiltinRole 内置角色（不可改名/删除，权限行不可配置 systemadmin）
export function isBuiltinRole(role) {
  const hit = rolesState.list.find((r) => r.key === role)
  return hit ? hit.builtin : Object.prototype.hasOwnProperty.call(BUILTIN_ROLE_LABELS, role)
}
