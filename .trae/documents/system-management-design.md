# 系统管理页面实现计划

## Context

舆情值班登记管理系统（dutymgr）的管理员菜单里「系统管理」目前是占位页（`SystemManagement.vue` 仅显示"页面建设中"），无任何后端支撑。经用户确认，本期实现 4 个模块：**审计日志查询、在线会话管理、数据库备份（手动触发+列表，不做恢复）、运行配置展示（只读）**。全部管理员专用（adminOnly），遵循全站表单/表格规范（required-mark、popconfirm 确认、列单一职责）。

## 后端

### 1. `internal/db/backup.go` 扩展
- 新增 `TryRunBackup(handle, cfg)`：包级 `atomic.Bool` 防并发，进行中返回 `ErrBackupInProgress`；内部复用现有 `RunBackup` 逻辑；`app.go` 的定时备份循环也改走它
- 新增 `ListBackups(cfg)`：`os.ReadDir(cfg.Directory)`，复用 `backupPrefix`/`isBackupFile` 过滤，返回 `[{name, size_bytes, mtime, encrypted}]`
- 现有可复用符号：`backupPrefix`(L22)、`isBackupFile`(L89)、`RunBackup`(L28)

### 2. 新增 `internal/api/auditlog_handler.go`
- `GET /api/audit-logs?page&page_size&start&end&username&action&object_type`，返回 `{items,total,page,page_size}`
- SQL 动态 WHERE + `likeEscape`（复用 respond 辅助与 entries 分页模式）；时间参数为 UTC 串

### 3. 新增 `internal/api/system_handler.go`（一个 `System` struct）
- `GET /api/sessions`：`sessions JOIN users`，只列未过期（`expires_at`/`absolute_expires_at` > now，时间格式与 session.go 一致的 RFC3339 UTC）；字段：id/username/display_name/ip/user_agent/created_at/last_seen_at/expires_at
- `DELETE /api/sessions/{id}`：会话哈希串直接 `r.PathValue("id")`，复用 `auth.DeleteSessionByID`(session.go L127)；写审计 `session:kill`；禁止删除当前用户自己的活跃会话（400 明确提示，防止误踢自己）
- `POST /api/backups`：`cfg.Backup.Enabled=false` → 400；`ErrBackupInProgress` → 409；成功写审计 `backup:create`；目录权限等错误原样透出 500
- `GET /api/backups`：调 `ListBackups`
- `GET /api/system/config`：专用响应 struct 脱敏——会话滑动/绝对时长（转可读字符串）、审计开关与记录项、备份开关/目录/保留期/是否加密、日志级别、密码哈希算法名；密钥/证书只返回"是否配置"布尔，不回显任何值

### 4. `internal/app/routes.go` 注册（全部 `adminOnly`）
```
GET    /api/audit-logs
GET    /api/sessions
DELETE /api/sessions/{id}
POST   /api/backups
GET    /api/backups
GET    /api/system/config
```

## 前端

### 5. `frontend/src/views/SystemManagement.vue` 改写为 t-tabs 容器
4 个子组件放 `frontend/src/views/system/`：
- **AuditLogsTab.vue**：t-date-range-picker + 操作人/动作/对象类型筛选；列：时间/操作人/动作/对象类型/对象ID/详情/IP/UA（ellipsis+tooltip）
- **SessionsTab.vue**：列：用户/IP/UA/创建时间/最后活跃/过期时间/操作；强制下线用 popconfirm（含"该用户将被退出登录"说明）
- **BackupsTab.vue**：「立即备份」按钮（loading，409 时提示"已有备份在执行"）；列：文件名/大小（人类可读格式化）/时间/是否加密 tag
- **ConfigTab.vue**：t-descriptions 分组只读展示（会话/审计/备份/日志/安全）

所有表格/表单遵循统一规范：列单一职责、操作确认用 popconfirm、loading 状态。

## 实施顺序

1. db/backup.go：TryRunBackup + ListBackups + 单测
2. auditlog_handler.go + system_handler.go
3. routes.go 注册
4. 前端 tabs 容器 + 4 个子组件
5. 门禁（gofmt/vet/test + npm build）→ 重建二进制 → 重启冒烟服务

## 验证

- **门禁**：`gofmt -l . && go vet ./... && go test ./...`；`npm run build`
- **curl 冒烟**（端口 8443）：
  - admin 查审计日志（筛选 username/action/时间范围生效、分页正确）
  - 会话列表含当前登录会话；zhang 登录后 admin 强制下线其会话 → zhang 再请求返回 401
  - zhang 访问以上所有端点 → 403
  - `POST /api/backups` 在备份目录不可写时返回明确错误；把冒烟 app.yaml 备份目录改到 /tmp 后成功，列表出现新文件
  - `GET /api/system/config` 无任何密钥明文
- **浏览器**：四 tab 渲染正常、审计筛选、被踢用户刷新即登出、备份后列表出现新记录
