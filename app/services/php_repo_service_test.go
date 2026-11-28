package services

import (
	"os"
	"strings"
	"testing"
)

func TestParseAptPolicy(t *testing.T) {
	out := `php8.3-fpm:
  Installed: (none)
  Candidate: 8.3.20-1+ubuntu26.04.1+deb.sury.org+1
  Version table:
     8.3.20-1+ubuntu26.04.1+deb.sury.org+1 500
        500 https://ppa.launchpadcontent.net/ondrej/php/ubuntu resolute/main amd64 Packages
php8.3-common:
  Installed: (none)
  Candidate: (none)
  Version table:
`
	res := map[string]bool{"php8.3-fpm": false, "php8.3-common": false, "php7.4-fpm": false}
	parseAptPolicy(out, res)
	if !res["php8.3-fpm"] {
		t.Fatal("php8.3-fpm should be available")
	}
	if res["php8.3-common"] {
		t.Fatal("php8.3-common has no candidate")
	}
	if res["php7.4-fpm"] {
		t.Fatal("unknown package must not be available")
	}
}

func TestParseOSRelease(t *testing.T) {
	cases := []struct {
		name, content, family, codename string
	}{
		{"ubuntu 26.04", "PRETTY_NAME=\"Ubuntu 26.04.1 LTS\"\nID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"26.04\"\nVERSION_CODENAME=resolute\nUBUNTU_CODENAME=resolute\n", "ubuntu", "resolute"},
		{"ubuntu 22.04", "ID=ubuntu\nVERSION_CODENAME=jammy\n", "ubuntu", "jammy"},
		{"mint 22", "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nVERSION_CODENAME=wilma\nUBUNTU_CODENAME=noble\n", "ubuntu", "noble"},
		{"pop", "ID=pop\nID_LIKE=\"ubuntu debian\"\nVERSION_CODENAME=noble\nUBUNTU_CODENAME=noble\n", "ubuntu", "noble"},
		{"debian 13", "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n", "debian", "trixie"},
		{"debian testing", "ID=debian\nVERSION_CODENAME=forky\n", "debian", "forky"},
		{"lmde", "ID=linuxmint\nID_LIKE=debian\nVERSION_CODENAME=gigi\nDEBIAN_CODENAME=trixie\n", "debian", "trixie"},
		{"fedora", "ID=fedora\nVERSION_ID=41\n", "", ""},
		{"empty", "", "", ""},
	}
	for _, c := range cases {
		got := parseOSRelease(c.content)
		if got.Family != c.family || got.Codename != c.codename {
			t.Errorf("%s: got %s/%s, want %s/%s", c.name, got.Family, got.Codename, c.family, c.codename)
		}
	}
}

func TestParseRepoPHPVersions(t *testing.T) {
	idx := "Package: php8.3-fpm\nVersion: 8.3.1\n\nPackage: php8.3-fpm\nVersion: 8.3.0\n\nPackage: php7.4-fpm\n\nPackage: php8.10-fpm\n\nPackage: php-fpm\n\nPackage: php8.4-fpm-dbgsym\n\nPackage: php8.5-cli\n"
	got := strings.Join(parseRepoPHPVersions(idx), " ")
	if got != "8.10 8.3 7.4" {
		t.Fatalf("got %q", got)
	}
	if len(parseRepoPHPVersions("")) != 0 {
		t.Fatal("empty index must give no versions")
	}
}

func TestParseDistroPHP(t *testing.T) {
	out := "php-fpm\n  Depends: php8.5-fpm\n"
	if v := parseDistroPHP(out); v != "8.5" {
		t.Fatalf("got %q", v)
	}
	if v := parseDistroPHP(""); v != "" {
		t.Fatalf("got %q", v)
	}
}

func TestLegacyRepoFile(t *testing.T) {
	cases := []struct {
		name, content string
		want          bool
	}{
		{"akpanel-php.list", "deb [signed-by=/etc/apt/keyrings/akpanel-php.gpg] https://packages.sury.org/php resolute main", false},
		{"ondrej-ubuntu-php-noble.sources", "Types: deb\nURIs: https://ppa.launchpadcontent.net/ondrej/php/ubuntu/\n", true},
		{"php.list", "deb [signed-by=/usr/share/keyrings/debsuryorg-archive-keyring.gpg] https://packages.sury.org/php/ trixie main", true},
		{"sury-php.list", "", true},
		{"docker.list", "deb https://download.docker.com/linux/ubuntu noble stable", false},
		{"old.list", "deb http://ppa.launchpad.net/ondrej/php/ubuntu focal main", true},
		{"nginx.list", "deb https://packages.sury.org/nginx/ noble main", false},
		{"sury-nginx.list", "deb https://packages.sury.org/nginx/ noble main", false},
		{"ondrej-ubuntu-nginx-noble.sources", "URIs: https://ppa.launchpadcontent.net/ondrej/nginx/ubuntu/", false},
	}
	for _, c := range cases {
		if got := legacyRepoFile(c.name, c.content); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestCommentLegacyLines(t *testing.T) {
	in := "deb http://archive.ubuntu.com/ubuntu noble main\ndeb http://ppa.launchpad.net/ondrej/php/ubuntu noble main\n# deb http://ppa.launchpad.net/ondrej/php/ubuntu noble main\n"
	out, changed := commentLegacyLines(in)
	if !changed {
		t.Fatal("expected a change")
	}
	lines := strings.Split(out, "\n")
	if lines[0] != "deb http://archive.ubuntu.com/ubuntu noble main" {
		t.Fatalf("archive line touched: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "# disabled by AKpanel") {
		t.Fatalf("ppa line not disabled: %q", lines[1])
	}
	if lines[2] != "# deb http://ppa.launchpad.net/ondrej/php/ubuntu noble main" {
		t.Fatalf("comment touched: %q", lines[2])
	}
	if _, again := commentLegacyLines(out); again {
		t.Fatal("must be idempotent")
	}
}

// Live check against packages.sury.org; run with AKPANEL_NET_TESTS=1.
func TestProbeSuryLive(t *testing.T) {
	if os.Getenv("AKPANEL_NET_TESTS") == "" {
		t.Skip("set AKPANEL_NET_TESTS=1")
	}
	for _, c := range []string{"jammy", "noble", "resolute", "bookworm", "trixie"} {
		v, err := probeSury(c, "amd64")
		if err != nil || len(v) == 0 {
			t.Errorf("%s: %v %v", c, v, err)
			continue
		}
		t.Logf("%s: %v", c, v)
	}
	for _, c := range []string{"questing", "forky", "doesnotexist"} {
		v, err := probeSury(c, "amd64")
		if err != nil || len(v) != 0 {
			t.Errorf("%s should be unsupported: %v %v", c, v, err)
		}
	}
}

func TestClassifySuryUpdate(t *testing.T) {
	cases := map[string]string{
		"Hit:1 http://archive.ubuntu.com/ubuntu resolute InRelease\nGet:4 https://packages.sury.org/php resolute InRelease\n":                                                                                                                    "ok",
		"Err:6 https://packages.sury.org/php resolute/main amd64 Packages\nE: Failed to fetch https://packages.sury.org/php/dists/resolute/main/binary-amd64/Packages.gz  File has unexpected size (441705 != 433529). Mirror sync in progress?": "transient",
		"Err:4 https://packages.sury.org/php noble InRelease\n  The following signatures couldn't be verified because the public key is not available: NO_PUBKEY B188E2B695BD4743\nW: GPG error: https://packages.sury.org/php noble InRelease":  "bad",
		"E: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/noble/InRelease":                                                                                                                                                              "ok",
	}
	for out, want := range cases {
		if got := classifySuryUpdate(out); got != want {
			t.Errorf("%q: got %s want %s", out[:40], got, want)
		}
	}
}

// Real run inside a disposable Ubuntu/Debian container as root (see
// tests/installer/panel_repo_test.sh). Never run on a real server or a dev machine.
func TestEnsurePHPRepositoryContainer(t *testing.T) {
	if os.Getenv("AKPANEL_CONTAINER_TESTS") == "" {
		t.Skip("container-only test")
	}
	p := NewPHPManagerService()
	var logs []string
	st := p.EnsurePHPRepository(func(s string) { logs = append(logs, s) })
	for _, l := range logs {
		t.Log(l)
	}
	t.Logf("status: source=%s supported=%v migrated=%v installable=%v msg=%s", st.Source, st.Supported, st.Migrated, st.Installable, st.Message)
	want := os.Getenv("EXPECT")
	switch want {
	case "sury":
		if st.Source != "sury" || !st.Supported || len(st.RepoVersions) == 0 {
			t.Fatalf("expected sury, got %+v", st)
		}
		b, _ := os.ReadFile(phpRepoList)
		if !strings.Contains(string(b), suryBase+" "+st.OS.Codename+" main") {
			t.Fatalf("bad list: %q", b)
		}
	case "distro":
		if st.Source != "distro" {
			t.Fatalf("expected distro, got %+v", st)
		}
		if _, err := os.Stat(phpRepoList); err == nil {
			t.Fatal("list must be removed on unsupported release")
		}
	}
	if os.Getenv("LEGACY") != "" && !st.Migrated {
		t.Fatal("legacy entries should have been migrated")
	}
	entries, _ := os.ReadDir(aptSourcesDir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "ondrej") || e.Name() == "php.list" {
			t.Fatalf("legacy entry left: %s", e.Name())
		}
	}
	if _, err := os.Stat(phpRepoStateFile); err != nil {
		t.Fatal("status file not written")
	}
	got := p.GetPHPRepoStatus()
	if got.Source != st.Source || got.CheckedAt.IsZero() {
		t.Fatalf("saved status mismatch: %+v", got)
	}
	// Second run must be a no-op migration-wise and keep the same source.
	st2 := p.EnsurePHPRepository(nil)
	if st2.Source != st.Source || st2.Migrated {
		t.Fatalf("second run changed things: %+v", st2)
	}
}
