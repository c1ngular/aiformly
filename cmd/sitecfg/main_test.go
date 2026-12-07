package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goodServer 是与 config/server.yaml 同构的最小可用配置（2 空格缩进）。
const goodServer = `network:
  ports:
    ssh: 22
    http: 80
    https: 443
  management_cidrs:
    - "192.168.1.0/24"
  application_cidrs:
    - "192.168.1.0/24"
  firewall:
    zone: "public"
users:
  admin:
    name: "aiformly-admin"
  application:
    shell: "/sbin/nologin"
    create: true
directories:
  application: "/opt/aiformly"
  configuration: "/etc/aiformly"
  data: "/var/lib/aiformly"
  logs: "/var/log/aiformly"
  backups: "/var/backups/aiformly"
  certificates: "/opt/aiformly/certs"
  keys: "/etc/aiformly/keys"
permissions:
  application: "0755"
  configuration: "0750"
  data: "0700"
  logs: "0750"
  backups: "0700"
  certificates: "0750"
  private_key: "0600"
service:
  name: "aiformly"
  user: "aiformly"
  group: "aiformly"
  restart: "on-failure"
  restart_sec: 5
  security:
    no_new_privileges: true
    private_tmp: true
    private_devices: true
    protect_system: "strict"
    protect_home: true
    protect_kernel_tunables: true
    protect_kernel_modules: true
    protect_control_groups: true
    restrict_suid_sgid: true
    lock_personality: true
    restrict_realtime: true
    read_write_paths:
      - "/var/lib/aiformly"
ssh:
  permit_root_login: false
  authentication:
    password: false
  allow_users:
    - "aiformly-admin"
hardening:
  modify_ssh_config: true
backup:
  enabled: true
  schedule: "*-*-* 03:30:00"
  retention_days: 30
`

const goodCert = `deploy:
  host: "192.168.1.100"
  port: 22
  user: "aiformly-admin"
  ssh_key: "~/.ssh/aiformly_server"
paths:
  ca_cert: "certs/ca/ca.crt"
  ca_key: "certs/ca/ca.key"
  server_cert: "certs/https/server.crt"
  server_key: "certs/https/server.key"
  server_csr: "certs/https/server.csr"
`

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkProblems(t *testing.T, server, cert string) *problems {
	t.Helper()
	dir := t.TempDir()
	p := &problems{}
	if server != "" {
		root, err := loadDoc(writeFile(t, dir, "server.yaml", server))
		if err != nil {
			t.Fatalf("加载 server.yaml: %v", err)
		}
		checkServer("server.yaml", root, p)
	}
	if cert != "" {
		root, err := loadDoc(writeFile(t, dir, "cert.yaml", cert))
		if err != nil {
			t.Fatalf("加载 cert.yaml: %v", err)
		}
		checkCert("cert.yaml", root, p)
	}
	return p
}

func TestShellQuoteIsInjectionSafe(t *testing.T) {
	cases := map[string]string{
		"plain":              `'plain'`,
		"with space":         `'with space'`,
		`it's`:               `'it'\''s'`,
		`$(rm -rf /)`:        `'$(rm -rf /)'`,
		"a;b|c&d`e`":         "'a;b|c&d`e`'",
		`"quoted"`:           `'"quoted"'`,
		`back\slash`:         `'back\slash'`,
		"":                   `''`,
		"~/.ssh/aiformly_ky": `'~/.ssh/aiformly_ky'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestEmitLineRejectsControlChars(t *testing.T) {
	if _, err := emitLine("X", "a\nb"); err == nil {
		t.Fatal("含换行的值应被拒绝")
	}
	if _, err := emitLine("X", "a\tb"); err == nil {
		t.Fatal("含制表符的值应被拒绝")
	}
	if _, err := emitLine("X", "ok"); err != nil {
		t.Fatalf("正常值不应报错: %v", err)
	}
}

// TestCheckGoodConfig 合法配置不得产生任何错误。
func TestCheckGoodConfig(t *testing.T) {
	p := checkProblems(t, goodServer, goodCert)
	if len(p.errs) > 0 {
		t.Fatalf("合法配置不应报错: %v", p.errs)
	}
}

// TestCheckFourSpaceIndent 旧 awk 解析器在缩进变化时静默返回空值；
// 结构化解析必须照常取值。
func TestCheckFourSpaceIndent(t *testing.T) {
	body := strings.ReplaceAll(goodServer, "\n  ", "\n    ")
	body = strings.ReplaceAll(body, "\n    - ", "\n      - ")
	p := checkProblems(t, body, goodCert)
	if len(p.errs) > 0 {
		t.Fatalf("4 空格缩进应照常通过校验: %v", p.errs)
	}
}

// TestCheckTabIndentFailsLoudly Tab 缩进在 YAML 中非法，必须显式失败而不是静默空值。
func TestCheckTabIndentFailsLoudly(t *testing.T) {
	dir := t.TempDir()
	body := strings.Replace(goodServer, "\n  ports:", "\n\tports:", 1)
	if _, err := loadDoc(writeFile(t, dir, "server.yaml", body)); err == nil {
		t.Fatal("Tab 缩进应解析失败（显式报错），不得静默通过")
	}
}

func TestCheckDetectsDefects(t *testing.T) {
	cases := []struct {
		name   string
		server string
		cert   string
		want   string
	}{
		{
			name:   "缺少目录键",
			server: strings.Replace(goodServer, `  logs: "/var/log/aiformly"`, "", 1),
			want:   "directories.logs",
		},
		{
			name:   "相对路径",
			server: strings.Replace(goodServer, `application: "/opt/aiformly"`, `application: "opt/aiformly"`, 1),
			want:   "必须是绝对路径",
		},
		{
			name:   "空服务名",
			server: strings.Replace(goodServer, `  name: "aiformly"`, `  name: ""`, 1),
			want:   "service.name",
		},
		{
			name:   "端口越界",
			server: strings.Replace(goodServer, "https: 443", "https: 70000", 1),
			want:   "端口范围",
		},
		{
			name:   "安全项缺失",
			server: strings.Replace(goodServer, "    no_new_privileges: true\n", "", 1),
			want:   "service.security.no_new_privileges",
		},
		{
			name:   "安全项类型错误",
			server: strings.Replace(goodServer, "    no_new_privileges: true", `    no_new_privileges: "ture"`, 1),
			want:   "布尔值",
		},
		{
			name:   "权限未加引号",
			server: strings.Replace(goodServer, `application: "0755"`, "application: 0755", 1),
			want:   "八进制",
		},
		{
			name:   "非法 CIDR",
			server: strings.Replace(goodServer, `- "192.168.1.0/24"`, `- "192.168.1.0/33"`, 1),
			want:   "CIDR",
		},
		{
			name:   "IPv6 CIDR",
			server: strings.Replace(goodServer, `- "192.168.1.0/24"`, `- "fd00::/8"`, 1),
			want:   "IPv4",
		},
		{
			name:   "AllowUsers 为空会锁死 SSH",
			server: strings.Replace(goodServer, "  allow_users:\n    - \"aiformly-admin\"\n", "  allow_users: []\n", 1),
			want:   "allow_users",
		},
		{
			name: "缺少部署连接",
			cert: strings.Replace(goodCert, `  host: "192.168.1.100"`, "", 1),
			want: "deploy.host",
		},
		{
			name: "部署账号含元字符",
			cert: strings.Replace(goodCert, `user: "aiformly-admin"`, `user: "aiformly;rm -rf /"`, 1),
			want: "deploy.user",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := checkProblems(t, tc.server, tc.cert)
			joined := strings.Join(p.errs, "\n")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("应报出 %q，实际错误: %v", tc.want, p.errs)
			}
		})
	}
}

// TestResolveBindings 校验 env 的取值与规范化行为。
func TestResolveBindings(t *testing.T) {
	dir := t.TempDir()
	serverRoot, err := loadDoc(writeFile(t, dir, "server.yaml", goodServer))
	if err != nil {
		t.Fatal(err)
	}
	certRoot, err := loadDoc(writeFile(t, dir, "cert.yaml", goodCert))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range bindings {
		root := serverRoot
		if b.file == "cert" {
			root = certRoot
		} else if b.file != "server" {
			continue
		}
		v, err := resolveBinding(b, root)
		if err != nil {
			t.Fatalf("%s: %v", b.name, err)
		}
		if v == "" && b.def != "" {
			v = b.def
		}
		got[b.name] = v
	}
	for name, want := range map[string]string{
		"SVC_NAME":              "aiformly",
		"APP_DIR":               "/opt/aiformly",
		"MGT_CIDRS":             "192.168.1.0/24",
		"PORT_HTTPS":            "443",
		"PERM_APP":              "0755",
		"SSH_ROOT":              "no",
		"SSH_PWD":               "no",
		"ALLOW_USERS":           "aiformly-admin",
		"RW_PATHS":              "/var/lib/aiformly",
		"SEC_NO_NEW_PRIVILEGES": "true",
		"SEC_PROTECT_SYSTEM":    "strict",
		"BK_RETENTION":          "30",
		"DEPLOY_HOST":           "192.168.1.100",
		"CERT_SERVER_KEY":       "certs/https/server.key",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
}

// TestResolveBoolWords yes/no/on/off 不是 YAML 1.2 布尔，但 systemd/sshd 接受，
// 必须规范化为 true/false 而不是当成类型错误。
func TestResolveBoolWords(t *testing.T) {
	dir := t.TempDir()
	root, err := loadDoc(writeFile(t, dir, "s.yaml", "a: yes\nb: Off\nc: TRUE\nd: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"a": "true", "b": "false", "c": "true"} {
		v, err := resolveBool(lookup(root, path), path)
		if err != nil || v != want {
			t.Errorf("%s = %q (%v), want %q", path, v, err, want)
		}
	}
	if _, err := resolveBool(lookup(root, "d"), "d"); err == nil {
		t.Error("数字 1 不应被当作布尔值")
	}
}

// TestResolveListRejectsWhitespace 列表以空格连接供 shell 消费，
// 含空白的项必须显式失败而不是悄悄错位。
func TestResolveListRejectsWhitespace(t *testing.T) {
	dir := t.TempDir()
	root, err := loadDoc(writeFile(t, dir, "s.yaml", "l:\n  - \"a b\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveList(lookup(root, "l"), "l"); err == nil {
		t.Fatal("含空白的列表项应报错")
	}
}

// TestLookupMissingKey 键缺失返回 nil（env 输出空串，由 check/断言兜底）。
func TestLookupMissingKey(t *testing.T) {
	dir := t.TempDir()
	root, err := loadDoc(writeFile(t, dir, "s.yaml", "a:\n  b: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if n := lookup(root, "a.c"); n != nil {
		t.Fatalf("缺失键应返回 nil, got %v", n)
	}
	if n := lookup(root, "a.b.c"); n != nil {
		t.Fatalf("穿过标量应返回 nil, got %v", n)
	}
}
