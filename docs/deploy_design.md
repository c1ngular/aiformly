# AIFormly 部署流水线设计

> 状态：设计定稿（2026-11-25，与项目约定同步）。实现按文末路线图分步进行。

## 1. 目标与原则

- **构建与部署分离**：构建产物为一个版本化 Release Bundle；部署脚本只消费 Bundle，不现场编译。
- **配置即真相**：脚本零硬编码。SSH 连接来自 `config/cert.yaml` 的 `deploy` 段；系统供给来自 `config/server.yaml`；应用运行时来自 `config/app.yaml`（配置三分法不变）。
- **支持矩阵（项目级一次声明，全局对齐）**：
  - **运行时（二进制）**：任何 Linux，amd64/arm64（CGO=0 静态，无发行版依赖）。
  - **自动供给（deploy:system / server.yaml）**：systemd + Linux，防火墙按能力
    探测适配（`network.firewall.backend`，缺省 auto，解析顺序
    firewalld > nftables > ufw）。分层承诺：
    - **Tier 1**（承诺 + 实弹演练）：systemd + firewalld（RHEL 系——
      openEuler / Rocky / Alma；假 RHEL 演练 `task ops:drill` 覆盖）。
    - **Tier 2**（承诺 + 演练剖面）：systemd + nftables / ufw
      （Debian 系等；`task ops:drill -- TARGET_PROFILE=debian` 覆盖 ufw）。
    - **Tier 3**（不承诺）：无 systemd（Alpine/OpenRC 等）——可用 Bundle +
      手工服务单元部署，或使用容器发布镜像。
  - 供给脚本**不安装任何软件包**：缺依赖一律 fail-fast 并给出安装提示；
    新增发行版/后端支持 = 扩展适配器 + 补演练剖面，属显式决策。
- **幂等**：所有供给步骤写成"ensure"声明式操作（ensure 用户存在、ensure 目录+权限），任何命令可安全重跑。
- **数据红线**：`/var/lib/aiformly`（SQLite）在安装/回滚中绝不触碰，唯一例外是升级前快照到 `/var/backups/aiformly/app`。
- **显式优于魔法**：在未初始化的服务器上运行 `app`/`certs` 必须在 preflight 快速失败并提示 `deploy_ssh.sh all`，而不是自动补跑 system 阶段。回滚只逆转当前命令造成的变更。
- **私钥不入分发包**：嵌入规则见 §3。

## 2. 架构总览

```
workstation                                server (RHEL 系 Linux, amd64/arm64)
───────────                                ──────────────────────────────
build_release.sh ──► release/<version>/ ──► deploy_ssh.sh (SSH, aiformly-admin)
  │                   ├─ aiformly 二进制        ├─ preflight（deployment.check_*）
  │                   ├─ server.crt/key        ├─ system 供给（幂等）
  │                   ├─ app.yaml              ├─ certs 推送（0600/0750）
  │                   ├─ themes/*.css          ├─ app 原子切换 + DB 快照
  │                   └─ SHA256SUMS            ├─ verify（脚本内只读校验：health/证书/私钥/sshd/防火墙）
  └─ windows 安装包（独立分发，不入 Bundle）      └─ rollback（失败自动/手动）

docker compose（本机测试）: 消费同一 Bundle（Dockerfile.release + AIFORMLY_IMAGE）或源码构建；
                            验证用 curl 对 https://localhost/api/health。
```

- 两个部署目标（生产 systemd / 本机 Docker），**一个产物源、一套验证实现**。
- deploy_ssh.sh 不增加 Docker 模式：systemd→docker restart、供给→镜像构建的映射由 compose 声明式承担，避免脚本分叉。

## 3. 产物嵌入规则

| 内容 | 嵌入？ | 理由 |
|---|---|---|
| frontend/dist | ✅ go:embed 进二进制 | 公开静态资源；配合 systemd `protect_system: strict` |
| ca.crt → Windows 安装包 | ✅（现状保留） | 公开证书，客户端信任所需 |
| server.crt / server.key | ❌ 保持文件 `/opt/aiformly/certs/` | 私钥可轮换、按主机签发；二进制 0755 与 private_key 0600 冲突；防止分发包泄漏私钥 |
| app.yaml | ❌ 保持文件 `/etc/aiformly/` | 配置变更不应触发重建 |

推论：cert-tool 的 sign/verify/archive 流程不变；证书轮换 = 重新 sign → `deploy_ssh.sh certs`，无需重建二进制。
可选（远期）：`tls.cert_file` 缺失时按配置开关自动生成临时自签证书（仅测试用，不含私钥分发）。

## 4. build_release.sh（构建侧 DAG）

```
cert-tool(ca 存在性检查) ─┬─► Windows 安装包（内嵌 ca.crt，独立分发）
                          └─► server.crt/key
frontend: vite build ──► dist ──┐
backend:  go build (CGO=0) ◄────┘─ go:embed ──► aiformly-linux-{amd64,arm64}
全部产物 ──► release/<version>/ + SHA256SUMS
```

- 版本戳：`git describe --always --tags`；Bundle 内含 `VERSION` 文件。
- 多架构：`GOOS=linux` × `GOARCH=amd64,arm64` 矩阵；`server.yaml architecture: "auto"` 由部署端 `uname -m` 解析。
- **CA 新鲜度门禁**：`certs/ca/ca.crt` 摘要与 Windows 安装包内嵌值比对，不一致则拒绝构建并提示重跑 `build_windows_clients.sh`（可 `--force` 覆盖）。
- `release/` 加入 .gitignore。

## 5. deploy_ssh.sh（部署侧）

### 5.1 CLI（沿用 cert-tool 风格）

```sh
用法: deploy_ssh.sh <命令> [选项]

命令:
  all       首次部署: preflight → system → certs → app → verify
  system    仅系统供给（幂等）
  certs     仅推送/轮换证书 → 服务器端归档旧证书 → 重启 → 校验
  app       部署新版本: 上传 → SHA256 → DB 快照 → 原子切换 → 重启 → 验证
  rollback  回滚到上一版本（--version 指定）
  status    只读: 当前版本、证书有效期、服务健康
  verify    只读: 运行部署后校验（verify_https_after_install）
  logs      只读: 服务日志（journalctl，参数透传；sudoers 白名单已含 journalctl）

选项:
  --config <路径>    cert.yaml 路径，默认 config/cert.yaml
  --release <路径>   Bundle 目录，默认 release/latest
  --version <v>      rollback 目标版本
  --dry-run          打印将执行的操作清单，不做变更
  --yes              跳过交互确认
未知命令 exit 2，阶段失败 exit 非 0（rollback 自动执行后仍返回失败码）。
```

### 5.2 阶段要点

- **preflight**：`server.yaml deployment.check_*`（OS/openEuler、架构、systemd、firewalld、SSH key）；`app`/`certs` 在新机器上快速失败。
- **system**：aiformly-admin/aiformly 用户、目录树（server.yaml `directories`）、权限（`permissions`）、firewalld 规则、SSH 加固、SELinux（enforcing）。全部 ensure 语义。
- **certs**：上传 server.crt/key → 服务器端归档旧文件（同 cert-tool 的 `archive/<时间戳>/` 模式）→ 权限 0600/0750 → restart → verify。
- **app**：上传 Bundle → SHA256 校验 → DB 快照 → 解包至 `/opt/aiformly/releases/<version>/` → **`current` 符号链接原子切换** → restart → verify → 失败自动回滚。
- **rollback**：切回上一版本符号链接（或 `--version`）→ restart → verify。仅逆转当前变更，不回滚数据库（SQLite 由升级前快照兜底，人工恢复）。

### 5.3 服务器目录布局（与 server.yaml directories 对齐）

```
/opt/aiformly/
├── releases/<version>/aiformly      # 只读二进制
├── releases/<version>/VERSION
├── current -> releases/<version>/  # systemd ExecStart 指向 current/aiformly
└── certs/{server.crt,server.key,archive/<时间戳>/}
/etc/aiformly/{app.yaml,keys/}       # 0750
/var/lib/aiformly/aiformly.db         # 0700，唯一数据
/var/backups/aiformly/app/           # 0700（加密备份；日志走 journald，无文件日志）
```

systemd 单元（server.yaml `service.security.*` 沙箱项）`ExecStart=/opt/aiformly/current/aiformly -config /etc/aiformly/app.yaml`，`NoNewPrivileges` 等按既有配置生成。

### 5.4 部署安全不变量（2026-12-11 收口）

- **升级前快照强制**：`deploy:app` / `deploy:rollback` / `deploy:backup` 一律用 `aiformly -snapshot`，
  忽略 `backup.enabled`——旧实现用 `-backup`，站点关闭日常备份时命令返回成功却没有任何产物。
- **回滚目标 = current 的上一个版本**：按 `sort -V` 取紧邻的上一版（字典序会把 v1.10.0 排在 v1.9.0
  之前，"排除 current 后取最后一个"会选到更旧的版本）；current 已是最旧版本时报错要求 `--version` 显式指定。
- **健康检查按服务器侧配置推导**：端口与协议取 `app.yaml` 的 `server.port` / `tls.enabled`，并带重试；
  硬编码 443 会让非默认端口的站点每次部署都误判失败并触发自动回滚（certs/app/config/rollback/status/verify 全部同口径）。
- **自动回滚不谎报成功**：切回旧版本后同样做 is-active + health 校验，并显式打印「数据库仍是新版本
  schema（迁移 forward-only）」；回滚后服务未恢复健康时仍打印完整说明并以非零码收尾。
- **证书私钥按需上传**：服务器已有证书时 `deploy:app` 不再上传 `server.crt/key`（证书变更走 `deploy:certs`）。
- **sudoers 收口**：`visudo` 只放行 `-cf`、`sshd` 只放行 `-t -f`、`runuser` 固定 `-u <服务用户> --`，
  去掉 `sudo sh` / `runuser -u root` 这两条等价于 root shell 的入口（前者还曾让白名单装好后的
  `deploy:system` 重跑必失败）。**残留风险**：`install/chown/chmod/mv/systemctl` 参数不受限，
  部署账号仍等价于 root，只能视为受信任运维账号；彻底收口需改为固定路径的 root 助手脚本。
- **防火墙语义如实告知**：ufw 走 default deny，规则即白名单；firewalld/nftables 只追加 ACCEPT、
  不接管宿主默认策略，system 阶段会显式警告「management_cidrs 未收口」，避免误以为已按网段隔离。

## 6. Docker 测试环境复用（已有 docker/ 目录）

| deploy_ssh.sh 阶段 | Docker 对应 |
|---|---|
| system 供给 | 镜像构建（docker/Dockerfile） |
| certs | bind-mount `docker/test-certs/https` → `/opt/aiformly/certs` |
| app 切换 | 重建镜像 / 重挂新二进制 |
| rollback | 上一镜像 tag |
| verify | 同一 curl health 检查，目标 https://localhost |

实现：`docker/Dockerfile.release` 直接 COPY Bundle 内二进制（`TARGETARCH` 自动选架构）；compose 经 `AIFORMLY_IMAGE=aiformly:bundle` 切换运行 Bundle 镜像（缺省仍为源码构建）。

版本注入：容器内无 `.git`，Go 的 VCS 烙印不可用。源码镜像经 compose `APP_VERSION` 构建参数接收
`AIFORMLY_VERSION`（`task docker:up -- --build` 已自动传 `git describe`）；Bundle 镜像无需注入——
二进制由 build_release.sh 构建时已烙印（详见 [versioning.md](versioning.md)）。

证书：`docker/cert.docker.yaml`（SAN localhost/127.0.0.1）独立于生产 cert.yaml；`docker/setup-certs.sh` 生成。

引导凭据（2026-11-28）：内置管理员初始密码经 `bootstrap.admin.password_file` 外部文件提供
（`/etc/aiformly/keys/bootstrap.password`，仓库零明文凭据）。本机凭据文件 `config/bootstrap.password`
（gitignored、chmod 600）由 `task docker:up` / `docker:up:bundle` 在容器 up **之前**经一次性
alpine 写入 keys 卷（属主 10001:10001），全新引导零竞态；文件不存在时该步自动跳过
（回退随机生成，密码打印于启动日志一次）。`docker/verify.sh` 内置最长 30s 服务就绪等待，
冷启动/引导不再误报 FAIL。compose 会提示 keys 卷非其创建（warning，可忽略）。

## 7. 实施路线图（已完成，2026-11-25）

1. ✅ **前端内嵌**：`go:embed frontend/dist` + routes 静态服务（SPA fallback + 分级缓存）＋ HTTP 重定向 Location 修复（请求 Host + TLS 端口）。
2. ✅ **DB 备份实现**：`internal/db/backup.go`（VACUUM INTO + AES-GCM + 保留期 + 单测）；`aiformly -backup` CLI 一次性入口。
3. ✅ **build_release.sh**：DAG、amd64/arm64 矩阵、SHA256SUMS、证书只读门禁 + CA 新鲜度门禁。
4. ✅ **deploy_ssh.sh**：全部子命令（system/certs/app/rollback/status/verify/all + --dry-run/--release/--version）。
5. 🔶 验证阶梯：✅ Docker Bundle 模式复验同一产物（2026-11-25 本机完成：`task docker:release` 全链路 + `docker/verify.sh` 4 项检查全 PASS，含清卷重置后全新引导复验）；⏳ 全新 VM 跑 `all` → 第二次跑 `system`/`certs`/`app`（兼作幂等测试）→ `verify` 全 pass（待真实服务器）。

## 8. 已知依赖与风险

- 拉取基础镜像需经镜像源（docker.m.daocloud.io）后 retag；本机代理 127.0.0.1:10808 需在线。
- 镜像构建已离线化：`Dockerfile.release` 的 CA 证书从本地 `golang:1.27.4-alpine` 镜像
  COPY（多阶段），不再 `apk add` 联网；`docker:build:bundle` 仅在代理 10808 在线时
  才注入 `--build-arg http(s)_proxy`（小写变量），离线时直连构建。容器运行时不需要外网。
- Windows 安装包与 CA 的一致性依赖构建顺序，由 §4 门禁兜底。
- SQLite 无主从：单实例假设；备份/快照是唯一恢复手段，app 阶段强制先快照。
- **卷名前缀**：compose 按项目目录给卷加前缀，实际卷名为 `docker_aiformly-data` /
  `docker_aiformly-backups` / `docker_aiformly-keys`。手工检查/修数据时若挂错裸名卷
  （`aiformly-data`），会得到一个空库——SQLite 驱动对不存在的文件静默建空库，极易误判。

## 9. 密钥保管与多站点巡检（2026-12-04）

### 9.1 备份加密密钥（backup.key）——单点风险治理

`/etc/aiformly/keys/backup.key`（每站点一份，app.yaml `backup.encryption_key_file`）丢失 =
该站点全部历史加密备份永久不可解密。服务**不会**自动生成新密钥：启用
`backup.encrypt` 而密钥文件缺失时，备份直接失败并报错（fail-closed，
`internal/db/backup.go` encryptFile），明文快照随即删除——宁可不备份，
也不静默换一把救不回历史备份的新密钥。部署新站点必须先显式生成密钥：

`umask 077 && openssl rand -hex 32 > /etc/aiformly/keys/backup.key`

**托管（escrow）约定**——三处分开保管，任丢其一仍可恢复：

1. 站点服务器 `/etc/aiformly/keys/backup.key`（0600，运行时事实源）；
2. 本仓库 `ops/sites/<site>/keys/backup.key.age`（gitignored，age 口令加密）；
   拷贝：`ssh <site> 'cat /etc/aiformly/keys/backup.key' | age -p -o ops/sites/<site>/keys/backup.key.age`；
3. 加密口令（密码管理器/纸质密封，**不与 .age 文件同处存放**）。

**季度演练**：从 escrow 恢复 backup.key → 解密最近一份 `.enc` 备份 →
`sqlite3 <明文库> "PRAGMA integrity_check"` 通过。

**轮换程序**（默认不轮换；怀疑泄露或人员变动时执行）：

1. 服务器上生成新密钥：
   `umask 077 && openssl rand -hex 32 > /etc/aiformly/keys/backup.key.new && mv /etc/aiformly/keys/backup.key.new /etc/aiformly/keys/backup.key`
   （旧密钥先留存本地一份供第 4 步）；
2. 触发一次手动备份（管理后台备份页或 `aiformly -backup`），确认新产物为 `.enc` 且能用新密钥解密；
3. escrow 新密钥（同上约定）；
4. 旧密钥保留至旧备份全部滚出保留期（缺省 30 天）后销毁。

### 9.2 多站点巡检（ops:status，拉模式）

授权体系刻意离线（license 无 phone-home，见 license_design.md），站点健康靠供应商侧主动拉取，
**不设站点回连端点**。两级工具：

- `task license:due`（`scripts/ops_due.sh`）：纯台账汇总，无需 SSH——各站点 license/证书到期排序；
- `task ops:status`（`scripts/ops_status.sh`）：台账 + 探活。扫描 `ops/sites/*/site.yaml`，
  对配置了 `deployed.host` 的站点用 cert.yaml deploy 凭据 SSH 探测连通性、服务状态、在线版本、
  最近备份，与台账字段合并输出；站点不可达、服务非 active、license 已过期 → exit 1。
  挂 cron/定期手动执行，把"有人在看"制度化；单项深入诊断仍走 `task deploy:status`。
