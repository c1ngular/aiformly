# AIFormly 主题预设体系

品牌主题预设是**部署级配置**：由 app.yaml 单点决定，全站统一，重启生效。
最终用户不感知主题的存在——没有选择 UI、没有协议暴露、没有本地持久化；
用户级唯一的外观控制是顶栏深色/浅色开关（localStorage），与品牌预设正交。

## 1. 机制架构

```
themes/<name>.css（仓库 / 发布包）
        ↓  主题目录解析（进程工作目录/themes，可被 app.theme_dir 覆盖）
GET /theme.css（公开端点，ETag 校验缓存）
        ↓  index.html 静态 <link rel="stylesheet">
浏览器级联生效（零 JS、零首屏闪烁、深浅切换即时兼容）
```

| 设计点 | 决策 | 理由 |
|---|---|---|
| 主题目录 | 缺省 = 进程工作目录下的 `themes/`；`app.theme_dir` 可覆盖 | systemd 单元设 `WorkingDirectory=<应用目录>/current`，`current/themes` 随发布包自动生效；Docker 镜像 `WORKDIR /opt/aiformly` + 内置 `themes/`；本地 `go run` 命中仓库 `themes/`——三种运行时零额外配置 |
| 主题选择 | `app.theme: ""` 空 = 内置默认（不读文件）；非空 = `themes/<值>.css` | 与 `app.name`/`app.company` 同模式，重启生效 |
| 公开性 | `GET /theme.css` 注册在 mux 顶层（不在 `/api/` 会话链内） | 登录页也要主题；CSS 无敏感信息 |
| 缓存 | ETag（sha256）+ `Cache-Control: no-cache` | 每次页面加载轻量校验，换预设后普通刷新即生效，无旧缓存陷阱 |
| 非法与缺失 | fail-open：文件名白名单 `[a-z0-9][a-z0-9_-]{0,63}`、拒绝路径穿越；文件缺失记 warning 返回空 200 | 装饰性配置不阻断启动；空响应即浏览器回退内置默认 |
| 前端接入 | 仅 `index.html` 一行 `<link>` + vite dev 代理一行 | 前端零 JS 感知主题，bundle 不随主题变化 |

两个「主题」维度的边界：

| 维度 | 谁控制 | 生效方式 | 存储 |
|---|---|---|---|
| 品牌预设（brand 色系） | 部署方（app.yaml） | 重启生效，全站统一 | `themes/*.css` |
| 深色/浅色模式 | 最终用户（顶栏开关） | 即时切换 | localStorage |

**生效语义**：「运行时」指免构建——换主题不改配置则零重启；主题文件内容每次请求实时读取
（配合 ETag 再验证），**直接替换 `themes/<name>.css` 文件内容刷新页面即生效**；
切换主题名（`app.theme` 值）属部署期配置变更，需重启进程（秒级，与 `app.name` 同模式）。

## 2. TDesign Token 定制标准

TDesign 通用 Design Token 全部以 CSS Variables 声明（官方推荐的自定义方式，
见 [custom-theme 文档](https://tdesign.tencent.com/vue-next/custom-theme)），分三层：

1. **色板层**：`--td-brand-color-1..10` 十级色阶——主题文件唯一需要覆盖的东西
2. **派生层**：主色/hover/active/focus/disabled/light 全部是官方别名
   （如 `--td-brand-color-hover: var(--td-brand-color-6)`），自动跟随色阶，**永远不要手动覆盖**
3. **组件层**：按钮、链接、选中态引用别名，零改动

关键标准细节（实测自 `tdesign.css`）：

- **深色模式色阶方向反转**：浅色 1→10 由浅到深；深色（`:root[theme-mode='dark']`）1→10 由深到浅
- **主色档位换位**：浅色主色 = `brand-7`，深色主色 = `brand-8`（更亮一档保证深底对比度）
- 因此**只覆盖 `--td-brand-color` 单值是错误的**：深色模式下 hover/active/disabled 会退回默认蓝

**Seed 主色挑选规则**：

- 白字压主色的 WCAG 对比度 ≥ 4.5:1（浅色 s7 与深色 s8 双查）
- 色相避开三个语义色：success `#2BA471`、warning `#E37318`、error `#D54941`（它们保持官方值不随主题变）
- 白字 4.5:1 约束下，40°~70° 暖色区（金/橙）只能落成深棕调——这是可达域的结构性限制，非挑选问题

**级联顺序陷阱（实测踩坑，2026-11-27）**：官方导出以 `:root` / `:root[theme-mode=...]`
（0,1,0 / 0,2,0）声明 token，与 tdesign.min.css 内置默认值（`:root[theme-mode='light']`，
0,2,0）**同优先级**，胜负取决于加载顺序——而 index.html 中 Vite 打包的组件库样式排在
`/theme.css` 之后，同优先级下**默认蓝永远覆盖主题**。官方「import 该 CSS 文件」方案正是
靠 bundle 内 import 顺序规避此问题；运行时 `<link>` 方案的解法是服务时把选择器升一档
（`:root` → `html:root:root`，0,2,1 恒胜 0,2,0），无论加载顺序主题必胜。
实现见 `internal/api/theme_handler.go` 的 `bumpSelectorSpecificity`（改写仅发生在服务时，
文件保持生成器原样入库；ETag 基于改写后内容）。

**前端颜色纪律**：主题敏感视觉（文字/背景/边框/图表/阴影）一律 `var(--td-*)`，
禁止硬编码 hex；允许的例外仅为静态 logo 资源与 charts.js 的防御性回退值。
（2026-11-27 审计：`src/` 下 `.vue`/`.css` 零硬编码，`charts.js` 主路径全部读 token。）

## 3. 官方预设清单（15 个）

来源：TDesign 主题生成器「官方推荐」（源码 `Tencent/tdesign` 仓库
`packages/theme-generator/src/color-panel/built-in/color-preset.ts`，2026-11-27 取得）。
文件已就位仓库 `themes/` 目录，命名采用官方英文名（kebab-case）。

**Default 组（3）**

| 文件名 | 中文 | 官方英文名 | 官方种子色 | 导出后主色（浅 s7） |
|---|---|---|---|---|
| `tencent-blue.css` | 腾讯蓝 | Tencent Blue | `#0052D9` | `#0052D9` |
| `hyacinth-blue.css` | 风信子蓝 | Hyacinth Blue | `#0894FA` | `#0060A8` |
| `petelotii-yellow.css` | 金花茶黄 | Petelotii Yellow | `#F3B814` | `#8B6600` |

**Recommend 组（8）**

| 文件名 | 中文 | 官方英文名 | 官方种子色 | 导出后主色（浅 s7） |
|---|---|---|---|---|
| `davidia-green.css` | 珙桐绿 | Davidia Green | `#45C58B` | `#006C44` |
| `viridiflora-green.css` | 鸢尾绿 | Viridiflora Green | `#0ED6CA` | `#006B64` |
| `plumbago-blue.css` | 花丹蓝 | Plumbago Blue | `#53B1FD` | `#00629C` |
| `agapanthus-purple.css` | 百子莲紫 | Agapanthus Purple | `#7A5AF8` | `#5C37D9` |
| `yulania-pink.css` | 玉兰粉 | Yulania Pink | `#EF45B3` | `#A61379` |
| `taxus-red.css` | 豆衫红 | Taxus Red | `#F54343` | `#B82529` |
| `multiflora-red.css` | 蔷薇红 | Multiflora Red | `#FF5479` | `#B2294B` |
| `marigold-orange.css` | 万寿菊橙 | Marigold Orange | `#FD853A` | `#9A4200` |

**Scene 组（4）**

| 文件名 | 中文 | 官方英文名 | 官方种子色 | 导出后主色（浅 s7） |
|---|---|---|---|---|
| `wechat-green.css` | 微信绿 | WeChat Green | `#07C160` | `#006D30` |
| `tcloud-black.css` | 腾云黑 | TCloud Black | `#262626` | `#5F5F5F` |
| `tourism-purple.css` | 文旅紫 | Tourism Purple | `#623BFF` | `#623BFF` |
| `government-red.css` | 政务红 | Government Red | `#EE1C25` | `#C10A18` |

**导出格式验证结论**（2026-11-27，逐文件核验）：

- 每个文件自带 `:root, :root[theme-mode="light"]` 与 `:root.dark, :root[theme-mode="dark"]` 两块，深浅动态切换天然兼容
- 导出为完整 token 集（brand/gray/语义色全 ramp），语义色（success/warning/error）保持官方值，仅 brand ramp 随主题变化——与「只动 brand 色阶」的最佳实践一致
- 官方 `value` 是鲜亮种子色，导出 ramp 主色已被生成器自动压深至 AA 达标（如风信子蓝 `#0894FA` → `#0060A8`）：官方管线内部即「种子 → AA 校验 → ramp 生成」，与本项目的候选色管线同构
- 已知观察：官方推荐内部存在相近色对（风信子蓝 `#0060A8` ≈ 花丹蓝 `#00629C`），官方设定如此，部署时按喜好二选一即可

## 4. 新增主题操作指引

1. 打开 [主题生成器](https://tdesign.tencent.com/theme)（官网底部悬浮按钮）挑选/定制颜色，点「下载」导出 CSS；
   或提供任何符合第 2 节 token 契约的 CSS 文件
2. 文件放入仓库 `themes/`，命名为 `[a-z0-9][a-z0-9_-]*`（kebab-case，如 `my-brand.css`）
3. `config/app.yaml` 设置 `app.theme: my-brand`
4. 重启服务生效；发布部署需重打 bundle（themes/ 随包分发）

**验收清单**（本地浏览器人工核验）：

- 登录页 / 顶栏 logo / 主按钮四态（默认、hover、active、disabled）
- 链接文字色（= brand-8）与表格选中行底色（= brand-1）
- 图表配色跟随（charts.js 运行时读 `--td-brand-color`，自动生效）
- 深色/浅色开关往返切换，两种模式下 ramp 均正确（深色 ramp 方向反转）

## 5. 实施状态

已于 2026-11-27 全量实施，门禁全绿（gofmt / go vet / go build / go test -race ./...）：

- `internal/config/config.go`：`AppConfig` 增 `theme` / `theme_dir` 字段；`AppTheme()` 小写清洗 + 白名单校验（`default`/`none` 视为内置默认）；`AppThemeDir()` 缺省 `themes/`
- `internal/api/theme_handler.go`（新增）：`GET /theme.css`——公开、ETag/304 再验证、未配置或文件缺失返回空 200（fail-open）
- `internal/app/routes.go`：mux 顶层注册公开路由（不在 `/api/` 会话链内）
- `internal/api/system_handler.go`：`GET /api/system/config` 增加 `theme` 只读展示
- `frontend/index.html`：head 加 `<link rel="stylesheet" href="/theme.css">`；`frontend/vite.config.js`：dev 代理 `/theme.css`
- `scripts/build_release.sh`：Bundle 打包 `themes/` 并纳入 SHA256SUMS
- `scripts/deploy_ssh.sh`：systemd 单元增 `WorkingDirectory=<应用目录>/current`；app 部署 scp -r 推送 `themes/` 并按 sudoers 白名单内 `install` 逐文件安装到 `releases/<v>/themes`
- `docker/Dockerfile` / `docker/Dockerfile.release`：`WORKDIR /opt/aiformly` + 内置 `themes/`
- 测试：`internal/api/theme_handler_test.go`（空配置/有效内容/304 命中/陈旧 ETag/非法名矩阵/大小写清洗/缺文件/级联升档断言）、`internal/config/theme_test.go`（AppTheme 18 例矩阵 + AppThemeDir）

## 6. 每部署品牌图标（favicon_file，2026-11-28）

与主题同策略的装饰性配置：`app.yaml app.favicon_file` 指向部署自有图标文件
（svg/png/ico）。配置后由服务端接管 `GET /favicon.svg`（`internal/api/favicon_handler.go`，
公开无认证，非识别扩展名按 SVG Content-Type 返回）；留空时由 SPA 静态服务直接
返回内嵌缺省图标（零行为变化）。文件缺失/不可读时请求期回退内嵌缺省（fail-open，
不阻断启动）；`Cache-Control: no-cache` 保证换图标普通刷新即生效。浏览器标签页
标题随 `app.name`（前端 `setAppName` 同步 `document.title`，index.html 静态标题
仅为首屏缺省）。

## 7. 每部署品牌 Logo（logo_file）

与 favicon 同策略的装饰性配置：`app.yaml app.logo_file` 指向部署自有 Logo 文件
（svg/png/jpg/webp/gif，宽高比不限）。配置后由服务端接管 `GET /logo`
（`internal/api/logo_handler.go`，公开无认证；路由仅在 `logo_file` 非空时注册，
见 `internal/app/routes.go`）；留空时前端按 `GET /api/app-config` 的 `logo_url`
空值仅展示文字名称。文件缺失/不可读时请求期回退内嵌缺省图标（fail-open，不阻断
启动）；`Cache-Control: no-cache` 保证换图普通刷新即生效。Content-Type 由文件实际
扩展名推断（未识别扩展名回退内容嗅探，再回退 SVG）。注意 JPEG 不支持透明，深色
主题会带白底，建议 PNG/SVG。

`scripts/ops_init.sh` 已把该项纳入站点脚手架（app.yaml 生成与提示清单）。
测试见 `internal/app/routes_test.go`（缺省静态服务/接管返回自定义内容/文件缺失回退三态）。
