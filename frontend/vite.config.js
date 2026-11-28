import vue from '@vitejs/plugin-vue'
import { writeFileSync } from 'node:fs'
import { defineConfig } from 'vite'

// emptyOutDir 清空 dist 时会连带删掉入库占位文件 dist/.gitkeep（go:embed
// 全新克隆编译依赖），构建结束后补回，保证工作树不因构建而变脏。
const keepGitkeep = () => ({
  name: 'keep-dist-gitkeep',
  closeBundle() {
    writeFileSync(new URL('./dist/.gitkeep', import.meta.url), '')
  },
})

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue(), keepGitkeep()],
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
