// cert-tool 是 dutymgr 的证书管理工具，支持本地 CA 创建与服务端 HTTPS 证书签发。
package main

import (
	"flag"
	"fmt"
	"os"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/certificate"
)

const defaultConfigPath = "config/certConfig.yaml"

const usage = `用法: cert-tool <组> <动作> [选项]

CA 证书:
  cert-tool ca create      创建根 CA（ca.key + ca.crt）
  cert-tool ca recreate    归档旧 CA 后重新创建
  cert-tool ca info        查看 CA 证书信息
  cert-tool ca verify      校验 CA 私钥/证书匹配与自签链

服务端 HTTPS 证书:
  cert-tool https create   生成服务端私钥与 CSR（server.key + server.csr）
  cert-tool https recreate 归档旧文件后重新生成
  cert-tool https sign     使用本地 CA 签发服务端证书（server.crt）
  cert-tool https verify   校验服务端证书链、SAN 与私钥匹配

选项:
  --config <路径>   配置文件路径，默认 config/certConfig.yaml
  --certs  <目录>   默认证书输出目录（config 中 paths 段的未配置项回退到此目录），默认 certs

文件布局（可在 config 的 paths 段覆盖）:
  <certs>/ca/ca.key ca.crt archive/<时间戳>/
  <certs>/https/server.key server.csr server.crt archive/<时间戳>/
`

func main() {
	if len(os.Args) < 3 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	group, action := os.Args[1], os.Args[2]

	fs := flag.NewFlagSet(group+" "+action, flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath, "配置文件路径")
	certsDir := fs.String("certs", "certs", "默认证书输出目录")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	fs.Parse(os.Args[3:])

	cfg, err := certificate.LoadConfig(*cfgPath)
	if err != nil {
		fatal("%v", err)
	}
	loc := cfg.ResolvePaths(*certsDir)

	actions := map[string]func() error{
		"ca create":   func() error { return certificate.CreateCA(cfg, loc) },
		"ca recreate": func() error { return certificate.RecreateCA(cfg, loc) },
		"ca info":     func() error { return certificate.CAInfo(loc) },
		"ca verify":   func() error { return certificate.CAVerify(loc) },
		"https create": func() error {
			return certificate.CreateServerCSR(cfg, loc)
		},
		"https recreate": func() error {
			return certificate.RecreateServerCSR(cfg, loc)
		},
		"https sign":   func() error { return certificate.SignServerCert(cfg, loc) },
		"https verify": func() error { return certificate.VerifyServerCert(cfg, loc) },
	}

	fn, ok := actions[group+" "+action]
	if !ok {
		fmt.Fprintf(os.Stderr, "未知命令: %s %s\n\n%s", group, action, usage)
		os.Exit(2)
	}
	if err := fn(); err != nil {
		fatal("%v", err)
	}
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+format+"\n", args...)
	os.Exit(1)
}
