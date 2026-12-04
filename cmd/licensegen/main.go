// licensegen 授权签发工具（仅供应商本机使用，部署环境无需此工具）。
//
// 子命令：
//
//	issue      --site ops/sites/<站点>  读取站点 license.yaml 签发 → 写入 <站点>/keys/license.json
//	info       --file license.json     验签并展示 claims（用编译期内嵌公钥，保证与二进制同源）
//	verify     --file license.json     仅验签，静默（exit 0/1，供脚本门禁）
//	verify-key --key <私钥路径>        私钥派生公钥与内嵌公钥比对（exit 0/1）。
//	                                    私钥恢复/备份回验用：--key - 从 stdin 读 PEM
//	                                    （age -d ... | licensegen verify-key --key -）
//
// 私钥默认路径 ops/vendor-key/license.ed25519.key（PKCS#8 Ed25519，gitignored，
// openssl genpkey -algorithm ed25519 生成）。可用 --key 覆盖。
package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
	"gopkg.in/yaml.v3"
)

// siteClaims ops/sites/<站点>/license.yaml 的结构（设计文档 §7）。
type siteClaims struct {
	ID       string `yaml:"id"`
	Licensee string `yaml:"licensee"`
	Tier     string `yaml:"tier"`
	Seats    int    `yaml:"seats"`
	Expires  string `yaml:"expires"` // 2006-01-02 或 RFC3339
}

// checkUniqueLicenseID 签发门禁：license ID 全局唯一（每站点一个 ID，
// 续期保持同 ID 只改 expires）。ops 仓库是唯一事实源，签发时扫描同级站点
// 的 license.yaml 拒绝重复，杜绝"两个站点同一个授权编号"的台账歧义。
func checkUniqueLicenseID(siteDir, id string) error {
	sitesRoot := filepath.Dir(filepath.Clean(siteDir))
	others, err := filepath.Glob(filepath.Join(sitesRoot, "*", "license.yaml"))
	if err != nil {
		return err
	}
	for _, other := range others {
		if filepath.Dir(filepath.Clean(other)) == filepath.Clean(siteDir) {
			continue
		}
		raw, err := os.ReadFile(other)
		if err != nil {
			continue
		}
		var sc siteClaims
		if yaml.Unmarshal(raw, &sc) == nil && sc.ID == id {
			return fmt.Errorf("license ID %s 已被站点 %s 占用（ID 全局唯一，续期应保持原 ID 只改 expires）",
				id, filepath.Base(filepath.Dir(other)))
		}
	}
	return nil
}

const defaultKeyPath = "ops/vendor-key/license.ed25519.key"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "issue":
		cmdIssue(os.Args[2:])
	case "info":
		cmdInfo(os.Args[2:])
	case "verify":
		cmdVerify(os.Args[2:])
	case "verify-key":
		cmdVerifyKey(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "用法: licensegen <issue|info|verify|verify-key> [参数]\n  issue      --site <站点目录> [--key <私钥路径>]\n  info       --file <license.json>\n  verify     --file <license.json>\n  verify-key --key <私钥路径>（- 为 stdin）")
	os.Exit(2)
}

// loadPrivateKey 读取 PEM PKCS#8 私钥（chmod 600，不入库）。path 为 "-"
// 时从 stdin 读取（备份回验管道: age -d <备份> | licensegen verify-key --key -，
// 明文私钥不落盘）。
func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
		if err != nil {
			return nil, fmt.Errorf("读取 stdin: %w", err)
		}
	} else {
		data, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读取私钥 %s: %w", path, err)
		}
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("私钥 %s 不是 PEM PKCS#8 格式", path)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("解析私钥: %w", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("私钥不是 Ed25519 类型")
	}
	return priv, nil
}

// parseExpires 支持 2006-01-02（按 UTC）与 RFC3339 两种写法。
func parseExpires(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02", s)
}

func cmdIssue(args []string) {
	fs := flag.NewFlagSet("issue", flag.ExitOnError)
	site := fs.String("site", "", "站点目录（含 license.yaml，输出到 <站点>/keys/license.json）")
	keyPath := fs.String("key", defaultKeyPath, "签发私钥路径")
	_ = fs.Parse(args)
	if *site == "" {
		fmt.Fprintln(os.Stderr, "issue: --site 必填")
		os.Exit(2)
	}

	raw, err := os.ReadFile(filepath.Join(*site, "license.yaml"))
	if err != nil {
		fail("读取站点 claims: %v", err)
	}
	var sc siteClaims
	if err := yaml.Unmarshal(raw, &sc); err != nil {
		fail("解析 license.yaml: %v", err)
	}
	if sc.ID == "" || sc.Licensee == "" {
		fail("license.yaml 缺少 id 或 licensee")
	}
	if err := checkUniqueLicenseID(*site, sc.ID); err != nil {
		fail("%v", err)
	}
	expires, err := parseExpires(sc.Expires)
	if err != nil {
		fail("expires 解析失败（支持 2006-01-02 或 RFC3339）: %v", err)
	}

	priv, err := loadPrivateKey(*keyPath)
	if err != nil {
		fail("%v", err)
	}
	data, err := license.SignFile(priv, license.Claims{
		ID: sc.ID, Licensee: sc.Licensee, Tier: sc.Tier, Seats: sc.Seats, Expires: expires,
	})
	if err != nil {
		fail("签发: %v", err)
	}

	// 自检：用编译期内嵌公钥回验，确保签发内容与二进制验签链一致
	if _, err := license.Verify(mustEmbeddedPub(), data); err != nil {
		fail("签发自检失败（公钥/私钥不配对？）: %v", err)
	}

	outDir := filepath.Join(*site, "keys")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		fail("创建 keys 目录: %v", err)
	}
	out := filepath.Join(outDir, "license.json")
	if err := os.WriteFile(out, data, 0o600); err != nil {
		fail("写入授权文件: %v", err)
	}
	fmt.Printf("已签发 %s（licensee=%s, expires=%s）→ %s\n", sc.ID, sc.Licensee, expires.Format("2006-01-02"), out)
}

func cmdInfo(args []string) {
	fs := flag.NewFlagSet("info", flag.ExitOnError)
	file := fs.String("file", "", "license.json 路径")
	_ = fs.Parse(args)
	if *file == "" {
		fmt.Fprintln(os.Stderr, "info: --file 必填")
		os.Exit(2)
	}
	claims, err := license.ReadFile(mustEmbeddedPub(), *file)
	if err != nil {
		fail("%v", err)
	}
	seats := "不限"
	if claims.Seats > 0 {
		seats = fmt.Sprintf("%d 用户", claims.Seats)
	}
	fmt.Printf("授权编号: %s\n被授权方: %s\n档位:     %s（%s）\n到期:     %s\n",
		claims.ID, claims.Licensee, claims.Tier, seats, claims.Expires.Format("2006-01-02 15:04 MST"))
	if d := time.Until(claims.Expires); d <= 0 {
		if d > -license.GracePeriod {
			fmt.Printf("状态:     宽限期内（距只读 %.1f 天）\n", -d.Hours()/24)
		} else {
			fmt.Println("状态:     已过期（只读）")
		}
	} else {
		fmt.Printf("状态:     有效（剩余 %.1f 天）\n", d.Hours()/24)
	}
}

func cmdVerify(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	file := fs.String("file", "", "license.json 路径")
	_ = fs.Parse(args)
	if *file == "" {
		fmt.Fprintln(os.Stderr, "verify: --file 必填")
		os.Exit(2)
	}
	if _, err := license.ReadFile(mustEmbeddedPub(), *file); err != nil {
		fail("%v", err)
	}
	fmt.Println("签名有效")
}

func cmdVerifyKey(args []string) {
	fs := flag.NewFlagSet("verify-key", flag.ExitOnError)
	keyPath := fs.String("key", defaultKeyPath, "签发私钥路径（- 表示从 stdin 读 PEM）")
	_ = fs.Parse(args)
	priv, err := loadPrivateKey(*keyPath)
	if err != nil {
		fail("%v", err)
	}
	if err := verifyKeyMatch(priv); err != nil {
		fail("%v", err)
	}
	fmt.Println("私钥与编译期内嵌公钥匹配")
}

// verifyKeyMatch 校验私钥派生公钥与编译期内嵌公钥一致。
// 用途：签发私钥的加密备份回验、恢复演练——确认恢复出的私钥仍能签出
// 可被现有二进制验证的授权。
func verifyKeyMatch(priv ed25519.PrivateKey) error {
	derived, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return errors.New("派生公钥类型异常")
	}
	embedded, err := license.EmbeddedPublicKey()
	if err != nil {
		return fmt.Errorf("内嵌公钥解析: %w", err)
	}
	if !derived.Equal(embedded) {
		return errors.New("私钥派生公钥与编译期内嵌公钥不匹配：该私钥签出的授权无法被现有二进制验证（私钥放错或公钥/私钥不同代？）")
	}
	return nil
}

func mustEmbeddedPub() ed25519.PublicKey {
	pub, err := license.EmbeddedPublicKey()
	if err != nil {
		fail("内嵌公钥解析: %v", err)
	}
	return pub
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", args...)
	os.Exit(1)
}
