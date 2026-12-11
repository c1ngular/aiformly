// API 客户端：统一封装 fetch 请求、CSRF 头与用户会话标记
import { clearPermissions, setPermissions } from '../composables/usePermissions'
import { setRoles } from '../utils/roles'

const USER_KEY = 'aiformly_user'

// 应用显示名称（app.yaml app.name 决定）：登录后从 /api/app-config 拉取并缓存，
// 未拉取到时回退缺省值（项目中文名）；setAppName 供拉取后同步更新
const DEFAULT_NAME = '内部信息管理系统'
let appName = localStorage.getItem('aiformly_app_name') || DEFAULT_NAME

export function getAppName() {
  return appName
}

export function setAppName(name) {
  if (name && typeof name === 'string') {
    appName = name
    localStorage.setItem('aiformly_app_name', name)
    // 浏览器标签页标题随部署应用名（index.html 静态标题仅为首屏缺省）
    document.title = name
  }
}

// 公司名称（app.yaml app.company）：页脚版权信息展示，留空回退通用文案；
// 与系统名称同策略：登录后拉取缓存，启动时刷新
const DEFAULT_COMPANY = ''
let appCompany = localStorage.getItem('aiformly_app_company') || DEFAULT_COMPANY

export function getAppCompany() {
  return appCompany
}

export function setAppCompany(company) {
  if (company && typeof company === 'string') {
    appCompany = company
    localStorage.setItem('aiformly_app_company', company)
  }
}

// 品牌 Logo URL（app.yaml app.logo_file 配置后由服务端接管 GET /logo）：
// 登录页/侧边栏头部展示（与名称并列），留空 = 仅展示文字名称。
// 与名称同策略登录后拉取缓存；Logo 可被移除，故空值也写回清缓存
const DEFAULT_LOGO_URL = ''
let appLogoUrl = localStorage.getItem('aiformly_app_logo') || DEFAULT_LOGO_URL

export function getAppLogoUrl() {
  return appLogoUrl
}

export function setAppLogoUrl(url) {
  appLogoUrl = typeof url === 'string' ? url : DEFAULT_LOGO_URL
  if (appLogoUrl) {
    localStorage.setItem('aiformly_app_logo', appLogoUrl)
  } else {
    localStorage.removeItem('aiformly_app_logo')
  }
}

// 应用版本：从 /api/app-config 拉取（登录后端点才返回版本号），供页脚展示；
// 不落 localStorage——重新部署后旧缓存会误导，刷新页面即随 layout 拉取更新
let appVersion = ''

export function getAppVersion() {
  return appVersion
}

export function setAppVersion(version) {
  if (version && typeof version === 'string') {
    appVersion = version
  }
}

// 密码最小长度：来自 /api/app-config 的 password_min_length（服务端
// security.password.min_length 的生效值），供改密/建号表单前端校验对齐；
// 未拉取到时回退 8（与后端 config 缺省一致）
let passwordMinLength = 8

export function getPasswordMinLength() {
  return passwordMinLength
}

export function setPasswordMinLength(n) {
  if (Number.isInteger(n) && n > 0) {
    passwordMinLength = n
  }
}

// 周起始日（first_day_of_week）：0=周日 1=周一；来自 /api/app-config 的运行时设置
//（系统设置可调），供日期类选择器 first-day-of-week 使用；未拉取到时回退 1（周一）
let firstDayOfWeek = 1

export function getFirstDayOfWeek() {
  return firstDayOfWeek
}

export function setFirstDayOfWeek(n) {
  if (n === 0 || n === 1) {
    firstDayOfWeek = n
  }
}

// 从 cookie 中读取指定名称的值（登录后服务端下发 aiformly_session_csrf）
// 供组件内的原生 fetch（如文件下载）自行携带 CSRF 头
export function getCookie(name) {
  const match = document.cookie.match(new RegExp(`(?:^|;\\s*)${name}=([^;]*)`))
  return match ? decodeURIComponent(match[1]) : ''
}

// 401 统一处理：会话过期/失效时清除本地登录标记与权限快照并跳转登录页，
// 避免用户面对一串报错却不知需重新登录（登录页自身触发的 401 除外）。
// 携带 redirect 参数，登录后由 Login 页按需处理（当前简单跳概览即可）。
function handleUnauthorized() {
  localStorage.removeItem(USER_KEY)
  clearPermissions()
  if (window.location.pathname !== '/login') {
    window.location.assign('/login')
  }
}

// 核心请求方法：所有错误响应统一抛出中文消息 Error
async function request(method, path, body) {
  const headers = {}
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  // 写操作需携带 CSRF Token
  if (['POST', 'PUT', 'DELETE'].includes(method.toUpperCase())) {
    headers['X-CSRF-Token'] = getCookie('aiformly_session_csrf')
  }

  const res = await fetch(path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })

  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    if (res.status === 401) {
      handleUnauthorized()
    }
    // 403 快照纠偏：权限被管理员调整后本地快照可能过期（UI 仍显示入口
    // 但请求被拒），触发全局刷新事件让 BasicLayout 重拉 /api/me/permissions
    if (res.status === 403 && typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('aiformly:permissions-change'))
    }
    // message 优先：只读守卫等中间件返回 {error: 机器码, message: 人类文案} 双字段
    throw new Error(data.message || data.error || '请求失败')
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
      headers: { 'X-CSRF-Token': getCookie('aiformly_session_csrf') },
      body: formData,
      credentials: 'same-origin',
    })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) {
      if (res.status === 401) {
        handleUnauthorized()
      }
      throw new Error(data.message || data.error || '上传失败')
    }
    return data
  },

  // 登录：成功后将用户信息写入 localStorage 作为会话标记，并拉取应用配置；
  // 登录响应内联权限快照（后端合并模块级 + 类型级）直接写入 store
  async login(username, password) {
    const user = await request('POST', '/api/auth/login', { username, password })
    localStorage.setItem(USER_KEY, JSON.stringify(user))
    setPermissions(user.permissions)
    // 角色表缓存必须随账号切换清空：上一位登录者的可见集/grantable 标记
    // 属于那个账号（读侧收口），残留会让新登录者的角色下拉按旧账号过滤
    setRoles([])
    try {
      const cfg = await request('GET', '/api/app-config')
      setAppName(cfg.name)
      setAppCompany(cfg.company)
      setAppVersion(cfg.version)
      setPasswordMinLength(cfg.password_min_length)
      setFirstDayOfWeek(cfg.first_day_of_week)
    } catch {
      // 应用配置拉取失败不影响登录，沿用缺省名称
    }
    return user
  },

  // 登出：调用后端接口并清除本地用户标记、权限快照与角色表缓存（应用名称
  // 缓存保留，下次登录刷新）；角色可见集属于该账号，登出即失效
  async logout() {
    await request('POST', '/api/auth/logout')
    localStorage.removeItem(USER_KEY)
    clearPermissions()
    setRoles([])
  },

  // 简单会话判断：localStorage 有用户标记即视为已登录
  isLoggedIn() {
    return localStorage.getItem(USER_KEY) !== null
  },
}

export default api
