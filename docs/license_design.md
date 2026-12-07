# AIFormly 授权（Licensing）设计

> 状态：设计定稿（2026-11-29），已实施（见文末路线图）。

## 1. 目标与原则

面向多站点/多客户的自托管部署，提供商业化授权控制：控制谁可以用、用到什么时候、用到什么规模，并在授权失效时**优雅降级而非锁死数据**。

- **离线优先**：Ed25519 签名的 license 文件，本地校验，无 phone-home、无激活服务器。符合多站点内网部署形态（多数站点可能无外网）。
- **最小配置面**：`app.yaml` 仅新增 `license.file` 一项；策略常量（宽限期、提醒窗口、复查间隔、豁免路径）全部在代码里，不进配置。
- **权益只出自签名**：一切权益字段（被授权方、档位、席位数、有效期）都在签名覆盖范围内；本地配置不可能给自己加权益。
- **优雅降级**：授权过期进入只读模式，登录、查看、导出/备份永不被阻断——绝不把客户锁在自己的数据之外。
- **威慑而非 DRM**：Go 二进制可被逆向，授权的目标是诚实合规 + 续期摩擦，不追求对抗恶意破解；不做混淆等高成本对抗。
- **基线/身份分离**：授权相关安全行为仓库统一；站点身份（被授权方名称等）随 license 签发，与 `app.name` 等站点配置互不绑定。

## 2. 授权格式与密码学

```go
// 签名覆盖的 claims（canonical JSON：键排序、无空白）
type Claims struct {
    ID       string    `json:"id"`        // LIC-2026-004，全局唯一 = 站点标识（见下）
    Licensee string    `json:"licensee"`  // 被授权方（客户组织名，非 app.name）
    Tier     string    `json:"tier"`      // 档位；档位→功能映射在代码里，不在配置里
    Seats    int       `json:"seats"`     // 活跃用户数上限；0 = 不限
    Expires  time.Time `json:"expires"`   // 到期时间
}
```

**标识模型**：`ID` 全局唯一且**每站点一个、续期保持不变**（续期只改 expires，签发时
`licensegen` 扫描同级站点 license.yaml 拒绝重复 ID）——license ID 即站点标识，
支持工单经设置页卡片对账；`Licensee` 是组织名，同一客户多站点 = 多个 license
同 licensee 不同 ID，刻意不唯一。

license 文件（`license.json`）= claims + Ed25519 签名：

```json
{
  "claims":    { "id": "LIC-2026-004", "licensee": "...", "...": "..." },
  "signature": "base64(ed25519(canonical(claims)))"
}
```

- **私钥**：`ops/vendor-key/`（gitignored，加密备份），永不进仓库、永不进分发包。
- **公钥**：编译进二进制（与 frontend/dist 同等内嵌地位）。
- 签发工具 `cmd/licensegen`：读站点 claims YAML → canonical JSON → 签名 → 写 `license.json`。该工具随主仓库构建，但仅在你自己的机器上使用。
- 有效期 ≤ 12 个月：离线授权无远程撤销，短有效期即"不续费不续期"的天然杠杆，且保证每年一次客户接触点。

## 3. 运行时设计（internal/license）

```
internal/license/
├── license.go      // 解析 + 验签 + claims
├── manager.go      // Manager：状态机 + 并发安全持有 + Reload
└── license_test.go // 测试签名密钥覆盖过期/篡改/缺失/热更新路径
```

- **Manager**：`NewManager(pub, path, nowFn)` 构造后启动时 `Reload()` 一次，之后 RWMutex 持有已验证状态（`Snapshot()` 一次性取回状态与 claims，供自查与上传回显避免代际错配）；后台每日复查（对齐 `cleanupLoop`/`backupLoop` 模式）——续期文件落盘后**无需重启**即生效；`POST /api/license` 成功后立即触发一次 Reload，前端即刻解除只读。
- **策略常量**（刻意极小，全部代码定义，`internal/license/manager.go:14-21`）：

```go
const (
    WarnBeforeDays  = 30                     // 到期前 N 天开始提醒
    GracePeriod     = 14 * 24 * time.Hour    // 过期后宽限期
    RecheckInterval = 24 * time.Hour         // 文件复查间隔
)
```

- **状态机**：

| 状态 | 条件 | 行为 |
|---|---|---|
| disabled | `license.file` 未配置 | 不启用（自有部署/dev 默认） |
| valid | 签名有效且未到期 | 全功能 |
| grace | 已过期但在宽限期内 | 全功能 + 管理员琥珀横幅 |
| expired | 超过宽限期，或配置了路径但文件丢失 | 只读（见 §4） |
| 启动失败 | 签名非法 / 文件损坏 | 启动直接报错退出（防篡改语义） |

宽限期计算以签发时 claims 内 `expires` + 代码常量为准；若未来需要按客户差异化宽限（如企业版 30 天），把 `grace_days` 升级为签名 claim，而不是配置项。

## 4. 强制执行

**API 层是唯一可信执行点**，UI 只做展示。中间件位于 auth 之后、路由处理之前，挂在 `internal/app/routes.go`：

- 拦截 `POST/PUT/PATCH/DELETE`（除豁免清单）→ `403`，响应体 `{"error":"license_expired_readonly"}`，前端据此渲染解释文案。
- 豁免清单（防死锁的关键，刻意极小且显式；判定入口 `license.WriteExempt(path)`，
  由「精确路径表」+「prefix + 单路径段 + suffix 模式表」两部分组成，
  `internal/license/manager.go:34-72`）：

| 豁免端点 | 理由 |
|---|---|
| `POST /api/auth/logout` | 会话卫生操作（精确路径豁免） |
| `POST /api/license` | **续期通道**。若拦截，过期客户只能靠 SSH 恢复——经典死锁（精确路径豁免） |
| `POST /api/registry-types/{id}/entries/export` | **Excel 导出**：它是 POST 但语义为只读，且只读态提示文案明确承诺「可查看与导出数据」——授权过期正是客户最需要导出数据的时候（模式豁免，中间段必须是单个路径段，避免 `batch-delete` 之类借后缀蒙混）。导出 handler 自身仍做完整的 view/export 作用域校验，豁免的只是 license 只读守卫 |
| `POST /api/auth/login` | 不在豁免表里——它注册在公开路由（不走 authed 链），天然不受只读拦截 |
| 自助改密（可选项） | 账号卫生操作；保持豁免清单最小，倾向不放行 |

- **防绕过**：配置了 `license.file` 但运行中文件被删 → 按 expired 处理（不回退 disabled）；disabled 只能由"配置为空"产生。
- 不做功能级细粒度拦截（如"宽限期可编辑、过期仅可看"）：方法级只读 + 短豁免清单简单、可审计、不会出细微错误；细粒度把测试面放大数倍而无实际收益。

## 5. 通知与交互

**授权管理是独立侧栏菜单项 `/license`**（管理员及以上可见；2026-11-29 由系统管理页签独立；2026-11-30 起仅当授权校验启用时进入菜单——`license.file` 未配置（disabled）时隐藏，直接访问 URL 仍可达并显示未启用说明）——到期/只读横幅的解除入口需要稳定可寻址的位置，宽限/只读期间它是全站最紧要的页面。

**上传续期权限 = 管理员及以上**（2026-11-29 定稿）：上传是唯一应用内授权操作，坏文件 400 拒收且旧授权不受影响，无伪造签名能力即无风险；系统管理员缺席时运营管理员可续期，组织有弹性。停用授权/换签发钥等敏感操作不存在于应用内（配置/构建级），不受此放宽影响。

| 受众 | 渠道 | 时机 | 文案示意 |
|---|---|---|---|
| 运营管理员+系统管理员 | 顶部横幅（琥珀色，持续） | 到期前 30 天起 + grace 全程 | 「系统授权将于 2027-06-30 到期（剩余 45 天），请尽快在"授权管理"中续期」 |
| 运营管理员+系统管理员 | 授权管理页授权卡片 | 常驻 | licensee / 档位 / 到期日 / 剩余天数 / 状态 / 上传按钮 |
| 全体用户 | 红色横幅 + 灰按钮 | 仅 expired 后 | 「系统授权已过期，当前为只读模式：可查看与导出数据，暂不能填报。请联系贵单位系统管理员续期授权」 |
| 运维 | 启动日志 + 每日复查日志 | grace 起 | `WARN 授权将于 X 到期` / `授权已过期，进入只读模式` |
| 供应商自己 | ops 台账（§7） | 签发时定 | 续期台账，git log 即发放历史 |

- **联系链路**：普通填报用户 → 本站点系统管理员 → 供应商（商务渠道）。普通用户永远不直接联系供应商；grace 阶段不打扰无能为力的普通用户。
- 灰掉的按钮必须带原因文案（前端读 `GET /api/license` 的 state 渲染），避免无解释的死按钮产生工单。灰按钮覆盖范围：填报页（新增/编辑/删除/批量删除/保存）与类型管理（新增类型）——覆盖用户主流程，其余写页面点击后收到服务端 403 的中文 message toast 形成第二层提示。
- 不引入邮件/SMTP 提醒——站内无通知渠道就不发明一个；真正的续期提醒发生在供应商台账上。
- 远期可选：claims 增加 `support_email`，横幅显示"续期遇到问题请联系 xxx@yourcompany.com"；随签名逐客户不同。v1 不做。

## 6. 配置

```yaml
# app.yaml 新增段（唯一配置面）
license:
  # 授权文件路径；留空 = 不启用授权校验（自有部署/dev 不受影响）
  # 建议与既有密钥同卷：/etc/aiformly/keys/license（0600）
  file: ""
```

三层职责，不可互相渗透：

| 层 | 内容 | 存放 | 谁能改 |
|---|---|---|---|
| 权益（授权什么） | licensee/tier/seats/expires | 签名 claims | 仅供应商，重新签发 |
| 策略（怎么执行） | grace/warn/复查间隔/豁免 | 代码常量 | 仅供应商，构建时 |
| 管道（文件在哪） | `license.file` | app.yaml | 站点管理员 |

`cmd/dev` 清空 `License.File`（与 `PasswordFile` 同模式），dev 清库引导永不受授权影响；Docker 测试环境默认不配置即为 disabled。

## 7. 签发与站点管理（ops/）

客户与站点记录存放在**本仓库顶层 `ops/` 目录**（本仓库保持私有是前提；不嵌 `internal/`/`cmd/`）：

```
ops/                            # 入库（商业记录；仓库私有）
├── sites/<client>/
│   ├── site.yaml               # 站点台账（联系人、app_name、host、版本、证书到期）
│   ├── license.yaml            # licensegen 的 claims 源
│   ├── cert.yaml / server.yaml / app.yaml   # 站点部署上下文副本（缺省回落仓库 config/）
│   ├── keys/                   # gitignored：bootstrap.password、ca.*、license.json
│   └── artifacts/              # gitignored：本站 Windows CA 客户端等分发产物归档
└── vendor-key/                 # gitignored：Ed25519 签发私钥（加密备份）
# 脚手架（scripts/ops_init.sh）生成 license/site/cert/server/app.yaml + keys/ + artifacts/，
# 不生成 notes.md——支持/事件历史需要时手工新建。
```

`site.yaml` 示例：

```yaml
client: Acme Corp
app_name: "Acme 报表系统"        # 与该站点 app.yaml 的 app.name 对应
tier: pro
seats: 50
license_id: LIC-2026-004
license_expires: 2027-06-30
deployed:
  version: v1.4.2               # deploy 脚本部署成功后回写
  date: 2026-11-20
  host: 192.168.1.100
certs:
  ca_expires: 2046-05-10
  https_expires: 2036-05-10
contact:
  name: 王工
  email: wang@acme.example
```

运维要点：

- `task license:due`：扫描 `ops/sites/*/site.yaml`，按日期排序输出即将到期项（license / HTTPS 证书 / CA）。供应商每周自查，替代一切提醒系统。任务定义在 `Taskfile.yml`（与 `cert:*` 同款薄封装），逻辑在 `scripts/ops_due.sh`（退出码 0 OK / 1 WARNING / 2 CRITICAL / 3 UNKNOWN，见 docs/ops_manual.md §2）。
- `task license:init SITE=acme`：生成站点脚手架（`license.yaml`/`site.yaml`/`cert.yaml`/`server.yaml`/`app.yaml` 待填模板 + `keys/` + `artifacts/`），拒绝覆盖已有目录；目录粒度是**站点（部署）**而非客户——同一客户多站点 = 多目录，客户组织名是 `site.yaml` 的 `client` 字段与 claims 的 `licensee`，不作为目录唯一键。
- `task license:issue SITE=acme`（`cmd/licensegen` 薄封装）：读 `ops/sites/acme/license.yaml` 签发 → 写入 `ops/sites/acme/keys/license.json` → 交付客户（设置页上传，或部署时放入 keys 卷）。
- 版本台账自动化：deploy 脚本成功后回写 `deployed.version/date/host`（`scripts/deploy_ssh.sh` 调 `ops_writeback.sh set`），否则台账必然腐化。
- `keys/` 不入库但**必须加密备份**（age 等）：丢 `license.json` 可重签，丢站点 CA 私钥 = 重新签 CA + 逐台 Windows 重装信任。
- **vendor 签发私钥加密备份**（单一最高价值资产：丢失 = 全部站点换 pubkey → 重建并重部署所有二进制 → 重签全部授权）：`task license:key:backup` 生成 `ops/vendor-key/license.ed25519.key.age`（age 口令加密、gitignored、已存在拒绝覆盖），并自动回验——解密后 `licensegen verify-key --key -` 与编译期内嵌公钥比对，明文不落盘。恢复演练：`age -d ops/vendor-key/license.ed25519.key.age | go run ./cmd/licensegen verify-key --key -` 输出"匹配"即恢复成功。口令与 `.age` 文件分开 escrow（口令在密码管理器，文件可在另一介质）。
- **vendor 私钥丢失/泄露预案**：丢失 → 从备份恢复，`verify-key` 通过即无事，站点零动作；泄露 → 生成新密钥对并替换 `internal/license/pubkey.pem` → 全量重建 + 重新部署所有站点二进制 → 用新私钥重签全部站点授权（license ID 不变，见 `checkUniqueLicenseID`）→ 通知各客户上传新 `license.json`；升级完成前旧 pubkey 站点的旧授权仍有效（泄露私钥可伪造授权，故以最快速度全局轮换为上）。
- **红线**：`ops/` 含全部客户商业数据——release 打包脚本必须确认不扫入 `ops/`；仓库若未来开放/共享，先迁移 `ops/` 并清理历史（git filter-repo）。

`.gitignore` 新增：

```gitignore
# 授权与站点运维：本地持有，不入库（同 certs/、bootstrap.password 策略）
ops/*/keys/
ops/vendor-key/
```

## 8. 端到端流程

- **首次交付**：签发 → 部署 Bundle + 站点配置 + keys（含 license.json）→ 启动即 valid；客户后台可见授权卡片。
- **续期**：改 `license.yaml` 的 expires → 重新签发 → 客户管理员设置页上传（无需重启，POST 成功即 Reload）或供应商部署时直接放 keys 卷。
- **过期**：到期前 30 天管理员琥珀横幅 → 过期进入 grace（仍可写）→ 14 天后 read-only（全员红横幅、写接口 403）→ 上传新 license 立即恢复。
- **不续费**：license 自然过期滑向 read-only，无远程断供行为；≤12 个月有效期保证杠杆。

## 9. 测试策略

- 单测使用独立测试签名密钥（testdata 或测试内生成，绝不使用真实 vendor key）。
- 边界用例：未到期/已到期/宽限期内/宽限期外、签名篡改、文件丢失、文件损坏、续期热更新（写新文件后 Reload 生效）、`seats` 上限、过期前 30/31 天横幅切换、豁免端点放行、禁用态（未配置）全通过。
- 中间件测试无需前端 dist（区别于既有 routes 测试的 t.Skip 行为）；CI 门禁照常：前端 `npm test` + `npm run build` → `gofmt -l` → `go vet ./...` → `go test -race -count=1 ./...`（`.github/workflows/ci.yml`）。
- 手工验证路径：dev 模式下用 `cmd/licensegen` + 测试 key 签发过期/有效 license，走一遍横幅与只读链路。

## 10. 已知边界与风险

- **反篡改现实**：Go 二进制可被 patch（绕过状态机、内嵌公钥可换）。接受"诚实合规 + 续期摩擦"定位，不做混淆对抗；检查点分散（中间件 + UI + 后台复查）而非单布尔门。
- **disabled 即最大后门**：客户删掉 `license.file` 配置即回到不启用。属有意设计（自有部署需要），不为最后 5% 引入配置复杂度；愿意改配置文件的客户也会 patch 二进制。
- **无远程撤销**：离线授权固有；依赖短有效期而非撤销列表。引入撤销 = 引入 phone-home，明确不做。
- **ops/ 在同一仓库**：依赖仓库持续私有（用户已确认）。这是便利性与访问控制粒度的已知取舍。
- **豁免清单是安全面**：新增写端点时若恰需豁免（如未来加自助改密），必须显式进清单并写明理由，禁止通配豁免。

## 11. 实施路线图（已完成，2026-11-29）

1. ✅ **internal/license 包**：claims/验签/Manager 状态机 + `license.file` 配置项 + 单测（无任何接线，行为零变化）。
2. ✅ **服务端接线**：启动加载 + 每日复查 loop + 只读中间件（豁免清单）+ `GET/POST /api/license`；`cmd/dev` 清空配置。
3. ✅ **前端**：设置页授权卡片 + grace/readonly 横幅 + 灰按钮原因文案。
4. ✅ **供应商侧**：`cmd/licensegen` + `Taskfile.yml` license 任务组（issue/info/verify/due）+ `ops/` 脚手架 + `.gitignore` 条目 + 本文档状态更新为已完成。

vendor keypair 已生成：私钥 `ops/vendor-key/license.ed25519.key`（gitignored，0600，**需加密备份**），
公钥 `internal/license/pubkey.pem`（入库，编译内嵌）。

验证记录（2026-11-29）：全量门禁（gofmt/vet/build/go test -race）通过；独立代码评审修复
2 项 SHOULD-FIX（原子落盘、前端只读条件）后提交 3184373；dev 模式端到端浏览器验证
（license.file 启用的临时配置 + licensegen 签发的 valid/grace/expired 三态）全通过：
启动门禁、授权卡片、琥珀/红横幅、灰按钮带 tooltip、expired 下 API 403 与豁免端点、
续期上传立即恢复 valid——详见 git 提交历史。
