// 前端校验正则：与服务端同口径（internal/config/config.go）。
// 手机号：1 开头的 11 位数字（与后端 ^1\d{10}$ 一致，前端不得自行收紧）
export const PHONE_RE = /^1\d{10}$/
