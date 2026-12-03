package services

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNormalizeGeoToken(t *testing.T) {
	for in, want := range map[string]string{"continent:eu": "continent:EU", " country:eg ": "country:EG", "Country:US": "country:US"} {
		if got, err := normalizeGeoToken(in); err != nil || got != want {
			t.Fatalf("%q: got %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"EU", "continent:XX", "country:ZZ", "city:Cairo", ""} {
		if _, err := normalizeGeoToken(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestRuleCovers(t *testing.T) {
	cases := []struct {
		rule, view string
		want       bool
	}{
		{"continent:AF", "country:EG", true},
		{"continent:EU", "country:EG", false},
		{"country:EG", "country:EG", true},
		{"country:EG", "continent:AF", false},
		{"continent:EU", "continent:EU", true},
	}
	for _, c := range cases {
		if ruleCovers(c.rule, c.view) != c.want {
			t.Fatalf("%s covers %s: want %v", c.rule, c.view, c.want)
		}
	}
	if len(countryContinent) < 240 {
		t.Fatalf("country table too short: %d", len(countryContinent))
	}
}

func TestGeoRecords(t *testing.T) {
	recs := []DNSRecord{
		{Name: "@", Type: "A", Value: "1.1.1.1"},
		{Name: "www", Type: "CNAME", Value: "shop.com."},
		{Name: "mail", Type: "A", Value: "1.1.1.9"},
		{Name: "@", Type: "MX", Value: "mail.shop.com.", Priority: 10},
	}
	out := geoRecords(recs, "shop.com", []string{"2.2.2.2", "3.3.3.3"})
	var a []string
	for _, r := range out {
		if r.Type == "A" {
			a = append(a, r.Name+"="+r.Value)
		}
	}
	if strings.Join(a, ",") != "mail=1.1.1.9,@=2.2.2.2,@=3.3.3.3" {
		t.Fatalf("A records: %v", a)
	}
	if len(out) != 5 {
		t.Fatalf("records: %+v", out)
	}
}

func TestRenderGeoConf(t *testing.T) {
	p := GeoDNSPlan{Views: []GeoDNSView{
		{Name: "akp-geo-country-eg", Match: "country EG", Zones: map[string]string{"shop.com": "x"}},
		{Name: "akp-geo-continent-eu", Match: "continent EU", Zones: map[string]string{"shop.com": "y"}},
	}}
	c := renderGeoConf(p, []string{"10.0.0.2"}, []string{"other.org", "shop.com"})
	for _, want := range []string{
		"acl akp-geo-country-eg { geoip country EG; };",
		`match-clients { 127.0.0.0/8; ::1; 10.0.0.2; !akp-geo-country-eg; !akp-geo-continent-eu; any; };`,
		`zone "other.org" { in-view "akp-default"; };`,
		`file "/var/lib/bind/akpanel-geo/akp-geo-country-eg/db.shop.com"`,
	} {
		if !strings.Contains(c, want) {
			t.Fatalf("missing %q in\n%s", want, c)
		}
	}
	if strings.Index(c, `view "akp-default"`) > strings.Index(c, `view "akp-geo-country-eg"`) {
		t.Fatal("the default view must come first (in-view)")
	}
	if strings.Contains(c, `zone "shop.com" { in-view`) {
		t.Fatal("a view's own zone must not also be in-view")
	}
}

func TestGeoPlanFrom(t *testing.T) {
	g := HAGroup{ID: "g1", Status: "ready", Domains: []string{"shop.com"}, Entry: HAEntry{Mode: "geodns", Rules: []GeoRule{
		{Match: []string{"continent:AF", "continent:EU"}, Region: "Germany"},
		{Match: []string{"country:US"}, Region: "USA"},
	}}}
	health := map[string]HAGroupHealth{"g1": {Serving: []string{"1.1.1.1", "2.2.2.2"}, Regions: map[string][]string{"germany": {"1.1.1.1"}, "usa": {"2.2.2.2"}}}}
	zt := func(d string, ips []string) (string, bool) { return d + "=" + strings.Join(ips, ","), true }
	p := geoPlanFrom([]HAGroup{g}, health, zt)
	if p == nil || len(p.Views) != 3 {
		t.Fatalf("views: %+v", p)
	}
	if p.Views[0].Name != "akp-geo-country-us" || p.Views[0].Zones["shop.com"] != "shop.com=2.2.2.2" {
		t.Fatalf("countries first: %+v", p.Views[0])
	}
	if p.Views[1].Match != "continent AF" || p.Views[1].Zones["shop.com"] != "shop.com=1.1.1.1" {
		t.Fatalf("africa: %+v", p.Views[1])
	}
	// Germany down: its locations fall back to the default answer, so only the US view stays.
	health["g1"] = HAGroupHealth{Serving: []string{"2.2.2.2"}, Regions: map[string][]string{"usa": {"2.2.2.2"}}}
	if p := geoPlanFrom([]HAGroup{g}, health, zt); p != nil {
		t.Fatalf("a view equal to the default answer must be dropped: %+v", p)
	}
	g.Status = "draft"
	if geoPlanFrom([]HAGroup{g}, health, zt) != nil {
		t.Fatal("a draft group must not be served")
	}
}

// TestGeoDNSLive runs against a real BIND (root, inside a throwaway container):
// AKP_GEO_LIVE=enable|disable.
func TestGeoDNSLive(t *testing.T) {
	mode := os.Getenv("AKP_GEO_LIVE")
	if mode == "" {
		t.Skip("set AKP_GEO_LIVE to run against a real named")
	}
	check := func() {
		if out, err := exec.Command("named-checkconf", "-z").CombinedOutput(); err != nil {
			t.Fatalf("named-checkconf: %s", out)
		}
	}
	if mode == "disable" {
		if _, err := prepareGeoDNS(nil, nil); err != nil {
			t.Fatal(err)
		}
		check()
		if geoViewsActive() {
			t.Fatal("still active")
		}
		return
	}
	cp := ClusterDNSPlan{Key: strings.Repeat("QUJD", 11), Peers: []string{"10.9.9.9"}, Catalog: map[string]string{"sec.test": "10.9.9.9"}}
	_ = os.WriteFile(clusterDNSKeysConf, []byte(renderClusterDNSKeys(cp)), 0o640)
	body, _ := renderClusterDNSConf(cp, map[string]bool{})
	_ = os.WriteFile(clusterDNSConf, []byte(body), 0o640)
	if _, err := setClusterKeysInclude(true); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureClusterInclude(true); err != nil {
		t.Fatal(err)
	}
	zone := func(ip string) string {
		return "$TTL 60\n@ IN SOA ns1.shop.test. admin.shop.test. ( 1 3600 1800 604800 60 )\n@ IN NS ns1.shop.test.\nns1 IN A 192.0.2.1\n@ IN A " + ip + "\nwww IN A " + ip + "\n"
	}
	plan := &GeoDNSPlan{Views: []GeoDNSView{
		{Name: geoViewName("country:EG"), Match: "country EG", Zones: map[string]string{"shop.test": zone("198.51.100.20")}},
		{Name: geoViewName("continent:EU"), Match: "continent EU", Zones: map[string]string{"shop.test": zone("198.51.100.30")}},
	}}
	if _, err := prepareGeoDNS(plan, cp.Peers); err != nil {
		t.Fatal(err)
	}
	check()
	if !geoViewsActive() {
		t.Fatal("views not active")
	}
	_ = restartNamed()
	if err := rndc("reconfig"); err != nil {
		t.Fatal(err)
	}
	if err := rndc("freeze", "shop.test"); err != nil {
		t.Fatal(err)
	}
	if err := rndc("thaw", "shop.test"); err != nil {
		t.Fatal(err)
	}
	// A zone added after the views were written is listed in every view.
	b, _ := os.ReadFile(namedLocalConf)
	_ = os.WriteFile(namedLocalConf, append(b, []byte(bindZoneBlock("late.test", "/var/lib/bind/zones/db.late.test"))...), 0o644)
	refreshGeoViews()
	check()
	c, _ := os.ReadFile(geoConfPath)
	if strings.Count(string(c), `zone "late.test" { in-view`) != 2 {
		t.Fatalf("late.test not in every view:\n%s", c)
	}
	if err := rndc("reconfig"); err != nil {
		t.Fatal(err)
	}
}

func TestDNSPlanFor(t *testing.T) {
	all := []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"}
	cat := map[string]string{"a.com": "2.2.2.2"}
	geo := &GeoDNSPlan{}
	// Every server answers.
	p := dnsPlanFor("2.2.2.2", "k", all, nil, cat, geo)
	if p.Hidden || len(p.Catalog) != 1 || strings.Join(p.Peers, ",") != "1.1.1.1,3.3.3.3" || p.Geo == nil {
		t.Fatalf("default: %+v", p)
	}
	// 1.1.1.1 is the only DNS server: it serves everything, the others are hidden primaries.
	ded := []string{"1.1.1.1"}
	if p := dnsPlanFor("1.1.1.1", "k", all, ded, cat, geo); p.Hidden || len(p.Catalog) != 1 || len(p.Peers) != 2 || p.Geo == nil {
		t.Fatalf("dns server: %+v", p)
	}
	p = dnsPlanFor("2.2.2.2", "k", all, ded, cat, geo)
	if !p.Hidden || len(p.Catalog) != 0 || strings.Join(p.Peers, ",") != "1.1.1.1" || p.Geo != nil {
		t.Fatalf("hidden: %+v", p)
	}
}

func TestValidGeoPlan(t *testing.T) {
	ok := &GeoDNSPlan{Views: []GeoDNSView{{Name: "akp-geo-country-eg", Match: "country EG", Zones: map[string]string{"shop.com": "x"}}}}
	if err := validGeoPlan(ok, []string{"10.0.0.2"}); err != nil {
		t.Fatal(err)
	}
	bad := []GeoDNSView{
		{Name: "../../etc", Match: "country EG"},
		{Name: "akp-geo-country-eg", Match: "country EG; }; include \"/etc/shadow\""},
		{Name: "akp-geo-country-eg", Match: "country EG", Zones: map[string]string{"../x": ""}},
	}
	for _, v := range bad {
		if validGeoPlan(&GeoDNSPlan{Views: []GeoDNSView{v}}, nil) == nil {
			t.Fatalf("accepted %+v", v)
		}
	}
	if validGeoPlan(ok, []string{"1.2.3.4; }"}) == nil {
		t.Fatal("accepted a bad peer")
	}
}
