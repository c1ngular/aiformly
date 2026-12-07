// sitecfg —— 运维脚本的站点配置读取/校验助手（scripts/*.sh 的 YAML 解析后端）。
//
// 背景：deploy_ssh.sh 与 ops_*.sh 曾用 awk 手写 YAML 解析（sv_get/sv_list），
// 缩进一变（2 空格 → 4 空格 / Tab）就静默返回空值，后果是实打实的生产事故：
//   - APP_DIR 为空时 `ln -sfn "$rel_dir" "$APP_DIR/.current.new"` 写到远端根目录；
//   - service.security.* 为空时 systemd 单元写成 `NoNewPrivileges=`，加固静默关闭。
//
// YAML 本就无法用 awk 正确解析，这里改为结构化解析 + 显式校验 + 安全输出。
//
// 用法:
//
//	sitecfg env   [--dir D | --cert F --server F] [--site F] [--license F]
//	sitecfg check [--dir D | --cert F --server F] [--site F]
//	sitecfg get   --file F <点分键>
//
// env 输出 `NAME='值'`（POSIX 单引号转义），供脚本 eval：
//
//	SITECFG_ENV=$(sitecfg env --dir "$CONFIG_DIR") || exit 1
//	eval "$SITECFG_ENV"
//
// 变量名与旧 sv_get/sv_list 的消费方保持一致（APP_DIR/SVC_NAME/MGT_CIDRS …），
// 列表值以空格连接（与旧 sv_list 一致）。键缺失时输出空串（忠实于旧行为），
// 由 check 子命令与脚本侧断言负责把"空"变成显式失败；键存在但类型不符则
// 直接失败，绝不静默降级成空值。
//
// 退出码：0 成功；1 校验失败/文件不可读/YAML 解析失败；2 用法错误。
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const usage = `用法: sitecfg <子命令> [选项]

子命令:
  env     读取配置并输出 shell 赋值（NAME='值'，单引号转义），供脚本 eval
  check   校验配置；存在错误时逐条打印并 exit 1（警告只提示，不影响退出码）
  get     读取单个点分键并原样输出（键缺失输出空行，exit 0）

选项（env/check）:
  --dir <目录>      站点配置目录，推导 <目录>/cert.yaml 与 <目录>/server.yaml
  --cert <文件>     cert.yaml 路径（覆盖 --dir 推导）
  --server <文件>   server.yaml 路径（覆盖 --dir 推导）
  --site <文件>     site.yaml 路径（可选，输出 SITE_* 台账变量）
  --license <文件>  license.yaml 路径（可选，输出 LICENSE_* 变量）

选项（get）:
  --file <文件>     YAML 文件
  <点分键>          如 deploy.user / service.security.read_write_paths

示例:
  SITECFG_ENV=$(sitecfg env --dir "$CONFIG_DIR") || exit 1; eval "$SITECFG_ENV"
  sitecfg check --cert config/cert.yaml --server config/server.yaml
  sitecfg get --file config/cert.yaml paths.ca_key
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "env":
		os.Exit(runEnv(os.Args[2:]))
	case "check":
		os.Exit(runCheck(os.Args[2:]))
	case "get":
		os.Exit(runGet(os.Args[2:]))
	case "-h", "--help", "help":
		fmt.Print(usage)
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

// ---------- 输入解析与加载 ----------

// inputs 本次调用要读取的配置文件（空串 = 不读）。
type inputs struct {
	cert    string
	server  string
	site    string
	license string
}

func (in inputs) file(key string) string {
	switch key {
	case "cert":
		return in.cert
	case "server":
		return in.server
	case "site":
		return in.site
	case "license":
		return in.license
	}
	return ""
}

func (in inputs) keys() []string {
	keys := []string{}
	for _, k := range []string{"cert", "server", "site", "license"} {
		if in.file(k) != "" {
			keys = append(keys, k)
		}
	}
	return keys
}

func parseInputs(name string, args []string) (inputs, error) {
	fs := flag.NewFlagSet("sitecfg "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "站点配置目录（推导 <目录>/cert.yaml 与 <目录>/server.yaml）")
	cert := fs.String("cert", "", "cert.yaml 路径（覆盖 --dir 推导）")
	server := fs.String("server", "", "server.yaml 路径（覆盖 --dir 推导）")
	site := fs.String("site", "", "site.yaml 路径（可选）")
	license := fs.String("license", "", "license.yaml 路径（可选）")
	if err := fs.Parse(args); err != nil {
		return inputs{}, err
	}
	if fs.NArg() > 0 {
		return inputs{}, fmt.Errorf("多余的位置参数: %s", strings.Join(fs.Args(), " "))
	}
	in := inputs{cert: *cert, server: *server, site: *site, license: *license}
	if *dir != "" {
		if in.cert == "" {
			in.cert = filepath.Join(*dir, "cert.yaml")
		}
		if in.server == "" {
			in.server = filepath.Join(*dir, "server.yaml")
		}
	}
	if len(in.keys()) == 0 {
		return inputs{}, errors.New("必须给出 --dir 或至少一个显式文件（--cert/--server/--site/--license）")
	}
	return in, nil
}

// loadDoc 读取并解析 YAML；空文档返回 nil（所有键视为缺失）。
func loadDoc(path string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: 顶层必须是映射（key: value）", path)
	}
	return root, nil
}

func loadAll(in inputs) (map[string]*yaml.Node, error) {
	docs := make(map[string]*yaml.Node, 4)
	for _, key := range in.keys() {
		root, err := loadDoc(in.file(key))
		if err != nil {
			return nil, err
		}
		docs[key] = root
	}
	return docs, nil
}

// ---------- YAML 节点取值 ----------

// lookup 按点分路径查找节点；任一段缺失返回 nil。
func lookup(root *yaml.Node, path string) *yaml.Node {
	if root == nil {
		return nil
	}
	cur := root
	for _, seg := range strings.Split(path, ".") {
		if cur.Kind != yaml.MappingNode {
			return nil
		}
		var next *yaml.Node
		for i := 0; i+1 < len(cur.Content); i += 2 {
			if cur.Content[i].Value == seg {
				next = cur.Content[i+1]
				break
			}
		}
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

func isNull(n *yaml.Node) bool {
	return n != nil && n.Kind == yaml.ScalarNode && n.Tag == "!!null"
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "映射"
	case yaml.SequenceNode:
		return "列表"
	case yaml.AliasNode:
		return "别名"
	case yaml.ScalarNode:
		return "标量(" + n.Tag + ")"
	}
	return "未知节点"
}

// resolveScalar 标量取值：键缺失/空值 → ""（无错误）；键存在但不是标量 → 错误。
func resolveScalar(n *yaml.Node, path string) (string, error) {
	if n == nil || isNull(n) {
		return "", nil
	}
	if n.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("%s 必须是标量，实际为%s", path, kindName(n))
	}
	return n.Value, nil
}

// boolWords 布尔写法白名单：YAML 1.2 只把 true/false 解析为布尔，
// yes/no/on/off 会变成字符串，但 systemd/sshd 都接受，统一规范化。
var boolWords = map[string]string{
	"true": "true", "yes": "true", "on": "true",
	"false": "false", "no": "false", "off": "false",
}

func resolveBool(n *yaml.Node, path string) (string, error) {
	if n == nil || isNull(n) {
		return "", nil
	}
	if n.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("%s 必须是布尔值（true/false），实际为%s", path, kindName(n))
	}
	if n.Tag != "!!bool" && n.Tag != "!!str" {
		return "", fmt.Errorf("%s 必须是布尔值（true/false），实际为 %q", path, n.Value)
	}
	if v, ok := boolWords[strings.ToLower(strings.TrimSpace(n.Value))]; ok {
		return v, nil
	}
	return "", fmt.Errorf("%s 必须是布尔值（true/false），实际为 %q", path, n.Value)
}

// resolveList 列表取值（空格连接）：与旧 sv_list 的消费方式一致。
func resolveList(n *yaml.Node, path string) (string, error) {
	if n == nil || isNull(n) {
		return "", nil
	}
	if n.Kind != yaml.SequenceNode {
		return "", fmt.Errorf("%s 必须是列表，实际为%s", path, kindName(n))
	}
	items := make([]string, 0, len(n.Content))
	for _, item := range n.Content {
		if item.Kind != yaml.ScalarNode || isNull(item) {
			return "", fmt.Errorf("%s 的列表项必须是标量，实际为%s", path, kindName(item))
		}
		if strings.ContainsAny(item.Value, " \t") {
			return "", fmt.Errorf("%s 的列表项 %q 含空白，shell 以空格分隔消费会错位", path, item.Value)
		}
		items = append(items, item.Value)
	}
	return strings.Join(items, " "), nil
}

// ---------- env：shell 赋值输出 ----------

type kind int

const (
	kScalar kind = iota
	kBool
	kYesNo // 布尔 → sshd/systemd 的 yes/no
	kList
)

// binding 一个输出变量：名字、来源文件、点分键、类型与缺省值。
type binding struct {
	name string
	file string
	path string
	kind kind
	def  string
}

// bindings 输出变量表。变量名与旧 sv_get/sv_list 消费方保持一致，
// 新增项一律用可区分的前缀（CERT_/SEC_/SITE_/LICENSE_）。
var bindings = []binding{
	// cert.yaml —— 部署连接与证书材料路径
	{"DEPLOY_HOST", "cert", "deploy.host", kScalar, ""},
	{"DEPLOY_PORT", "cert", "deploy.port", kScalar, ""},
	{"DEPLOY_USER", "cert", "deploy.user", kScalar, ""},
	{"DEPLOY_KEY", "cert", "deploy.ssh_key", kScalar, ""},
	{"CERT_CA_CERT", "cert", "paths.ca_cert", kScalar, ""},
	{"CERT_CA_KEY", "cert", "paths.ca_key", kScalar, ""},
	{"CERT_SERVER_CERT", "cert", "paths.server_cert", kScalar, ""},
	{"CERT_SERVER_KEY", "cert", "paths.server_key", kScalar, ""},
	{"CERT_SERVER_CSR", "cert", "paths.server_csr", kScalar, ""},

	// server.yaml —— systemd 服务
	{"SVC_NAME", "server", "service.name", kScalar, ""},
	{"SVC_USER", "server", "service.user", kScalar, ""},
	{"SVC_GROUP", "server", "service.group", kScalar, ""},
	{"SVC_RESTART", "server", "service.restart", kScalar, ""},
	{"SVC_RESTART_SEC", "server", "service.restart_sec", kScalar, ""},

	// server.yaml —— 目录与权限
	{"APP_DIR", "server", "directories.application", kScalar, ""},
	{"CONF_DIR", "server", "directories.configuration", kScalar, ""},
	{"DATA_DIR", "server", "directories.data", kScalar, ""},
	{"LOGS_DIR", "server", "directories.logs", kScalar, ""},
	{"BACKUP_DIR", "server", "directories.backups", kScalar, ""},
	{"CERTS_DIR", "server", "directories.certificates", kScalar, ""},
	{"KEYS_DIR", "server", "directories.keys", kScalar, ""},
	{"PERM_APP", "server", "permissions.application", kScalar, ""},
	{"PERM_CONF", "server", "permissions.configuration", kScalar, ""},
	{"PERM_DATA", "server", "permissions.data", kScalar, ""},
	{"PERM_LOGS", "server", "permissions.logs", kScalar, ""},
	{"PERM_BACKUPS", "server", "permissions.backups", kScalar, ""},
	{"PERM_CERTS", "server", "permissions.certificates", kScalar, ""},
	{"PERM_KEY", "server", "permissions.private_key", kScalar, ""},

	// server.yaml —— 网络与防火墙
	{"MGT_CIDRS", "server", "network.management_cidrs", kList, ""},
	{"APP_CIDRS", "server", "network.application_cidrs", kList, ""},
	{"ZONE", "server", "network.firewall.zone", kScalar, ""},
	// 防火墙后端：auto = 部署时在目标机探测（firewalld > nftables > ufw）；
	// firewalld/nftables/ufw = 显式固定（目标机缺对应命令时部署 fail-fast）。
	// none 不是合法值——不托管防火墙请用 network.firewall.enabled=false。
	{"FW_BACKEND", "server", "network.firewall.backend", kScalar, "auto"},
	{"FW_ENABLED", "server", "network.firewall.enabled", kBool, "true"},
	// ufw 适配器消费：false 时不设 default deny incoming（沿用宿主既有策略）
	{"FW_DEFAULT_DENY", "server", "network.firewall.default_deny_inbound", kBool, "true"},
	{"PORT_SSH", "server", "network.ports.ssh", kScalar, ""},
	{"PORT_HTTP", "server", "network.ports.http", kScalar, ""},
	{"PORT_HTTPS", "server", "network.ports.https", kScalar, ""},

	// server.yaml —— 系统用户
	{"ADMIN_USER", "server", "users.admin.name", kScalar, ""},
	{"AIFORMLY_SHELL", "server", "users.application.shell", kScalar, ""},
	{"AIFORMLY_CREATE", "server", "users.application.create", kBool, ""},

	// server.yaml —— systemd 安全项（缺一项即等于静默关闭该加固）
	{"SEC_NO_NEW_PRIVILEGES", "server", "service.security.no_new_privileges", kBool, ""},
	{"SEC_PRIVATE_TMP", "server", "service.security.private_tmp", kBool, ""},
	{"SEC_PRIVATE_DEVICES", "server", "service.security.private_devices", kBool, ""},
	{"SEC_PROTECT_SYSTEM", "server", "service.security.protect_system", kScalar, ""},
	{"SEC_PROTECT_HOME", "server", "service.security.protect_home", kBool, ""},
	{"SEC_PROTECT_KERNEL_TUNABLES", "server", "service.security.protect_kernel_tunables", kBool, ""},
	{"SEC_PROTECT_KERNEL_MODULES", "server", "service.security.protect_kernel_modules", kBool, ""},
	{"SEC_PROTECT_CONTROL_GROUPS", "server", "service.security.protect_control_groups", kBool, ""},
	{"SEC_RESTRICT_SUID_SGID", "server", "service.security.restrict_suid_sgid", kBool, ""},
	{"SEC_LOCK_PERSONALITY", "server", "service.security.lock_personality", kBool, ""},
	{"SEC_RESTRICT_REALTIME", "server", "service.security.restrict_realtime", kBool, ""},
	{"RW_PATHS", "server", "service.security.read_write_paths", kList, ""},

	// server.yaml —— SSH 加固
	{"SSH_ROOT", "server", "ssh.permit_root_login", kYesNo, ""},
	{"SSH_PWD", "server", "ssh.authentication.password", kYesNo, ""},
	{"ALLOW_USERS", "server", "ssh.allow_users", kList, ""},

	// server.yaml —— 每日备份 timer（缺省值与旧脚本一致）
	{"BK_ENABLED", "server", "backup.enabled", kBool, "true"},
	{"BK_SCHEDULE", "server", "backup.schedule", kScalar, "*-*-* 03:30:00"},
	{"BK_RETENTION", "server", "backup.retention_days", kScalar, "30"},

	// server.yaml —— 其它行为开关
	{"SELINUX_AUTO", "server", "selinux.change_mode_automatically", kBool, ""},
	{"SELINUX_MODE", "server", "selinux.mode", kScalar, ""},
	{"CORE_DUMPS_DISABLE", "server", "hardening.disable_core_dumps", kBool, ""},
	{"SSHD_MODIFY", "server", "hardening.modify_ssh_config", kBool, ""},
	{"REQUIRE_SSH_KEY", "server", "deployment.require_ssh_key", kBool, ""},
	{"VERIFY_FLAG", "server", "deployment.verify_https_after_install", kBool, ""},
	{"ROLLBACK_FLAG", "server", "deployment.rollback_on_failure", kBool, ""},

	// site.yaml —— 站点台账（ops_status/ops_due/ops_backup_pull 消费）
	{"SITE_CLIENT", "site", "client", kScalar, ""},
	{"SITE_APP_NAME", "site", "app_name", kScalar, ""},
	{"SITE_STAGE", "site", "stage", kScalar, ""},
	{"SITE_TIER", "site", "tier", kScalar, ""},
	{"SITE_SEATS", "site", "seats", kScalar, ""},
	{"SITE_LICENSE_ID", "site", "license_id", kScalar, ""},
	{"SITE_LICENSE_EXPIRES", "site", "license_expires", kScalar, ""},
	{"SITE_DEPLOYED_VERSION", "site", "deployed.version", kScalar, ""},
	{"SITE_DEPLOYED_DATE", "site", "deployed.date", kScalar, ""},
	{"SITE_DEPLOYED_HOST", "site", "deployed.host", kScalar, ""},
	{"SITE_CERTS_CA_EXPIRES", "site", "certs.ca_expires", kScalar, ""},
	{"SITE_CERTS_HTTPS_EXPIRES", "site", "certs.https_expires", kScalar, ""},
	{"SITE_CONTACT_NAME", "site", "contact.name", kScalar, ""},
	{"SITE_CONTACT_EMAIL", "site", "contact.email", kScalar, ""},

	// license.yaml —— 签发 claims 源（ops_writeback license 消费）
	{"LICENSE_ID", "license", "id", kScalar, ""},
	{"LICENSE_LICENSEE", "license", "licensee", kScalar, ""},
	{"LICENSE_TIER", "license", "tier", kScalar, ""},
	{"LICENSE_SEATS", "license", "seats", kScalar, ""},
	{"LICENSE_EXPIRES", "license", "expires", kScalar, ""},
}

func resolveBinding(b binding, root *yaml.Node) (string, error) {
	n := lookup(root, b.path)
	switch b.kind {
	case kScalar:
		return resolveScalar(n, b.path)
	case kBool:
		return resolveBool(n, b.path)
	case kYesNo:
		v, err := resolveBool(n, b.path)
		if err != nil || v == "" {
			return v, err
		}
		if v == "true" {
			return "yes", nil
		}
		return "no", nil
	case kList:
		return resolveList(n, b.path)
	}
	return "", fmt.Errorf("内部错误: 未知类型 %d", b.kind)
}

// shellQuote POSIX 单引号转义：值内的单引号按 shell 惯例拆成三段拼接，
// 其余字符全部字面量，空格、$、反引号、分号、管道等元字符都不可能被 eval 重新解释。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// emitLine 生成一行赋值；含控制字符或非法 UTF-8 的值直接拒绝输出
// （控制字符会破坏 eval 的按行消费，也是注入的载体）。
func emitLine(name, val string) (string, error) {
	if !utf8.ValidString(val) {
		return "", fmt.Errorf("%s 含非法 UTF-8 字节，拒绝输出", name)
	}
	for _, r := range val {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%s 含控制字符 U+%04X，拒绝输出（防 eval 注入/换行错位）", name, r)
		}
	}
	return name + "=" + shellQuote(val), nil
}

func runEnv(args []string) int {
	in, err := parseInputs("env", args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n\n%s", err, usage)
		return 2
	}
	docs, err := loadAll(in)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		return 1
	}
	out := bufio.NewWriter(os.Stdout)
	for _, b := range bindings {
		root, ok := docs[b.file]
		if !ok {
			continue
		}
		val, err := resolveBinding(b, root)
		if err != nil {
			fmt.Fprintf(os.Stderr, "错误: %s: %v\n", in.file(b.file), err)
			return 1
		}
		if val == "" && b.def != "" {
			val = b.def
		}
		line, err := emitLine(b.name, val)
		if err != nil {
			fmt.Fprintf(os.Stderr, "错误: %s: %v\n", in.file(b.file), err)
			return 1
		}
		fmt.Fprintln(out, line)
	}
	if err := out.Flush(); err != nil {
		fmt.Fprintf(os.Stderr, "错误: 写出失败: %v\n", err)
		return 1
	}
	return 0
}

// ---------- get：单键读取 ----------

func runGet(args []string) int {
	fs := flag.NewFlagSet("sitecfg get", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	file := fs.String("file", "", "YAML 文件")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n\n%s", err, usage)
		return 2
	}
	if *file == "" || fs.NArg() != 1 {
		fmt.Fprintf(os.Stderr, "错误: get 需要 --file <文件> 与恰好一个点分键\n\n%s", usage)
		return 2
	}
	path := fs.Arg(0)
	root, err := loadDoc(*file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		return 1
	}
	n := lookup(root, path)
	if n == nil || isNull(n) {
		// 键缺失：与旧 awk 行为一致，输出空行且 exit 0（调用方自行判空）。
		fmt.Println()
		return 0
	}
	if n.Kind == yaml.SequenceNode {
		val, err := resolveList(n, path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "错误: %s: %v\n", *file, err)
			return 1
		}
		fmt.Println(val)
		return 0
	}
	val, err := resolveScalar(n, path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %s: %v\n", *file, err)
		return 1
	}
	fmt.Println(val)
	return 0
}

// ---------- check：校验 ----------

type problems struct {
	errs  []string
	warns []string
}

func (p *problems) errf(format string, a ...any) {
	p.errs = append(p.errs, fmt.Sprintf(format, a...))
}

func (p *problems) warnf(format string, a ...any) {
	p.warns = append(p.warns, fmt.Sprintf(format, a...))
}

var (
	nameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	zoneRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	hostRE = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
	portRE = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	modeRE = regexp.MustCompile(`^[0-7]{3,4}$`)
	secsRE = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	dateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

var restartPolicies = map[string]bool{
	"no": true, "always": true, "on-failure": true,
	"on-abnormal": true, "on-abort": true, "on-watchdog": true,
}

var protectSystemValues = map[string]bool{
	"no": true, "yes": true, "true": true, "false": true,
	"full": true, "strict": true,
}

// secBoolKeys systemd 布尔安全项：缺失或写成非布尔值都会让加固静默失效。
var secBoolKeys = []string{
	"service.security.no_new_privileges",
	"service.security.private_tmp",
	"service.security.private_devices",
	"service.security.protect_home",
	"service.security.protect_kernel_tunables",
	"service.security.protect_kernel_modules",
	"service.security.protect_control_groups",
	"service.security.restrict_suid_sgid",
	"service.security.lock_personality",
	"service.security.restrict_realtime",
}

// dirKeys 必须存在且为绝对路径的目录（空值会让远端命令写到根目录或直接失败）。
var dirKeys = []string{
	"directories.application",
	"directories.configuration",
	"directories.data",
	"directories.logs",
	"directories.backups",
	"directories.certificates",
	"directories.keys",
}

var permKeys = []string{
	"permissions.application",
	"permissions.configuration",
	"permissions.data",
	"permissions.logs",
	"permissions.backups",
	"permissions.certificates",
	"permissions.private_key",
}

var portKeys = []string{
	"network.ports.ssh",
	"network.ports.http",
	"network.ports.https",
}

// checker 单个文件的校验上下文。
type checker struct {
	file string
	root *yaml.Node
	p    *problems
}

func (c *checker) node(path string) *yaml.Node { return lookup(c.root, path) }

// requireScalar 必填标量；缺失/空/类型不符都记为错误。
func (c *checker) requireScalar(path string) string {
	n := c.node(path)
	if n == nil {
		c.p.errf("%s: 缺少必填键 %s", c.file, path)
		return ""
	}
	if n.Kind != yaml.ScalarNode {
		c.p.errf("%s: %s 必须是标量，实际为%s", c.file, path, kindName(n))
		return ""
	}
	if isNull(n) || strings.TrimSpace(n.Value) == "" {
		c.p.errf("%s: %s 不能为空", c.file, path)
		return ""
	}
	return n.Value
}

// optionalScalar 可选标量；存在但类型不符记为错误。
func (c *checker) optionalScalar(path string) (string, bool) {
	n := c.node(path)
	if n == nil || isNull(n) {
		return "", false
	}
	if n.Kind != yaml.ScalarNode {
		c.p.errf("%s: %s 必须是标量，实际为%s", c.file, path, kindName(n))
		return "", false
	}
	if strings.TrimSpace(n.Value) == "" {
		return "", false
	}
	return n.Value, true
}

func (c *checker) requireBool(path string) string {
	v, ok := c.optionalBool(path)
	if !ok {
		c.p.errf("%s: %s 必须显式配置为布尔值（true/false）", c.file, path)
	}
	return v
}

func (c *checker) optionalBool(path string) (string, bool) {
	n := c.node(path)
	if n == nil || isNull(n) {
		return "", false
	}
	v, err := resolveBool(n, path)
	if err != nil {
		c.p.errf("%s: %v", c.file, err)
		return "", false
	}
	return v, true
}

func (c *checker) requireList(path string) []string {
	n := c.node(path)
	if n == nil {
		c.p.errf("%s: 缺少必填键 %s", c.file, path)
		return nil
	}
	if n.Kind != yaml.SequenceNode {
		c.p.errf("%s: %s 必须是列表，实际为%s", c.file, path, kindName(n))
		return nil
	}
	items, err := resolveList(n, path)
	if err != nil {
		c.p.errf("%s: %v", c.file, err)
		return nil
	}
	if items == "" {
		c.p.errf("%s: %s 不能为空列表", c.file, path)
		return nil
	}
	return strings.Split(items, " ")
}

func (c *checker) optionalList(path string) ([]string, bool) {
	n := c.node(path)
	if n == nil || isNull(n) {
		return nil, false
	}
	if n.Kind != yaml.SequenceNode {
		c.p.errf("%s: %s 必须是列表，实际为%s", c.file, path, kindName(n))
		return nil, false
	}
	joined, err := resolveList(n, path)
	if err != nil {
		c.p.errf("%s: %v", c.file, err)
		return nil, false
	}
	if joined == "" {
		return nil, false
	}
	return strings.Split(joined, " "), true
}

// checkAbsDir 目录必须是非根的绝对路径，且不含 .. 与空白。
func (c *checker) checkAbsDir(path, val string) {
	switch {
	case !strings.HasPrefix(val, "/"):
		c.p.errf("%s: %s 必须是绝对路径，当前为 %q", c.file, path, val)
	case val == "/":
		c.p.errf("%s: %s 不能是根目录 /", c.file, path)
	case strings.Contains(val, ".."):
		c.p.errf("%s: %s 不能包含 ..（当前 %q）", c.file, path, val)
	case strings.ContainsAny(val, " \t"):
		c.p.errf("%s: %s 不能包含空白（当前 %q）", c.file, path, val)
	}
}

func (c *checker) checkPort(path, val string) {
	if !portRE.MatchString(val) {
		c.p.errf("%s: %s 必须是 1-65535 的十进制整数（无前导零），当前为 %q", c.file, path, val)
		return
	}
	n, err := strconv.Atoi(val)
	if err != nil || n < 1 || n > 65535 {
		c.p.errf("%s: %s 超出端口范围 1-65535，当前为 %q", c.file, path, val)
	}
}

func (c *checker) checkName(path, val, what string) {
	if !nameRE.MatchString(val) {
		c.p.errf("%s: %s（%s）只能由字母/数字/下划线/点/短横线组成且以字母或下划线开头，当前为 %q",
			c.file, path, what, val)
	}
}

func checkCert(file string, root *yaml.Node, p *problems) {
	c := &checker{file: file, root: root, p: p}
	host := c.requireScalar("deploy.host")
	if host != "" && !hostRE.MatchString(host) {
		c.p.errf("%s: deploy.host 只能是主机名或 IP（不含 @ / 空白），当前为 %q", file, host)
	}
	user := c.requireScalar("deploy.user")
	if user != "" {
		c.checkName("deploy.user", user, "SSH 账号")
	}
	port := c.requireScalar("deploy.port")
	if port != "" {
		c.checkPort("deploy.port", port)
	}
	if key := c.requireScalar("deploy.ssh_key"); key != "" && strings.ContainsAny(key, " \t") {
		c.p.errf("%s: deploy.ssh_key 不能包含空白，当前为 %q", file, key)
	}
	for _, path := range []string{
		"paths.ca_cert", "paths.ca_key",
		"paths.server_cert", "paths.server_key", "paths.server_csr",
	} {
		if v, ok := c.optionalScalar(path); ok && strings.ContainsAny(v, " \t") {
			c.p.errf("%s: %s 不能包含空白，当前为 %q", file, path, v)
		}
	}
}

func checkServer(file string, root *yaml.Node, p *problems) {
	c := &checker{file: file, root: root, p: p}

	// 服务标识
	for _, item := range []struct{ path, what string }{
		{"service.name", "systemd 单元名"},
		{"service.user", "运行账号"},
		{"service.group", "运行组"},
	} {
		if v := c.requireScalar(item.path); v != "" {
			c.checkName(item.path, v, item.what)
		}
	}
	if v := c.requireScalar("service.restart"); v != "" && !restartPolicies[v] {
		c.p.errf("%s: service.restart 只能是 no|always|on-failure|on-abnormal|on-abort|on-watchdog，当前为 %q", file, v)
	}
	if v := c.requireScalar("service.restart_sec"); v != "" && !secsRE.MatchString(v) {
		c.p.errf("%s: service.restart_sec 必须是非负秒数，当前为 %q", file, v)
	}

	// 目录与权限
	for _, path := range dirKeys {
		if v := c.requireScalar(path); v != "" {
			c.checkAbsDir(path, v)
		}
	}
	for _, path := range permKeys {
		n := c.node(path)
		if n == nil {
			c.p.errf("%s: 缺少必填键 %s", file, path)
			continue
		}
		if n.Kind != yaml.ScalarNode || isNull(n) {
			c.p.errf("%s: %s 必须是非空标量", file, path)
			continue
		}
		if n.Tag != "!!str" {
			c.p.errf("%s: %s 必须加引号写成字符串（如 \"0755\"），否则 YAML 会按八进制数字解析，当前为 %q",
				file, path, n.Value)
			continue
		}
		if !modeRE.MatchString(n.Value) {
			c.p.errf("%s: %s 必须是 3-4 位八进制权限（如 0755），当前为 %q", file, path, n.Value)
		}
	}

	// 网络与防火墙
	for _, path := range portKeys {
		if v := c.requireScalar(path); v != "" {
			c.checkPort(path, v)
		}
	}
	if v := c.requireScalar("network.firewall.zone"); v != "" && !zoneRE.MatchString(v) {
		c.p.errf("%s: network.firewall.zone 只能由字母/数字/点/下划线/短横线组成，当前为 %q", file, v)
	}
	// 防火墙后端取值校验（探测发生在部署时目标机上，这里只卡取值面）
	if v, ok := c.optionalScalar("network.firewall.backend"); ok {
		switch v {
		case "auto", "firewalld", "nftables", "ufw":
		default:
			c.p.errf("%s: network.firewall.backend 只能是 auto|firewalld|nftables|ufw，当前为 %q", file, v)
		}
	}
	c.optionalBool("network.firewall.enabled")
	c.optionalBool("network.firewall.default_deny_inbound")
	for _, path := range []string{"network.management_cidrs", "network.application_cidrs"} {
		for _, cidr := range c.requireList(path) {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil {
				c.p.errf("%s: %s 的 %q 不是合法 CIDR（示例 192.168.1.0/24）", file, path, cidr)
				continue
			}
			if !prefix.Addr().Is4() {
				c.p.errf("%s: %s 的 %q 不是 IPv4 网段（防火墙规则按 family=ipv4 下发）", file, path, cidr)
			}
		}
	}

	// 系统用户
	if v := c.requireScalar("users.admin.name"); v != "" {
		c.checkName("users.admin.name", v, "部署账号")
	}
	if v, ok := c.optionalScalar("users.application.shell"); ok && !strings.HasPrefix(v, "/") {
		c.p.errf("%s: users.application.shell 必须是绝对路径，当前为 %q", file, v)
	}
	c.optionalBool("users.application.create")

	// systemd 安全项：缺失/类型不符 = 静默关闭加固，必须报错
	for _, path := range secBoolKeys {
		if v := c.requireBool(path); v == "false" {
			c.p.warnf("%s: %s=false，该 systemd 加固项已显式关闭", file, path)
		}
	}
	if v := c.requireScalar("service.security.protect_system"); v != "" && !protectSystemValues[v] {
		c.p.errf("%s: service.security.protect_system 只能是 no|yes|true|false|full|strict，当前为 %q", file, v)
	}
	if paths, ok := c.optionalList("service.security.read_write_paths"); ok {
		for _, rw := range paths {
			c.checkAbsDir("service.security.read_write_paths", rw)
		}
	} else {
		c.p.warnf("%s: service.security.read_write_paths 为空，ProtectSystem=strict 下服务可能无法写入数据/备份目录", file)
	}

	// SSH 加固
	if v, ok := c.optionalBool("ssh.permit_root_login"); ok && v == "true" {
		c.p.warnf("%s: ssh.permit_root_login=true，允许 root 直登", file)
	}
	if v, ok := c.optionalBool("ssh.authentication.password"); ok && v == "true" {
		c.p.warnf("%s: ssh.authentication.password=true，允许密码登录", file)
	}
	sshdModify, _ := c.optionalBool("hardening.modify_ssh_config")
	allowUsers, hasAllow := c.optionalList("ssh.allow_users")
	if sshdModify == "true" && !hasAllow {
		c.p.errf("%s: hardening.modify_ssh_config=true 时 ssh.allow_users 不能为空（空 AllowUsers 会锁死所有 SSH 登录）", file)
	}
	for _, u := range allowUsers {
		c.checkName("ssh.allow_users", u, "SSH 账号")
	}
	c.optionalBool("hardening.disable_core_dumps")

	// 每日备份 timer
	if enabled, ok := c.optionalBool("backup.enabled"); ok {
		if enabled == "true" {
			if v := c.requireScalar("backup.schedule"); v != "" && strings.ContainsAny(v, "\n\r") {
				c.p.errf("%s: backup.schedule 不能包含换行", file)
			}
			if v := c.requireScalar("backup.retention_days"); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 || n > 3650 {
					c.p.errf("%s: backup.retention_days 必须是 0-3650 的整数天数，当前为 %q", file, v)
				}
			}
		} else {
			c.p.warnf("%s: backup.enabled=false，每日备份 timer 不会安装", file)
		}
	}

	// 其它行为开关（存在则必须是布尔）
	c.optionalBool("selinux.change_mode_automatically")
	c.optionalBool("deployment.require_ssh_key")
	c.optionalBool("deployment.verify_https_after_install")
	c.optionalBool("deployment.rollback_on_failure")
	if v, ok := c.optionalScalar("selinux.mode"); ok && v != "enforcing" {
		c.p.warnf("%s: selinux.mode=%s（非 enforcing）", file, v)
	}
}

func checkSite(file string, root *yaml.Node, p *problems) {
	c := &checker{file: file, root: root, p: p}
	// 类型不符由 optionalScalar 记为错误；键缺失是允许的（台账字段逐步补全）。
	for _, path := range []string{
		"client", "app_name", "stage", "tier", "seats", "license_id",
		"deployed.version", "deployed.date", "deployed.host",
		"certs.ca_expires", "certs.https_expires",
		"contact.name", "contact.email",
	} {
		c.optionalScalar(path)
	}
	for _, path := range []string{
		"license_expires", "certs.ca_expires", "certs.https_expires", "deployed.date",
	} {
		if v, ok := c.optionalScalar(path); ok && !dateRE.MatchString(v) {
			c.p.errf("%s: %s 必须是 YYYY-MM-DD，当前为 %q", file, path, v)
		}
	}
}

func runCheck(args []string) int {
	in, err := parseInputs("check", args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n\n%s", err, usage)
		return 2
	}
	docs, err := loadAll(in)
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		return 1
	}
	p := &problems{}
	if root, ok := docs["cert"]; ok {
		checkCert(in.cert, root, p)
	}
	if root, ok := docs["server"]; ok {
		checkServer(in.server, root, p)
	}
	if root, ok := docs["site"]; ok {
		checkSite(in.site, root, p)
	}
	for _, w := range p.warns {
		fmt.Fprintf(os.Stderr, "警告: %s\n", w)
	}
	if len(p.errs) > 0 {
		for _, e := range p.errs {
			fmt.Fprintf(os.Stderr, "错误: %s\n", e)
		}
		fmt.Fprintf(os.Stderr, "sitecfg check 未通过（%d 项错误，%d 项警告）\n", len(p.errs), len(p.warns))
		return 1
	}
	fmt.Printf("sitecfg check 通过（%d 项警告）\n", len(p.warns))
	return 0
}
