# AIFormly 站点运维手册

> 面向：负责接入与管理站点的人（厂商侧运维）。
> 配套设计：docs/multisite_ops_design.md（方案与落地状态）；底层机制 docs/deploy_design.md。
> 标注约定：【可用】= 今天就能跑；【P0/P1/P2】= 规划中，落地前按「现状做法」一栏操作。

## 0. 准备条件

**ops 机（你的工作站）**：go-task（`brew install go-task`）、Go、age（私钥备份用）、
deploy 专用 SSH 私钥。

**目标服务器**：RHEL 系 Linux（openEuler/Rocky/Alma），amd64/arm64；
一个具备 sudo（wheel）的部署账号，`authorized_keys` 已配好公钥，root SSH 登录保持关闭。

**仓库目录约定**：`config/` 是 dev 实例 + 模板；站点资料一律放 `ops/sites/<站点>/`
（keys/、artifacts/ 不入库，gitignored）。站点名只能用小写字母/数字/短横线。

## 1. 接入一个新站点（runbook）

### Step 1 建档【可用】

```sh
task license:init SITE=acme
```

生成 `ops/sites/acme/{license.yaml, site.yaml, keys/}`（已存在则拒绝覆盖）。填两个文件：

- `license.yaml`：`id`（习惯 LIC-<年份>-<序号>，先 `task license:due` 查占用）、
  `licensee`、`expires`（≤12 个月）
- `site.yaml`：`client`、`app_name`（该站 app.yaml 的 app.name）、
  `deployed.host`（部署完填，填了巡检才探活）

### Step 2 签发授权【可用】

```sh
task license:issue SITE=acme          # 产物 ops/sites/acme/keys/license.json
task license:info --file ops/sites/acme/keys/license.json   # 回验 claims
```

### Step 3 CA 与服务端证书【可用，单站上下文】

P0 前 CA 材料在 `certs/ca/`（单站上下文，每接入新站前确认这是哪个客户的 CA）：

```sh
task cert:ca:create          # 已有 CA 则跳过（cert:ca:info 查看）
task cert:https:create && task cert:https:sign && task cert:https:verify
```

**现状做法**：把到期日手填进 `site.yaml` 的 `certs.ca_expires / https_expires`
（P2 后 cert-tool 自动回写）。

### Step 4 Windows CA 客户端【可用】

```sh
task build:win-clients       # 构建期注入 certs/ca/ca.crt，需 CA 已存在
```

产物 `installer/windows/ca-windows-client-installer.exe`（+ uninstaller）。
**现状做法**：手动归档到 `ops/sites/acme/artifacts/`（P0 后纳入建档），命名带站点与日期。
注意：CA 重建（cert:ca:recreate）后必须重跑本脚本并重新分发全部客户端。

### Step 5 发布包 + 上线前演练【可用】

```sh
task build:release           # 版本化 Release Bundle（含证书门禁）
task docker:fresh            # 全新安装演练（清卷→bundle 镜像→起容器→验证）
task docker:upgrade          # 升级演练（保留数据卷，验证 DB 迁移与数据存活）
```

### Step 6 首次部署【可用】

```sh
task deploy:all -- --dry-run   # 先预演
task deploy:all                # 确认后执行：system → certs → app
```

app 段自动完成：上传 → SHA256 → **DB 快照** → 原子切换 → 验证 → 失败自动回滚。

### Step 7 部署后校验与台账【可用】

```sh
task deploy:verify           # 只读校验（服务/health/证书/私钥/sshd/防火墙），失败 exit 1
task deploy:status           # 当前版本/证书有效期/服务健康/最近备份
```

**现状做法**：手填 `site.yaml` 的 `deployed.version / date`（P2 后脚本自动回写）。

### Step 8 私钥备份（不可跳过）【部分可用】

```sh
task license:key:backup      # vendor 签发私钥 age 加密备份（口令另存 escrow）
```

站点 CA 私钥（`certs/ca/` 下该站的 ca.key）**现状做法**：手动
`age -p -o ops/sites/acme/keys/ca.key.age certs/ca/ca.key` 并异地存放。
CA 私钥丢失 = 全站 Windows 客户端重装，这是最重的事故路径。

## 2. 日常巡检（无人值守）

ops 机 crontab（路径按实际改）：

```cron
# 每日 09:00 多站点巡检 + 到期台账（异常时 exit 1，cron 邮件即告警出口）
0 9 * * * cd /path/to/aiformly && task ops:status   >> /tmp/ops_status.log 2>&1
0 9 * * * cd /path/to/aiformly && task license:due  >> /tmp/ops_due.log  2>&1
```

- `ops:status`【可用】：台账 + SSH 探活合并表。
  FAIL（→ exit 1）：deployed.host 非空但 SSH 不可达、远端服务非 active、
  license/HTTPS 证书已过期；WARN（仅提示）：license ≤90 天、证书 ≤30 天；
  未部署站点（host 空）只报台账。
- `license:due`【可用】：各站 license/CA/HTTPS 到期台账，负数 = 已过期。
- `ops:backup:pull`【P1】：定期把各站备份拉回 ops 机归档；落地前按需手工 scp。

## 3. 例行操作

### 3.1 换证（每年）【可用】

```sh
task cert:rotate             # recreate → sign → verify（本地）
task deploy:certs            # 推送到站点 + 重启 + 校验（不动版本）
```

之后核对 `site.yaml` 的 `https_expires`（现状手填更新）。P0 后为
`task site:deploy:certs SITE=acme`。

### 3.2 版本升级（每发版）【可用】

```sh
task build:release                          # 新版本 Bundle
task docker:upgrade                         # 迁移演练（DB 存活验证）
task deploy:app -- --release release/v1.2.3 # 部署（自动快照→切换→失败回滚）
task deploy:verify
```

更新台账 `deployed.version/date`（现状手填）。发布说明含破坏性迁移时**不得直接回滚**，
见 §5.4。

### 3.3 紧急回滚【可用】

```sh
task deploy:status                       # 确认当前版本
task deploy:rollback -- --version v1.2.2 # 软链切换，缺省自动选上一版本
task deploy:verify
```

### 3.4 配置变更（不发版）【P0】

落地后：改 `ops/sites/<site>/app.yaml` → `task site:deploy:config SITE=acme`
（prompt 确认 + 旧配置备份）。
**现状做法**：登服务器手改 `$CONF_DIR/app.yaml` → `systemctl restart` → `task deploy:verify`。
注意 deploy:app 不会覆盖服务器上的 app.yaml（不同则保留并告警）。

### 3.5 授权续期（≤90 天）【可用】

```sh
task license:issue SITE=acme   # 同 id 续期，产物 keys/license.json
```

把新 `license.json` 上传到该站点管理后台的「授权」页，立即恢复（无需重启）。
到期前 30 天起管理员见琥珀横幅；过期全员只读（登录/查看/导出备份不受限）。

## 4. 站点追踪

- **唯一台账**：`ops/sites/<site>/site.yaml`——台账只被脚本写（P2 后），人只读；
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
改用升级前 DB 快照：停服 → 恢复快照 → 切换旧版本 → 起服 → `deploy:verify`。
快照位置见站点 app.yaml 的 backup.directory（缺省 /var/backups/aiformly/app）。

### 5.5 CA 私钥丢失/泄露

最重流程：`cert:ca:recreate`（归档旧 CA）→ 重签服务端证书 →
`task build:win-clients` → **重新分发全部 Windows 客户端**。
预防手段是 Step 8 的加密备份——没有例外。

## 6. 命令速查

| 场景 | 命令 | 状态 |
|---|---|---|
| 本地开发/测试 | `task dev` / `task test` | 可用 |
| 建站脚手架 | `task license:init SITE=<站点>` | 可用 |
| 签发/续期授权 | `task license:issue SITE=<站点>` | 可用 |
| CA/证书 | `task cert:ca:create` / `task cert:rotate` 等 | 可用 |
| 发布包 | `task build:release` | 可用 |
| Windows 客户端 | `task build:win-clients` | 可用 |
| 首次部署/换证/升级 | `task deploy:all` / `deploy:certs` / `deploy:app -- --release ...` | 可用 |
| 回滚/状态/校验/日志 | `task deploy:rollback -- --version ...` / `deploy:status` / `deploy:verify` / `deploy:logs -- -n 100` | 可用 |
| 巡检 | `task ops:status` / `task license:due` | 可用 |
| 发布 parity 演练 | `task docker:release` / `docker:fresh` / `docker:upgrade` | 可用 |
| 仅配置更新 | `task site:deploy:config SITE=<站点>` | P0 |
| 按站点选上下文 | `SITE=<站点>` 参数 / site: 前缀 | P0 |
| 定时备份+拉回 | `site:backup` / `ops:backup:pull` | P1 |
| 升级编排/维护触发 | `site:upgrade` / `site:maintain` | P2 |
| 台账自动回写/CA 备份任务化 | cert-tool/licensegen/deploy 回写、`site:key:backup` | P2 |
| 只读批量 | `SITE=all`（仅 status/due） | P3 |

## 7. 红线

1. 写动词（app/upgrade/restore/config）禁止批量执行；`SITE=all` 仅限只读。
2. 生产不上 Docker；不按站点混用底座；不拆前端独立部署。
3. 一切站点密钥（license.json、CA 私钥、bootstrap.password）加密备份并异地存放；
   `ops/*/keys/`、artifacts/ 永不入库。
4. 数据目录（SQLite）在安装/回滚中绝不手动触碰，唯一例外是升级前快照恢复。
5. 发布说明含破坏性迁移 → 该版本禁用直接回滚（§5.4）。
