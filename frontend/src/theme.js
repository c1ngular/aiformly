// 主题模式管理：TDesign 通过 <html theme-mode="dark"> 启用深色模式，
// 用户选择持久化到 localStorage，启动时先应用以避免闪烁。
const THEME_KEY = 'dutymgr_theme'

export function getTheme() {
  return localStorage.getItem(THEME_KEY) === 'dark' ? 'dark' : 'light'
}

export function applyTheme(mode) {
  if (mode === 'dark') {
    document.documentElement.setAttribute('theme-mode', 'dark')
  } else {
    document.documentElement.removeAttribute('theme-mode')
  }
}

export function initTheme() {
  applyTheme(getTheme())
}

export function setTheme(mode) {
  localStorage.setItem(THEME_KEY, mode)
  applyTheme(mode)
}
