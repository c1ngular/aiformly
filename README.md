# AIFormly

项目中文名「内部信息管理系统」：管理员定义信息类型与字段，填报人按表单填写提交，支持统计概览、导出、审计与备份。单二进制部署，内置 HTTPS、静态资源与 SQLite，无外部依赖。

## 技术栈

- **后端**：Go 1.27+（stdlib `net/http` ServeMux，无 Web 框架）+ SQLite（modernc 纯 Go 驱动，CGO 免依赖）
- **前端**：Vue 3 + TDesign Vue Next + Vite，构建产物经 `go:embed` 打进二进制
- **认证**：session cookie（HttpOnly/SameSite=Strict/Secure）+ CSRF 双 cookie 校验 + argon2id 密码哈希
- **任务编排**：[go-task](https://taskfile.dev)（`Taskfile.yml` 覆盖开发/测试/证书/构建/Docker/部署/维护全流程）

## 目录结构

```
├── cmd/
│   ├── aiformly/            # 生产入口（-version 打印版本号）
│   ├── dev/                # 本地开发入口（127.0.0.1:8443，TLS 关闭，/tmp 隔离目录）
│   ├── cert-tool/          # CA/HTTPS 证书生成、签发、校验 CLI
│   ├── licensegen/         # 授权签发 CLI（读 ops/sites/<站点>/ 台账，见 docs/license_design.md）
│   ├── reset-admin/        # 运维工具：重置 admin 密码（引导密码丢失时应急）
│   ├── ca-windows-client-installer/   # Windows CA 客户端安装器（内嵌 ca.crt）
│   └── ca-windows-client-uninstaller/ # Windows CA 客户端卸载器
├── internal/
│   ├── api/                # HTTP handlers（用户/类型/字段/记录/统计/导出/审计/备份/授权…）
│   ├── app/                # 应用装配与路由注册
│   ├── auth/               # argon2id、会话
│   ├── bootstrap/          # 首次启动引导（空库自动创建管理员并打印初始密码）
│   ├── certificate/        # 证书加载与 TLS
│   ├── config/             # app.yaml / server.yaml / cert.yaml 加载
│   ├── db/                 # SQLite 打开、迁移调度
│   ├── fields/             # 字段类型系统（校验、取值）
│   ├── license/            # 授权验签（Ed25519）与状态机（valid/grace/expired）
│   ├── middleware/         # 会话/CSRF/安全头
│   ├── settings/           # 运行时设置存储（周起始日、备份保留天数/间隔等在线可调项）
│   ├── sysstats/           # 跨平台系统指标（磁盘/内存/负载/运行时长）
│   ├── version/            # 版本号解析（ldflags 注入 → VCS 烙印 → dev）
│   └── windowsca/          # Windows 证书信任逻辑
├── migrations/             # SQL 迁移（启动时自动执行）
├── frontend/               # Vue 3 前端（views 按页面组织）
├── config/                 # app.yaml（应用）、server.yaml（部署）、cert.yaml（证书）
├── ops/                    # 多站点运营台账（sites/<站点>/site.yaml + license.yaml；vendor-key/ 私钥不入库）
├── docker/                 # Docker 测试环境（compose/镜像/证书/verify.sh）
├── scripts/                # build_release.sh / build_windows_clients.sh / deploy_ssh.sh
├── docs/                   # 设计文档（部署/授权/权限/维护/版本/填报/字段/选项/唯一约束）
└── installer/              # Windows 客户端构建产物（独立分发，不入发布包）
```

## 功能一览

| 模块 | 管理员 | 普通用户 |
|---|---|---|
| 数据概览 | 全队统计（汇总/趋势/分布/最近动态） | 同左（团队全局视角） |
| 数据填报 | 全部记录，可按创建者筛选 | 仅本人创建的记录（服务端强制，不可见不可改他人记录） |
| 类型管理 / 字段管理 / 选项管理 | 增删改（有记录的类型删除受 409 保护） | — |
| 用户管理 | 增删改、重置密码（手机号必填；删用户即失效其会话） | 修改自己密码/个人信息 |
| 系统管理 | 系统状态（应用+系统两级快照 + app.yaml 只读运行配置）、系统维护（DB 完整性检查/WAL checkpoint/VACUUM/孤儿上传清扫/审计清理）、审计日志、在线会话管理、备份/恢复、运行配置（在线可调：周起始日、备份保留天数/间隔） | — |
| 权限管理 | 权限矩阵（角色×模块×动作在线编辑，systemadmin 地板不可改）+ 信息类型级填报权限覆盖 | — |
| 附件 | 上传/下载（按 id，登录即可下载；图片/视频/音频/文档/压缩包五类按字段白名单收口，字段级 `max_size_mb` 生效） | 同左 |
| 授权管理 | 查看授权状态、上传续期授权文件（admin 及以上可操作；到期自动降级：宽限期提醒 → 只读） | 查看状态（到期横幅提示） |
| 导出 | Excel 导出 + 批量删除（≤500，归属校验） | 仅本人记录 |
| 我的填报 | — | 跨信息类型的个人填报聚合（数量/最近条目/直达入口） |

附件生命周期：删除记录（单个/批量）或编辑移除附件后，不再被任何记录引用的上传记录与磁盘文件会被自动清理；引用扫描失败时跳过（宁留孤儿不误删在用文件）。

安全要点：argon2id、CSRF 全覆盖（写请求需 `X-CSRF-Token`）、路径穿越拒绝、越权 403、配置文件无密钥泄漏。

## 快速开始

### 环境要求

Go 1.27+、Node.js、go-task（`brew install go-task`）、可选 Docker。

### 本地开发

```sh
task dev            # 并行起后端(127.0.0.1:8443) 与前端 Vite(5173)
task test           # 前端 vitest 单测 + 构建，再全量 go test（串行，路由测试依赖内嵌 dist）
```

首次启动若数据库为空会自动引导创建内置管理员：登录名可用 app.yaml `bootstrap.admin.username` 自定义（缺省 `admin`），初始密码优先级 `password_file` > `password` > 随机生成（随机时打印在启动日志，即 `task docker:logs` 或进程 stdout；来自配置/文件时不回显）。该段仅在数据库零管理员时生效一次，登录后请立即修改密码。

### 证书（生产 HTTPS）

```sh
task cert:ca:create     # 创建根 CA
task cert:https:create  # 服务端私钥 + CSR
task cert:https:sign    # 本地 CA 签发
task cert:https:verify  # 链/SAN/私钥匹配校验
task cert:rotate        # 一键轮换（recreate→sign→verify）
```

### 构建与发布包

```sh
git tag -a v1.0.0 -m "..."   # 版本号来源：git describe --tags --always --dirty
task build:release           # 版本化 Release Bundle（release/<git描述>/，含证书新鲜度门禁）
task build:win-clients       # Windows CA 客户端（内嵌当前 ca.crt，CA 变更后必须重建）
```

版本号在构建时烙进产物，不可配置：`aiformly -version`、启动日志、页脚版权、
`/api/app-config`、系统管理 → 系统状态 → 运行配置「应用」分组（含数据库结构版本）均展示同一来源。
详见 [docs/versioning.md](docs/versioning.md)。

### Docker 测试环境（生产部署前验证，与生产同一发布包）

```sh
task docker:release     # 构建发布包 → Bundle 镜像 → 起容器 → 4 项验证
task docker:fresh       # 全新安装演练（清卷重建，重新生成初始管理员）
task docker:upgrade     # 升级演练（换镜像保留数据卷，验证迁移与数据存活）
task docker:verify      # 部署后验证（80 跳转/health/前端/登录链路）
task docker:logs        # 跟踪容器日志（随机生成密码时含初始密码）
```

浏览器访问 `https://localhost`，信任 `docker/test-certs/ca/ca.crt` 即可全功能测试。

### 生产部署（SSH，config/cert.yaml 配置目标主机）

```sh
task deploy:all         # 首次部署：系统供给 → 证书 → 应用（幂等，可重跑）
task deploy:app         # 发布新版本：上传 → SHA256 → DB 快照 → 原子切换 → 验证，失败自动回滚
task deploy:rollback    # 版本回退（--version 指定）
task deploy:status      # 只读巡检：版本/证书有效期/服务健康/最近备份
task deploy:verify      # 只读：部署后校验
task deploy:logs        # 只读：服务日志（journalctl，参数透传 -- -f / -- -n 100）
task cert:rotate && task deploy:certs   # 证书轮换并推送
```

推荐节奏：`docker:release` 全链路验证通过 → 浏览器人工确认 → `deploy:app` 上生产。

## 注意事项

1. **初始密码**：首次启动引导的管理员初始密码只打印一次，登录后立即改密；`docker:reset` 会清空数据卷并重新引导。引导密码彻底丢失时可用 `go run ./cmd/reset-admin -db <库文件路径>` 重置（随机新密码打印到 stdout，密码哈希与应用同算法）。
2. **备份与恢复**：启动即自动备份 + 周期备份；生产备份加密密钥在 `/etc/aiformly/keys/backup.key`，丢失即无法解密历史备份；**恢复备份后需重启服务生效**，且恢复会将数据库回滚到快照时点（会话/密码一并回退）。
3. **CA 轮换联动**：`cert:ca:recreate` 后必须重建 Windows CA 客户端（`build:win-clients`）并重新分发，否则客户端无法建立信任。
4. **sudoers 白名单**：部署账号的 sudo 白名单由 `deploy:system` 安装（含 systemctl/journalctl 等），脚本升级后重跑 `deploy:system` 即可幂等更新。
5. **Docker 构建网络**：本机构建镜像需代理（Taskfile 已内置 `host.docker.internal:10808`，apk 只认小写环境变量）；容器运行时不需要外网。
6. **Docker 卷名前缀**：compose 会给卷加项目目录前缀，本仓库实际卷名为 `docker_aiformly-data` / `docker_aiformly-backups` / `docker_aiformly-keys`；手工检查或修数据时勿挂错裸名卷。
7. **展示配置**：`app.yaml` 的 `app.name`（系统名称）、`app.company`（页脚版权公司名，留空只显示通用文案）与 `app.theme`（界面主题预设：`themes/` 目录下的 CSS 文件名，留空用内置默认）均为部署期配置，修改后需重启服务生效；官方 15 个预设与自定义主题指引见 [docs/theme_design.md](docs/theme_design.md)。
8. **数据可见性**：普通用户对信息记录的可见范围由权限矩阵 `entries.view` 决定（own/all，含类型级覆盖），列表、导出、批删都在服务端强制收口；数据概览刻意保持团队全局视角。
9. **登录限流**：默认 5 次/分钟/IP，连续失败会触发限流（429），稍候重试。
10. **手机号必填**：创建用户必须提供合法 11 位手机号（`^1\d{10}$`）。

## 更多文档

- [docs/versioning.md](docs/versioning.md) — 版本号体系（来源/注入点/展示面/发布流程）
- [docs/theme_design.md](docs/theme_design.md) — 界面主题预设体系（token 标准/预设清单/级联陷阱/新增主题指引）
- [docs/permission_design.md](docs/permission_design.md) — 权限体系设计（模块级矩阵/类型级覆盖/快照与前端接入）
- [docs/maintenance_design.md](docs/maintenance_design.md) — 系统维护与状态设计（两级边界/维护动作/深度健康检查）
- [docs/deploy_design.md](docs/deploy_design.md) — 部署体系设计（支持矩阵、Bundle 结构、SSH 流程、已知问题）
- [docs/entry_design.md](docs/entry_design.md) — 填报模块设计
- [docs/field_design.md](docs/field_design.md) — 字段类型系统设计
- [docs/option_design.md](docs/option_design.md) — 选项集设计
- [docs/unique_constraint_design.md](docs/unique_constraint_design.md) — 字段唯一约束设计
- [docs/license_design.md](docs/license_design.md) — 授权体系设计（离线 Ed25519 签名/降级链/签发与站点台账）
