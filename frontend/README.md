# AIFormly 前端

后端单二进制应用的前端部分：构建产物 `dist/` 由 `frontend/embed.go` 的
`//go:embed all:dist` 打进二进制，运行时由 Go 侧 SPA 静态服务直接返回。

## 技术栈

- **Vue 3**（`<script setup>` SFC）+ **Vue Router**
- **TDesign Vue Next**（`tdesign-vue-next` + `tdesign-icons-vue-next`）组件库
- **Vite** 构建，**Vitest** 单测
- 其他运行时依赖：`@wangeditor/editor(-for-vue)`（富文本）、`echarts`（统计图表）

## 运行

```sh
npm ci            # 安装依赖（CI 用 npm ci，本地可用 npm install）
npm run dev       # Vite 开发服务器（5173）；后端另起 task dev（127.0.0.1:8443）
npm run test      # Vitest 单测（vitest run）
npm run build     # 产出 dist/（供 go:embed 与路由测试）
```

仓库级编排见根目录 `Taskfile.yml`：`task dev`（并行起前后端）、`task test`
（前端单测 + 构建 → 全量 `go test`，**串行**：路由测试读取内嵌的 `frontend/dist`）。

## dist/ 与 go:embed

`dist/` 是构建产物，`.gitignore` 忽略 `dist/*` 但保留 `!dist/.gitkeep`——
`//go:embed all:dist` 要求该目录在编译期存在，缺目录会直接编译失败。
因此克隆仓库后必须先 `npm run build`（或 `task test`）才能 `go build` / `go test`。
CI 亦是前端构建在前、Go 检查在后（见 `.github/workflows/ci.yml`）。

## 两条硬规则

1. **后端 `json.RawMessage` 字段直出对象，不要 `JSON.parse`**。
   例如类型级 `config.permissions` / `config.workflow` 在响应里已是解析好的对象，
   再 `JSON.parse` 会抛异常。需要深拷贝用 `JSON.parse(JSON.stringify(x))`。
2. **TDesign `DialogPlugin` 的 `onConfirm` 只拿到 `{e, trigger}`**，上下文里没有
   `close` 函数（直接解构会抛 `close is not a function`）。关闭对话框必须保存插件
   实例并调用其 `.destroy()`：

   ```js
   confirm.value = DialogPlugin.confirm({
     header: '…', body: '…',
     onConfirm: () => { confirm.value?.destroy(); /* 执行动作 */ },
   })
   ```

   参考实现：`src/views/system/MaintenanceTab.vue`、`src/views/system/BackupsTab.vue`。
