# AIFormly 系统维护与状态设计

状态：设计定稿（2026-11-27），已实施（见 §8 实施清单）。原则：**检查 → 分析 → 执行**闭环全部第一方实现，
零第三方依赖；两级职责分离——**看可以集中，管必须各归其位**。

部署假设（项目级支持矩阵，一次声明全局对齐，见 `docs/deploy_design.md` §1）：
**运行时 = 任何 Linux amd64/arm64（静态二进制）；自动供给 = systemd + RHEL 系发行版**。
因此：应用层指标只用 Linux 通用事实源（/proc/*，与 init/发行版无关）；发行版相关
机制（日志后端、防火墙、包管理）只出现在 server 层建议与 provisioning。其余发行版
可手工部署运行，供给脚本不承诺。

## 1. 设计原则

1. **可看可管**：应用层与系统层都可检查（inspect）、可维护（maintain）；检查可集中到
   系统管理页，维护动作必须留在所属层（应用数据用 Web UI，主机用 OS/deploy 工具）。
2. **监视单向**：server 层监视应用（healthcheck 轮询、systemd 拉起），应用绝不反向。
   应用挂掉时，外部检查工具照常工作。
3. **诚实 N/A**：跨平台取不到的指标显示 N/A，不伪造数值、不塞第三方库补齐。
4. **一个接口一个职责**：stats 是只读快照，不做决策、不落历史；告警逻辑在外部脚本。
5. **配置与代码一致**：所有新增能力不需要 app.yaml 新键（维护参数全部请求级传入并钳制）。

## 2. 两级职责边界

| 层 | 检查（看） | 维护（管） |
|---|---|---|
| 应用 | `/api/system/stats` 应用卡片 · 深度 `/api/health` · 审计日志 · 备份列表 · 版本/结构版本 | 系统维护页签 6 动作 · 备份创建/恢复 · 踢会话 |
| 系统 | `/api/system/stats` 系统卡片（磁盘/内存/负载/uptime，尽力而为） · `healthcheck.sh` 告警 · `deploy:status` 巡检 | LUKS 磁盘加密（Linux 标准，发行版无关） · 日志容量上限（journald `SystemMaxUse` 或发行版对应机制） · systemd 重启回滚 · `cert:rotate` |

明确不做（理由）：Web 重启服务（自杀式接口）；运行时改配置（既定 app.yaml+重启）；
审计自动保留（配置蔓延，先手动按龄清理）；错误日志 Web 查看（无文件日志，journald
是唯一事实源）；CPU 百分比/cgroup 内存（跨平台泥潭，用负载均值 + N/A + 文档化局限替代）。

## 3. 深度健康检查（改版 `/api/health`）

- 保持**公开无认证**（Docker healthcheck / 外部监视器用），状态码即语义：
  - 200 `{"status":"ok"}`
  - 503 `{"status":"unavailable","error":"database unreachable"}`（DB ping 1s 超时）
- **不含版本号**：与「版本仅登录后可见」的既定安全决策一致，避免未认证端点泄露部署版本
- 请求计数中间件豁免本端点（监视器轮询不污染流量统计）

## 4. 状态查看 `GET /api/system/stats`（矩阵 `system.admin`，只读不审计）

### 4.1 应用卡片（完整，纯 stdlib）

| 分组 | 字段 |
|---|---|
| 标识 | version · db_schema（最新迁移） · goos/goarch · 进程 uptime_sec |
| 数据库 | db_size · wal_size · entries 行数 · audit_logs 行数 |
| 安全态势 | 活跃会话数 · 近 24h 失败登录 · 上次备份距今（秒；无备份 null） |
| 运行时 | goroutines · heap_alloc · sys_alloc · gc_count（runtime.MemStats） |
| 流量 | requests_total · status_4xx · status_5xx · 最近 5xx（时间+路径；无则 null） |

### 4.2 系统卡片（尽力而为，`internal/sysstats` 构建标签分平台）

| 指标 | Linux | macOS | Windows | 实现 |
|---|---|---|---|---|
| **数据卷磁盘用量**（`database.path` 所在卷） | ✓ | ✓ | ✓ | x/sys statfs / GetDiskFreeSpaceEx |
| 内存 总量/可用 | ✓ /proc | N/A | ✓ | /proc/meminfo / GlobalMemoryStatusEx |
| 负载均值（1m） | ✓ /proc/loadavg | N/A | N/A | — |
| 主机 uptime | ✓ /proc/uptime | ✓ boottime sysctl | ✓ GetTickCount64 | — |

容器局限（文档化，不解析 cgroup）：磁盘 = 数据卷文件系统（恰好是关心值）；
内存通常读到宿主机数值。

### 4.3 流量计数中间件

`middleware.RequestMetrics`：原子计数 total/4xx/5xx + 最近 5xx 时间与路径；
ResponseWriter 包装捕获状态码；`/api/health` 豁免。

## 5. 维护动作 `POST /api/maintenance/*`（矩阵 `system.admin`）

路由经 `rr.Module(..., "system", "admin", …)` 声明、由 `middleware.RequireModule`
校验（`internal/app/routes.go:274-279`、`internal/middleware/rbac.go:13`），
即权限矩阵模块 `system.admin`——种子值 systemadmin=allow / admin=deny，但自迁移
0017 起可在线授予运营管理员（不再是代码硬编码的角色地板）。

统一规则：参数服务端钳制（不信任前端）→ 执行 → 随结果写审计（参数+结果入 detail）→
失败诚实返回。诊断类 GET 不审计（与「不审计读」策略一致）。

| 端点 | 方法 | 参数（钳制） | 审计动作 | 失败语义 |
|---|---|---|---|---|
| `/maintenance/db/check` | GET | — | 无（只读） | — |
| `/maintenance/db/wal-checkpoint` | POST | — | `system:wal_checkpoint` | busy 如实返回 |
| `/maintenance/uploads/purge-orphans` | POST | `older_than_hours` ∈ [1, 8760]，缺省 24 | `upload:purge_orphans` | 扫描失败整体跳过 |
| `/maintenance/audit-logs/purge` | POST | `older_than_days` ∈ [30, 36500]，缺省 365 | `system:audit_purge` | — |
| `/maintenance/db/vacuum` | POST | — | `system:vacuum`（执行后写审计） | busy → 409「数据库忙，请低峰重试」 |
| `/maintenance/search/rebuild` | POST | — | `system:search_rebuild`（全量重建 FTS 索引，见 docs/search_design.md） | — |

### 5.1 DB 完整性检查（GET，只读）

`PRAGMA integrity_check`（逐行返回结果）+ `PRAGMA foreign_key_check`（空 = 无违规）
+ db_size / wal_size / freelist 可回收页。回答「库健康吗」从猜测变为一键事实。

### 5.2 孤儿上传清扫（最重要的安全设计）

- **年龄护栏**：只候选 `created_at < now - N 小时` 的 uploads。原因：草稿表单里
  已上传未保存的文件不在任何表里——无护栏会把别人打开中的表单附件从脚下抽走。
  缺省 24h，服务端钳制 ≥1h。
- **复用既有内核**：候选集直接交给 `purgeUploads()`（自带四重保护：引用判定与删行
  同处一个 `BEGIN IMMEDIATE` 写事务，写锁被占用即整体跳过；仍被引用含停用字段历史
  引用的剔除；磁盘删除防路径穿越；删盘失败记日志不静默）。
  引用判定走 `entry_upload_refs`（迁移 0029），不再扫描 `entry_values`。
  本次为回报数量/字节数给返回值加 `(purged, bytes)`，既有三个调用点忽略返回值。
  写入侧配套：`entries` 创建/更新在写事务内复核本次**新增**引用的 upload id 仍存在
  （`uploadsStillExist`），清扫先提交时写入失败而不留悬挂引用。
- 返回：`{purged, reclaimed_bytes}`。

### 5.3 审计日志清理的自保护

`DELETE FROM audit_logs WHERE created_at < now - N 天` → 返回清理行数 →
**之后**再写入本次清理的审计行（新行晚于删除窗口，天然存活）——日志里永远可查
「谁在何时清了哪些审计」。

## 6. 前端 — 系统管理 6 页签

审计日志 / 在线会话 / 数据库备份 / **系统状态** / 运行配置 / 系统维护。
（2026-11-27 重构：原「状态」与「运行配置」两页签合并为「系统状态」——上为状态快照、
下为 app.yaml 只读配置（默认折叠）；原「数据可见性」页签更名「运行配置」（在线可调，
与只读快照区分）；原「维护」页签更名「系统维护」。）

- **系统状态页签**：上为应用 / 系统 两卡片状态快照；30s 自动刷新仅页签可见时 + 手动刷新；
  磁盘使用率 ≥90% 前端警告徽章；N/A 原样显示「—」；字节人性化单位。
  下为运行配置只读快照（`ConfigTab` 以 `collapsed` prop 默认折叠）。
- **系统维护页签**：一动作一卡片（说明 + 参数 + 执行 + 内联结果）；三个破坏性动作
  t-dialog 确认，VACUUM 文案注明「执行期间短暂锁库」；诊断卡片展示结构化结果。

## 7. 依赖声明

零新增：stdlib（runtime/database/sql/PRAGMA）+ `golang.org/x/sys`（已在 go.mod，
indirect → direct，版本不变）+ 前端 Vue/TDesign 既有包。明确拒绝引入：
gopsutil、Uptime Kuma、Prometheus、Sentry（各自已给出第一方替代）。

## 8. 实施清单

- [x] `internal/sysstats`（构建标签分平台，N/A 契约；darwin/linux/windows 三平台交叉编译验证）
- [x] `middleware.RequestMetrics` + 深度 `/api/health`（DB ping 1s，503 语义，健康端点豁免计数）
- [x] `GET /api/system/stats`（应用 + 系统两级，null = 平台不支持）
- [x] `internal/api/maintenance_handler.go`（5 动作 + purgeUploads 返回值重构为 (purged, reclaimed)）
- [x] `POST /api/maintenance/search/rebuild`（第 6 个动作，全量重建 FTS 索引，见 docs/search_design.md）
- [x] 前端 `StatsTab.vue` / `MaintenanceTab.vue` / SystemManagement 注册（系统状态页签条件渲染，离开即停轮询）
- [x] README 系统管理行 + live 验证（dev + 容器：stats 真实数值、wal checkpoint 844KB→0、
      clamp 参数钳制、300MB 请求体拒收均实测）—— commit 421470a
