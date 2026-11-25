// API 客户端：统一封装 fetch 请求、CSRF 头与用户会话标记
const USER_KEY = 'dutymgr_user'

// 从 cookie 中读取指定名称的值（登录后服务端下发 dutymgr_session_csrf）
// 供组件内的原生 fetch（如文件下载）自行携带 CSRF 头
export function getCookie(name) {
  const match = document.cookie.match(new RegExp(`(?:^|;\\s*)${name}=([^;]*)`))
  return match ? decodeURIComponent(match[1]) : ''
}

// 核心请求方法：所有错误响应统一抛出中文消息 Error
async function request(method, path, body) {
  const headers = {}
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  // 写操作需携带 CSRF Token
  if (['POST', 'PUT', 'DELETE'].includes(method.toUpperCase())) {
    headers['X-CSRF-Token'] = getCookie('dutymgr_session_csrf')
  }

  const res = await fetch(path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })

  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new Error(data.error || '请求失败')
  }
  return data
}

export const api = {
  get: (path) => request('GET', path),
  post: (path, body) => request('POST', path, body),
  put: (path, body) => request('PUT', path, body),
  del: (path) => request('DELETE', path),

  // 上传：multipart 表单（CSRF 头照常携带，body 不做 JSON 序列化）
  async upload(path, formData) {
    const res = await fetch(path, {
      method: 'POST',
      headers: { 'X-CSRF-Token': getCookie('dutymgr_session_csrf') },
      body: formData,
      credentials: 'same-origin',
    })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) {
      throw new Error(data.error || '上传失败')
    }
    return data
  },

  // 登录：成功后将用户信息写入 localStorage 作为会话标记
  async login(username, password) {
    const user = await request('POST', '/api/auth/login', { username, password })
    localStorage.setItem(USER_KEY, JSON.stringify(user))
    return user
  },

  // 登出：调用后端接口并清除本地用户标记
  async logout() {
    await request('POST', '/api/auth/logout')
    localStorage.removeItem(USER_KEY)
  },

  // 简单会话判断：localStorage 有用户标记即视为已登录
  isLoggedIn() {
    return localStorage.getItem(USER_KEY) !== null
  },
}

export default api
