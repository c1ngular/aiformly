// 信息类型生命周期：enabled（停用）与 archived（归档）两个标志的展示与校验。
//
// 语义（与后端 internal/policy.EntryScopeForType 一致）：
//   启用中（enabled=1, archived=0）：正常填报
//   停用  （enabled=0, archived=0）：菜单隐藏、不可新增，历史记录仍可读可改
//   归档  （enabled=0, archived=1）：菜单隐藏，历史记录只读（可查询/导出）
//   enabled=1 且 archived=1 为非法组合，前端表单不得提交

export const LIFECYCLE_LABELS = {
  active: '启用中',
  disabled: '已停用',
  archived: '已归档',
}

export const LIFECYCLE_THEMES = {
  active: 'success',
  disabled: 'warning',
  archived: 'default',
}

// lifecycleState 类型 → 'active' | 'disabled' | 'archived'
export function lifecycleState(type) {
  if (type?.archived) return 'archived'
  return type?.enabled ? 'active' : 'disabled'
}

export function lifecycleLabel(type) {
  return LIFECYCLE_LABELS[lifecycleState(type)]
}

export function lifecycleTheme(type) {
  return LIFECYCLE_THEMES[lifecycleState(type)]
}

// lifecycleError 校验非法组合，返回错误文案（合法返回空串）
export function lifecycleError({ enabled, archived } = {}) {
  return enabled && archived ? '启用与归档不能同时开启：归档前请先停用该信息类型' : ''
}

// isArchived 归档类型的历史记录只读（后端 create/update/delete 一律 deny）
export function isArchived(type) {
  return !!type?.archived
}

// canCreateOnType 是否可新增记录：停用与归档都禁止新增
export function canCreateOnType(type) {
  return !!type?.enabled && !type?.archived
}
