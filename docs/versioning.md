# AIFormly 版本号体系

一次构建产生一个版本号，贯穿二进制、API、页面与安装包。版本号是**构建事实，不可配置**——
不存在 app.yaml 字段，运行期无法伪造，保证「页脚显示什么，跑的就是什么」。

## 1. 版本来源与解析顺序

唯一来源：`git describe --tags --always --dirty`（如 `v1.0.0-2-g1212eaa`，工作区未提交时追加 `-dirty`）。

`internal/version.Current()` 按以下顺序解析：

1. **ldflags 注入**（发布路径）：构建时
   `-ldflags "-X github.com/c1ngular/aiformly/internal/version.Version=<git describe>"`
2. **Go VCS 烙印**（兜底）：git 仓库内 `go build` 自动记录 vcs.revision/vcs.modified，
   返回 `git-<短哈希>[-dirty]`
3. **`dev`**：两者皆不可得（如 tarball 构建、`go run`——go run 不做 VCS 烙印）

## 2. 注入点矩阵

| 构建路径 | 注入方式 | 说明 |
|---|---|---|
| `task build:release`（scripts/build_release.sh） | ldflags 直接注入 | 服务端 amd64/arm64 二进制 |
| `task build:win-clients`（scripts/build_windows_clients.sh） | ldflags 直接注入 | Windows CA 安装/卸载器，运行横幅首行打印版本；**文件名刻意不带版本**——build_release.sh 以 mtime 比对安装包与 ca.crt 新鲜度，版本化文件名会永久误触发门禁 |
| `docker compose up --build` / `task docker:up -- --build` | compose `APP_VERSION` 构建参数 ← `AIFORMLY_VERSION` 环境变量（Taskfile 已自动传 `git describe`） | 容器内无 `.git`，VCS 烙印不可用，缺省 `dev` |
| `docker/Dockerfile.release` | 无需注入 | 直接 COPY Bundle 产物，版本已由 build_release.sh 烙印 |
| 裸 `go build` | 无需注入 | VCS 烙印自动生效 |

## 3. 版本展示面

| 位置 | 形式 |
|---|---|
| `aiformly -version` | 单行版本号后退出 |
| 启动日志 | `AIFormly <版本> 监听 <addr>（TLS=…）` |
| 页脚 | `Copyright © 2026 <公司名>. All Rights Reserved · <版本>`（公司名未配置则省略） |
| `GET /api/app-config` | `{"name","company","version"}`（登录可读；登录页的未授权请求拿不到版本） |
| `GET /api/system/config` | 管理员只读：`version` + `database.schema_version`（最新已应用迁移，如 `0026_custom_roles_and_archive`） |

## 4. 发布流程

```sh
git tag -a v1.0.1 -m "..."        # 版本号 = tag，describe 自动带上
task build:release                # release/<版本>/ 产物，VERSION 文件与二进制内嵌一致
task deploy:app                   # 上产（或 task docker:release 先本机全链路验证）
```

- 版本号规则：语义化 `v主.次.修订`；tag 之后的提交显示为 `v1.0.0-N-g<hash>`，一眼可判「在哪个 tag 之后、差几个提交」
- 移动已有 tag（`git tag -fa`）仅限 tag 未推送时；已推送的 tag 视为不可变

## 5. 排障速查

- 页脚/接口显示 `dev`：构建路径没有注入且无 VCS 烙印。检查：是否 `go run`（改用 `go build`）；
  Docker 构建是否经过 compose 的 `AIFORMLY_VERSION`（直接 `docker build` 需手动传
  `--build-arg APP_VERSION=$(git describe --tags --always --dirty)`）
- 版本带 `-dirty`：构建时工作区有未提交改动——提交后重建即消失
- 版本与 tag 对不上：确认 tag 在构建的那次 commit 上（`git log --decorate -1`）
