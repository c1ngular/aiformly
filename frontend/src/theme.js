// 主题模式管理：TDesign 通过 <html theme-mode="dark"> 启用深色模式，
// 用户选择持久化到 localStorage，启动时先应用以避免闪烁。
import { ref } from 'vue'

const THEME_KEY = 'aiformly_theme'

export function getTheme() {
  return localStorage.getItem(THEME_KEY) === 'dark' ? 'dark' : 'light'
}

// 响应式镜像，供需要随主题切换的组件（如表格 ellipsis tooltip）使用
export const themeMode = ref(getTheme())

export function applyTheme(mode) {
  if (mode === 'dark') {
    document.documentElement.setAttribute('theme-mode', 'dark')
  } else {
    document.documentElement.removeAttribute('theme-mode')
  }
}

export function initTheme() {
  applyTheme(getTheme())
  themeMode.value = getTheme()
}

export function setTheme(mode) {
  localStorage.setItem(THEME_KEY, mode)
  applyTheme(mode)
  themeMode.value = mode
  // 通知图表等组件按新主题重新渲染
  window.dispatchEvent(new CustomEvent('aiformly:theme-change', { detail: mode }))
}
