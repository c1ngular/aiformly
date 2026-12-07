// 授权状态前端 store：/api/license 的轻量缓存，横幅与只读态共享
//（server 端 API 层是唯一可信执行点，此处状态仅供 UI 展示）
import { computed, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import api from './client'

const state = ref('disabled') // disabled/valid/grace/expired（与服务端状态机同名）
const info = ref({})
const loaded = ref(false)

// 只读模式：expired 且启用过授权时为 true（disabled/加载失败不设限，行为与启用前一致）
export const licenseReadonly = computed(
  () => loaded.value && state.value === 'expired',
)

// 只读态统一提示文案（灰化按钮的 tooltip 与写操作拦截共用）
export const LICENSE_READONLY_TIP = '授权已过期，系统为只读模式'

// blockIfReadonly 写操作前置拦截：只读态返回 true 并提示，调用方应立即 return。
// 灰按钮只是展示层，这里保证对话框确认、快捷键等旁路同样被挡住（服务端仍会 403 兜底）。
export function blockIfReadonly() {
  if (!licenseReadonly.value) return false
  MessagePlugin.warning(LICENSE_READONLY_TIP)
  return true
}

export const licenseState = state
export const licenseInfo = info
// loaded 标记服务端状态是否已就绪（菜单显隐用它避免以初始 disabled 误判）
export const licenseLoaded = loaded

// 拉取授权状态：失败静默（未启用时接口返回 disabled，不影响页面使用）
export async function loadLicense(force = false) {
  if (loaded.value && !force) return
  try {
    const data = await api.get('/api/license')
    applyLicense(data)
  } catch {
    // 拉取失败沿用上次状态
  }
}

// 写入服务端返回的授权数据（上传成功后由授权管理页调用，横幅即时解除只读态）
export function applyLicense(data) {
  info.value = data || {}
  state.value = data?.state || 'disabled'
  loaded.value = true
}
