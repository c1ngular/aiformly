import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue()],
  server: {
    proxy: {
      // 开发环境把 /api 转发到本地服务端（服务端默认 0.0.0.0:443，本地调试改 8443）
      '/api': {
        target: 'http://127.0.0.1:8443',
        changeOrigin: true,
      },
      // 主题预设 CSS 同样由服务端提供（app.yaml app.theme 决定内容）
      '/theme.css': {
        target: 'http://127.0.0.1:8443',
        changeOrigin: true,
      },
    },
  },
})
