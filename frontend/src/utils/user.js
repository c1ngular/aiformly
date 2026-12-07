// 本地登录用户缓存（localStorage aiformly_user）的安全读取：
// 各视图需要当前用户 id/角色做按钮显隐与身份判断，统一从这里取，
// 避免各处重复 JSON.parse 与各写各的兜底。
export const USER_KEY = 'aiformly_user'

// readStoredUser 解析失败/缺失/非对象一律返回空对象（调用方按缺省处理）
export function readStoredUser() {
  try {
    const parsed = JSON.parse(localStorage.getItem(USER_KEY) || 'null')
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    return {}
  }
}

// storedUserId 当前登录用户 ID（缺失为 null）
export function storedUserId() {
  const id = readStoredUser().id
  return id ?? null
}

// storedRole 当前登录用户角色（缺失按普通用户）
export function storedRole() {
  return readStoredUser().role || 'normal'
}
