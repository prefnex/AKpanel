package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"goravel/app/domain"
	"goravel/app/templates"
)

func TestHtaccessListFitsApacheLimit(t *testing.T) {
	n := len(htaccessCore)
	for _, m := range htaccessByModule {
		n += len(strings.Fields(m.directives))
	}
	if n > maxOverrideList {
		t.Fatalf("%d directives; Apache silently ignores all after %d", n, maxOverrideList)
	}
	list := " " + strings.ToLower(strings.Join(htaccessCore, " ")) + " "
	for _, bad := range []string{"options", "sethandler", "addhandler", "action", "luahookfixups", "allowoverride", "fcgidwrapper"} {
		if strings.Contains(list, " "+bad+" ") {
			t.Errorf("%s must not be allowed in .htaccess", bad)
		}
	}
}

func TestSiteTemplatesIsolateAccounts(t *testing.T) {
	v := siteView{Mode: domain.ModeNginxApache, Domain: "a.test", Root: "/home/alice/domains/a.test/public_html", Owner: "alice",
		SiteType: "php", Handler: "fpm", PHPSocket: "unix:/run/php/php8.3-fpm-alice.sock", AccountHome: "/home/alice",
		Overrides: `"Header"`, ApacheGuard: apacheGuardPath, NginxOrigin: true}
	ng, err := templates.Render("nginx", "site.conf.tmpl", v)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ng, "disable_symlinks if_not_owner from=/home/alice;"); n != 2 {
		t.Errorf("nginx: want the link check in the public and the Varnish origin server, got %d", n)
	}
	for _, ext := range []string{"|pdf", "|zip", "|txt", "|png", "|jpg", "|mp4"} {
		proxied := v
		proxied.Upstream, proxied.NginxOrigin = "apache", false
		if out, err := templates.Render("nginx", "site.conf.tmpl", proxied); err != nil || strings.Contains(out, ext) || !strings.Contains(out, "location @apache") {
			t.Errorf("%s served by nginx past .htaccess (%v)", ext, err)
		}
	}
	ap, err := templates.Render("apache", "site.conf.tmpl", v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ap, "FollowSymLinks") || strings.Contains(ap, "AllowOverride All") || !strings.Contains(ap, "LuaHookFixups "+apacheGuardPath) {
		t.Errorf("apache vhost of an account is not restricted:\n%s", ap)
	}
	if !strings.Contains(ap, `<LocationMatch "/\.(ht|git`) {
		t.Error("apache serves the contents of .git")
	}
	v.AccountHome = ""
	if ap, _ = templates.Render("apache", "site.conf.tmpl", v); !strings.Contains(ap, "AllowOverride All") {
		t.Error("root sites keep the full .htaccess")
	}
}

func TestClientDocrootRejects(t *testing.T) {
	for _, bad := range []string{"/home/bob/../../etc", "../../etc", "/home/bob", "/home/bobby/x", "/etc", "a b", "x; } server {", "a\nb", "a$b", `a"b`, "a#b", ".ssh/x", "%{HOST}"} {
		if got, err := clientDocroot("bob", "b.test", bad); err == nil {
			t.Errorf("%q accepted as %s", bad, got)
		}
	}
	for in, want := range map[string]string{"": "/home/bob/domains/b.test/public_html", "app/public": "/home/bob/app/public", "/home/bob/x_1-y.z": "/home/bob/x_1-y.z", "موقع/public": "/home/bob/موقع/public"} {
		if got, err := clientDocroot("bob", "b.test", in); err != nil || got != want {
			t.Errorf("%q: %s %v", in, got, err)
		}
	}
}

func TestDomainConflict(t *testing.T) {
	owners := map[string]string{"alice.com": "alice", "shop.bob.com": "bob", "x.carol.org": "carol", "server.net": "root"}
	for _, bad := range []string{"www.alice.com", "a.b.alice.com", "carol.org", "gmail.com", "mail.gmail.com", "co.uk", "com.eg", "a.server.net"} {
		if domainConflict("bob", bad, owners) == nil {
			t.Errorf("%s allowed", bad)
		}
	}
	for _, ok := range []string{"bob.com", "a.bob.com", "notalice.com", "bob.co.uk", "bob.github.io"} {
		if err := domainConflict("bob", ok, owners); err != nil {
			t.Error(err)
		}
	}
}

func TestAccountNames(t *testing.T) {
	for in, want := range map[string]string{"dev": "bob_dev", "bob_dev": "bob_dev", "alice_bob_x": "bob_alice_bob_x"} {
		if got, err := ftpAccountName("bob", in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	for _, bad := range []string{"a:b", "a\nroot", "a b", "../x", "bob_", "-m"} {
		if _, err := ftpAccountName("bob", bad); err == nil {
			t.Errorf("ftp %q accepted", bad)
		}
	}
	for _, ok := range []string{"info", "a.b", "a+b", "a_b", "x", "first-last"} {
		if !mailboxLocalRe.MatchString(ok) {
			t.Errorf("mailbox %q refused", ok)
		}
	}
	for _, bad := range []string{"..", ".", "../x", "a/b", "a:b", "a b", "a\nb", "a,b", "-x", ""} {
		if mailboxLocalRe.MatchString(bad) {
			t.Errorf("mailbox %q accepted", bad)
		}
	}
	for _, bad := range []string{"a b.com", "a;b", "../x", "a..b", "a/b", "", "a\nb"} {
		if safeConfigHost(bad) {
			t.Errorf("host %q accepted", bad)
		}
	}
}

func TestOpenBeneathRefusesLinks(t *testing.T) {
	base, out := t.TempDir(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(out, "secret"), []byte("s"), 0600))
	must(os.MkdirAll(filepath.Join(base, "d"), 0755))
	must(os.WriteFile(filepath.Join(base, "d", "f"), []byte("ok"), 0600))
	must(os.Symlink(out, filepath.Join(base, "dir")))
	must(os.Symlink(filepath.Join(out, "secret"), filepath.Join(base, "file")))
	for _, bad := range []string{"dir/secret", "file", "dir"} {
		if f, err := openBeneath(base, bad, unix.O_RDONLY, 0); err == nil {
			f.Close()
			t.Errorf("%s followed a link", bad)
		}
	}
	f, err := openBeneath(base, "d/f", unix.O_RDONLY, 0)
	must(err)
	f.Close()

	// Ownership walks change the link itself at most, never what it points to.
	must(os.Chmod(filepath.Join(out, "secret"), 0600))
	must(chownTree(base, "", os.Getuid(), os.Getgid()))
	must(fixTreeOwnership(base, base, os.Getuid(), os.Getgid()))
	if fi, _ := os.Stat(filepath.Join(out, "secret")); fi.Mode().Perm() != 0600 {
		t.Errorf("mode of a file outside changed to %v", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Join(base, "d", "f")); fi.Mode().Perm() != 0644 {
		t.Errorf("own file not repaired: %v", fi.Mode())
	}
	if err := WriteWelcomeIndex(filepath.Join(base, "file"), "x", "y"); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "secret")); string(b) != "s" {
		t.Error("welcome page written through a link")
	}
}
