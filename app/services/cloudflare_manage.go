package services

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Cloudflare, managed from the panel. The root administrator (for every domain on the
// server) and each hosting account (for its own domains) connect a Cloudflare API token;
// then each domain can be added to Cloudflare with one click: the zone is created, the
// panel's DNS records are copied over, the web records are proxied (the server's IP is
// hidden behind Cloudflare), HTTPS is forced and the SSL mode is set to match the
// certificate the server has. Proxying can be switched on and off per domain. While any
// domain is proxied, the web server takes the visitor's real address from Cloudflare's
// CF-Connecting-IP header — trusted only from Cloudflare's own address ranges.

// CloudflareRootOwner is the root administrator's Cloudflare connection.
const CloudflareRootOwner = "_root"

// CloudflareTokenURL opens Cloudflare's "create token" page with the permissions the
// panel needs already selected.
const CloudflareTokenURL = "https://dash.cloudflare.com/profile/api-tokens?name=AKpanel&permissionGroupKeys=" +
	"%5B%7B%22key%22%3A%22zone%22%2C%22type%22%3A%22edit%22%7D%2C" + // zone: create and read
	"%7B%22key%22%3A%22zone_dns%22%2C%22type%22%3A%22edit%22%7D%2C" + // DNS
	"%7B%22key%22%3A%22zone_settings%22%2C%22type%22%3A%22edit%22%7D%2C" + // SSL mode, HTTPS
	"%7B%22key%22%3A%22cache_purge%22%2C%22type%22%3A%22edit%22%7D%2C" +
	"%7B%22key%22%3A%22account_settings%22%2C%22type%22%3A%22read%22%7D%5D" // the account to add zones to

// cfDomains is the set of domains an owner may manage.
func cfDomains(owner string) map[string]bool {
	if owner == CloudflareRootOwner {
		set := map[string]bool{}
		for _, z := range localMasterZones() {
			set[z] = true
		}
		return set
	}
	return GetClientService().accountDomainSet(owner)
}

// CFDomain is one domain of the owner as the page shows it.
type CFDomain struct {
	Domain      string   `json:"domain"`
	OnCF        bool     `json:"on_cloudflare"`
	ZoneID      string   `json:"zone_id,omitempty"`
	Status      string   `json:"status,omitempty"` // active | pending | …
	NameServers []string `json:"name_servers,omitempty"`
	Proxied     int      `json:"proxied"` // proxied web records
	WebRecords  int      `json:"web_records"`
	LocalDNS    bool     `json:"local_dns"` // the zone is on this server (records can be copied)
}

// CFOverview is everything the Cloudflare page needs.
type CFOverview struct {
	Connected   bool       `json:"connected"`
	ConnectedAt string     `json:"connected_at,omitempty"`
	Account     string     `json:"account,omitempty"`
	Domains     []CFDomain `json:"domains"`
	TokenURL    string     `json:"token_url"`
	RealIP      bool       `json:"real_ip"` // the web server restores visitors' addresses
	Warning     string     `json:"warning,omitempty"`
}

type cfZoneInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Status      string   `json:"status"`
	NameServers []string `json:"name_servers"`
}

func cfListZones(token string) ([]cfZoneInfo, error) {
	var all []cfZoneInfo
	for page := 1; page <= 20; page++ {
		var zones []cfZoneInfo
		if err := cfCall(token, "GET", fmt.Sprintf("/zones?per_page=50&page=%d", page), nil, &zones); err != nil {
			return all, err
		}
		all = append(all, zones...)
		if len(zones) < 50 {
			break
		}
	}
	return all, nil
}

// isWebRecord: records that point visitors at the websites (proxied by Cloudflare). Mail,
// FTP and other service names must reach the server directly.
func isWebRecord(typ, name, zone string) bool {
	if typ != "A" && typ != "AAAA" && typ != "CNAME" {
		return false
	}
	label := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(name), "."), "."+zone)
	if label == zone || label == "@" || label == "" {
		return true
	}
	first := strings.SplitN(label, ".", 2)[0]
	switch first {
	case "mail", "smtp", "imap", "pop", "pop3", "ftp", "autoconfig", "autodiscover", "ns1", "ns2", "mta-sts":
		return false
	}
	return !strings.HasPrefix(first, "_")
}

// GetCFOverview lists the owner's domains with their Cloudflare state.
func GetCFOverview(owner string) CFOverview {
	out := CFOverview{Domains: []CFDomain{}, TokenURL: CloudflareTokenURL, RealIP: cloudflareRealIPOn()}
	domains := cfDomains(owner)
	names := make([]string, 0, len(domains))
	for d := range domains {
		names = append(names, d)
	}
	sort.Strings(names)
	local := map[string]bool{}
	for _, z := range localMasterZones() {
		local[z] = true
	}
	creds, ok := readCloudflareCreds(owner)
	zones := map[string]cfZoneInfo{}
	if ok {
		out.Connected, out.ConnectedAt = true, creds.ConnectedAt
		list, err := cfListZones(creds.Token)
		if err != nil {
			out.Warning = "Could not list your Cloudflare zones: " + err.Error() + ". The token needs Zone: Read."
		}
		for _, z := range list {
			zones[strings.ToLower(z.Name)] = z
		}
		if acc, err := cfAccount(creds.Token); err == nil {
			out.Account = acc.Name
		}
	}
	for _, d := range names {
		row := CFDomain{Domain: d, LocalDNS: local[d]}
		if z, ok := zones[d]; ok {
			row.OnCF, row.ZoneID, row.Status, row.NameServers = true, z.ID, z.Status, z.NameServers
			if recs, err := cfZoneRecords(creds.Token, z.ID); err == nil {
				for _, r := range recs {
					if isWebRecord(r.Type, r.Name, d) {
						row.WebRecords++
						if r.Proxied {
							row.Proxied++
						}
					}
				}
			}
		}
		out.Domains = append(out.Domains, row)
	}
	return out
}

type cfAccountInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func cfAccount(token string) (*cfAccountInfo, error) {
	var list []cfAccountInfo
	if err := cfCall(token, "GET", "/accounts?per_page=5", nil, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("the token sees no Cloudflare account (it needs Account Settings: Read)")
	}
	return &list[0], nil
}

func cfZoneRecords(token, zone string) ([]CFRecord, error) {
	var all []CFRecord
	for page := 1; page <= 20; page++ {
		var recs []CFRecord
		if err := cfCall(token, "GET", fmt.Sprintf("/zones/%s/dns_records?per_page=100&page=%d", zone, page), nil, &recs); err != nil {
			return all, err
		}
		all = append(all, recs...)
		if len(recs) < 100 {
			break
		}
	}
	return all, nil
}

func cfOwnerToken(owner, d string) (string, error) {
	creds, ok := readCloudflareCreds(owner)
	if !ok {
		return "", fmt.Errorf("connect Cloudflare first")
	}
	if !cfDomains(owner)[strings.ToLower(strings.TrimSpace(d))] {
		return "", fmt.Errorf("%s is not one of your domains", d)
	}
	return creds.Token, nil
}

// CFAddResult tells the administrator what to do at the registrar.
type CFAddResult struct {
	ZoneID      string   `json:"zone_id"`
	NameServers []string `json:"name_servers"`
	Copied      int      `json:"copied"`
	SSLMode     string   `json:"ssl_mode"`
}

// AddDomainToCloudflare creates the zone (or uses the existing one), copies the server's
// DNS records, proxies the web records when proxy is set, forces HTTPS and sets the SSL
// mode (strict when the server has a valid certificate, full otherwise).
func AddDomainToCloudflare(owner, d string, proxy bool) (*CFAddResult, error) {
	d = strings.ToLower(strings.TrimSpace(d))
	token, err := cfOwnerToken(owner, d)
	if err != nil {
		return nil, err
	}
	var zone cfZoneInfo
	var existing []cfZoneInfo
	if err := cfCall(token, "GET", "/zones?name="+url.QueryEscape(d), nil, &existing); err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		zone = existing[0]
	} else {
		acc, err := cfAccount(token)
		if err != nil {
			return nil, err
		}
		body := map[string]any{"name": d, "account": map[string]string{"id": acc.ID}, "type": "full", "jump_start": false}
		if err := cfCall(token, "POST", "/zones", body, &zone); err != nil {
			return nil, fmt.Errorf("Cloudflare would not add %s: %w", d, err)
		}
	}
	res := &CFAddResult{ZoneID: zone.ID, NameServers: zone.NameServers}
	// Copy the server's records (what Cloudflare already has is left alone).
	have := map[string]bool{}
	if recs, err := cfZoneRecords(token, zone.ID); err == nil {
		for _, r := range recs {
			have[r.Type+" "+strings.ToLower(r.Name)] = true
		}
	}
	if local, err := NewDNSService().GetZone(d); err == nil && local != nil {
		for _, r := range local.Records {
			if r.Type == "SOA" || r.Type == "NS" || !cfRecordTypes[r.Type] {
				continue
			}
			name := strings.TrimSuffix(r.Name, ".")
			switch {
			case name == "@" || name == "":
				name = d
			case !strings.HasSuffix(name, d):
				name = name + "." + d
			}
			if have[r.Type+" "+strings.ToLower(name)] && r.Type != "TXT" && r.Type != "MX" {
				continue
			}
			content := strings.TrimSuffix(r.Value, ".")
			if r.Type == "TXT" {
				content = strings.Trim(r.Value, `"`)
			}
			rec := CFRecord{Type: r.Type, Name: name, Content: content, TTL: 1, Proxied: proxy && isWebRecord(r.Type, name, d)}
			if r.Type == "MX" || r.Type == "SRV" {
				p := r.Priority
				rec.Priority = &p
			}
			if cfCall(token, "POST", "/zones/"+zone.ID+"/dns_records", rec, nil) == nil {
				res.Copied++
			}
		}
	}
	if proxy {
		if err := SetCloudflareProxy(owner, d, true); err != nil {
			return res, err
		}
	}
	// HTTPS: strict when the server's certificate is valid for the domain, full otherwise.
	res.SSLMode = "full"
	if info := domainSSLInfo(d); info.Status == "valid" || info.Status == "expiring" {
		res.SSLMode = "strict"
	}
	_ = cfCall(token, "PATCH", "/zones/"+zone.ID+"/settings/ssl", map[string]string{"value": res.SSLMode}, nil)
	_ = cfCall(token, "PATCH", "/zones/"+zone.ID+"/settings/always_use_https", map[string]string{"value": "on"}, nil)
	return res, nil
}

// SetCloudflareProxy turns Cloudflare's proxy on or off for a domain's web records.
func SetCloudflareProxy(owner, d string, on bool) error {
	d = strings.ToLower(strings.TrimSpace(d))
	token, err := cfOwnerToken(owner, d)
	if err != nil {
		return err
	}
	var zones []cfZoneInfo
	if err := cfCall(token, "GET", "/zones?name="+url.QueryEscape(d), nil, &zones); err != nil || len(zones) == 0 {
		return fmt.Errorf("%s is not on Cloudflare yet", d)
	}
	recs, err := cfZoneRecords(token, zones[0].ID)
	if err != nil {
		return err
	}
	changed := 0
	for _, r := range recs {
		if !isWebRecord(r.Type, r.Name, d) || r.Proxied == on {
			continue
		}
		if err := cfCall(token, "PATCH", "/zones/"+zones[0].ID+"/dns_records/"+url.PathEscape(r.ID), map[string]bool{"proxied": on}, nil); err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
		changed++
	}
	if on {
		return EnsureCloudflareRealIP(true)
	}
	return nil
}

// ── Visitors' real addresses behind Cloudflare ──────────────────────────────

const (
	cfRealIPNginx  = "/etc/nginx/conf.d/akpanel-cloudflare-realip.conf"
	cfRealIPApache = "/etc/apache2/conf-enabled/akpanel-cloudflare-remoteip.conf"
)

func cloudflareRealIPOn() bool {
	for _, p := range []string{cfRealIPNginx, cfRealIPApache} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// cloudflareRanges fetches Cloudflare's published address ranges.
func cloudflareRanges() ([]string, error) {
	var out []string
	client := &http.Client{Timeout: 20 * time.Second}
	for _, u := range []string{"https://www.cloudflare.com/ips-v4/", "https://www.cloudflare.com/ips-v6/"} {
		resp, err := client.Get(u)
		if err != nil {
			return nil, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("%s: %s", u, resp.Status)
		}
		for _, l := range strings.Fields(string(b)) {
			if _, _, err := net.ParseCIDR(l); err == nil {
				out = append(out, l)
			}
		}
	}
	if len(out) < 10 {
		return nil, fmt.Errorf("Cloudflare's address list looks wrong")
	}
	return out, nil
}

// EnsureCloudflareRealIP writes (on=true) or removes the web server settings that take the
// visitor's address from CF-Connecting-IP when the connection comes from Cloudflare.
func EnsureCloudflareRealIP(on bool) error {
	mode := CurrentMode()
	var ranges []string
	if on {
		var err error
		if ranges, err = cloudflareRanges(); err != nil {
			return fmt.Errorf("could not load Cloudflare's address ranges: %w", err)
		}
	}
	return GetWebStack().applyIncludes(func(t *fsTxn) error {
		if !on {
			t.Remove(cfRealIPNginx)
			t.Remove(cfRealIPApache)
			return nil
		}
		if mode.HasNginx() {
			var b strings.Builder
			b.WriteString("# Managed by AKpanel: visitors' real addresses behind Cloudflare (only from Cloudflare's ranges).\n")
			for _, r := range ranges {
				b.WriteString("set_real_ip_from " + r + ";\n")
			}
			b.WriteString("real_ip_header CF-Connecting-IP;\n")
			if err := t.Write(cfRealIPNginx, b.String(), 0644); err != nil {
				return err
			}
		} else if mode.HasApache() {
			// Apache in front (no nginx): mod_remoteip.
			_ = exec.Command("a2enmod", "-q", "remoteip").Run()
			var b strings.Builder
			b.WriteString("# Managed by AKpanel: visitors' real addresses behind Cloudflare.\n<IfModule remoteip_module>\nRemoteIPHeader CF-Connecting-IP\n")
			for _, r := range ranges {
				b.WriteString("RemoteIPTrustedProxy " + r + "\n")
			}
			b.WriteString("</IfModule>\n")
			if err := t.Write(cfRealIPApache, b.String(), 0644); err != nil {
				return err
			}
		}
		return nil
	})
}
