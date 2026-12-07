// 授权覆盖判定：前端镜像后端 permissions.Covers（internal/permissions/permissions.go）。
//
// 权限矩阵页据此禁用「比自身更宽」的取值——后端 PUT /api/permissions 逐格校验
// 提交值必须被调用者自身生效值覆盖（403 无权授予 X=Y：不能授予自己没有的权限），
// 前端提前挡住只是 UX，硬约束仍在服务端。
//
// 取值宽窄排序（同一动作的取值域只会是开关型 {deny, allow} 或作用域型
// {deny, own, all} 之一，故可直接比较大小）：deny=0 < own=1 < allow/all=2。

const RANKS = { own: 1, allow: 2, all: 2 }

export function valueRank(value) {
  return RANKS[value] || 0
}

// covers 自身取值 myValue 是否覆盖目标取值 targetValue（deny 恒被覆盖）
export function covers(myValue, targetValue) {
  return valueRank(myValue) >= valueRank(targetValue)
}

// grantableValues 取值域 values 中当前用户可授予的部分（保持原顺序）
export function grantableValues(myValue, values) {
  return (values || []).filter((v) => covers(myValue, v))
}
