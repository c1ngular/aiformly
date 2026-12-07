package main

// cmd/licensegen 缺口补齐测试：覆盖 usage/cmdIssue/cmdInfo/cmdVerify/
// cmdVerifyKey/mustEmbeddedPub/fail。
//
// 成功路径依赖 ops/vendor-key/license.ed25519.key（gitignored，仅供应商签发机
// 存在，且必须与编译期内嵌公钥配对）；公钥编译期内嵌，随机私钥无法通过
// cmdIssue 的签发自检，因此私钥缺失/不配对时相关用例自动跳过。
//
// usage/fail 以及 cmd* 的失败分支都会 os.Exit，进程内直调会杀死测试二进制；
// 这里用标准"辅助子进程"模式：TestMain 检测环境变量后执行目标函数，
// 父测试用 exec 复跑测试二进制自身，断言退出码与输出。

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
)

// 辅助子进程约定：LICENSEGEN_HELPER_MODE 指定要执行的目标函数，
// LICENSEGEN_HELPER_TMP 指定父测试预建的临时目录（t.TempDir，由父进程清理）。
const (
	helperModeEnv = "LICENSEGEN_HELPER_MODE"
	helperTmpEnv  = "LICENSEGEN_HELPER_TMP"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" {
		runHelperMode(mode)
		// 各模式内部必然 os.Exit；走到这里说明该模式意外返回。
		fmt.Fprintln(os.Stderr, "辅助子进程意外返回（未触发 os.Exit）")
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// helperWriteSite 在 dir 下写 license.yaml（dir 自动创建）。供辅助子进程与
// 父测试两侧共用，错误交由调用方处置。
func helperWriteSite(dir, content string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "license.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		return "", err
	}
	return dir, nil
}

// helperRandomKeyPath 生成随机 Ed25519 私钥的 PKCS#8 PEM 文件（必然与
// 编译期内嵌公钥不配对）。
func helperRandomKeyPath(dir string) (string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "random.key")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// runHelperMode 辅助子进程入口：按模式直调会 os.Exit 的目标函数。
// 无 *testing.T 可用，脚手架失败直接 exit 3（父测试会看到异常退出码）。
func runHelperMode(mode string) {
	tmp := os.Getenv(helperTmpEnv)
	hf := func(v string, err error) string {
		if err != nil {
			fmt.Fprintln(os.Stderr, "辅助子进程准备夹具失败:", err)
			os.Exit(3)
		}
		return v
	}
	switch mode {
	case "usage":
		usage() // exit 2
	case "fail":
		fail("boom %s", "详情") // exit 1
	case "issue-no-site":
		cmdIssue(nil) // exit 2
	case "issue-missing-site":
		cmdIssue([]string{"--site", filepath.Join(tmp, "no-such-site")}) // exit 1
	case "issue-missing-id":
		hf(helperWriteSite(tmp, "licensee: 某站点\nexpires: 2027-01-01\n"))
		cmdIssue([]string{"--site", tmp}) // exit 1
	case "issue-dup-id":
		hf(helperWriteSite(filepath.Join(tmp, "site-a"), "id: DUP-1\nlicensee: 甲\nexpires: 2027-01-01\n"))
		hf(helperWriteSite(filepath.Join(tmp, "site-b"), "id: DUP-1\nlicensee: 乙\nexpires: 2027-01-01\n"))
		cmdIssue([]string{"--site", filepath.Join(tmp, "site-b")}) // exit 1
	case "issue-bad-expires":
		hf(helperWriteSite(tmp, "id: E-1\nlicensee: 某站点\nexpires: not-a-date\n"))
		cmdIssue([]string{"--site", tmp}) // exit 1
	case "issue-bad-yaml":
		// Tab 缩进在 YAML 中非法 → 解析失败 exit 1。
		hf(helperWriteSite(tmp, "\tid: X\nlicensee: Y\n"))
		cmdIssue([]string{"--site", tmp}) // exit 1
	case "issue-missing-key":
		hf(helperWriteSite(tmp, "id: K-1\nlicensee: 某站点\nexpires: 2027-01-01\n"))
		cmdIssue([]string{"--site", tmp, "--key", filepath.Join(tmp, "absent.key")}) // exit 1
	case "issue-selfcheck":
		hf(helperWriteSite(tmp, "id: S-1\nlicensee: 某站点\nexpires: 2027-01-01\n"))
		cmdIssue([]string{"--site", tmp, "--key", hf(helperRandomKeyPath(tmp))}) // exit 1
	case "verify-no-file":
		cmdVerify(nil) // exit 2
	case "verify-bad-signature":
		p := filepath.Join(tmp, "license.json")
		_ = os.WriteFile(p, []byte(`{"claims":{"id":"X","expires":"2027-01-01T00:00:00Z"},"signature":"AAAA"}`), 0o600)
		cmdVerify([]string{"--file", p}) // exit 1
	case "info-no-file":
		cmdInfo(nil) // exit 2
	case "info-missing-file":
		cmdInfo([]string{"--file", filepath.Join(tmp, "absent.json")}) // exit 1
	case "verifykey-mismatch":
		cmdVerifyKey([]string{"--key", hf(helperRandomKeyPath(tmp))}) // exit 1
	case "verifykey-bad-key":
		cmdVerifyKey([]string{"--key", filepath.Join(tmp, "absent.key")}) // exit 1
	}
}

// runHelper 以辅助子进程模式复跑测试二进制，返回合并输出与退出码。
func runHelper(t *testing.T, mode string) (string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), helperModeEnv+"="+mode, helperTmpEnv+"="+t.TempDir())
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("运行辅助子进程失败: %v", err)
		}
		return buf.String(), ee.ExitCode()
	}
	return buf.String(), 0
}

// captureBoth 同时捕获 fn 执行期间的标准输出与标准错误
// （fn 内不得触发 os.Exit，否则管道读取会挂起或丢失）。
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

// vendorKeyRelPath 从包目录指向签发私钥（gitignored，仅供应商签发机存在）。
const vendorKeyRelPath = "../../ops/vendor-key/license.ed25519.key"

// vendorKeyForTest 返回与编译期内嵌公钥配对的签发私钥路径；
// 私钥缺失、不可读或不配对时跳过（随机私钥无法替代）。
func vendorKeyForTest(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(vendorKeyRelPath); err != nil {
		t.Skipf("签发私钥不存在（gitignored，仅签发机有）: %v", err)
	}
	priv, err := loadPrivateKey(vendorKeyRelPath)
	if err != nil {
		t.Skipf("签发私钥不可用: %v", err)
	}
	if err := verifyKeyMatch(priv); err != nil {
		t.Skipf("私钥与内嵌公钥不配对: %v", err)
	}
	return vendorKeyRelPath
}

// writeSiteFixture 在 dir 下写 license.yaml 并返回站点目录路径。
func writeSiteFixture(t *testing.T, dir, id, licensee, expires string) string {
	t.Helper()
	body := fmt.Sprintf("id: %s\nlicensee: %s\ntier: enterprise\nseats: 25\nexpires: %s\n", id, licensee, expires)
	p, err := helperWriteSite(dir, body)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestMustEmbeddedPub 内嵌公钥必须能解析，与 license 包同源且为 32 字节 Ed25519。
func TestMustEmbeddedPub(t *testing.T) {
	pub := mustEmbeddedPub()
	if len(pub) != ed25519.PublicKeySize {
		t.Fatalf("内嵌公钥长度 = %d, want %d", len(pub), ed25519.PublicKeySize)
	}
	want, err := license.EmbeddedPublicKey()
	if err != nil {
		t.Fatalf("EmbeddedPublicKey: %v", err)
	}
	if !pub.Equal(want) {
		t.Error("mustEmbeddedPub 应与 license.EmbeddedPublicKey 一致")
	}
}

// TestCmdIssueVerifyInfoLifecycle 签发→验签→展示全链路（同包直调，无退出路径）。
func TestCmdIssueVerifyInfoLifecycle(t *testing.T) {
	keyPath := vendorKeyForTest(t)
	root := t.TempDir()
	siteA := writeSiteFixture(t, filepath.Join(root, "site-a"), "LIC-TEST-001", "测试站点甲", "2027-06-30")
	// 同级站点用于触发 checkUniqueLicenseID 的全局唯一扫描。
	writeSiteFixture(t, filepath.Join(root, "site-b"), "LIC-TEST-002", "测试站点乙", "2027-06-30")

	out := captureStdout(t, func() { cmdIssue([]string{"--site", siteA, "--key", keyPath}) })
	if !strings.Contains(out, "已签发 LIC-TEST-001") || !strings.Contains(out, "测试站点甲") {
		t.Errorf("签发输出不符: %q", out)
	}

	licFile := filepath.Join(siteA, "keys", "license.json")
	data, err := os.ReadFile(licFile)
	if err != nil {
		t.Fatalf("签发产物缺失: %v", err)
	}
	if _, err := license.Verify(mustEmbeddedPub(), data); err != nil {
		t.Fatalf("签发产物应能用内嵌公钥验签: %v", err)
	}
	if fi, err := os.Stat(licFile); err != nil {
		t.Fatalf("stat license.json: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("license.json 权限应为 0600，got %v", fi.Mode().Perm())
	}

	// verify：静默验签成功。
	out = captureStdout(t, func() { cmdVerify([]string{"--file", licFile}) })
	if !strings.Contains(out, "签名有效") {
		t.Errorf("verify 输出不符: %q", out)
	}

	// info：展示 claims 元数据。
	out = captureStdout(t, func() { cmdInfo([]string{"--file", licFile}) })
	for _, want := range []string{"LIC-TEST-001", "测试站点甲", "enterprise", "25 用户", "状态:"} {
		if !strings.Contains(out, want) {
			t.Errorf("info 输出缺少 %q: %q", want, out)
		}
	}

	// 续期：本站沿用原 ID 只改 expires，应放行（跳过自身目录）。
	writeSiteFixture(t, siteA, "LIC-TEST-001", "测试站点甲", "2027-12-31")
	out = captureStdout(t, func() { cmdIssue([]string{"--site", siteA, "--key", keyPath}) })
	if !strings.Contains(out, "已签发 LIC-TEST-001") {
		t.Errorf("同 ID 续期应放行: %q", out)
	}
}

// TestCmdInfoStatusVariants 到期时间处于不同区间时，状态行分别为
// 有效（seats=0 显示不限）/宽限期内/已过期（宽限期 14 天）。
func TestCmdInfoStatusVariants(t *testing.T) {
	keyPath := vendorKeyForTest(t)
	priv, err := loadPrivateKey(keyPath)
	if err != nil {
		t.Fatalf("loadPrivateKey: %v", err)
	}
	dir := t.TempDir()
	writeLicense := func(name string, expires time.Time, seats int) string {
		t.Helper()
		data, err := license.SignFile(priv, license.Claims{
			ID: name, Licensee: "租户", Tier: "pro", Seats: seats, Expires: expires,
		})
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	cases := []struct {
		name    string
		expires time.Time
		seats   int
		want    []string
	}{
		{"有效_未到期", time.Now().Add(30 * 24 * time.Hour), 0, []string{"有效", "剩余", "不限"}},
		{"宽限期内", time.Now().Add(-7 * 24 * time.Hour), 10, []string{"宽限期内", "10 用户"}},
		{"已过期只读", time.Now().Add(-30 * 24 * time.Hour), 10, []string{"已过期（只读）"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeLicense(tc.name, tc.expires.UTC(), tc.seats)
			out := captureStdout(t, func() { cmdInfo([]string{"--file", p}) })
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("info(%s) 输出缺少 %q: %q", tc.name, want, out)
				}
			}
		})
	}
}

// TestCmdVerifyKeySuccess 签发私钥派生公钥应与编译期内嵌公钥匹配。
func TestCmdVerifyKeySuccess(t *testing.T) {
	keyPath := vendorKeyForTest(t)
	out := captureStdout(t, func() { cmdVerifyKey([]string{"--key", keyPath}) })
	if !strings.Contains(out, "私钥与编译期内嵌公钥匹配") {
		t.Errorf("verify-key 输出不符: %q", out)
	}
}

// TestUsageExitCode usage 打印用法说明并 exit 2（辅助子进程验证）。
func TestUsageExitCode(t *testing.T) {
	out, code := runHelper(t, "usage")
	if code != 2 {
		t.Errorf("usage 退出码 = %d, want 2; 输出: %q", code, out)
	}
	if !strings.Contains(out, "用法: licensegen") || !strings.Contains(out, "verify-key") {
		t.Errorf("usage 应打印全部子命令说明: %q", out)
	}
}

// TestFailExitCode fail 输出"错误: ..."并 exit 1。
func TestFailExitCode(t *testing.T) {
	out, code := runHelper(t, "fail")
	if code != 1 {
		t.Errorf("fail 退出码 = %d, want 1; 输出: %q", code, out)
	}
	if !strings.Contains(out, "错误: boom 详情") {
		t.Errorf("fail 输出不符: %q", out)
	}
}

// TestCmdIssueExitPaths issue 各失败分支的退出码与报错文案（辅助子进程验证）。
func TestCmdIssueExitPaths(t *testing.T) {
	cases := []struct {
		name string
		mode string
		code int
		want string
	}{
		{"缺少 --site", "issue-no-site", 2, "--site 必填"},
		{"站点目录不存在", "issue-missing-site", 1, "读取站点 claims"},
		{"缺少 id", "issue-missing-id", 1, "缺少 id 或 licensee"},
		{"license ID 被他站占用", "issue-dup-id", 1, "已被站点"},
		{"expires 非法", "issue-bad-expires", 1, "expires 解析失败"},
		{"license.yaml 解析失败", "issue-bad-yaml", 1, "解析 license.yaml"},
		{"私钥文件缺失", "issue-missing-key", 1, "读取私钥"},
		{"随机私钥签发自检失败", "issue-selfcheck", 1, "签发自检失败"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, code := runHelper(t, tc.mode)
			if code != tc.code {
				t.Errorf("退出码 = %d, want %d; 输出: %q", code, tc.code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("输出缺少 %q: %q", tc.want, out)
			}
		})
	}
}

// TestCmdVerifyExitPaths verify 的用法错误与验签失败路径。
func TestCmdVerifyExitPaths(t *testing.T) {
	cases := []struct {
		name string
		mode string
		code int
		want string
	}{
		{"缺少 --file", "verify-no-file", 2, "verify: --file 必填"},
		{"签名无效", "verify-bad-signature", 1, "签名验证失败"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, code := runHelper(t, tc.mode)
			if code != tc.code {
				t.Errorf("退出码 = %d, want %d; 输出: %q", code, tc.code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("输出缺少 %q: %q", tc.want, out)
			}
		})
	}
}

// TestCmdInfoExitPaths info 的用法错误与文件缺失路径。
func TestCmdInfoExitPaths(t *testing.T) {
	cases := []struct {
		name string
		mode string
		code int
		want string
	}{
		{"缺少 --file", "info-no-file", 2, "info: --file 必填"},
		{"文件不存在", "info-missing-file", 1, "no such file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, code := runHelper(t, tc.mode)
			if code != tc.code {
				t.Errorf("退出码 = %d, want %d; 输出: %q", code, tc.code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("输出缺少 %q: %q", tc.want, out)
			}
		})
	}
}

// TestCmdVerifyKeyExitPaths verify-key 私钥不可读/不匹配 → exit 1。
func TestCmdVerifyKeyExitPaths(t *testing.T) {
	cases := []struct {
		name string
		mode string
		want string
	}{
		{"私钥文件缺失", "verifykey-bad-key", "读取私钥"},
		{"随机私钥不匹配", "verifykey-mismatch", "不匹配"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, code := runHelper(t, tc.mode)
			if code != 1 {
				t.Errorf("退出码 = %d, want 1; 输出: %q", code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("输出缺少 %q: %q", tc.want, out)
			}
		})
	}
}
