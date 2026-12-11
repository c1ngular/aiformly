# AIFormly 站点运维手册

> 面向：负责接入与管理站点的人（厂商侧运维）。
> 配套设计：docs/multisite_ops_design.md；底层机制 docs/deploy_design.md。
> 状态：P0–P2 已落地（2026-12-04）；`site:maintain`、`SITE=all` 只读批量（写动词一律拒绝）、
> 破坏性迁移 CI 门禁（`scripts/check_migrations.sh`）均已落地。唯一遗留：**staging 真机演练**。
> 上下文约定：部署类任务均支持 `SITE=<站点>` 选择 ops/sites/<站点>/ 上下文；
> 不带 SITE 时作用于 config/ 单站上下文（dev/演练）。

## 0. 准备条件

**ops 机（你的工作站）**：go-task（`brew install go-task`）、Go、age（私钥备份用）、
deploy 专用 SSH 私钥。

**目标服务器**：RHEL 系 Linux（openEuler/Rocky/Alma），amd64/arm64；
一个具备 sudo（wheel）的部署账号，`authorized_keys` 已配好公钥，root SSH 登录保持关闭。

**仓库目录约定**：`config/` 是 dev 实例 + 模板；站点资料一律放 `ops/sites/<站点>/`
（keys/、artifacts/ 不入库，gitignored）。站点名只能用小写字母/数字/短横线。

## 1. 接入一个新站点（runbook）

### Step 0 服务器与密钥 bootstrap（可选自动化）【可用】

把服务器带到「SSH 可部署」状态（deploy.user 账号 + 公钥 + sudo 组）。两个前置 task 只备料不改链：

```sh
task site:preflight SITE=<站点>     # 幂等 keygen（缺才生成）+ intake 校验 + SSH 连通性探测（只读）
task site:init-server SITE=<站点>   # root 密码运行时输入（不落盘）：建账号+装公钥+加 sudo 组
```

- 也可以手动完成（useradd + ssh-copy-id + sudo 组），两个 task 只是同样动作的幂等封装。
- **分工边界**：sudoers 命令白名单与 sshd 加固（禁 root/禁密码登录）由 `deploy:system` 负责；
  加固完成后 init-server 输入的 root 密码自动失效（自毁设计）。
- 凭证规则：root 密码只在交互终端输入一次（非 TTY 直接拒绝），永不落盘、永不写入 intake；
  init-server 之后建议在云控制台改掉/禁用 root 密码（双保险）。
- 幂等：重复执行只补齐差异（账号已存在则跳过建号），失败无残留。

### Step 1 建档（接入单模式，推荐）【可用】

```sh
mkdir -p ops/sites/acme && cp config/site.intake.yaml ops/sites/acme/intake.yaml
# 编辑 intake.yaml：meta / brand / license / deploy / cert / server 六组，注释即字段说明
task license:init SITE=acme TEMPLATE=ops/sites/acme/intake.yaml
```

生成 `license/site/cert/server/app.yaml` 全套站点文件 + `keys/` + `artifacts/`：
必填项缺失会指名报错、未知键告警（防拼错）、license `years` 自动换算 expires、
cert paths 自动指向本站 `certs/`。生成后打印精确到命令的「下一步」清单。
**intake 仅创建时一次性消费**（留作建档审计），之后变更直接改各站点文件。
红线：intake 会入库（私有 repo），只填非密钥项；口令/私钥永不入表。

空白模式（不推荐，逐文件手填）：`task license:init SITE=acme` 生成 TODO 模板。

### Step 2 签发授权【可用】

```sh
task license:issue SITE=acme          # 产物 ops/sites/acme/keys/license.json
task license:info --file ops/sites/acme/keys/license.json   # 回验 claims
```

### Step 3 CA 与服务端证书【可用，站点内隔离】

```sh
task cert:ca:create SITE=acme        # 本站 CA → ops/sites/acme/certs/ca/，ca_expires 自动回写台账
task cert:https:create SITE=acme
task cert:https:sign SITE=acme       # https_expires 自动回写台账
task cert:https:verify SITE=acme
```

站点 cert.yaml 的 `paths` 段由脚手架生成时已指向站点内 `certs/`——各站证书材料
按站隔离，互不覆盖。不带 SITE 时作用于共享 `certs/`（dev/单站上下文）。

### Step 4 Windows CA 客户端【可用】

```sh
task build:win-clients SITE=acme     # 构建期注入本站 CA，产物归档 ops/sites/acme/artifacts/
```

注意：CA 重建（cert:ca:recreate）后必须重跑本脚本并重新分发全部客户端。

### Step 5 发布包 + 上线前演练【可用】

```sh
task build:release           # 版本化 Release Bundle（含证书门禁）
task docker:fresh            # 全新安装演练（清卷→bundle 镜像→起容器→验证）
task docker:upgrade          # 升级演练（保留数据卷，验证 DB 迁移与数据存活）
```

### Step 6 首次部署【可用】

```sh
task deploy:all SITE=acme -- --dry-run   # 先预演
task deploy:all SITE=acme                # 确认后执行：system → certs → app
```

app 段自动完成：上传 → SHA256 → **DB 快照** → 原子切换 → 验证 → 失败自动回滚。

### Step 7 部署后校验与台账【可用】

```sh
task deploy:verify SITE=acme           # 只读校验（服务/health/证书/私钥/sshd/防火墙），失败 exit 1
task deploy:status SITE=acme           # 当前版本/证书有效期/服务健康/最近备份
```

`deploy:app SITE=acme` 成功后**自动回写** `site.yaml` 的
`deployed.version / date / host`——无需手填；填了 host 巡检才会探活。

### Step 8 私钥备份（不可跳过）【可用】

```sh
task license:key:backup                # vendor 签发私钥 age 加密备份（一次性，口令另存 escrow）
task site:key:backup SITE=acme         # 站点 CA 私钥 age 加密备份 + 回验 → ops/sites/acme/keys/
```

CA 私钥丢失 = 全站 Windows 客户端重装，这是最重的事故路径——没有例外。

## 2. 日常巡检（无人值守）

ops 机 crontab（路径按实际改）：

```cron
# 每日 09:00 巡检；退出码即告警分级（cron 邮件为告警出口）
0 9 * * * cd /path/to/aiformly && task ops:inspect >> /tmp/ops_inspect.log 2>&1
```

**退出码约定**（Nagios/Icinga 通用，`ops:status` 与 `license:due` 一致，
故任何监控系统都能直接消费，且能区分「该提醒了」与「该动手了」）：

| 码 | 含义 | 触发条件 |
|---|---|---|
| 0 | OK | 无项目进入预警窗口 |
| 1 | WARNING | 进入预警窗口（license ≤90 天 / HTTPS ≤30 天 / CA ≤90 天） |
| 2 | CRITICAL | 已过期或进入临界窗口（license ≤14 天 / HTTPS ≤7 天 / CA ≤30 天）；`ops:status` 另含 SSH 不可达、服务非 active |
| 3 | UNKNOWN | 台账不可读 / 无站点 / 日期无法解析 —— **绝不降级为 OK** |

`3` 是刻意设计：监控工具报「一切正常」而实际台账全坏，比报错更危险。

阈值依据：license 临界 14 天 = 应用 `GracePeriod`（`internal/license/manager.go`），
进窗口即意味着不做动作会落入宽限期；HTTPS 临界 7 天因过期立即断 TLS、无宽限；
CA 临界 30 天因轮换需重跑 `build_windows_clients.sh` 并重新分发给每个 Windows 客户端。

- `ops:inspect`【可用】：cron 入口 = `ops:status` + `license:due`。
- `ops:status`【可用】：台账 + SSH 探活合并表（每站点优先 `ops/sites/<站点>/cert.yaml`
  解析凭据，回落 `config/cert.yaml`）。未部署站点（host 空）只报台账。
- `license:due`【可用】：各站 license/CA/HTTPS 到期台账，负数 = 已过期。
- `ops:backup:pull`【可用】：把各站备份归档拉回 `ops/backups/<站点>/`
  （SITE=<站点> 拉单站；远端经既有 sudoers 白名单内的 runuser 打包，不扩权）。

## 3. 例行操作

### 3.1 换证（每年）【可用】

```sh
task cert:rotate SITE=acme             # recreate → sign → verify（本站 certs/，https_expires 自动回写）
task deploy:certs SITE=acme            # 推送到站点 + 重启 + 校验（不动版本）
```

### 3.2 版本升级（每发版）【可用】

```sh
task build:release                                # 新版本 Bundle
task docker:upgrade                               # 迁移演练（DB 存活验证）
task site:upgrade SITE=acme -- --release release/v1.2.3
# 等价于编排：deploy:backup → deploy:app → deploy:verify
# deploy:app 成功后自动回写台账 deployed 段
```

发布说明含破坏性迁移时**不得直接回滚**，见 §5.4。

### 3.3 紧急回滚【可用】

```sh
task deploy:status SITE=acme                        # 确认当前版本
task deploy:rollback SITE=acme -- --version v1.2.2  # 软链切换，缺省自动选上一版本
task deploy:verify SITE=acme
```

### 3.4 配置变更（不发版）【可用】

```sh
# 编辑 ops/sites/acme/app.yaml 后：
task deploy:config SITE=acme
```

自动完成：备份旧配置 → 替换 → 重启 → health 校验 → 失败自动恢复旧配置。
注意 deploy:app 不会覆盖服务器上的 app.yaml（不同则保留并告警）。

### 3.5 授权续期（≤90 天）【可用】

```sh
task license:issue SITE=acme   # 同 id 续期；license_expires 自动回写台账
```

把新 `license.json` 上传到该站点管理后台的「授权」页，立即恢复（无需重启）。
到期前 30 天起管理员见琥珀横幅；过期后进入 14 天宽限期（`GracePeriod = 14 * 24 * time.Hour`，
`internal/license/manager.go`；期内仍可写，仅提醒）；宽限期满才全员只读（登录/查看/导出备份不受限）。

## 4. 站点追踪

- **唯一台账**：`ops/sites/<site>/site.yaml`——自动回写已落地：license 域
  （`license:issue`）、证书域（`cert:ca:create` / `cert:https:sign`）、
  部署域（`deploy:app` 成功后）全部由 `ops_writeback.sh` 更新；
  仅 `client / app_name / contact` 需人工填写（`deployed.host` 亦由 `deploy:app` 自动回写）。
  字段与写入者见 docs/multisite_ops_design.md §8.1。
- **三个只读视图**：`license:due`（到期）、`ops:status`（健康+探活）、
  `deploy:status`（单站深查）。
- 版本漂移：`ops:status` 可对照台账 deployed.version 与 release/ 最新构建，
  哪个站点落后一目了然。

## 5. 应急手册

### 5.1 站点不可达

SSH 通吗（`ssh -p <port> <user>@<host>`）→ 不通查网络/防火墙/主机；
通则 `task deploy:status` + `task deploy:logs -- -n 100` 看服务与日志，
恢复后 `task deploy:verify`。

### 5.2 服务异常（非 active）

`task deploy:logs -- -f` 跟踪日志定位；处理动作限于 sudoers 白名单
（journalctl/systemctl 等）；修复后 `task deploy:verify`。

### 5.3 授权过期

全员红横幅只读（登录/查看/导出备份不受限）。按 §3.5 续期上传即恢复。

### 5.4 需要回滚但版本含破坏性迁移

不能直接 `deploy:rollback`（旧二进制跑不了新 schema 的破坏性变更）。
改用升级前 DB 快照（唯一安全路径，勿手工 cp 覆盖库文件）：服务运行中经管理后台
「系统管理 → 数据库备份 → 恢复」或 `POST /api/backups/<快照名>/restore` 恢复
（会校验快照完整性/外键/迁移版本/关键表非空并自动做安全备份；**恢复会关闭数据库连接**，
此后所有请求失败，属预期）→ 切换旧版本 → 起服 → `deploy:verify`。
快照位置见站点 app.yaml 的 backup.directory（缺省 /var/backups/aiformly/app）。

判断「是否含破坏性迁移」有 **CI 门禁**：`scripts/check_migrations.sh`（本地可跑
`sh scripts/check_migrations.sh` 预检）跨迁移累积表结构模型，拦截 `drop_column` /
`rename_column` / `rename_table` / `drop_table` / `rebuild_drops_column` / `notnull_no_default`，
并放行 `*_new|old|backup` 工件与同文件自建自删的表（故 0011/0015/0026 的合法重建不误报）。
基线 `AIFORMLY_MIGRATION_BASELINE`（缺省 `0025`）及之前视为历史、不检查。

但门禁只能拦住「结构破坏」，最终判据仍是**「旧二进制能否跑新 schema」**，而不是迁移文本
是否只含 ADD——例如 `0026_custom_roles_and_archive.sql` 为去掉写死的角色 CHECK
重建了 `users` 与 `role_module_permissions` 两张表（DROP + RENAME，数据保留），
并新增 `registry_types.archived` 列（旧二进制不认识该列，归档/停用类型的历史可读性会退回旧口径），
这类版本按「不可直接回滚」处理。`deploy:rollback` 会显式打印「数据库未回滚」+ 迁移差异
+ 快照位置与恢复命令。

### 5.5 CA 私钥丢失/泄露

最重流程：`cert:ca:recreate`（归档旧 CA）→ 重签服务端证书 →
`task build:win-clients` → **重新分发全部 Windows 客户端**。
预防手段是 Step 8 的加密备份——没有例外。

## 6. 命令速查

| 场景 | 命令 | 状态 |
|---|---|---|
| 本地开发/测试 | `task dev` / `task test` | 可用 |
| 建站脚手架 | `task license:init SITE=<站点>` | 可用 |
| 签发/续期授权 | `task license:issue SITE=<站点>`（自动回写台账） | 可用 |
| CA/证书（按站隔离） | `task cert:ca:create SITE=<站点>` / `task cert:rotate SITE=<站点>` 等 | 可用 |
| 发布包 | `task build:release` | 可用 |
| Windows 客户端 | `task build:win-clients SITE=<站点>`（产物归档站点 artifacts/） | 可用 |
| 首次部署/换证/升级 | `task deploy:all SITE=...` / `deploy:certs SITE=...` / `deploy:app SITE=... -- --release ...` | 可用 |
| 升级编排 | `task site:upgrade SITE=<站点> -- --release ...`（backup→app→verify） | 可用 |
| 仅配置更新 | `task deploy:config SITE=<站点>` | 可用 |
| 手动快照 | `task deploy:backup SITE=<站点>` | 可用 |
| 回滚/状态/校验/日志 | `task deploy:rollback SITE=... -- --version ...` / `deploy:status` / `deploy:verify` / `deploy:logs` | 可用 |
| 巡检 | `task ops:status` / `task license:due` | 可用 |
| 备份拉回 | `task ops:backup:pull SITE=<站点>`（缺省全部） | 可用 |
| CA 私钥备份 | `task site:key:backup SITE=<站点>` | 可用 |
| 台账自动回写 | `ops_writeback.sh`（license/cert/deploy 域） | 可用 |
| 维护触发 | `task site:maintain SITE=<站点>`（VACUUM/WAL checkpoint/孤儿上传清扫/审计清理/重建搜索索引） | 可用（`scripts/site_maintain.sh`；经既有 deploy SSH 账号在服务器本机调维护 API，不新增网络暴露面；服务非 active 或 health 不 ok 时拒绝执行） |
| 只读批量 | `SITE=all`（仅 status/verify/backup-pull/due） | 可用（`scripts/site_batch.sh` 逐站点表格，任一失败 exit 1）；**写动词遇 `SITE=all` 一律报错退出**，不会静默回落 `config/` |

## 7. 红线

1. 写动词（app/upgrade/restore/config/maintain）禁止批量执行；`SITE=all` 仅限只读，
   写动词遇 `SITE=all` 会**报错退出**而非静默回落 `config/`（`scripts/site_guard.sh`）。
2. 生产不上 Docker；不按站点混用底座；不拆前端独立部署。
3. 一切站点密钥（license.json、CA 私钥、bootstrap.password）加密备份并异地存放；
   `ops/*/keys/`、artifacts/ 永不入库。
4. 数据目录（SQLite）在安装/回滚中绝不手动触碰，唯一例外是升级前快照恢复。
5. 发布说明含破坏性迁移 → 该版本禁用直接回滚（§5.4）。结构破坏有 CI 门禁兜底
   （`scripts/check_migrations.sh`），但「旧二进制能否跑新 schema」仍靠人工标注。
