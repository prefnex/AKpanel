package services

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// GeoDNS for high-availability groups. A group whose entry is "geodns" has rules such as
// "visitors from Africa and Europe → the members in Germany". Every server of the cluster
// answers the group's domains differently by the asker's location, with BIND views:
//
//   - a GeoIP country database sits on each server (/usr/share/GeoIP, DB-IP's free
//     "IP to Country Lite", CC BY 4.0, refreshed monthly); named matches clients with
//     `geoip country XX` / `geoip continent XX` ACLs — a local lookup, no outside call;
//   - the view "akp-default" holds every zone as before (named.conf.local and the
//     cluster's secondaries) and answers everyone no geo view takes: the server itself,
//     the cluster's servers (zone transfers, NOTIFY) and visitors matching no rule;
//   - one view per location (countries before continents) holds a copy of each geo
//     group's zones with the A records of @ and www pointed at the healthy members the
//     rule names, and every other zone through `in-view "akp-default"`.
//
// The primary builds the copies (it masters the groups' zones) from the last health
// round and ships them with the DNS plan (cluster_dns.go), so every nameserver answers
// the same. A location whose members are all down falls back to the default answer.

const (
	namedConfPath      = "/etc/bind/named.conf"
	namedDefaultZones  = "/etc/bind/named.conf.default-zones"
	clusterDNSKeysConf = "/etc/bind/named.conf.akpanel-cluster-keys"
	geoConfPath        = "/etc/bind/named.conf.akpanel-geo"
	geoZonesDir        = "/var/lib/bind/akpanel-geo"
	geoPlanPath        = "/etc/akpanel/geodns_plan.json"
	geoIPDir           = "/usr/share/GeoIP" // named's default GeoIP2 directory (and AppArmor allows it)
	geoIPMarker        = geoIPDir + "/.akpanel-dbip"
	geoDefaultView     = "akp-default"
	geoIPMaxAge        = 35 * 24 * time.Hour
)

var (
	includeLocal        = `include "` + namedLocalConf + `";`
	includeDefaultZones = `include "` + namedDefaultZones + `";`
	includeGeo          = `include "` + geoConfPath + `";`
	includeClusterKeys  = `include "` + clusterDNSKeysConf + `";`
)

// GeoRule sends visitors matching any of Match to the group's members in Region.
// Match entries are "continent:EU" or "country:EG".
type GeoRule struct {
	Match  []string `json:"match"`
	Region string   `json:"region"`
}

// GeoDNSView is one location's view: its zones (zone → zone file) differ from the default.
type GeoDNSView struct {
	Name  string            `json:"name"`
	Match string            `json:"match"` // "country EG" | "continent EU"
	Zones map[string]string `json:"zones"`
}

// GeoDNSPlan is what every server needs to answer by location.
type GeoDNSPlan struct {
	Views []GeoDNSView `json:"views"`
}

// GeoDNSStatus is shown on the Network page.
type GeoDNSStatus struct {
	Active    bool   `json:"active"`
	Views     int    `json:"views"`
	Database  string `json:"database"` // file in use, "" when none
	Updated   int64  `json:"updated"`  // database file time
	LastError string `json:"last_error,omitempty"`
}

var (
	geoMu      sync.Mutex
	geoLastErr string
)

// ── Locations ────────────────────────────────────────────────────────────────

// Continent codes as GeoIP databases use them, and the countries in each.
var geoContinents = map[string]string{
	"AF": "DZ AO BJ BW BF BI CV CM CF TD KM CD CG CI DJ EG GQ ER SZ ET GA GM GH GN GW KE LS LR LY MG MW ML MR MU YT MA MZ NA NE NG RE RW SH ST SN SC SL SO ZA SS SD TZ TG TN UG EH ZM ZW",
	"AN": "AQ BV GS HM TF",
	"AS": "AF AM AZ BH BD BT BN KH CN GE HK IN ID IR IQ IL JP JO KZ KW KG LA LB MO MY MV MN MM NP KP OM PK PS PH QA SA SG KR LK SY TW TJ TH TL TR TM AE UZ VN YE IO CX CC",
	"EU": "AL AD AT BY BE BA BG HR CY CZ DK EE FO FI FR DE GI GR GG HU IS IE IM IT JE XK LV LI LT LU MT MD MC ME NL MK NO PL PT RO RU SM RS SK SI ES SJ SE CH UA GB VA AX",
	"NA": "AI AG AW BS BB BZ BM BQ VG CA KY CR CU CW DM DO SV GL GD GP GT HT HN JM MQ MX MS NI PA PR BL KN LC MF PM VC SX TT TC US VI UM",
	"OC": "AS AU CK FJ PF GU KI MH FM NR NC NZ NU NF MP PW PG PN WS SB TK TO TV VU WF",
	"SA": "AR BO BR CL CO EC FK GF GY PY PE SR UY VE",
}

var countryContinent = func() map[string]string {
	m := map[string]string{}
	for c, list := range geoContinents {
		for _, cc := range strings.Fields(list) {
			m[cc] = c
		}
	}
	return m
}()

// normalizeGeoToken checks and normalizes "continent:eu" / "country:eg".
func normalizeGeoToken(t string) (string, error) {
	kind, code, ok := strings.Cut(strings.TrimSpace(t), ":")
	code = strings.ToUpper(strings.TrimSpace(code))
	switch strings.ToLower(kind) {
	case "continent":
		if _, known := geoContinents[code]; ok && known {
			return "continent:" + code, nil
		}
	case "country":
		if _, known := countryContinent[code]; ok && known {
			return "country:" + code, nil
		}
	}
	return "", fmt.Errorf("%q is not a continent (AF, AN, AS, EU, NA, OC, SA) or a country code", t)
}

// ruleCovers reports whether a rule token takes the visitors of a view token.
func ruleCovers(rule, view string) bool {
	if rule == view {
		return true
	}
	if strings.HasPrefix(rule, "continent:") && strings.HasPrefix(view, "country:") {
		return countryContinent[strings.TrimPrefix(view, "country:")] == strings.TrimPrefix(rule, "continent:")
	}
	return false
}

func geoViewName(token string) string {
	kind, code, _ := strings.Cut(token, ":")
	return "akp-geo-" + kind + "-" + strings.ToLower(code)
}

// ── Primary: the plan ───────────────────────────────────────────────────────

var exportedAtRe = regexp.MustCompile(`(?m)^; Exported at:.*\n`)

// buildGeoDNSPlan computes every location's view from the geo groups and their last
// health round. It returns nil when no built group uses GeoDNS.
func buildGeoDNSPlan() *GeoDNSPlan {
	dns := NewDNSService()
	settings := dns.GetSettings()
	return geoPlanFrom(readHAGroups(), GetHAHealth(), func(d string, ips []string) (string, bool) {
		z, err := dns.GetZone(d)
		if err != nil || z == nil {
			return "", false
		}
		zc := *z
		zc.Records = geoRecords(z.Records, d, ips)
		return exportedAtRe.ReplaceAllString(dns.exportZoneFileDirect(&zc, settings), ""), true
	})
}

// geoPlanFrom builds the views: one per location named in a rule (countries before
// continents, as named takes the first view that matches). In each, a geo group's zones
// answer with the healthy members of the first rule covering that location; a group
// with no covering rule, or whose region is down, keeps the default answer (in-view).
func geoPlanFrom(all []HAGroup, hl map[string]HAGroupHealth, zoneText func(d string, ips []string) (string, bool)) *GeoDNSPlan {
	type geoGroup struct {
		g      HAGroup
		health HAGroupHealth
	}
	var groups []geoGroup
	tokens := map[string]bool{}
	for _, g := range all {
		if g.Status != "ready" || g.Entry.Mode != "geodns" || len(g.Domains) == 0 {
			continue
		}
		h, ok := hl[g.ID]
		if !ok || len(h.Serving) == 0 {
			continue
		}
		groups = append(groups, geoGroup{g, h})
		for _, r := range g.Entry.Rules {
			for _, t := range r.Match {
				tokens[t] = true
			}
		}
	}
	order := make([]string, 0, len(tokens))
	for t := range tokens {
		order = append(order, t)
	}
	sort.Slice(order, func(i, j int) bool {
		ci, cj := strings.HasPrefix(order[i], "country:"), strings.HasPrefix(order[j], "country:")
		if ci != cj {
			return ci
		}
		return order[i] < order[j]
	})
	plan := &GeoDNSPlan{}
	for _, t := range order {
		v := GeoDNSView{Name: geoViewName(t), Match: strings.Replace(t, ":", " ", 1), Zones: map[string]string{}}
		for _, gg := range groups {
			var ips []string
			for _, r := range gg.g.Entry.Rules {
				covered := false
				for _, m := range r.Match {
					covered = covered || ruleCovers(m, t)
				}
				if covered {
					ips = append([]string(nil), gg.health.Regions[strings.ToLower(strings.TrimSpace(r.Region))]...)
					break
				}
			}
			sort.Strings(ips)
			def := append([]string(nil), gg.health.Serving...)
			sort.Strings(def)
			if len(ips) == 0 || strings.Join(ips, ",") == strings.Join(def, ",") {
				continue // the default answer: the view takes the zone from akp-default
			}
			for _, d := range gg.g.Domains {
				if body, ok := zoneText(d, ips); ok {
					v.Zones[d] = body
				}
			}
		}
		if len(v.Zones) > 0 {
			plan.Views = append(plan.Views, v)
		}
	}
	if len(plan.Views) == 0 {
		return nil
	}
	return plan
}

// geoRecords replaces the A records of @ and www (unless www is a CNAME) with ips.
func geoRecords(recs []DNSRecord, d string, ips []string) []DNSRecord {
	out := make([]DNSRecord, 0, len(recs)+len(ips))
	cname := map[string]bool{}
	for _, r := range recs {
		for _, l := range []string{"@", "www"} {
			if r.Type == "CNAME" && sameLabel(r.Name, l, d) {
				cname[l] = true
			}
		}
	}
	for _, r := range recs {
		if r.Type == "A" && ((sameLabel(r.Name, "@", d) && !cname["@"]) || (sameLabel(r.Name, "www", d) && !cname["www"])) {
			continue
		}
		out = append(out, r)
	}
	for _, l := range []string{"@", "www"} {
		if cname[l] {
			continue
		}
		for _, ip := range ips {
			out = append(out, DNSRecord{Name: l, Type: "A", Value: ip, TTL: 60})
		}
	}
	return out
}

// ── Every server: the views ─────────────────────────────────────────────────

// geoViewsActive reports whether named.conf serves through the geo views.
func geoViewsActive() bool {
	b, err := os.ReadFile(namedConfPath)
	return err == nil && strings.Contains(string(b), includeGeo)
}

type savedGeoPlan struct {
	Plan  GeoDNSPlan `json:"plan"`
	Peers []string   `json:"peers"`
}

// prepareGeoDNS writes the views of the plan (or takes them away when p is nil). It is
// called by ApplyClusterDNS before named-checkconf; it never points named.conf at views
// without a GeoIP database to match them. reload is true when the database changed.
var (
	geoViewNameRe  = regexp.MustCompile(`^akp-geo-(country|continent)-[a-z]{2}$`)
	geoViewMatchRe = regexp.MustCompile(`^(country|continent) [A-Z]{2}$`)
)

// validGeoPlan checks a plan received from the primary before any of it reaches a path
// or named.conf: view names become directories and ACL names, matches and peers are
// written into the configuration.
func validGeoPlan(p *GeoDNSPlan, peers []string) error {
	if len(p.Views) > 300 {
		return fmt.Errorf("too many GeoDNS views (%d)", len(p.Views))
	}
	seen := map[string]bool{}
	for _, v := range p.Views {
		if !geoViewNameRe.MatchString(v.Name) || seen[v.Name] {
			return fmt.Errorf("bad GeoDNS view name %q", v.Name)
		}
		seen[v.Name] = true
		if !geoViewMatchRe.MatchString(v.Match) {
			return fmt.Errorf("bad GeoDNS match %q", v.Match)
		}
		for z := range v.Zones {
			if !validZoneName(z) {
				return fmt.Errorf("bad zone name %q in the GeoDNS plan", z)
			}
		}
	}
	for _, ip := range peers {
		if net.ParseIP(ip) == nil {
			return fmt.Errorf("bad peer address %q", ip)
		}
	}
	return nil
}

func prepareGeoDNS(p *GeoDNSPlan, peers []string) (reload bool, err error) {
	geoMu.Lock()
	defer geoMu.Unlock()
	if p == nil || len(p.Views) == 0 {
		geoLastErr = ""
		return false, disableGeoViewsLocked()
	}
	if err := validGeoPlan(p, peers); err != nil {
		geoLastErr = err.Error()
		_ = disableGeoViewsLocked()
		return false, err
	}
	fresh, err := ensureGeoIPDatabase()
	if err != nil {
		geoLastErr = err.Error()
		_ = disableGeoViewsLocked()
		return false, err
	}
	// Zone files: one directory per view, written by root, read by named.
	keep := map[string]bool{}
	for _, v := range p.Views {
		dir := filepath.Join(geoZonesDir, v.Name)
		keep[v.Name] = true
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, err
		}
		names, _ := os.ReadDir(dir)
		for _, n := range names {
			if _, ok := v.Zones[strings.TrimPrefix(n.Name(), "db.")]; !ok {
				_ = os.Remove(filepath.Join(dir, n.Name()))
			}
		}
		for z, body := range v.Zones {
			if !validZoneName(z) {
				return false, fmt.Errorf("bad zone name %q in the GeoDNS plan", z)
			}
			if writeIfChanged(filepath.Join(dir, "db."+z), body, 0o644) {
				reload = true
			}
		}
	}
	dirs, _ := os.ReadDir(geoZonesDir)
	for _, d := range dirs {
		if !keep[d.Name()] {
			_ = os.RemoveAll(filepath.Join(geoZonesDir, d.Name()))
		}
	}
	b, _ := json.Marshal(savedGeoPlan{Plan: *p, Peers: peers})
	_ = os.WriteFile(geoPlanPath, b, 0o600)
	if writeIfChanged(geoConfPath, renderGeoConf(*p, peers, defaultViewZones()), 0o644) {
		reload = true
	}
	changed, err := setNamedConfGeo(true)
	if err != nil {
		return false, err
	}
	geoLastErr = ""
	return reload || fresh || changed, nil
}

// disableGeoViewsLocked puts named.conf back to the plain layout and removes the views.
func disableGeoViewsLocked() error {
	if _, err := setNamedConfGeo(false); err != nil {
		return err
	}
	_ = os.Remove(geoConfPath)
	_ = os.Remove(geoPlanPath)
	_ = os.RemoveAll(geoZonesDir)
	return nil
}

// refreshGeoViews re-renders the views after zones were added to or removed from
// named.conf.local: every view must list every zone (with in-view), or visitors it
// matches would be refused for a new domain. Call it before named-checkconf/reconfig.
func refreshGeoViews() {
	if !geoViewsActive() {
		return
	}
	geoMu.Lock()
	defer geoMu.Unlock()
	var s savedGeoPlan
	b, err := os.ReadFile(geoPlanPath)
	if err != nil || json.Unmarshal(b, &s) != nil {
		return
	}
	writeIfChanged(geoConfPath, renderGeoConf(s.Plan, s.Peers, defaultViewZones()), 0o644)
}

var zoneStanzaRe = regexp.MustCompile(`(?m)^\s*zone\s+"([^"]+)"`)

// defaultViewZones lists the zones of the default view (the panel's and the cluster's).
func defaultViewZones() []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range []string{namedLocalConf, clusterDNSConf} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, m := range zoneStanzaRe.FindAllStringSubmatch(string(b), -1) {
			z := strings.ToLower(m[1])
			if !seen[z] {
				seen[z] = true
				out = append(out, z)
			}
		}
	}
	sort.Strings(out)
	return out
}

// renderGeoConf is named.conf.akpanel-geo: the location ACLs, the default view first
// (in-view needs the view it names to come earlier), then one view per location.
func renderGeoConf(p GeoDNSPlan, peers []string, zones []string) string {
	var b strings.Builder
	b.WriteString("# Managed by AKpanel (GeoDNS for server groups). Edits are overwritten.\n")
	for _, v := range p.Views {
		fmt.Fprintf(&b, "acl %s { geoip %s; };\n", v.Name, v.Match)
	}
	fmt.Fprintf(&b, "view \"%s\" {\n    match-clients { 127.0.0.0/8; ::1;", geoDefaultView)
	for _, ip := range peers {
		fmt.Fprintf(&b, " %s;", ip)
	}
	for _, v := range p.Views {
		fmt.Fprintf(&b, " !%s;", v.Name)
	}
	b.WriteString(" any; };\n    " + includeDefaultZones + "\n    " + includeLocal + "\n};\n")
	for _, v := range p.Views {
		fmt.Fprintf(&b, "view \"%s\" {\n    match-clients { %s; };\n    recursion no;\n", v.Name, v.Name)
		own := make([]string, 0, len(v.Zones))
		for z := range v.Zones {
			own = append(own, z)
		}
		sort.Strings(own)
		for _, z := range own {
			fmt.Fprintf(&b, "    zone \"%s\" { type master; file \"%s\"; allow-query { any; }; allow-transfer { none; }; notify no; };\n",
				z, filepath.Join(geoZonesDir, v.Name, "db."+z))
		}
		for _, z := range zones {
			if _, mine := v.Zones[z]; !mine {
				fmt.Fprintf(&b, "    zone \"%s\" { in-view \"%s\"; };\n", z, geoDefaultView)
			}
		}
		b.WriteString("};\n")
	}
	return b.String()
}

// setNamedConfGeo switches named.conf between the plain layout (named.conf.local and
// the default zones included at the top level) and the views file.
func setNamedConfGeo(on bool) (bool, error) {
	b, err := os.ReadFile(namedConfPath)
	if err != nil {
		return false, err
	}
	conf := string(b)
	lines := strings.Split(conf, "\n")
	out := make([]string, 0, len(lines)+2)
	has := strings.Contains(conf, includeGeo)
	switch {
	case on && !has:
		if !strings.Contains(conf, includeLocal) {
			return false, fmt.Errorf("%s does not include %s: GeoDNS left off", namedConfPath, namedLocalConf)
		}
		placed := false
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if t == includeLocal || t == includeDefaultZones {
				if !placed {
					out = append(out, includeGeo)
					placed = true
				}
				continue
			}
			out = append(out, l)
		}
	case !on && has:
		for _, l := range lines {
			if strings.TrimSpace(l) == includeGeo {
				out = append(out, includeLocal, includeDefaultZones)
				continue
			}
			out = append(out, l)
		}
	default:
		return false, nil
	}
	return true, os.WriteFile(namedConfPath, []byte(strings.Join(out, "\n")), 0o644)
}

// setClusterKeysInclude puts the cluster's key and peer list at the top level of
// named.conf (views may not hold a "primaries" list, and keys must be global to be
// used from every view).
func setClusterKeysInclude(on bool) (bool, error) {
	b, err := os.ReadFile(namedConfPath)
	if err != nil {
		return false, err
	}
	conf := string(b)
	has := strings.Contains(conf, includeClusterKeys)
	switch {
	case on && !has:
		conf = includeClusterKeys + "\n" + conf
	case !on && has:
		conf = strings.Replace(conf, includeClusterKeys+"\n", "", 1)
		conf = strings.Replace(conf, includeClusterKeys, "", 1)
	default:
		return false, nil
	}
	return true, os.WriteFile(namedConfPath, []byte(conf), 0o644)
}

// ── GeoIP database ───────────────────────────────────────────────────────────

// geoIPDatabase returns the country database named will open, "" when none.
func geoIPDatabase() string {
	for _, n := range []string{"GeoIP2-Country.mmdb", "GeoLite2-Country.mmdb"} {
		if _, err := os.Stat(filepath.Join(geoIPDir, n)); err == nil {
			return filepath.Join(geoIPDir, n)
		}
	}
	return ""
}

// ensureGeoIPDatabase makes sure a country database is in place. A database the admin
// installed (MaxMind's geoipupdate, for example) is used as it is; otherwise DB-IP's free
// country database is downloaded and refreshed monthly. fresh is true when it changed.
func ensureGeoIPDatabase() (fresh bool, err error) {
	have := geoIPDatabase()
	ours := false
	if _, e := os.Stat(geoIPMarker); e == nil {
		ours = true
	}
	if have != "" && !ours {
		return false, nil
	}
	if have != "" {
		if st, e := os.Stat(have); e == nil && time.Since(st.ModTime()) < geoIPMaxAge {
			return false, nil
		}
	}
	data, derr := downloadDBIPCountry()
	if derr != nil {
		if have != "" {
			log.Printf("⚠️ [AKpanel] GeoIP database refresh failed (keeping the current one): %v", derr)
			return false, nil
		}
		return false, fmt.Errorf("could not download the GeoIP database: %v", derr)
	}
	if err := os.MkdirAll(geoIPDir, 0o755); err != nil {
		return false, err
	}
	dst := filepath.Join(geoIPDir, "GeoLite2-Country.mmdb") // a name named 9.18 recognises
	tmp := dst + ".akpanel-new"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return false, err
	}
	_ = os.WriteFile(geoIPMarker, []byte("DB-IP IP to Country Lite (CC BY 4.0, https://db-ip.com)\n"), 0o644)
	return true, nil
}

func downloadDBIPCountry() ([]byte, error) {
	client := &http.Client{Timeout: 90 * time.Second}
	var lastErr error
	now := time.Now().UTC()
	for _, t := range []time.Time{now, now.AddDate(0, -1, 0)} {
		url := fmt.Sprintf("https://download.db-ip.com/free/dbip-country-lite-%s.mmdb.gz", t.Format("2006-01"))
		resp, err := client.Get(url)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("%s: %s", url, resp.Status)
			continue
		}
		zr, err := gzip.NewReader(io.LimitReader(resp.Body, 64<<20))
		if err != nil {
			resp.Body.Close()
			lastErr = err
			continue
		}
		data, err := io.ReadAll(io.LimitReader(zr, 128<<20))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		// A MaxMind DB ends with its metadata, marked by this sequence.
		if len(data) < 1<<20 || !bytes.Contains(data[len(data)-min(len(data), 128<<10):], []byte("\xab\xcd\xefMaxMind.com")) {
			lastErr = fmt.Errorf("%s: not a GeoIP database", url)
			continue
		}
		return data, nil
	}
	return nil, lastErr
}

// GetGeoDNSStatus reports this server's GeoDNS state.
func GetGeoDNSStatus() GeoDNSStatus {
	st := GeoDNSStatus{Active: geoViewsActive(), Database: geoIPDatabase()}
	if st.Database != "" {
		if fi, err := os.Stat(st.Database); err == nil {
			st.Updated = fi.ModTime().Unix()
		}
	}
	var s savedGeoPlan
	if b, err := os.ReadFile(geoPlanPath); err == nil && json.Unmarshal(b, &s) == nil {
		st.Views = len(s.Plan.Views)
	}
	geoMu.Lock()
	st.LastError = geoLastErr
	geoMu.Unlock()
	return st
}
