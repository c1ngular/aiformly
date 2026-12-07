package main

// cmd/sitecfg 缺口补齐测试：覆盖 inputs.file/keys、parseInputs、loadAll、
// kindName、warnf、checkSite、runEnv、runGet、runCheck。
//
// run* 子命令返回退出码而非 os.Exit，可在进程内直调；stdout/stderr 通过
// 管道捕获，避免用例输出污染测试日志。夹具复用 main_test.go 的
// goodServer/goodCert/writeFile，site/license 台账结构见 bindings 的
// SITE_*/LICENSE_* 前缀（与 ops/sites/<站点>/ 台账同构）。

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// goodSite 与 ops/sites/<站点>/site.yaml 同构的最小台账（键集对应 bindings 的 SITE_*）。
const goodSite = `client: "客户甲"
app_name: "AIFormly"
stage: "prod"
tier: "enterprise"
seats: 25
license_id: "LIC-2026-004"
license_expires: "2027-06-30"
deployed:
  version: "v1.2.3"
  date: "2026-12-01"
  host: "192.168.1.100"
certs:
  ca_expires: "2027-06-30"
  https_expires: "2027-06-30"
contact:
  name: "张三"
  email: "ops@example.com"
`

// goodLicense 与 ops/sites/<站点>/license.yaml 同构（签发 claims 源）。
const goodLicense = `id: "LIC-2026-004"
licensee: "客户甲"
tier: "enterprise"
seats: 25
expires: "2027-06-30T00:00:00Z"
`

// captureBoth 同时捕获 fn 执行期间的标准输出与标准错误
// （fn 内不得触发 os.Exit）。
func captureBoth(t *testing.T, fn func()) (string, string) {
	t.Helper()
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = ow, ew
	outCh := make(chan string, 1)
	errCh := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(or)
		_ = or.Close()
		outCh <- string(data)
	}()
	go func() {
		data, _ := io.ReadAll(er)
		_ = er.Close()
		errCh <- string(data)
	}()
	fn()
	_ = ow.Close()
	_ = ew.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	return <-outCh, <-errCh
}

// captureStdout 捕获 fn 执行期间的标准输出。
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	out, _ := captureBoth(t, fn)
	return out
}

// captureStderr 捕获 fn 执行期间的标准错误。
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	_, errOut := captureBoth(t, fn)
	return errOut
}

// writeFullSiteDir 写入 cert/server/site/license 四件套，返回目录路径。
func writeFullSiteDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "cert.yaml", goodCert)
	writeFile(t, dir, "server.yaml", goodServer)
	writeFile(t, dir, "site.yaml", goodSite)
	writeFile(t, dir, "license.yaml", goodLicense)
	return dir
}

// parseEnvOutput 把 runEnv 的 NAME='值' 输出解析成 map（值保留引号原样比对）。
func parseEnvOutput(t *testing.T, out string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		name, val, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("env 输出行不含 '=': %q", line)
		}
		if !strings.HasPrefix(val, "'") || !strings.HasSuffix(val, "'") {
			t.Fatalf("env 值必须单引号包裹（POSIX 转义约定）: %q", line)
		}
		if _, dup := m[name]; dup {
			t.Errorf("env 输出重复变量 %s", name)
		}
		m[name] = val
	}
	return m
}

// TestInputsFileAndKeys inputs.file 按键名取路径；keys 按固定顺序返回非空文件键。
func TestInputsFileAndKeys(t *testing.T) {
	in := inputs{cert: "c.yaml", server: "s.yaml", license: "l.yaml"}
	if got := strings.Join(in.keys(), ","); got != "cert,server,license" {
		t.Errorf("keys() = %q, want cert,server,license（保持声明的固定顺序）", got)
	}
	if got := in.file("cert"); got != "c.yaml" {
		t.Errorf("file(cert) = %q, want c.yaml", got)
	}
	if got := in.file("site"); got != "" {
		t.Errorf("file(site) = %q, want 空串", got)
	}
	if got := in.file("bogus"); got != "" {
		t.Errorf("未知键 file(bogus) = %q, want 空串", got)
	}
	if got := (inputs{}).keys(); len(got) != 0 {
		t.Errorf("空 inputs 的 keys() = %v, want 空", got)
	}
}

// TestParseInputs --dir 推导 cert/server 路径，显式文件覆盖推导，缺参/多余参数报错。
func TestParseInputs(t *testing.T) {
	// 仅 --dir：推导 <dir>/cert.yaml 与 <dir>/server.yaml。
	in, err := parseInputs("env", []string{"--dir", "/srv/config"})
	if err != nil {
		t.Fatalf("parseInputs(--dir): %v", err)
	}
	if in.cert != "/srv/config/cert.yaml" || in.server != "/srv/config/server.yaml" {
		t.Errorf("--dir 推导结果 = %q/%q", in.cert, in.server)
	}
	if in.site != "" || in.license != "" {
		t.Errorf("--dir 不应设置 site/license: %q/%q", in.site, in.license)
	}

	// 显式 --cert 覆盖 --dir 推导。
	in, err = parseInputs("env", []string{"--dir", "/d", "--cert", "/override/c.yaml"})
	if err != nil {
		t.Fatalf("parseInputs(--dir --cert): %v", err)
	}
	if in.cert != "/override/c.yaml" {
		t.Errorf("显式 --cert 应覆盖推导 = %q", in.cert)
	}
	if in.server != "/d/server.yaml" {
		t.Errorf("未覆盖的 --server 仍应推导 = %q", in.server)
	}

	// 全部显式指定。
	in, err = parseInputs("check", []string{"--cert", "c", "--server", "s", "--site", "si", "--license", "l"})
	if err != nil {
		t.Fatalf("parseInputs(全显式): %v", err)
	}
	if got := strings.Join(in.keys(), ","); got != "cert,server,site,license" {
		t.Errorf("keys() = %q, want cert,server,site,license", got)
	}

	// 空参数：必须给出 --dir 或至少一个文件。
	if _, err := parseInputs("env", nil); err == nil || !strings.Contains(err.Error(), "必须给出") {
		t.Errorf("空参数应报错，got %v", err)
	}

	// 多余位置参数：显式拒绝，不得静默吞掉。
	if _, err := parseInputs("env", []string{"--cert", "c", "extra"}); err == nil || !strings.Contains(err.Error(), "多余的位置参数") {
		t.Errorf("多余位置参数应报错，got %v", err)
	}

	// 未知 flag：ContinueOnError 返回错误（不 os.Exit）。
	if _, err := parseInputs("env", []string{"--nope"}); err == nil {
		t.Error("未知 flag 应报错")
	}
}

// TestLoadAll 按输入组装各文档；缺失/空文档/顶层非映射各有明确结果。
func TestLoadAll(t *testing.T) {
	dir := t.TempDir()
	in := inputs{
		cert:   writeFile(t, dir, "cert.yaml", goodCert),
		server: writeFile(t, dir, "server.yaml", goodServer),
	}
	docs, err := loadAll(in)
	if err != nil {
		t.Fatalf("loadAll: %v", err)
	}
	if len(docs) != 2 || docs["cert"] == nil || docs["server"] == nil {
		t.Fatalf("应加载 cert/server 两个文档, got %v", docs)
	}

	// 文件缺失 → 明确报错。
	if _, err := loadAll(inputs{cert: filepath.Join(dir, "absent.yaml")}); err == nil || !strings.Contains(err.Error(), "读取") {
		t.Errorf("缺失文件应报读取错误, got %v", err)
	}

	// 空文档 → nil 根节点且不报错（所有键视为缺失）。
	empty := writeFile(t, dir, "empty.yaml", "")
	docs, err = loadAll(inputs{cert: empty})
	if err != nil {
		t.Fatalf("空文档不应报错, got %v", err)
	}
	if docs["cert"] != nil {
		t.Errorf("空文档根节点应为 nil, got %v", docs["cert"])
	}

	// 顶层非映射 → 显式报错。
	seq := writeFile(t, dir, "seq.yaml", "- a\n- b\n")
	if _, err := loadAll(inputs{cert: seq}); err == nil || !strings.Contains(err.Error(), "顶层必须是映射") {
		t.Errorf("顶层列表应报错, got %v", err)
	}
}

// TestKindName 节点类型→中文描述（错误文案用），含别名节点的真实解析路径。
func TestKindName(t *testing.T) {
	cases := []struct {
		name string
		node *yaml.Node
		want string
	}{
		{"映射", &yaml.Node{Kind: yaml.MappingNode}, "映射"},
		{"列表", &yaml.Node{Kind: yaml.SequenceNode}, "列表"},
		{"别名", &yaml.Node{Kind: yaml.AliasNode}, "别名"},
		{"标量", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int"}, "标量(!!int)"},
		{"未知", &yaml.Node{Kind: yaml.DocumentNode}, "未知节点"},
	}
	for _, tc := range cases {
		if got := kindName(tc.node); got != tc.want {
			t.Errorf("%s: kindName = %q, want %q", tc.name, got, tc.want)
		}
	}

	// 真实 YAML 锚点/别名解析出 AliasNode。
	dir := t.TempDir()
	root, err := loadDoc(writeFile(t, dir, "alias.yaml", "a: &anc 1\nb: *anc\n"))
	if err != nil {
		t.Fatal(err)
	}
	if n := lookup(root, "b"); n == nil || n.Kind != yaml.AliasNode || kindName(n) != "别名" {
		t.Errorf("别名节点应识别为\"别名\", got %v", n)
	}
}

// TestWarnfAppends warnf 逐条追加到 warns，不影响 errs。
func TestWarnfAppends(t *testing.T) {
	p := &problems{}
	p.warnf("第 %d 项警告", 1)
	p.warnf("第二条")
	if len(p.warns) != 2 || p.warns[0] != "第 1 项警告" || p.warns[1] != "第二条" {
		t.Errorf("warns = %v", p.warns)
	}
	if len(p.errs) != 0 {
		t.Errorf("warnf 不应写入 errs, got %v", p.errs)
	}
}

// TestCheckSiteValid 完整且格式正确的台账不得报错；空/缺失键允许（逐步补全）。
func TestCheckSiteValid(t *testing.T) {
	dir := t.TempDir()
	root, err := loadDoc(writeFile(t, dir, "site.yaml", goodSite))
	if err != nil {
		t.Fatal(err)
	}
	p := &problems{}
	checkSite("site.yaml", root, p)
	if len(p.errs) > 0 {
		t.Fatalf("合法台账不应报错: %v", p.errs)
	}
	if len(p.warns) > 0 {
		t.Errorf("checkSite 不产生警告: %v", p.warns)
	}

	// 仅含一个键的最小台账也应通过（缺失键是允许的）。
	root, err = loadDoc(writeFile(t, dir, "mini.yaml", "client: \"某客户\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	p = &problems{}
	checkSite("mini.yaml", root, p)
	if len(p.errs) > 0 {
		t.Errorf("最小台账不应报错: %v", p.errs)
	}

	// 空文档（nil 根节点）不报错。
	p = &problems{}
	checkSite("none.yaml", nil, p)
	if len(p.errs) > 0 {
		t.Errorf("nil 根节点不应报错: %v", p.errs)
	}
}

// TestCheckSiteDetectsDefects 台账日期格式与字段类型的显式报错。
func TestCheckSiteDetectsDefects(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "license_expires 非日期",
			body: "client: \"x\"\nlicense_expires: \"2027/06/30\"\n",
			want: "YYYY-MM-DD",
		},
		{
			name: "deployed.date 缺前导零",
			body: "client: \"x\"\ndeployed:\n  date: \"2026-6-1\"\n",
			want: "YYYY-MM-DD",
		},
		{
			name: "certs.https_expires 非日期",
			body: "client: \"x\"\ncerts:\n  https_expires: \"n/a\"\n",
			want: "YYYY-MM-DD",
		},
		{
			name: "client 类型不符",
			body: "client:\n  name: \"x\"\n",
			want: "必须是标量",
		},
		{
			name: "deployed.host 类型不符",
			body: "deployed:\n  host:\n    - \"h1\"\n",
			want: "必须是标量",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := loadDoc(writeFile(t, dir, "site.yaml", tc.body))
			if err != nil {
				t.Fatalf("加载台账: %v", err)
			}
			p := &problems{}
			checkSite("site.yaml", root, p)
			joined := strings.Join(p.errs, "\n")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("应报出 %q，实际错误: %v", tc.want, p.errs)
			}
		})
	}
}

// TestRunEnvSuccess 四件套齐全时输出全部变量，键值与引号约定保持一致。
func TestRunEnvSuccess(t *testing.T) {
	dir := writeFullSiteDir(t)
	args := []string{
		"--dir", dir,
		"--site", filepath.Join(dir, "site.yaml"),
		"--license", filepath.Join(dir, "license.yaml"),
	}
	var code int
	out := captureStdout(t, func() { code = runEnv(args) })
	if code != 0 {
		t.Fatalf("runEnv 退出码 = %d, want 0", code)
	}
	got := parseEnvOutput(t, out)
	want := map[string]string{
		"APP_DIR":               "'/opt/aiformly'",
		"DEPLOY_HOST":           "'192.168.1.100'",
		"DEPLOY_PORT":           "'22'",
		"PORT_HTTPS":            "'443'",
		"MGT_CIDRS":             "'192.168.1.0/24'",
		"SVC_NAME":              "'aiformly'",
		"PERM_KEY":              "'0600'",
		"SSH_ROOT":              "'no'",
		"SEC_NO_NEW_PRIVILEGES": "'true'",
		"BK_ENABLED":            "'true'",
		"SITE_CLIENT":           "'客户甲'",
		"SITE_STAGE":            "'prod'",
		"SITE_LICENSE_EXPIRES":  "'2027-06-30'",
		"SITE_DEPLOYED_VERSION": "'v1.2.3'",
		"LICENSE_ID":            "'LIC-2026-004'",
		"LICENSE_EXPIRES":       "'2027-06-30T00:00:00Z'",
		"LICENSE_SEATS":         "'25'",
	}
	for name, val := range want {
		if got[name] != val {
			t.Errorf("%s = %s, want %s", name, got[name], val)
		}
	}
}

// TestRunEnvDefaults 备份段整体缺失时启用缺省值（与旧脚本行为一致）。
func TestRunEnvDefaults(t *testing.T) {
	dir := t.TempDir()
	server := strings.Replace(goodServer, "backup:\n  enabled: true\n  schedule: \"*-*-* 03:30:00\"\n  retention_days: 30\n", "", 1)
	writeFile(t, dir, "cert.yaml", goodCert)
	writeFile(t, dir, "server.yaml", server)
	var code int
	out := captureStdout(t, func() { code = runEnv([]string{"--dir", dir}) })
	if code != 0 {
		t.Fatalf("runEnv 退出码 = %d, want 0", code)
	}
	got := parseEnvOutput(t, out)
	for name, val := range map[string]string{
		"BK_ENABLED":   "'true'",
		"BK_SCHEDULE":  "'*-*-* 03:30:00'",
		"BK_RETENTION": "'30'",
	} {
		if got[name] != val {
			t.Errorf("%s = %s, want 缺省值 %s", name, got[name], val)
		}
	}
}

// TestRunEnvDocScope 未传入的文档不输出其变量（--site 只出 SITE_*）。
func TestRunEnvDocScope(t *testing.T) {
	dir := t.TempDir()
	site := writeFile(t, dir, "site.yaml", goodSite)
	var code int
	out := captureStdout(t, func() { code = runEnv([]string{"--site", site}) })
	if code != 0 {
		t.Fatalf("runEnv 退出码 = %d, want 0", code)
	}
	got := parseEnvOutput(t, out)
	if _, ok := got["SITE_CLIENT"]; !ok {
		t.Error("传入 --site 时应输出 SITE_CLIENT")
	}
	for _, name := range []string{"APP_DIR", "DEPLOY_HOST", "SVC_NAME", "LICENSE_ID"} {
		if v, ok := got[name]; ok {
			t.Errorf("未传入 %s 文档不应输出 %s, got %s", name, name, v)
		}
	}
}

// TestRunEnvQuoteEscaping 值含单引号时按 POSIX 惯例转义，eval 后不失真。
func TestRunEnvQuoteEscaping(t *testing.T) {
	dir := t.TempDir()
	site := writeFile(t, dir, "site.yaml", "client: \"O'Reilly Ltd\"\n")
	var code int
	out := captureStdout(t, func() { code = runEnv([]string{"--site", site}) })
	if code != 0 {
		t.Fatalf("runEnv 退出码 = %d, want 0", code)
	}
	want := `SITE_CLIENT='O'\''Reilly Ltd'`
	if !strings.Contains(out, want) {
		t.Errorf("输出缺少 %q: %q", want, out)
	}
}

// TestRunEnvErrors 用法错误→2；文件不可读/类型不符/控制字符→1 且写 stderr。
func TestRunEnvErrors(t *testing.T) {
	t.Run("未知flag返回2", func(t *testing.T) {
		var code int
		_ = captureStderr(t, func() { code = runEnv([]string{"--bogus"}) })
		if code != 2 {
			t.Errorf("退出码 = %d, want 2", code)
		}
	})

	t.Run("文件不可读返回1", func(t *testing.T) {
		var code int
		errOut := captureStderr(t, func() { code = runEnv([]string{"--dir", "/no/such/dir"}) })
		if code != 1 {
			t.Errorf("退出码 = %d, want 1", code)
		}
		if !strings.Contains(errOut, "读取") {
			t.Errorf("stderr 应含读取错误: %q", errOut)
		}
	})

	t.Run("值类型不符返回1", func(t *testing.T) {
		dir := t.TempDir()
		server := strings.Replace(goodServer, `application: "/opt/aiformly"`, "application:\n    nested: \"x\"", 1)
		writeFile(t, dir, "cert.yaml", goodCert)
		writeFile(t, dir, "server.yaml", server)
		var code int
		errOut := captureStderr(t, func() { code = runEnv([]string{"--dir", dir}) })
		if code != 1 {
			t.Errorf("退出码 = %d, want 1", code)
		}
		if !strings.Contains(errOut, "必须是标量") {
			t.Errorf("stderr 应含类型错误: %q", errOut)
		}
	})

	t.Run("控制字符拒绝输出返回1", func(t *testing.T) {
		dir := t.TempDir()
		// YAML 双引号标量的 \u0001 转义解析出真实控制字符，emitLine 必须拒绝。
		site := writeFile(t, dir, "site.yaml", "client: \"a\\u0001b\"\n")
		var code int
		errOut := captureStderr(t, func() { code = runEnv([]string{"--site", site}) })
		if code != 1 {
			t.Errorf("退出码 = %d, want 1", code)
		}
		if !strings.Contains(errOut, "控制字符") {
			t.Errorf("stderr 应含控制字符报错: %q", errOut)
		}
	})
}

// TestRunGet 单键读取：标量/列表/缺失键（空行 exit 0）与各类失败路径。
func TestRunGet(t *testing.T) {
	dir := t.TempDir()
	f := writeFile(t, dir, "conf.yaml", "deploy:\n  user: \"ops-admin\"\n  ports:\n    - \"22\"\n    - \"80\"\nnullable: null\n")
	fMapping := writeFile(t, dir, "m.yaml", "a:\n  b: 1\n")
	fWsList := writeFile(t, dir, "w.yaml", "l:\n  - \"a b\"\n")

	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"标量", []string{"--file", f, "deploy.user"}, 0, "ops-admin\n"},
		{"列表空格连接", []string{"--file", f, "deploy.ports"}, 0, "22 80\n"},
		{"键缺失输出空行", []string{"--file", f, "deploy.absent"}, 0, "\n"},
		{"空值输出空行", []string{"--file", f, "nullable"}, 0, "\n"},
		{"缺少参数", nil, 2, "恰好一个点分键"},
		{"缺少点分键", []string{"--file", f}, 2, "恰好一个点分键"},
		{"多余点分键", []string{"--file", f, "a", "b"}, 2, "恰好一个点分键"},
		{"文件不存在", []string{"--file", filepath.Join(dir, "absent.yaml"), "x"}, 1, "读取"},
		{"映射值类型错误", []string{"--file", fMapping, "a"}, 1, "必须是标量"},
		{"列表项含空白", []string{"--file", fWsList, "l"}, 1, "含空白"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var code int
			if tc.code == 0 {
				out := captureStdout(t, func() { code = runGet(tc.args) })
				if out != tc.want {
					t.Errorf("stdout = %q, want %q", out, tc.want)
				}
			} else {
				errOut := captureStderr(t, func() { code = runGet(tc.args) })
				if !strings.Contains(errOut, tc.want) {
					t.Errorf("stderr 缺少 %q: %q", tc.want, errOut)
				}
			}
			if code != tc.code {
				t.Errorf("退出码 = %d, want %d", code, tc.code)
			}
		})
	}
}

// TestRunCheck 校验子命令：合法通过、警告不影响退出码、错误退出 1、解析失败退出 1。
// 防火墙后端绑定：缺省 auto 透出 env；合法值原样透出；非法值 check 报错。
// （探测发生在部署时目标机上，sitecfg 只负责取值面与透传。）
func TestFirewallBackend(t *testing.T) {
	setBackend := func(t *testing.T, dir, line string) {
		t.Helper()
		server := strings.Replace(goodServer, "    zone: \"public\"", line, 1)
		writeFile(t, dir, "server.yaml", server)
	}

	t.Run("缺省auto", func(t *testing.T) {
		dir := writeFullSiteDir(t)
		var code int
		out, _ := captureBoth(t, func() { code = runEnv([]string{"--dir", dir}) })
		if code != 0 {
			t.Fatalf("退出码 = %d, want 0", code)
		}
		if !strings.Contains(out, "FW_BACKEND='auto'") {
			t.Errorf("env 输出缺少 FW_BACKEND='auto': %q", out)
		}
	})

	t.Run("显式ufw原样透出", func(t *testing.T) {
		dir := writeFullSiteDir(t)
		setBackend(t, dir, "    zone: \"public\"\n    backend: \"ufw\"")
		var code int
		out, _ := captureBoth(t, func() { code = runEnv([]string{"--dir", dir}) })
		if code != 0 {
			t.Fatalf("退出码 = %d, want 0", code)
		}
		if !strings.Contains(out, "FW_BACKEND='ufw'") {
			t.Errorf("env 输出缺少 FW_BACKEND='ufw': %q", out)
		}
	})

	t.Run("非法取值check报错", func(t *testing.T) {
		dir := writeFullSiteDir(t)
		setBackend(t, dir, "    zone: \"public\"\n    backend: \"iptables\"")
		var code int
		errOut := captureStderr(t, func() { code = runCheck([]string{"--dir", dir}) })
		if code != 1 {
			t.Fatalf("退出码 = %d, want 1", code)
		}
		if !strings.Contains(errOut, "network.firewall.backend") {
			t.Errorf("stderr 缺少键名: %q", errOut)
		}
	})
}

func TestRunCheck(t *testing.T) {
	t.Run("合法目录通过", func(t *testing.T) {
		dir := writeFullSiteDir(t)
		var code int
		out, errOut := captureBoth(t, func() {
			code = runCheck([]string{"--dir", dir, "--site", filepath.Join(dir, "site.yaml")})
		})
		if code != 0 {
			t.Fatalf("退出码 = %d, want 0; stderr: %q", code, errOut)
		}
		if !strings.Contains(out, "通过（0 项警告）") {
			t.Errorf("stdout = %q", out)
		}
		if errOut != "" {
			t.Errorf("无警告时 stderr 应为空: %q", errOut)
		}
	})

	t.Run("警告只提示不失败", func(t *testing.T) {
		dir := t.TempDir()
		server := strings.Replace(goodServer, "permit_root_login: false", "permit_root_login: true", 1)
		server = strings.Replace(server, "    read_write_paths:\n      - \"/var/lib/aiformly\"\n", "", 1)
		writeFile(t, dir, "cert.yaml", goodCert)
		writeFile(t, dir, "server.yaml", server)
		var code int
		out, errOut := captureBoth(t, func() { code = runCheck([]string{"--dir", dir}) })
		if code != 0 {
			t.Fatalf("警告不应影响退出码, got %d; stderr: %q", code, errOut)
		}
		if !strings.Contains(out, "通过（2 项警告）") {
			t.Errorf("应恰好 2 项警告, stdout = %q", out)
		}
		for _, want := range []string{"permit_root_login", "read_write_paths"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("stderr 警告缺少 %q: %q", want, errOut)
			}
		}
	})

	t.Run("校验失败退出1", func(t *testing.T) {
		dir := t.TempDir()
		server := strings.Replace(goodServer, "  logs: \"/var/log/aiformly\"\n", "", 1)
		writeFile(t, dir, "cert.yaml", goodCert)
		writeFile(t, dir, "server.yaml", server)
		var code int
		out, errOut := captureBoth(t, func() { code = runCheck([]string{"--dir", dir}) })
		if code != 1 {
			t.Fatalf("退出码 = %d, want 1", code)
		}
		if strings.Contains(out, "通过") {
			t.Errorf("失败时不应输出通过: %q", out)
		}
		for _, want := range []string{"directories.logs", "未通过"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("stderr 缺少 %q: %q", want, errOut)
			}
		}
	})

	t.Run("YAML解析失败退出1", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "cert.yaml", goodCert)
		writeFile(t, dir, "server.yaml", strings.Replace(goodServer, "\n  ports:", "\n\tports:", 1))
		var code int
		errOut := captureStderr(t, func() { code = runCheck([]string{"--dir", dir}) })
		if code != 1 {
			t.Errorf("退出码 = %d, want 1", code)
		}
		if !strings.Contains(errOut, "解析") {
			t.Errorf("stderr 应含解析错误: %q", errOut)
		}
	})

	t.Run("缺参数返回2", func(t *testing.T) {
		var code int
		errOut := captureStderr(t, func() { code = runCheck(nil) })
		if code != 2 {
			t.Errorf("退出码 = %d, want 2", code)
		}
		if !strings.Contains(errOut, "必须给出") {
			t.Errorf("stderr 应含用法提示: %q", errOut)
		}
	})
}
