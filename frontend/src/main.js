import { createApp } from 'vue'
import TDesign from 'tdesign-vue-next'
import App from './App.vue'
import router from './router'
import { initTheme } from './theme'

import 'tdesign-vue-next/es/style/index.css'
import './style.css'

// 挂载前先应用主题，避免深色模式闪烁
initTheme()

const app = createApp(App)
app.use(TDesign)
app.use(router)
// 等待首条路由解析完成再挂载：登录守卫的重定向（未登录 → /login）在挂载前
// 生效，首帧直接渲染登录页，避免 BasicLayout 抢跑发出一串未登录 401 探测请求
router.isReady().then(() => app.mount('#app'))
