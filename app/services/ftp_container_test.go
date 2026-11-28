package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFTPContainer drives the real FTP and .user.ini code as root in a throwaway container
// (tests/installer/ftp_test.sh). It prepares the server; the script then logs in over FTP.
func TestFTPContainer(t *testing.T) {
	if os.Getenv("AKPANEL_CONTAINER_TESTS") == "" {
		t.Skip("container-only test")
	}
	// The old panel wrote this fragment; the Debian wrapper refuses to start with it.
	_ = os.MkdirAll(pureFTPdConfDir, 0755)
	_ = os.WriteFile(filepath.Join(pureFTPdConfDir, "CertFile"), []byte(pureFTPdTLSCert+"\n"), 0644)

	ftp := GetFTPService()
	if err := ftp.EnsureConfigured(); err != nil {
		t.Fatalf("EnsureConfigured: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pureFTPdConfDir, "CertFile")); err == nil {
		t.Fatal("CertFile fragment still present")
	}
	if b, _ := os.ReadFile(filepath.Join(pureFTPdConfDir, "TLS")); strings.TrimSpace(string(b)) != "1" {
		t.Fatal("TLS not enabled")
	}
	if err := ftp.EnsurePrimaryAccount("alice"); err != nil {
		t.Fatalf("EnsurePrimaryAccount: %v", err)
	}
	if err := ftp.SetPrimaryPassword("alice", "Pass1234!"); err != nil {
		t.Fatalf("SetPrimaryPassword: %v", err)
	}

	tenant, err := LookupTenant("alice")
	if err != nil {
		t.Fatal(err)
	}
	sub := "/home/alice/uploads-new"
	if err := tenant.Do(func() error { return os.MkdirAll(sub, 0755) }); err != nil {
		t.Fatalf("tenant mkdir: %v", err)
	}
	if err := ftp.CreateSubAccount("alice_dev", "Sub12345!", "alice", sub, 1); err != nil {
		t.Fatalf("CreateSubAccount: %v", err)
	}

	// .user.ini: a symlink planted by the tenant must not make root write elsewhere.
	docroot := "/home/alice/domains/a.com/public_html"
	secret := "/root/secret.txt"
	_ = os.WriteFile(secret, []byte("untouched\n"), 0600)
	_ = os.Remove(filepath.Join(docroot, ".user.ini"))
	if err := tenant.Do(func() error { return os.Symlink(secret, filepath.Join(docroot, ".user.ini")) }); err != nil {
		t.Fatal(err)
	}
	managed := map[string]string{"memory_limit": "128M"}
	if err := writeUserINI(tenant, filepath.Join(docroot, ".user.ini"), managed); err == nil {
		t.Fatal("writeUserINI followed a symlink")
	}
	if b, _ := os.ReadFile(secret); string(b) != "untouched\n" {
		t.Fatalf("root file modified: %q", b)
	}
	_ = os.Remove(filepath.Join(docroot, ".user.ini"))
	_ = os.WriteFile(filepath.Join(docroot, ".user.ini"), []byte("display_errors = On\n"), 0644)
	_ = os.Chown(filepath.Join(docroot, ".user.ini"), tenant.UID, tenant.GID)
	if err := writeUserINI(tenant, filepath.Join(docroot, ".user.ini"), managed); err != nil {
		t.Fatalf("writeUserINI: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(docroot, ".user.ini"))
	if string(b) != "display_errors = On\nmemory_limit = 128M\n" {
		t.Fatalf(".user.ini = %q", b)
	}
	t.Log("ftp prepared")
}
