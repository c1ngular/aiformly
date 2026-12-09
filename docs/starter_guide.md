# AIFormly 新手上路指南（全生命周期）

> 本指南是**入口导读**：按项目生命周期串起「环境准备 → 本地开发 → 测试环境 → 部署前准备 → 首次上线 → 日常运维 → 升级/续期 → 应急」各阶段，每阶段给出入口命令与最佳实践；深度细节见文末[文档地图](#12-文档地图)。
>
> 适用读者：第一次接手本项目的开发/运维人员。多站点批量运营的完整 runbook 见 [docs/ops_manual.md](ops_manual.md)。

---

## 0. 这是什么

**一句话**：管理员定义信息类型与字段，填报人按表单填写提交，支持统计概览、全局搜索、导出、工作流、审计与备份。

- **形态**：单二进制部署，内置 HTTPS、静态资源与 SQLite，无外部依赖（CGO-free）。
- **技术栈**：Go（stdlib `net/http` + modernc SQLite）+ Vue 3 / TDesign / Vite（前端经 `go:embed` 打进二进制）。
- **安全模型**：session cookie（HttpOnly/SameSite=Strict/Secure）+ CSRF 双 cookie + argon2id；权限 = 模块级矩阵（角色×模块×动作）+ 信息类型级覆盖，**fail-closed**（deny-by-default）；授权统一规则「不能授予自己没有的权限」。
- **内置角色**：系统管理员（systemadmin，永远全权限）＞ 运营管理员（admin）＞ 普通用户（normal）；支持自建角色。
- **授权机制**：Ed25519 签名的 license 文件，状态机 `valid → grace（宽限提醒）→ expired（只读）`。

---

## 1. 生命周期总览

| 阶段 | 入口命令 | 产出 | 深度文档 |
|---|---|---|---|
| 本地开发 | `task dev` / `task test` | 可运行系统 + 过门禁的代码 | 本文 §3 |
| 测试环境 | `docker/setup-certs.sh` + `task docker:up -- --build` | HTTPS Docker 站点 | 本文 §4 |
| 站点接入 | `task license:init`（站点台账） | `ops/sites/<站点>/` 全套配置 | ops_manual §1 |
| 证书签发 | `task cert:ca:create` → `cert:https:*` | CA + 服务端证书 | deploy_design |
| 授权签发 | `task license:issue` | license 文件 | license_design |
| 发布 | `git tag` + `task build:release` | Release Bundle | versioning |
| 首次部署 | `task deploy:system` / `deploy:all` | 上线站点 | ops_manual §1 Step 6-7 |
| 日常运维 | `ops:status` / `site:maintain` / `ops:backup:pull` | 巡检报告/备份 | ops_manual §2-3 |
| 升级/换证/续期 | `site:upgrade` / `cert:rotate` / `license:issue` | 平滑升级 | ops_manual §3 |
| 应急 | `cmd/reset-admin` / `deploy:rollback` | 故障恢复 | ops_manual §5 |

---

## 2. 环境准备

| 工具 | 用途 | 安装 |
|---|---|---|
| Go 1.27+ | 后端编译 | gvm/官网 |
| Node.js | 前端构建（vitest + Vite） | fnm/nvm |
| go-task | **一切操作的统一入口**（Taskfile 覆盖全流程） | `brew install go-task` |
| Docker | 测试站点/演练（可选但强烈推荐） | Docker Desktop |
| sqlite3 | 本地排查数据库（可选） | brew |

**先读一遍**：`README.md`（能力总表 + 快速开始）与本文 §10 最佳实践，避免踩已知的坑。

---

## 3. 本地开发与门禁

```sh
task dev          # 并行：后端 127.0.0.1:8443（TLS 关）+ 前端 Vite :5173
task test         # 前端 vitest + 构建 → 再全量 go test（串行，路由测试依赖内嵌 dist）
task vet          # go vet
```

**dev 入口的既定事实**（`cmd/dev/main.go`）：
- 监听 `127.0.0.1:8443`，TLS/HTTPRedirect 关闭，**会话 CookieSecure 同步关闭**——局域网 IP 直连 Vite 联调时浏览器才不会拒收 Cookie（明文 HTTP 下 Secure Cookie 会被丢弃，表现为登录 200 后全 401）。
- 数据库隔离在 `/tmp/aiformly_dev.db`，备份在 `/tmp/aiformly_dev_backups/`，不污染任何真实数据。
- 局域网访问：后端 `go run ./cmd/dev` 需配合前端 `npm run dev -- --host 0.0.0.0`（frontend/ 目录）。

**首次引导（bootstrap）**：数据库零管理员时自动创建内置管理员，仅生效一次：
- 登录名可自定义（app.yaml `bootstrap.admin.username`，缺省 `admin`）；
- 初始密码优先级：`password_file` > `password` > **随机生成**（随机时仅在启动日志打印一次）；
- **密码文件不入库、chmod 600、严禁提交或在 shell 中回显**；登录后立即改密。

**门禁纪律（每轮改动必过）**：
1. `gofmt -l .`、`go vet ./...`、`go test ./...`（偶发全量挂起多为环境负载，复跑即可）；
2. 前端：`cd frontend && npm run test`（vitest + 构建）；
3. 浏览器实测关键路径（三角色至少各走一遍涉及页面）；
4. 新增路由必须在 `internal/app/routes_guard_test.go` 登记授权理由，否则 CI 拒绝。

---

## 4. Docker 测试站点（HTTPS，部署前首选验证场）

```sh
docker/setup-certs.sh          # 生成本地 CA + 服务端证书（自动探测局域网 IP 追加 SAN）
task docker:up -- --build      # 起容器（首次或代码变更后加 --build）
task docker:logs               # 看启动日志（bootstrap 随机密码也在这里）
task docker:verify             # 部署后校验
task docker:down / docker:reset / docker:fresh   # 停止 / 重置 / 清库重建
task docker:lifecycle          # 全生命周期 E2E 演练
```

- 访问 `https://<局域网IP>`：自签证书会有浏览器警告（测试环境属正常，点「继续访问」）。
- 证书 SAN 覆盖规则：脚本只往**运行时临时配置**追加局域网 IP，`docker/cert.docker.yaml` 保持部署中立；换网络环境重跑脚本即可。
- 测试站点的品牌/主题/密码策略与生产共用同一份 `config/app.yaml`，**改品牌名等展示配置需重启进程生效**。

---

## 5. 生产部署前准备（清单）

按 [docs/ops_manual.md](ops_manual.md) §1 的 8 步 runbook 执行，此处是**不可遗漏项清单**：

| # | 准备项 | 命令/位置 | 要点 |
|---|---|---|---|
| 1 | 站点建档 | `ops/sites/<站点>/site.intake.yaml` | meta/brand/license/deploy/cert/server 六组，注释即字段说明 |
| 2 | 授权签发 | `task license:init` → `license:issue` | license 有效期与续期节奏一起定 |
| 3 | CA + 服务端证书 | `task cert:ca:create`、`cert:https:create/sign/verify` | **SAN 必须覆盖实际访问的域名/IP**；站点内隔离 |
| 4 | Windows CA 客户端（如有 Windows 终端） | `task build:win-clients` | 内嵌当前 ca.crt；**CA 变更后必须重建** |
| 5 | 发布包 + 上线前演练 | `git tag` → `task build:release`；`ops:drill` | 版本号烙进产物；演练通过再上线 |
| 6 | 服务器侧 | systemd 单元、目录、防火墙 | `task deploy:system` 首次供给；账号 bootstrap 可用 `site:preflight` + `site:init-server`（root 密码运行时输入，不落盘，见 ops_manual §1 Step 0） |
| 7 | 部署后校验 | `task deploy:verify` / `deploy:status` / `deploy:logs` | 版本、健康检查、登录链路 |
| 8 | **私钥备份（不可跳过）** | `task license:key:backup`、`site:key:backup` | CA 私钥/license 私钥丢失 = 全部作废重签 |

**app.yaml 生产要点**：
- `app.name/company/logo_file/theme`：品牌展示（改后重启生效）；
- `security.password.min_length`：密码策略（前端校验文案自动跟随）；
- `bootstrap.*`：生产密码文件路径 `/etc/aiformly/keys/bootstrap.password`；
- `backup.*`：备份目录与保留策略（保留天数/间隔可上线后在「系统管理 → 运行配置」在线调整）。

---

## 6. 首次部署与校验

```sh
task deploy:all        # = certs + app + config 全量（内部含 deploy:backup）
task deploy:verify     # 部署后校验（版本/健康/证书链）
task deploy:status     # 台账状态回显
```

- 上线后第一件事：**登录改掉 bootstrap 密码**；核对「系统管理 → 系统状态」的应用/系统快照与运行配置。
- 配置权限矩阵与信息类型的类型级覆盖（见 §10），再开放给业务用户。
- 确认每日巡检 cron 已就位（ops_manual §2，`ops:status` 退出码即告警分级）。

---

## 7. 上线后日常运维

| 例行 | 命令 | 节奏 |
|---|---|---|
| 巡检 | `ops:status`（cron 每日 09:00，邮件为告警出口） | 每日 |
| 备份拉取 | `ops:backup:pull`（拉回本地留存） | 每日 |
| 备份恢复演练 | 系统管理 → 备份/恢复，或 `site:maintain` | 季度 |
| 台账核对 | `ops:inspect` / `deploy:status` | 每月 |
| 授权到期检查 | `license:due`（≤90 天窗口续期） | 每月 |
| 批量只读巡检 | `SITE=all task site:maintain`（只读模式） | 按需 |
| 深度演练 | `ops:drill` | 半年 |

**备份恢复**：恢复会用所选备份整库覆盖当前数据（恢复前自动做安全备份），**完成后必须重启服务**；加密备份（.enc）需配合原密钥文件解密——密钥文件与备份分地存放。

---

## 8. 升级 / 换证 / 续期（例行三件事）

```sh
task site:upgrade      # 版本升级 = deploy:backup → deploy:app → deploy:verify（成功自动回写台账）
task cert:rotate       # 每年换证：recreate → sign → verify（Windows 客户端记得重建）
task license:issue     # 授权续期（到期前 ≤90 天窗口；上传新 license 文件即可）
```

- **破坏性迁移门禁**：`scripts/check_migrations.sh` 在 CI 拦截危险 schema 变更（site_guard）；升级前 `deploy:backup` 自动留档，出问题走 §9 回滚。
- **回滚**：`task deploy:rollback`（回到台账记录的上一版本）。
- 配置变更（不发版）：编辑站点 app.yaml 后走 ops_manual §3.4 的配置下发流程。

---

## 9. 应急手册（速查）

| 场景 | 处置 |
|---|---|
| admin 密码丢失 | `cmd/reset-admin` 运维工具重置（引导密码丢失时的应急通道） |
| 登录死循环（登录 200 后全 401） | 明文 HTTP + Secure Cookie 被 Browser 拒收；生产走 HTTPS，dev 已内置 CookieSecure=false |
| 证书过期/换 IP | `task cert:rotate`（确认 SAN 含新 IP/域名）+ 重启 |
| 授权 expired（系统只读） | 上传新 license（授权管理页或 ops 台账流程）；grace 期内尽快续 |
| 服务异常 | `deploy:logs` → `deploy:status` → 必要时 `deploy:rollback`；数据损坏走备份恢复 |
| 更多 | [docs/ops_manual.md](ops_manual.md) §5 应急手册 |

---

## 10. 权限与安全最佳实践

1. **安全边界只在数据层**：前端菜单/按钮隐藏只是 UX，真正的裁决在后端 403/404——不要新增「仅靠 UI 隐藏」的敏感数据依赖。
2. **读写对称**：GET 与 PUT 用同一 scope 函数判定（参考 permissions_handler 的读侧收口）。
3. **fail-closed**：新角色默认 deny；「不能授予自己没有的权限」是硬规则（矩阵 UI 与后端同时强制）。
4. **最小权限开局**：业务账号用 normal 起步；管理面按需授予 admin；类型级「可见范围=仅本人」先锁再放。
5. **新增路由必登记**：`routes_guard_test.go` 强制每条路由写明授权理由，公开端点必须是无敏感信息的品牌/健康类。
6. **凭据卫生**：bootstrap 密码文件不入库不回显；license/CA 私钥用 `license:key:backup`/`site:key:backup` 异地备份；测试密码与生产密码严格分离。
7. **审计可用**：权限变更、会话管理均记录审计日志；定期核查「系统管理 → 审计日志」。

## 11. 工程最佳实践

- **一切经 task**：不要绕过 Taskfile 手敲长命令——它封装了顺序、门禁与台账回写。
- **版本纪律**：发布必须打 tag（版本号烙印不可配置）；`aiformly -version`、启动日志、页脚、运行配置四处一致。
- **前后端同仓同步改**：改 API 响应形状时同步前端与测试（门禁会抓不一致）。
- **文档即设计**：行为变更同步对应 `docs/*_design.md`，避免文档漂移。

## 12. 文档地图

| 文档 | 主题 |
|---|---|
| [README.md](../README.md) | 能力总表、快速开始、安全要点 |
| [ops_manual.md](ops_manual.md) | **多站点运维 runbook（接入/巡检/例行/应急）** |
| [multisite_ops_design.md](multisite_ops_design.md) | 多站点运维体系设计 |
| [deploy_design.md](deploy_design.md) | 部署体系设计 |
| [license_design.md](license_design.md) | 授权签发与状态机 |
| [versioning.md](versioning.md) | 版本号来源与烙印 |
| [permission_design.md](permission_design.md) | 权限矩阵与类型级覆盖 |
| [entry_design.md](entry_design.md) | 信息记录模型 |
| [field_design.md](field_design.md) | 字段类型系统 |
| [option_design.md](option_design.md) | 选项集 |
| [workflow_design.md](workflow_design.md) | 工作流流转 |
| [search_design.md](search_design.md) | 全局搜索（FTS5） |
| [theme_design.md](theme_design.md) | 主题系统（预置 15 主题） |
| [maintenance_design.md](maintenance_design.md) | 系统维护功能 |
| [unique_constraint_design.md](unique_constraint_design.md) | 唯一约束校验 |
