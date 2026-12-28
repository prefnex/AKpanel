package cwpimport

import (
	"reflect"
	"strings"
	"testing"

	"goravel/app/services"
)

func find(rs []services.DNSRecord, name, typ string) (out []string) {
	for _, r := range rs {
		if r.Name == name && r.Type == typ {
			out = append(out, r.Value)
		}
	}
	return
}

const zoneText = `; Panel generated
$TTL 14400
example.com.      86400      IN      SOA     ns1.old.net.      root.old.net. (
			2024010101 ; serial, today's date + todays
			3600 ; refresh
			7200 ) ; retry
example.com. 86400 IN NS ns1.old.net.
example.com. IN A 192.0.2.10
localhost.example.com. IN A 127.0.0.1
example.com. IN MX 0 example.com.
mail IN CNAME example.com.
www IN CNAME example.com.
ftp IN CNAME example.com.
shop 1h IN A 192.0.2.10
     IN TXT "a;b" "c"
cdn IN A 198.51.100.7
status IN CNAME stats.example.net.
example.com. IN TXT "v=spf1 ip4:192.0.2.10 include:_spf.google.com ~all"
_sip._tcp IN SRV 5 10 5060 sip.example.com.
default._domainkey 14400 IN TXT ( "v=DKIM1; k=rsa; "
	"p=OLD" )
_dmarc IN TXT "v=DMARC1; p=reject"
@ IN CAA 0 issue "letsencrypt.org"
`

func TestZone(t *testing.T) {
	src := parseZone("example.com", zoneText)
	if got := find(src, "shop", "TXT"); !reflect.DeepEqual(got, []string{"a;bc"}) {
		t.Errorf("TXT: %q", got)
	}
	if got := find(src, "_sip._tcp", "SRV"); !reflect.DeepEqual(got, []string{"10 5060 sip.example.com."}) {
		t.Errorf("SRV: %q", got)
	}
	if got := find(src, "@", "CAA"); !reflect.DeepEqual(got, []string{`0 issue "letsencrypt.org"`}) {
		t.Errorf("CAA: %q", got)
	}
	ours := []services.DNSRecord{
		{Name: "@", Type: "A", Value: "203.0.113.5"}, {Name: "www", Type: "CNAME", Value: "example.com"},
		{Name: "ftp", Type: "A", Value: "203.0.113.5"}, {Name: "mail", Type: "A", Value: "203.0.113.5"},
		{Name: "@", Type: "NS", Value: "ns1.new.net."}, {Name: "@", Type: "MX", Value: "mail.example.com.", Priority: 10},
		{Name: "@", Type: "TXT", Value: "v=spf1 +a +mx +ip4:203.0.113.5 ~all"},
		{Name: "_dmarc", Type: "TXT", Value: "v=DMARC1; p=none"}, {Name: "default._domainkey", Type: "TXT", Value: "v=DKIM1; p=NEW"},
	}
	out := mergeZone("example.com", ours, src, map[string]bool{"192.0.2.10": true}, "203.0.113.5")
	for _, c := range []struct {
		name, typ string
		want      []string
	}{
		{"@", "A", []string{"203.0.113.5"}}, {"www", "CNAME", []string{"example.com"}}, {"ftp", "CNAME", nil},
		{"mail", "A", []string{"203.0.113.5"}}, {"mail", "CNAME", nil},
		{"@", "NS", []string{"ns1.new.net."}}, {"@", "MX", []string{"mail.example.com."}},
		{"shop", "A", []string{"203.0.113.5"}}, {"cdn", "A", []string{"198.51.100.7"}},
		{"status", "CNAME", []string{"stats.example.net."}}, {"localhost", "A", nil},
		{"@", "TXT", []string{"v=spf1 ip4:203.0.113.5 include:_spf.google.com ~all"}},
		{"_dmarc", "TXT", []string{"v=DMARC1; p=reject"}}, {"default._domainkey", "TXT", []string{"v=DKIM1; p=NEW"}},
	} {
		if got := find(out, c.name, c.typ); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s: got %q, want %q", c.name, c.typ, got, c.want)
		}
	}
	// A domain whose mail and site are elsewhere keeps that.
	ext := parseZone("example.com", "@ IN A 198.51.100.9\n@ IN MX 1 aspmx.l.google.com.\nwww IN A 198.51.100.9\n")
	out = mergeZone("example.com", ours, ext, map[string]bool{"192.0.2.10": true}, "203.0.113.5")
	if got := find(out, "@", "MX"); !reflect.DeepEqual(got, []string{"aspmx.l.google.com."}) {
		t.Errorf("MX: %q", got)
	}
	if a, c := find(out, "www", "A"), find(out, "www", "CNAME"); !reflect.DeepEqual(a, []string{"198.51.100.9"}) || c != nil {
		t.Errorf("www: %q %q", a, c)
	}
}

func TestBackupLayouts(t *testing.T) {
	for name, want := range map[string]string{
		"public_html/index.php": "", "alice/public_html/index.php": "alice/", "home/alice/public_html/a/public_html/x": "home/alice/",
	} {
		if p, ok := homePrefix(name); !ok || p != want {
			t.Errorf("%s: %q %v", name, p, ok)
		}
	}
	for name, want := range map[string]string{
		"alice/mysql/alice_wp.sql.gz": "alice_wp", "backups/mysql/2025-01-01/alice_wp.sql": "alice_wp", "alice_wp.sql.gz": "alice_wp",
		"home/alice/public_html/mysql/alice_wp.sql": "", "mysql/bob_wp.sql": "", "alice/docs/alice_wp.sql": "",
	} {
		if got := dumpIn(name, "alice"); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	d, u, rest := mailIn("alice/vmail/Example.com/info/cur/1:2,S")
	if d != "example.com" || u != "info" || rest != "cur/1:2,S" {
		t.Errorf("mail: %q %q %q", d, u, rest)
	}
}

func TestMapHome(t *testing.T) {
	j := &job{st: &State{Username: "alice", MainDomain: "example.com"}}
	for in, want := range map[string]string{
		"./public_html/a.php": "domains/example.com/public_html/a.php", "public_html": "domains/example.com/public_html",
		"addon.com/x": "addon.com/x", "public_html2/x": "public_html2/x", "backups/x": "", "../etc/passwd": "etc/passwd", ".": "",
	} {
		if got, _ := j.mapHome(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"/home/alice/public_html/shop/": "domains/example.com/public_html/shop", "/home/alice/addon.com": "addon.com",
		"/home/bob/x": "", "/home/alice": "", "/home/alice/../bob": "", "": "",
	} {
		if got := j.docroot(in); got != want {
			t.Errorf("docroot %s: %q", in, got)
		}
	}
}

func TestCron(t *testing.T) {
	jobs, skipped := parseCrontab("MAILTO=\"\"\n# x\n*/5 * * * * /usr/local/bin/php /home/a/x.php  a  b\n@daily  date +\\%F\n@reboot /bin/x\nbad\n")
	if len(jobs) != 2 || len(skipped) != 2 || jobs[0].Command != "/usr/local/bin/php /home/a/x.php  a  b" || jobs[1].Command != "date +%F" {
		t.Fatalf("%+v %q", jobs, skipped)
	}
	has74 := func(v string) bool { return v == "7.4" }
	for in, want := range map[string]string{
		"/usr/local/bin/php a": "/usr/bin/php a", "/opt/alt/php-fpm74/usr/bin/php -q a": "/usr/bin/php7.4 -q a",
		"/opt/alt/php56/usr/bin/php a": "/usr/bin/php a", "/usr/local/bin/phpunit a": "/usr/local/bin/phpunit a",
	} {
		if got, _ := cronCommand(in, has74); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestSiteConfig(t *testing.T) {
	wp := "<?php\n// define('DB_NAME', 'no');\ndefine('DB_NAME', 'a_wp');\ndefine( \"DB_USER\", \"a_u\" );\ndefine('DB_PASSWORD', 'p\\'q#1');\n"
	if d := readSiteDB("wp-config.php", wp); d != (siteDB{"a_wp", "a_u", "p'q#1"}) {
		t.Errorf("%+v", d)
	}
	if d := readSiteDB(".env", "DB_DATABASE=a_l\nDB_USERNAME=a_u\nDB_PASSWORD=\"x y#z\"\n"); d != (siteDB{"a_l", "a_u", "x y#z"}) {
		t.Errorf("%+v", d)
	}
	if d := readSiteDB("configuration.php", "class JConfig {\n\tpublic $user = 'a_u';\n\tpublic $password = 'pw';\n\tpublic $db = 'a_j';\n"); d != (siteDB{"a_j", "a_u", "pw"}) {
		t.Errorf("%+v", d)
	}
}

func TestTable(t *testing.T) {
	rows := parseTable("User\tDb\tNote\nalice\talice\\\\_wp\tNULL\n")
	if len(rows) != 1 || rows[0].get("username", "user") != "alice" || rows[0].get("db") != `alice\_wp` || rows[0].get("note") != "" {
		t.Errorf("%+v", rows)
	}
	inv := &inventory{
		domains: []row{{"domain": "Addon.com", "user": "alice", "path": "/home/alice/addon.com"}, {"domain": "x.com", "user": "bob"}},
		subs:    []row{{"subdomain": "blog", "domain": "example.com", "user": "alice", "path": "/home/alice/public_html/blog"}},
	}
	got := inv.sites("alice")
	if len(got) != 2 || got[0].Domain != "addon.com" || got[1].Domain != "blog.example.com" || got[1].Label != "blog" {
		t.Errorf("%+v", got)
	}
	if shq("a'b") != `'a'\''b'` || strings.Contains(shq("$(x)"), `"`) {
		t.Error("shell quoting")
	}
}
