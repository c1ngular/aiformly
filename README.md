# AIFormly

项目中文名「内部信息管理系统」：管理员定义信息类型与字段，填报人按表单填写提交，支持统计概览、导出、审计与备份。单二进制部署，内置 HTTPS、静态资源与 SQLite，无外部依赖。

## 技术栈

- **后端**：Go 1.27+（stdlib `net/http` ServeMux，无 Web 框架）+ SQLite（modernc 纯 Go 驱动，CGO 免依赖）
- **前端**：Vue 3 + TDesign Vue Next + Vite，构建产物经 `go:embed` 打进二进制
- **认证**：session cookie（HttpOnly/SameSite=Strict/Secure）+ CSRF 双 cookie 校验 + argon2id 密码哈希
- **任务编排**：[go-task](https://taskfile.dev)（`Taskfile.yml` 覆盖开发/测试/证书/构建/Docker/部署/多站点运营全流程，含站点维护入口 `site:maintain`、`SITE=all` 只读批量与破坏性迁移 CI 门禁）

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
│   ├── permissions/        # 权限矩阵（模块级 role×module×action + 类型级覆盖、roles 角色表、授权规则、快照）
│   ├── policy/             # 授权判定收口（类型作用域解析、停用/归档生命周期、附件访问）
│   ├── search/             # 全局搜索（FTS5 trigram 索引、渲染、权限后置过滤）
│   ├── settings/           # 运行时设置存储（周起始日、备份保留天数/间隔等在线可调项）
│   ├── sysstats/           # 跨平台系统指标（磁盘/内存/负载/运行时长）
│   ├── version/            # 版本号解析（ldflags 注入 → VCS 烙印 → dev）
│   ├── windowsca/          # Windows 证书信任逻辑
│   └── workflow/           # 信息记录流转状态（registry_types.config.workflow 解析/校验/合并）
├── migrations/             # SQL 迁移（启动时自动执行）
├── frontend/               # Vue 3 前端（views 按页面组织）
├── config/                 # app.yaml（应用）、server.yaml（部署）、cert.yaml（证书）、site.intake.yaml（站点接入单模板）
├── ops/                    # 多站点运营台账（sites/<站点>/{site,license,cert,server,app}.yaml + keys/ + artifacts/；vendor-key/ 私钥不入库）
├── docker/                 # Docker 测试环境（compose/镜像/证书/verify.sh）
├── scripts/                # build_release.sh / build_windows_clients.sh / deploy_ssh.sh + ops_*.sh（站点脚手架/台账回写/巡检/到期/密钥备份/备份拉回）+ site_*.sh（维护/批量/门禁）+ check_migrations.sh（破坏性 DDL 门禁）
├── docs/                   # 设计文档（部署/授权/权限/维护/版本/填报/字段/选项/唯一约束/主题/搜索/工作流/多站点运营/运维手册）
└── installer/              # Windows 客户端构建产物（独立分发，不入发布包）
```

## 功能一览

| 模块 | 管理员 | 普通用户 |
|---|---|---|
| 数据概览 | 汇总/趋势/分布/最近动态，**按可见范围统计**（`view=all` 的类型计全部记录、`view=own` 只计本人、`view=deny` 的类型不计入；`global` 字段 = 你能看到的全部） | 同左（同一口径，无全局特例） |
| 数据填报 | 全部记录，可按创建者筛选 | 可见全部记录（种子 `entries.view=all`），仅可编辑/删除本人创建的记录（服务端强制） |
| 类型管理 / 字段管理 / 选项管理 | 增删改（有记录的类型删除受 409 保护）；类型可停用（历史仍可读写）与归档（历史只读可导出） | — |
| 用户管理 | 增删改、重置密码（手机号必填；删用户即失效其会话）；角色分配受「不能授予自己没有的权限」约束 | 修改自己密码/个人信息 |
| 角色管理 | 自定义角色 CRUD（`GET/POST /api/roles`、`PUT/DELETE /api/roles/{key}`；内置三角色不可改删，仍有用户属于该角色或类型配置仍引用该角色时删除 409；新角色 deny-by-default）——**权限矩阵页内已提供角色管理界面** | — |
| 系统管理 | 系统状态（应用+系统两级快照 + app.yaml 只读运行配置）、系统维护（DB 完整性检查/WAL checkpoint/VACUUM/孤儿上传清扫/审计清理）、审计日志、在线会话管理、备份/恢复、运行配置（在线可调：周起始日、备份保留天数/间隔） | — |
| 权限管理 | 权限矩阵（角色×模块×动作在线编辑，行集合来自 `roles` 表，systemadmin 地板不可改）+ 信息类型级填报权限覆盖；授权规则统一为「不能授予自己没有的权限」 | — |
| 附件 | 上传（登录即可）；下载需「本人上传」或「存在对你可见的引用记录」，无权一律 404（图片/视频/音频/文档/压缩包五类按字段白名单收口，字段级 `max_size_mb` 生效） | 同左 |
| 授权管理 | 查看授权状态、上传续期授权文件（admin 及以上可操作；到期自动降级：宽限期提醒 → 只读） | 查看状态（到期横幅提示） |
| 导出 | Excel 导出 + 批量删除（≤500，归属校验）+ 详情页 Word 导出（打印口径所见即所得） | 仅本人记录 |
| 全局搜索 | 跨信息类型的关键字检索（`GET /api/search`，FTS5 trigram + 短词 LIKE 兜底，权限后置过滤，可见性与列表页同口径；停用/归档类型的历史记录仍可检索） | 同左（按可见范围） |
| 工作流流转 | 按信息类型配置状态与流转（`GET /api/registry-types/{id}/workflow`，迁移 0023）；`POST /api/entries/{id}/transition` 按角色校验可执行流转（归档类型的历史只读，不可流转）；`transitions[].roles` 可填任意已定义角色（含自建「审核员」），systemadmin 不得列入 | 同左（按流转角色白名单） |
| 我的填报 | — | 跨信息类型的个人填报聚合（数量/最近条目/直达入口；含停用/归档类型的历史记录） |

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
task docker:lifecycle   # 站点全生命周期 E2E 演练（全新安装→开通→备份→升级→授权三态→恢复→证书轮换→回滚→退役，-- STAGE=x 单跑某阶段）
task ops:drill          # 多站点运维全生命周期演练（假目标机：建站→授权→证书→deploy:all→巡检→备份拉回→升级→回滚→维护→批量门禁，-- STAGE=x 单跑；-- TARGET_PROFILE=debian 切 ufw 剖面）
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
2. **备份与恢复**：启动即自动备份 + 周期备份；生产备份加密密钥在 `/etc/aiformly/keys/backup.key`，丢失即无法解密历史备份——密钥缺失时加密备份**直接失败**，服务绝不自动生成新密钥（否则历史备份永久不可解密）。恢复前会严格校验快照（完整性/外键/迁移版本/关键表非空）并自动做安全备份；**恢复会关闭数据库连接（此后所有请求失败），必须立即重启服务**，且恢复会将数据库回滚到快照时点（会话/密码一并回退）。
3. **CA 轮换联动**：`cert:ca:recreate` 后必须重建 Windows CA 客户端（`build:win-clients`）并重新分发，否则客户端无法建立信任。
4. **sudoers 白名单**：部署账号的 sudo 白名单由 `deploy:system` 安装（含 systemctl/journalctl 等），脚本升级后重跑 `deploy:system` 即可幂等更新。
5. **Docker 构建网络**：容器运行时不需要外网。构建期需要外网的只有 `docker/Dockerfile` 的 `apk add`——该路径由 `task docker:up -- --build`（或 `docker:frontend`）触发，**Taskfile 未给它注入代理**，需自行设置 `http_proxy`/`https_proxy`（apk 只认小写环境变量）。Taskfile 内置的 `host.docker.internal:10808` 代理注入只在 `docker:build:bundle`（走 `docker/Dockerfile.release`，CA 证书从本地 golang alpine 镜像拷贝，离线可用、不跑 apk）。
6. **Docker 卷名前缀**：compose 会给卷加项目目录前缀，本仓库实际卷名为 `docker_aiformly-data` / `docker_aiformly-backups` / `docker_aiformly-keys`；手工检查或修数据时勿挂错裸名卷。
7. **展示配置**：`app.yaml` 的 `app.name`（系统名称）、`app.company`（页脚版权公司名，留空只显示通用文案）与 `app.theme`（界面主题预设：`themes/` 目录下的 CSS 文件名，留空用内置默认）均为部署期配置，修改后需重启服务生效；官方 15 个预设与自定义主题指引见 [docs/theme_design.md](docs/theme_design.md)。
8. **数据可见性**：对信息记录的可见范围由权限矩阵 `entries.view` 决定（deny/own/all，含类型级覆盖），列表、导出、批删、附件下载、概览统计都在服务端强制收口（概览统计已无「团队全局」特例）。
9. **登录限流**：默认 5 次/分钟/IP，连续失败会触发限流（429），稍候重试。
10. **手机号必填**：创建用户必须提供合法 11 位手机号（`^1\d{10}$`）。
11. **停用 vs 归档**：停用类型（`enabled=0`）只是不再接受新填报并从菜单隐藏，历史记录仍可读、可改、可导出；归档（`archived=1`）的历史记录只读（可查询可导出，不可新增/修改/删除，也不可流转工作流状态）。systemadmin 不受生命周期限制。归档标志可经 `POST`/`PUT /api/registry-types` 的 `archived` 字段写入（`enabled=1 && archived=1` 的非法组合返回 400）；全局搜索、概览统计与「我的填报」都已包含停用/归档类型的历史记录。
12. **自定义角色**：角色集合来自 `roles` 表（迁移 0026），可自建角色并逐格授权；统一授权规则为「不能授予自己没有的权限，且不能授予与自己同级的权限」。用户列表/重置密码/删除用户均按该规则（`CanGrantRole`）判定，不再硬编码 `normal` 角色；前端权限矩阵页已提供角色管理界面。详见 [docs/permission_design.md](docs/permission_design.md)。

## 更多文档

- [docs/versioning.md](docs/versioning.md) — 版本号体系（来源/注入点/展示面/发布流程）
- [docs/theme_design.md](docs/theme_design.md) — 界面主题预设体系（token 标准/预设清单/级联陷阱/新增主题指引/品牌 Logo 与 favicon）
- [docs/permission_design.md](docs/permission_design.md) — 权限体系设计（模块级矩阵/类型级覆盖/快照与前端接入）
- [docs/maintenance_design.md](docs/maintenance_design.md) — 系统维护与状态设计（两级边界/维护动作/深度健康检查）
- [docs/search_design.md](docs/search_design.md) — 全局搜索设计（trigram 分词/索引模型/查询与权限后置过滤）
- [docs/workflow_design.md](docs/workflow_design.md) — 信息记录工作流状态设计（状态与流转配置/校验/前端）
- [docs/deploy_design.md](docs/deploy_design.md) — 部署体系设计（支持矩阵、Bundle 结构、SSH 流程、已知问题）
- [docs/multisite_ops_design.md](docs/multisite_ops_design.md) — 多站点运营设计（站点目录结构、脚手架、唯一台账与自动回写）
- [docs/ops_manual.md](docs/ops_manual.md) — 站点运维手册（接入 runbook、巡检、例行操作、应急手册）
- [docs/entry_design.md](docs/entry_design.md) — 填报模块设计
- [docs/field_design.md](docs/field_design.md) — 字段类型系统设计
- [docs/option_design.md](docs/option_design.md) — 选项集设计
- [docs/unique_constraint_design.md](docs/unique_constraint_design.md) — 字段唯一约束设计
- [docs/license_design.md](docs/license_design.md) — 授权体系设计（离线 Ed25519 签名/降级链/签发与站点台账）
