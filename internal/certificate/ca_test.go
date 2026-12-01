package certificate

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCAInfo(t *testing.T) {
	_, loc := newCCA(t)
	if err := CAInfo(loc); err != nil {
		t.Fatalf("CAInfo: %v", err)
	}
	if err := CAInfo(Locations{CACert: filepath.Join(t.TempDir(), "none.crt")}); err == nil {
		t.Error("证书缺失时 CAInfo 应报错")
	}
}

func TestCAVerifyMismatch(t *testing.T) {
	cfg, loc := newCCA(t)

	// 第二套 CA：证书与别人的私钥配对必然不匹配。
	dir := t.TempDir()
	loc2 := Locations{CACert: filepath.Join(dir, "ca.crt"), CAKey: filepath.Join(dir, "ca.key")}
	if err := CreateCA(cfg, loc2); err != nil {
		t.Fatalf("CreateCA(第二个): %v", err)
	}
	if err := CAVerify(Locations{CACert: loc.CACert, CAKey: loc2.CAKey}); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Errorf("CA 私钥与证书不匹配应报错, got %v", err)
	}

	// 私钥缺失应报错。
	if err := CAVerify(Locations{CACert: loc.CACert, CAKey: filepath.Join(dir, "none.key")}); err == nil {
		t.Error("私钥缺失时 CAVerify 应报错")
	}
}
