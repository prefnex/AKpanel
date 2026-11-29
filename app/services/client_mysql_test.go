package services

import (
	"os"
	"testing"
)

func TestDBNameEscaping(t *testing.T) {
	if got := grantDBName("demo_shop"); got != `demo\_shop` {
		t.Fatalf("grantDBName = %q", got)
	}
	for in, want := range map[string]string{`demo\_shop`: "demo_shop", `demo\\_shop`: "demo_shop", "demo_shop": "demo_shop", `a\\_b\\_c`: "a_b_c"} {
		if got := unescapeDBName(in); got != want {
			t.Errorf("unescapeDBName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizePrivileges(t *testing.T) {
	if p, err := normalizePrivileges([]string{"select", "INSERT"}); err != nil || len(p) != 2 || p[0] != "SELECT" {
		t.Fatalf("got %v %v", p, err)
	}
	if p, _ := normalizePrivileges([]string{"all"}); p[0] != "ALL" {
		t.Fatalf("ALL not recognised: %v", p)
	}
	if _, err := normalizePrivileges([]string{"GRANT OPTION"}); err == nil {
		t.Fatal("GRANT OPTION must be refused")
	}
	if _, err := normalizePrivileges(nil); err == nil {
		t.Fatal("empty list must be refused")
	}
}

func TestResolveLimit(t *testing.T) {
	cases := []struct{ override, pkg, want int }{
		{0, 500, 500}, {-1, 500, 0}, {200, 500, 200}, {0, 0, 0}, {0, -1, 0}, {300, 0, 300},
	}
	for _, c := range cases {
		if got := resolveLimit(c.override, c.pkg); got != c.want {
			t.Errorf("resolveLimit(%d,%d) = %d, want %d", c.override, c.pkg, got, c.want)
		}
	}
}

func TestLimitExceeded(t *testing.T) {
	u := UserAccount{DiskQuotaMB: 100, InodesLimit: 10, BandwidthLimitMB: 1000}
	if k, _ := LimitExceeded(u, AccountUsage{DiskMB: 100}); k != "quota" {
		t.Fatalf("quota: got %q", k)
	}
	if k, _ := LimitExceeded(u, AccountUsage{DiskMB: 5, Inodes: 11}); k != "inodes" {
		t.Fatalf("inodes: got %q", k)
	}
	if k, _ := LimitExceeded(u, AccountUsage{TrafficMB: 1000}); k != "bandwidth" {
		t.Fatalf("bandwidth: got %q", k)
	}
	if k, _ := LimitExceeded(UserAccount{}, AccountUsage{DiskMB: 1 << 20}); k != "" {
		t.Fatalf("unlimited account must never be over: %q", k)
	}
}

func TestReadLogBytes(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/a.log"
	line := `1.2.3.4 - - [29/Nov/2026:10:00:00 +0000] "GET / HTTP/1.1" 200 1500 "-" "curl"` + "\n"
	writeFile(t, p, line+line)
	n, st := readLogBytes(p, logReadState{})
	if n != 3000 {
		t.Fatalf("first read = %d", n)
	}
	n, _ = readLogBytes(p, st)
	if n != 0 {
		t.Fatalf("second read must be incremental, got %d", n)
	}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0644); err != nil {
		t.Fatal(err)
	}
}
