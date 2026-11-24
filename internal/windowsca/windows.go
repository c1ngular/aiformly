//go:build windows

// Package windowsca 封装 Windows 根证书存储操作：
// 管理员权限检测/提权、certutil 安装/枚举/删除。
package windowsca

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/certificate"
)

var (
	modshell32           = syscall.NewLazyDLL("shell32.dll")
	procIsUserAnAdmin    = modshell32.NewProc("IsUserAnAdmin")
)

// IsAdmin 检测当前进程是否具有管理员权限。
func IsAdmin() bool {
	r, _, _ := procIsUserAnAdmin.Call()
	return r != 0
}

// ElevateAndExit 通过 PowerShell Start-Process -Verb RunAs 触发 UAC 提权，
// 以管理员身份重新启动自身；本进程随即退出。
// 用户在 UAC 弹窗中选择"否"时不会重新启动。
func ElevateAndExit() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取自身路径失败: %w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return fmt.Errorf("解析自身路径失败: %w", err)
	}
	ps := fmt.Sprintf("Start-Process -FilePath '%s' -Verb RunAs", strings.ReplaceAll(exe, "'", "''"))
	cmd := exec.Command("powershell", "-NoProfile", "-Command", ps)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("触发 UAC 提权失败: %w", err)
	}
	os.Exit(0)
	return nil
}

// InstallToRootStore 将证书文件安装到本地受信任的根证书存储区。
func InstallToRootStore(certPath string) error {
	cmd := exec.Command("certutil", "-f", "-addstore", "Root", certPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("certutil 安装失败: %w\n%s", err, string(out))
	}
	return nil
}

// RootStoreEntry 描述根证书存储中的一条证书。
type RootStoreEntry struct {
	Thumbprint string // SHA1 指纹（规范化：大写无分隔符）
	Subject    string
}

// listRootStore 枚举本地根证书存储，返回全部条目。
// certutil 输出可能随系统语言变化，解析失败时返回空列表而非报错。
func listRootStore() []RootStoreEntry {
	cmd := exec.Command("certutil", "-store", "Root")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil
	}
	return parseStoreOutput(string(out))
}

// parseStoreOutput 解析 certutil -store 的文本输出。
func parseStoreOutput(text string) []RootStoreEntry {
	var entries []RootStoreEntry
	lines := strings.Split(text, "\n")
	var pending *RootStoreEntry
	for _, line := range lines {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		if idx := strings.Index(lower, "cert hash(sha1)"); idx >= 0 {
			if pending != nil {
				entries = append(entries, *pending)
			}
			hash := line[idx+len("cert hash(sha1)"):]
			hash = strings.TrimPrefix(hash, ":")
			pending = &RootStoreEntry{Thumbprint: certificate.NormalizeThumbprint(hash)}
			continue
		}
		if pending != nil {
			if pending.Subject == "" {
				if idx := strings.Index(lower, "subject:"); idx >= 0 {
					pending.Subject = strings.TrimSpace(line[idx+len("subject:"):])
				}
			}
			// 条目以分隔线结束
			if strings.HasPrefix(line, "----------------") {
				entries = append(entries, *pending)
				pending = nil
			}
		}
	}
	if pending != nil {
		entries = append(entries, *pending)
	}
	return entries
}

// FindInRootStore 在根证书存储中按 SHA1 指纹精确查找证书。
// found=false 表示未安装；entries 解析失败时不影响该判断之外的信息展示。
func FindInRootStore(thumbprint string) (found bool, entry RootStoreEntry, listed int) {
	list := listRootStore()
	listed = len(list)
	for _, e := range list {
		if e.Thumbprint == thumbprint {
			return true, e, listed
		}
	}
	return false, RootStoreEntry{}, listed
}

// RemoveFromRootStore 按 SHA1 指纹从根证书存储精确删除证书。
// certutil 按完整指纹匹配，只会删除与公司 CA 完全一致的那张证书。
func RemoveFromRootStore(thumbprint string) error {
	cmd := exec.Command("certutil", "-delstore", "Root", thumbprint)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("certutil 删除失败: %w\n%s", err, string(out))
	}
	return nil
}

// WriteTempCert 将证书 DER 数据写入临时 PEM 文件，返回路径；调用方负责清理。
func WriteTempCert(pemData []byte) (string, error) {
	f, err := os.CreateTemp("", "dutymgr-ca-*.crt")
	if err != nil {
		return "", fmt.Errorf("创建临时文件失败: %w", err)
	}
	path := f.Name()
	if _, err := f.Write(pemData); err != nil {
		f.Close()
		os.Remove(path)
		return "", fmt.Errorf("写入临时证书失败: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}
