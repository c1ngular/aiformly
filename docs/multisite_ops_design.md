# AIFormly 多站点全生命周期运维方案

> 状态：方案定稿并已落地 P0–P2（2026-12-04，实现提交 1a0884e）。
> 后续补齐（2026-12-04）：`site:maintain` 维护入口、`SITE=all` 只读批量（写动词一律拒绝）、
> 破坏性迁移 CI 门禁（`scripts/check_migrations.sh`）、回滚显式提示。
> 容器等价演练已落地（2026-12-07；2026-12-09 扩展 bootstrap 实弹）：`task ops:drill`
> ——假目标机**双剖面**（rocky+firewalld / debian+ufw，sshd + 真 sudo/runuser +
> systemd/防火墙 shim）上实弹跑通 pristine bootstrap（site:preflight → site:init-server：
> 建号/装钥/加组 + 幂等复跑 + 错误密码负例）→建站→授权→证书→密钥备份→deploy:all
> →sshd 加固终态实弹断言（root 密码登录被拒、部署账号密钥路径存活）→verify→升级
> →回滚→维护→批量门禁全生命周期（docker/ops_drill.sh，单剖面 101 项断言）。
> 可选增强：**staging 真机演练**（同一 runbook，需 staging 主机）。
> 底层部署机制见 docs/deploy_design.md，站点台账模板见 docs/license_design.md §7，
> 使用手册见 docs/ops_manual.md。

## 1. 范围与定位

跨项目生命周期的多站点部署与管理：每个站点覆盖
**建（create）→ 测（test）→ 部署（deploy）→ 更新（update）→ 升级（upgrade）→ 备份（backup）→ 维护（maintain）→ 追踪（track）**，
支持分阶段（staging/prod）与分场景（仅证书 / 仅配置 / 整版本）选项。

本方案是 deploy_design.md（单站部署机制）与 license_design.md §7（站点台账）之上的
**编排层方案**，不重复底层机制，不引入新工具链。

## 2. 已锁定的架构决策

| # | 决策 | 内容 |
|---|---|---|
| 1 | 生产底座 | **systemd 裸机 + RHEL 系**；Docker 定格为测试/上线前演练角色（docker:fresh / docker:upgrade） |
| 2 | 运维模式 | **厂商 SSH 托管**：deploy_ssh.sh 直推，无 root，sudoers 白名单 |
| 3 | 更新粒度 | **粒度在编排层**（certs / system / config / app），产物不拆分；前端内嵌随版本走 |
| 4 | 配置分层 | **部署配置** = `ops/sites/<site>/` per-site 文件；**业务配置**（workflow / 权限矩阵 / 字段配置）= 站点数据库运行时改，无需重新部署 |

决策 3 的理由：单二进制自包含（前端 dist、迁移、公钥全内嵌），拆分前端独立部署
等于「买粒度、卖原子性」——分开部署迟早产生前后端版本偏差，内嵌模型里一个版本号
就是唯一事实，回滚也是原子的。

## 3. 目标架构：一个事实源 + 一套动词 + 一条闭环

```
ops/sites/<site>/          Taskfile 编排层            执行层（薄封装脚本）         站点服务器 ×N
（单一事实源）              site:<verb> 动词            （逻辑零迁移）              systemd + SQLite
─────────────             ───────────────            ──────────────────         ─────────────
site.yaml     台账    ──► license:init / site:test ──► deploy_ssh.sh  ──SSH──► 原子切换/回滚
app.yaml      身份         deploy:all/certs/app       cert-tool                  授权/证书
server.yaml   供给         deploy:config (P0)         licensegen
cert.yaml     证书         backup/restore (P1)        ops_status.sh ◄─拉模式探活─┘
license.yaml  签发源       upgrade/maintain (P2)            │
keys/         密钥         rollback / status                │ 台账自动回写 (P2)
artifacts/    产物 (P0)          ▲                          └────────────────────┘
                                 └── AIFORMLY_CONFIG_DIR 参数化 (P0) ──┘
```

核心原则：**repo 里 `ops/sites/<site>/` 是唯一事实源**——脚本从这里拿站点上下文，
执行结果自动回写台账，巡检从台账读。整个生命周期没有第二个真相。

## 4. 站点上下文层（P0 核心）

现状：license 域已按站点组织（`ops/sites/<site>/{license.yaml,site.yaml,keys/}`，
`task license:init` 脚手架），但部署链绑定 `config/cert.yaml` 单站上下文。

P0 改造（已落地）：

1. **目录补全**：`task license:init SITE=<站点>` 生成 `ops/sites/<site>/` 全量脚手架：
   `license.yaml / site.yaml / keys/` + **`cert.yaml / server.yaml / app.yaml` 站点副本**
   与 `artifacts/`（各站分发产物归档，gitignored）。仓库 `config/` 保持 dev 实例 + 模板角色不变。
2. **参数化**：`deploy_ssh.sh` 支持 `AIFORMLY_CONFIG_DIR`（缺省 `config/`，向后兼容；
   `scripts/deploy_ssh.sh:117-122`），Taskfile 的部署类任务以 `SITE=<站点>` 透传为该变量。
   **巡检/拉备份两个脚本不吃这个变量**：`ops_status.sh` 与 `ops_backup_pull.sh` 自己按站点
   解析上下文——每站点优先 `ops/sites/<站点>/{cert.yaml,server.yaml}`，缺失回落 `config/`
   （`scripts/ops_status.sh:36-39,109-116`、`scripts/ops_backup_pull.sh:28-42`），
   配置解析统一走 `cmd/sitecfg`（预编译 `bin/sitecfg` 优先，回落 `go run`）。
   cert-tool / licensegen 本就吃 `--config`，cert 系列任务以 SITE 解析为
   `ops/sites/<站点>/cert.yaml`。
3. **证书材料按站隔离**：脚手架生成站点 cert.yaml 时把 `paths.*` 与
   `windows_client.*.output` 改写到 `ops/sites/<站点>/certs|artifacts/`——
   各站 CA/服务端证书/安装器互不覆盖（`ops/*/certs/` gitignored）；
   `build_windows_clients.sh` 的 CA 路径取自 cert.yaml `paths.ca_cert`。
4. **站点接入单（intake）**：`config/site.intake.yaml` 模板 + `task license:init
   SITE=<站点> TEMPLATE=<intake>` 一次性展开全套站点文件。仅暴露「每站点必须决策」的
   六组项（meta/brand/license/deploy/cert/server 差异项），安全基线等继承仓库默认值；
   必填校验指名报错 + 未知键告警；**intake 仅创建时消费**，之后各站点文件为唯一事实源
   （intake 留作建档审计，永不回读——避免双真相）。
5. **staging 免费获得**：staging 就是一个 `stage: staging` 的站点条目，
   确认强度（prompt 门禁）由 site.yaml 的 `stage` 字段决定（约定项，脚本暂按 Taskfile prompt）。

## 5. site:<verb> 动词矩阵

| 动词 | 作用 | 状态 |
|---|---|---|
| `site:init` | 建站脚手架：接入单展开（TEMPLATE=）或空白模板；身份配置副本 + artifacts/（CA 签发与私钥备份见手册 Step 3/8） | 已建成（license:init + intake） |
| `site:preflight` | bootstrap 前备料（只读，不改服务器）：幂等 keygen（缺才生成）+ intake 必填校验 + 部署账号 SSH 连通性探测 | 已建成（`task site:preflight`） |
| `site:init-server` | 服务器 bootstrap：root 密码运行时输入（不落盘）建部署账号 + 装公钥 + 加 sudo 组；加固后 root 密码自毁 | 已建成（`task site:init-server`；实弹覆盖见 ops:drill s4a 阶段） |
| `site:test` | 上线前演练：docker:fresh（全新引导）/ docker:upgrade（迁移演练）+ verify | 已建成（docker:release / docker:fresh / docker:upgrade） |
| `site:deploy:all` | 首次部署：system → certs → app | 已建成（deploy:all + SITE） |
| `site:deploy:system` | 仅系统供给（幂等，不动版本；含每日备份 timer 安装） | 已建成（deploy:system + SITE） |
| `site:deploy:certs` | 仅证书：推送/轮换 → 重启 → 校验（不动版本） | 已建成（deploy:certs + SITE） |
| `site:deploy:app` | 版本原子部署：上传 → SHA256 → DB 快照 → 切换 → 验证 → 失败回滚 → 台账回写 | 已建成（deploy:app + SITE） |
| `site:deploy:config` | 仅配置：推送 app.yaml → 重启 → verify（备份旧配置，失败自动恢复，不动版本） | 已建成（deploy:config + SITE） |
| `site:backup` | 手动远端快照 / 每日 timer / ops 机拉回归档 | 已建成（deploy:backup + system timer + ops:backup:pull） |
| `site:rollback` | 版本回滚（软链切换；语义见 §6.3） | 已建成 |
| `site:upgrade` | 编排动词 = backup → deploy:app → verify | 已建成（task site:upgrade） |
| `site:key:backup` | 站点 CA 私钥 age 加密备份 + 回验 | 已建成（ops_key_backup.sh） |
| `site:maintain` | VACUUM / 孤儿清扫 / 审计清理触发 | 已建成（`scripts/site_maintain.sh` + `task site:maintain SITE=<站点>`）：经既有 deploy SSH 账号在服务器本机调维护 API（`POST /api/maintenance/db/vacuum`、`/uploads/purge-orphans`、`/audit-logs/purge`、`/db/wal-checkpoint`、`/db/check`、`/search/rebuild`，均需矩阵 `system.admin`），不新增网络暴露面；服务非 active 或 health 不 ok 时拒绝执行；全部动作幂等 |
| `site:status` / `license:due` | 单站深查 / 全群到期台账 | 已建成（deploy:status / license:due） |
| `ops:status` | 全群巡检：台账 + SSH 探活合并表（按站点解析凭据） | 已建成（退出码 0 正常/1 预警/2 临界/3 不可读，见 ops_manual §2） |
| `SITE=all` 批量 | 仅**只读动词**（status/verify/due/备份拉回）；写动词禁止批量 | 已建成（`scripts/site_batch.sh` 逐站点表格 + `scripts/site_guard.sh` 白名单）：写动词遇 `SITE=all` **报错退出**，不会静默回落 `config/` |

选项约定：`--dry-run` 全动词透传（deploy_ssh.sh 已支持）；变更类动词带 prompt
确认；每个变更动词后强制 verify 门禁（失败 exit 1）。

## 6. 更新粒度模型

### 6.1 粒度对照

| 想单独更新的 | 入口 | 动版本？ |
|---|---|---|
| SSL/证书 | deploy:certs | 否 |
| 系统供给 | deploy:system | 否 |
| 配置 app.yaml | site:deploy:config（P0）；P0 前登服务器手改+重启+verify | 否 |
| 前端+后端+themes+迁移 | deploy:app（内嵌整体） | 是 |
| DB schema | 随二进制启动自动迁移（无选择性，见 §6.3） | 随版本 |

### 6.2 配置更新

deploy:app 上传 bundle 内 app.yaml 时，**服务器现有 app.yaml 与 bundle 不同则保留
服务器版本并告警**（deploy_ssh.sh 现有保护逻辑）——per-site 配置不被发版覆盖。
缺的反向通道是「改站点配置不发版」：`site:deploy:config`（P0）从
`ops/sites/<site>/app.yaml` 推送，prompt 确认 + 替换前备份旧配置。

### 6.3 回滚语义（硬约定）

rollback 只切换 `releases/current` 软链，**不回数据库**。迁移为启动时自动执行的
forward-only。因此：

- **迁移默认 additive-only**（只加列/表，不改删）→ 旧二进制可跑新 schema，回滚安全。
- 破坏性迁移（删列/改类型）的版本在发布说明中**显式标注「不可直接回滚」**，
  回滚必须恢复升级前 DB 快照（deploy:app 已自动生成）。

**执行现状**：

- additive-only 已由 **CI 门禁强制**：`scripts/check_migrations.sh`（接入
  `.github/workflows/ci.yml`）跨迁移累积表结构模型，拦截 `drop_column` /
  `rename_column` / `rename_table`（源表已存在）/ `drop_table`（非同迁移内重建）/
  `rebuild_drops_column` / `notnull_no_default`。**放行** `*_new|old|backup` 工件
  与同文件自建自删的表——因此 0011/0015/0026 这类「建新表→复制→DROP→RENAME」
  的合法重建不会被误报。本地可用 `sh scripts/check_migrations.sh` 预检。
- **基线**（`AIFORMLY_MIGRATION_BASELINE`，缺省 `0025`）：基线及之前的迁移视为
  历史、不做破坏性检查——项目尚未部署，`0004` 按设计整体移除 RBAC 四表是既成事实，
  不需要逐条手写豁免理由。基线**之后**的迁移（含当前最新 0026 与今后新增的）必然受检。
  首次真正部署后若要放宽基线必须评审：基线之后的历史已不可再改。
- 「只加列/表，不改删」的字面口径不适用于表重建：`0026` 为去掉写死的角色 CHECK
  重建了 `users` 与 `role_module_permissions`（数据不丢，结构上是 DROP + RENAME）。
  真正判断依据是**「旧二进制能否跑新 schema」**——0026 新增 `roles` 表与
  `registry_types.archived` 列，旧二进制不认识 `archived`（归档/停用类型的历史
  可读性会退回旧口径），故该版本按「不可直接回滚」处理：走 §5.4 恢复升级前
  DB 快照，而非只切软链。
- `deploy:rollback` 现在**显式打印**「数据库未回滚」+ 库已应用迁移与目标二进制
  内嵌清单的差异 + 快照位置与恢复命令，不再静默留下更新的 schema。

## 7. 全生命周期政策（四条硬约定）

1. **有效期**：CA 10 年 / 服务端证书 1 年（cert:rotate 常态轮换，CA 重建为例外流程）；
   cert-tool / licensegen / deploy **签发与变更时自动回写 site.yaml**（已落地）——台账从手抄变事实。
2. **CA 私钥托管**：建站清单强制「CA 私钥 age 加密备份」（复用 license:key:backup 模式，
   `task site:key:backup SITE=<站点>`）。CA 私钥丢失 = 全站 Windows 客户端重装，是证书域最大单点。
3. **迁移可加性**：见 §6.3。
4. **备份三层**：升级前快照（已建成，/var/backups/aiformly/app）→
   定时备份 30 天保留（已落地，systemd timer）→ ops 机定期拉回归档（已落地，ops:backup:pull）。

## 8. 追踪与巡检

### 8.1 site.yaml 字段与写入者（唯一台账）

| 字段 | 写入者 | 状态 |
|---|---|---|
| client / app_name / contact | 人工建档填写 | 手填 |
| deployed.version / deployed.date / deployed.host | `deploy:app` 成功后 `ops_writeback.sh` 自动回写 | **已自动化**（host 亦自动，如需覆盖可手改） |
| license_id / license_expires | `license:issue` 后 `ops_writeback.sh` 自动回写 | **已自动化** |
| certs.ca_expires / certs.https_expires | `cert:ca:create` / `cert:https:sign` 后自动回写（SITE 给定时） | **已自动化** |

### 8.2 三个只读视图

| 视图 | 命令 | 回答的问题 | 语义 |
|---|---|---|---|
| 到期台账 | `task license:due` | 谁的 license/证书快到期？ | 剩余天数；≤90 天提示续期 |
| 站点健康 | `task ops:status` | 谁不可达/服务异常/版本落后？ | CRITICAL（不可达/服务非 active/授权或证书过期/配置解析失败）→ exit 2；WARNING（license ≤90 天、证书 ≤30 天）→ exit 1；台账不可读或无站点 → exit 3（UNKNOWN，绝不降级为 OK） |
| 单站深查 | `task deploy:status SITE=...` | 这站现在什么版本/证书/最近备份？ | 只读 |

`ops:status` 对比台账 deployed.version 与 release/ 最新构建可标出版本漂移；
cron 每日跑前两个视图即构成无人值守巡检（手册见 docs/ops_manual.md §2）。

## 9. 分期落地计划

| 期 | 内容 | 状态 |
|---|---|---|
| P0 | ops/sites/<site>/ 建档补全（cert/server/app.yaml + artifacts/，证书材料按站隔离）；`AIFORMLY_CONFIG_DIR` 参数化（仅 deploy_ssh.sh）；`deploy:config` 动词；Taskfile SITE 透传 | **已完成**（2026-12-04） |
| P1 | 备份 systemd timer（server.yaml backup 段）+ `deploy:backup` + `ops:backup:pull` | **已完成**（2026-12-04） |
| P2 | 台账自动回写（license/cert/deploy 域）+ `site:key:backup` + `site:upgrade` 编排 | **已完成**（2026-12-04） |
| P3 | staging VM 全流程演练（deploy:all → verify → rollback → verify）；`SITE=all` 只读批量 | `SITE=all` **已完成**；容器等价演练 **已完成**（`task ops:drill`，假 RHEL 目标机，2026-12-07）；staging 真机演练可选（需 staging 主机） |
| 后续 | `site:maintain` 维护入口（VACUUM/清扫 API 已有） | **已完成**（`scripts/site_maintain.sh`；凭据方案：复用 deploy SSH 账号 + 站点专用运维账号短会话） |
| 后续 | 破坏性迁移 CI 门禁（拒绝 DROP/改类型类迁移）+ 回滚提示 | **已完成**（`scripts/check_migrations.sh` 接入 CI；回滚输出显式声明「数据库未回滚」+ 快照位置与恢复命令） |

## 10. 明确不做（复杂度护栏）

- 不拆前端独立部署（买粒度卖原子性）
- 不上 Ansible/Terraform（单二进制 + SQLite 体量，bash + Taskfile 薄封装够用）
- 生产不上 Docker（已拍板；离线站点镜像分发链是纯新增运维面）
- 不做完整 site_ctx 解析层（deploy 侧 CONFIG_DIR 参数化 + 巡检侧按站点目录解析即全部，第 3 个站点再演进）
- 不做站点间 migrate（真实需求出现再做；导出 Excel 已可应急搬数据）
- 不按站点混用底座；写动词不批量（支持矩阵爆炸是运维债务之源）——Taskfile 确实没有任何写动词循环

## 11. 相关文档

- docs/deploy_design.md —— 部署流水线底层机制（bundle / 供给 / 原子切换）
- docs/license_design.md §7 —— 站点台账模板与 license 域
- docs/ops_manual.md —— 运维手册（面向使用者的接入与日常操作 runbook）
- docs/versioning.md —— 版本与发布包约定
