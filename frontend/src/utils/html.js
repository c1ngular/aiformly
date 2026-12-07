// HTML 转义与链接安全：列表页 innerHTML 拼接、详情页链接共用。
// esc 覆盖 & < > " '（文本节点与属性值通用）；safeUrl 仅放行 http/https，
// 阻断 javascript:/data:/vbscript: 等可执行伪协议（存储型 XSS 的主要入口）。
const ESCAPES = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
}

// esc 把任意值转成可安全嵌入 HTML 文本/属性的字符串（null/undefined 视为空串）
export function esc(value) {
  return String(value ?? '').replace(/[&<>"']/g, (ch) => ESCAPES[ch])
}

// safeUrl 仅在解析为 http/https 绝对地址时返回原值，否则返回 fallback：
// 相对路径、伪协议、无法解析的值一律不放行（调用方据此降级为纯文本展示）
export function safeUrl(value, fallback = '') {
  const raw = String(value ?? '').trim()
  if (!raw) return fallback
  let parsed
  try {
    parsed = new URL(raw)
  } catch {
    return fallback
  }
  return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? raw : fallback
}
