// 授权状态前端 store：/api/license 的轻量缓存，横幅与只读态共享
//（server 端 API 层是唯一可信执行点，此处状态仅供 UI 展示）
import { computed, ref } from 'vue'
import api from './client'

const state = ref('disabled') // disabled/valid/grace/expired（与服务端状态机同名）
const info = ref({})
const loaded = ref(false)

// 只读模式：expired 且启用过授权时为 true（disabled/加载失败不设限，行为与启用前一致）
export const licenseReadonly = computed(
  () => loaded.value && state.value === 'expired',
)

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
