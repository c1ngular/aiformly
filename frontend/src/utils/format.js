// 展示格式化：字节大小与日期时间的统一口径（此前各视图各自实现、行为漂移）。

// fmtBytes 字节数 → 带单位文本；null/负数（后端查询失败哨兵）显示 —
export function fmtBytes(n) {
  if (n == null || n < 0) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(i ? 1 : 0)} ${units[i]}`
}

// fmtDateOnly 仅日期（授权到期日等）；空值/非法值显示 —
export function fmtDateOnly(v) {
  if (!v) return '—'
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleDateString('zh-CN')
}

// fmtShortTime 服务端 UTC 文本（"YYYY-MM-DD HH:mm:ss"）→ 本地时区 MM-DD HH:mm
export function fmtShortTime(s) {
  const d = new Date(String(s).replace(' ', 'T') + 'Z')
  if (Number.isNaN(d.getTime())) return s
  const p = (n) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

// fmtMinute ISO 时间文本 → 分钟精度（YYYY-MM-DD HH:mm）
export function fmtMinute(v) {
  if (!v) return '—'
  return String(v).replace('T', ' ').slice(0, 16)
}

// fmtDateTime ISO 时间 → 本地完整时间（系统状态页）
export function fmtDateTime(v) {
  if (!v) return '—'
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString()
}
