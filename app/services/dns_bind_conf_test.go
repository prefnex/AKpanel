package services

import (
	"strings"
	"testing"
)

func TestUpsertBindZoneBlock(t *testing.T) {
	old := `zone "a.com" {
    type master;
    file "/etc/bind/zones/db.a.com";
    allow-transfer { none; };
    allow-update { key "akpanel-acme"; };
    allow-query { any; };
};

zone "sub.b2money.com" {
    type master;
    file "/etc/bind/zones/db.sub.b2money.com";
};

zone "b2money.com" {
    type master;
    file "/etc/bind/zones/db.b2money.com";
    allow-transfer { none; };
};
`
	conf, changed := upsertBindZoneBlock(old, "b2money.com", "/var/lib/bind/zones/db.b2money.com")
	if !changed {
		t.Fatal("expected change")
	}
	if !strings.Contains(conf, `file "/var/lib/bind/zones/db.b2money.com";`) {
		t.Fatalf("journal missing:\n%s", conf)
	}
	if !strings.Contains(conf, `file "/etc/bind/zones/db.sub.b2money.com";`) || strings.Count(conf, `zone "b2money.com"`) != 1 {
		t.Fatalf("other zones touched or duplicated:\n%s", conf)
	}
	if again, ch := upsertBindZoneBlock(conf, "b2money.com", "/var/lib/bind/zones/db.b2money.com"); ch || again != conf {
		t.Fatal("second upsert should be a no-op")
	}
	added, ch := upsertBindZoneBlock(conf, "new.org", "/var/lib/bind/zones/db.new.org")
	if !ch || !strings.Contains(added, `zone "new.org"`) {
		t.Fatal("new zone not added")
	}
	removed, ch := removeBindZoneBlock(added, "a.com")
	if !ch || strings.Contains(removed, `zone "a.com"`) || !strings.Contains(removed, `zone "new.org"`) {
		t.Fatalf("remove failed:\n%s", removed)
	}
}

func TestSOASerial(t *testing.T) {
	dump := "zone loaded\ndemo.akp.test.\t86400\tIN SOA\tns1.akpanel.local. admin.demo.akp.test. 2026112921 3600 1800 604800 86400\ndemo.akp.test.\t86400\tIN NS\tns1.\n"
	if n, ok := soaSerial(dump); !ok || n != 2026112921 {
		t.Fatalf("got %d %v", n, ok)
	}
	if _, ok := soaSerial("no soa here"); ok {
		t.Fatal("expected not found")
	}
}

// An account's certificate is requested before its site row exists; the service
// subdomains must still be part of it (they were left on the server certificate).
func TestSiteServiceHostsForUnsavedUserSite(t *testing.T) {
	hosts := siteServiceHostsFor("b2money.com", "/home/bob/domains/b2money.com/public_html")
	want := map[string]bool{"cpanel.b2money.com": false, "webmail.b2money.com": false}
	for _, h := range hosts {
		if _, ok := want[h]; ok {
			want[h] = true
		}
	}
	for h, seen := range want {
		if !seen {
			t.Fatalf("%s missing from %v", h, hosts)
		}
	}
}
