package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessACLUsers(t *testing.T) {
	dir := t.TempDir()
	old := haSessDir
	haSessDir = dir
	defer func() { haSessDir = old }()
	def := strings.Repeat("d", 24)
	if err := writeSessACL("g1", "", nil); err == nil {
		t.Fatal("a store without a default password must be refused")
	}
	if err := writeSessACL("g1", def, map[string]string{"alice": strings.Repeat("a", 24), "bob": strings.Repeat("b", 24)}); err != nil {
		t.Fatal(err)
	}
	if err := writeSessACL("g1", "", map[string]string{"bob": "", "../x": strings.Repeat("c", 24)}); err == nil {
		t.Fatal("a bad account name must be refused")
	}
	if err := writeSessACL("g1", "", map[string]string{"bob": ""}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "g1.acl"))
	got := string(b)
	for _, want := range []string{"user default on >" + def + " ~* &* +@all", "user acct_alice on >" + strings.Repeat("a", 24) + " ~PHPREDIS_SESSION:alice:* resetchannels -@all"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "acct_bob") {
		t.Fatalf("bob was removed:\n%s", got)
	}
}

func TestHASessionForPool(t *testing.T) {
	old := haLocalAccountsPath
	haLocalAccountsPath = filepath.Join(t.TempDir(), "ha_accounts.json")
	defer func() { haLocalAccountsPath = old }()
	if h, _ := haSessionFor("alice", "8.3", "/home/alice"); h != "" {
		t.Fatalf("an account outside groups keeps PHP's default, got %q", h)
	}
	setHALocalAccount("alice", &haLocalAccount{Group: "g1", DBHost: "10.88.0.1", Sess: "tcp://10.88.0.1:7379?auth[]=acct_alice&auth[]=x"})
	if got := AccountDBHost("alice"); got != "10.88.0.1" {
		t.Fatalf("db host %q", got)
	}
	if got := AccountDBHost("bob"); got != "localhost" {
		t.Fatalf("db host %q", got)
	}
	out, err := RenderUserFPMPool("alice", "0.0", "/home/alice/", 4, 0, FPMPoolDefaults{})
	if err != nil {
		t.Fatal(err)
	}
	// Without the redis extension for that PHP the sessions go to the shared home.
	for _, want := range []string{"session.save_handler] = files", `session.save_path] = "/home/alice/tmp/sessions"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	setHALocalAccount("alice", &haLocalAccount{Group: "g1", DBHost: "not an ip"})
	if got := AccountDBHost("alice"); got != "localhost" {
		t.Fatalf("a bad address must not be used: %q", got)
	}
	setHALocalAccount("alice", nil)
	if out, _ := RenderUserFPMPool("alice", "0.0", "/home/alice/", 4, 0, FPMPoolDefaults{}); strings.Contains(out, "session.save") {
		t.Fatalf("removed from the group, the pool is back to default:\n%s", out)
	}
}

func TestGroupOf(t *testing.T) {
	home := map[string]string{"alice": "primary|g1|EU HA"}
	if groupOf(home, "alice") != "g1" || groupOf(home, "bob") != "" {
		t.Fatal("groupOf")
	}
}
