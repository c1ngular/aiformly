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
app.mount('#app')
