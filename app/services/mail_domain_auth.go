package services

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"goravel/app/domain"
)

// Per-domain mail authentication the panel can switch on: the DMARC policy (what receivers
// do with mail that fails SPF/DKIM), MTA-STS (other servers must deliver to us over valid
// TLS) and TLS-RPT (they report TLS problems). SPF and DKIM are already set up with every
// domain; these build on them.

const mtaSTSPath = "/etc/akpanel/mta_sts.json"

// MTASTSConfig is one domain's MTA-STS setting.
type MTASTSConfig struct {
	Mode     string `json:"mode"` // testing | enforce | none
	ID       string `json:"id"`
	ReportTo string `json:"report_to"`
	MaxAge   int    `json:"max_age"`
}

var mtaSTSMu sync.Mutex

func readMTASTS() map[string]MTASTSConfig {
	m := map[string]MTASTSConfig{}
	if b, err := os.ReadFile(mtaSTSPath); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// MailDomainAuth is what the pages show for a domain.
type MailDomainAuth struct {
	Domain   string               `json:"domain"`
	Account  string               `json:"account"`
	Health   SecurityHealthReport `json:"health"`
	DMARC    string               `json:"dmarc_policy"` // none | quarantine | reject | "" (no record)
	MTASTS   MTASTSConfig         `json:"mta_sts"`
	TLSRPT   string               `json:"tls_rpt"`
	DNSLocal bool                 `json:"dns_local"` // the zone is hosted here (the panel can change it)
}

// MailAuthDomains lists the mail domains (of one account when account is set).
func MailAuthDomains(account string) []string {
	owners := guard.domainOwners()
	out := []string{}
	for _, d := range mailDomainsFile() {
		if account == "" || owners[d] == account {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

func dmarcPolicyOf(rec string) string {
	for _, part := range strings.Split(rec, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "p") {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

// GetMailDomainAuth checks one domain's records live.
func GetMailDomainAuth(d string) MailDomainAuth {
	d = strings.ToLower(strings.TrimSpace(d))
	out := MailDomainAuth{Domain: d, Account: guard.domainOwners()[d]}
	out.Health = NewEmailService().VerifySecurityHealth(d)
	out.DMARC = dmarcPolicyOf(out.Health.DMARCRecord)
	mtaSTSMu.Lock()
	out.MTASTS = readMTASTS()[d]
	mtaSTSMu.Unlock()
	if out.MTASTS.Mode == "" {
		out.MTASTS.Mode = "none"
	}
	if txt, err := net.LookupTXT("_smtp._tls." + d); err == nil && len(txt) > 0 {
		out.TLSRPT = strings.Join(txt, " ")
	}
	if z, err := NewDNSService().GetZone(d); err == nil && z != nil {
		out.DNSLocal = true
	}
	return out
}

// upsertZoneRecord replaces the first record with this name and type (and value prefix,
// for TXT) or adds it.
func upsertZoneRecord(d string, rec DNSRecord, prefix string) error {
	dns := NewDNSService()
	z, err := dns.GetZone(d)
	if err != nil || z == nil {
		return fmt.Errorf("the DNS zone of %s is not hosted on this server: add the record at your DNS provider", d)
	}
	for i, r := range z.Records {
		if strings.EqualFold(r.Name, rec.Name) && strings.EqualFold(r.Type, rec.Type) &&
			(prefix == "" || strings.HasPrefix(strings.ToLower(strings.Trim(r.Value, `"`)), strings.ToLower(prefix))) {
			if rec.TTL == 0 {
				rec.TTL = r.TTL
			}
			return dns.UpdateRecord(d, i, rec)
		}
	}
	if rec.TTL == 0 {
		rec.TTL = 3600
	}
	return dns.AddRecord(d, rec)
}

// SetDMARCPolicy writes the domain's DMARC record. quarantine and reject need working SPF
// and DKIM first, or the domain's own mail would be thrown away.
func SetDMARCPolicy(d, policy, reportTo string) error {
	d = strings.ToLower(strings.TrimSpace(d))
	switch policy {
	case "none", "quarantine", "reject":
	default:
		return fmt.Errorf("the policy must be none, quarantine or reject")
	}
	reportTo = strings.ToLower(strings.TrimSpace(reportTo))
	if reportTo != "" && !emailAddrRe.MatchString(reportTo) {
		return fmt.Errorf("%q is not an email address", reportTo)
	}
	if policy != "none" {
		h := NewEmailService().VerifySecurityHealth(d)
		if !h.SPFValid || !h.DKIMValid {
			return fmt.Errorf("SPF and DKIM must both pass before DMARC can be %s (SPF: %v, DKIM: %v): otherwise your own mail would be refused", policy, h.SPFValid, h.DKIMValid)
		}
	}
	val := fmt.Sprintf("v=DMARC1; p=%s; sp=%s; adkim=r; aspf=r", policy, policy)
	if reportTo != "" {
		val += "; rua=mailto:" + reportTo
	}
	return upsertZoneRecord(d, DNSRecord{Name: "_dmarc", Type: "TXT", Value: val}, "v=DMARC1")
}

// writeMTASTSPolicyFor writes .well-known/mta-sts.txt of a domain into its service root.
func writeMTASTSPolicyFor(d, root string) {
	mtaSTSMu.Lock()
	cfg, ok := readMTASTS()[d]
	mtaSTSMu.Unlock()
	if !ok {
		cfg = MTASTSConfig{Mode: "none", MaxAge: 86400}
	}
	mxs := []string{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if list, err := net.DefaultResolver.LookupMX(ctx, d); err == nil {
		for _, mx := range list {
			mxs = append(mxs, strings.TrimSuffix(strings.ToLower(mx.Host), "."))
		}
	}
	if len(mxs) == 0 {
		mxs = []string{"mail." + d}
	}
	var b strings.Builder
	b.WriteString("version: STSv1\nmode: " + cfg.Mode + "\n")
	for _, mx := range uniqueStrings(mxs) {
		b.WriteString("mx: " + mx + "\n")
	}
	fmt.Fprintf(&b, "max_age: %d\n", cfg.MaxAge)
	dir := filepath.Join(root, ".well-known")
	_ = os.MkdirAll(dir, 0755)
	_ = os.WriteFile(filepath.Join(dir, "mta-sts.txt"), []byte(b.String()), 0644)
	idx := filepath.Join(root, "index.html")
	if _, err := os.Stat(idx); err != nil {
		_ = os.WriteFile(idx, []byte("<!DOCTYPE html><title>MTA-STS</title><p>MTA-STS policy host for "+d+".</p>\n"), 0644)
	}
}

// SetMTASTS turns MTA-STS (and TLS-RPT) on in testing or enforce mode, or off ("none").
// It publishes the DNS records, the mta-sts.<domain> host and its certificate.
func SetMTASTS(d, mode, reportTo string) error {
	d = strings.ToLower(strings.TrimSpace(d))
	switch mode {
	case "testing", "enforce", "none":
	default:
		return fmt.Errorf("the mode must be testing, enforce or none")
	}
	reportTo = strings.ToLower(strings.TrimSpace(reportTo))
	if reportTo == "" {
		reportTo = "postmaster@" + d
	}
	if !emailAddrRe.MatchString(reportTo) {
		return fmt.Errorf("%q is not an email address", reportTo)
	}
	row := lookupWebsiteRow(d)
	if row == nil {
		return fmt.Errorf("%s is not a website on this server", d)
	}
	if mode == "enforce" {
		if h := NewEmailService().VerifySecurityHealth(d); !h.MXValid {
			return fmt.Errorf("the MX record of %s must point here before MTA-STS can be enforced", d)
		}
	}
	ip := NewDNSService().GetSystemIPv4()
	if ip == "" {
		return fmt.Errorf("the server's IPv4 address is unknown")
	}
	id := time.Now().UTC().Format("20060102150405")
	// Check every record first, so a refused one never leaves the others half done.
	for _, r := range []DNSRecord{{Name: "mta-sts", Type: "A", Value: ip}, {Name: "_smtp._tls", Type: "TXT", Value: "v=TLSRPTv1; rua=mailto:" + reportTo}, {Name: "_mta-sts", Type: "TXT", Value: "v=STSv1; id=" + id}} {
		if err := ValidateDNSRecord(d, r); err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
	}
	if mode != "none" {
		if err := upsertZoneRecord(d, DNSRecord{Name: "mta-sts", Type: "A", Value: ip}, ""); err != nil {
			return err
		}
		if err := upsertZoneRecord(d, DNSRecord{Name: "_smtp._tls", Type: "TXT", Value: "v=TLSRPTv1; rua=mailto:" + reportTo}, "v=TLSRPTv1"); err != nil {
			return err
		}
	}
	// The policy id changes with every change, so senders fetch the new policy.
	if err := upsertZoneRecord(d, DNSRecord{Name: "_mta-sts", Type: "TXT", Value: "v=STSv1; id=" + id}, "v=STSv1"); err != nil && mode != "none" {
		return err
	}
	mtaSTSMu.Lock()
	m := readMTASTS()
	maxAge := 86400
	if mode == "enforce" {
		maxAge = 604800
	}
	m[d] = MTASTSConfig{Mode: mode, ID: id, ReportTo: reportTo, MaxAge: maxAge}
	b, _ := json.MarshalIndent(m, "", "  ")
	err := os.WriteFile(mtaSTSPath, b, 0644)
	mtaSTSMu.Unlock()
	if err != nil {
		return err
	}
	// Publish mta-sts.<domain> (kept with mode "none" after turning off, as RFC 8461 asks).
	host := domain.ServiceMTASTS.Host(d)
	enabled := EnabledSiteServicesFor(row)
	names := []string{}
	has := false
	for _, s := range enabled {
		names = append(names, string(s))
		has = has || s == domain.ServiceMTASTS
	}
	if !has {
		names = append(names, string(domain.ServiceMTASTS))
		if _, err := GetWebStack().SetSiteServices(d, names, false); err != nil {
			return fmt.Errorf("could not publish %s: %w", host, err)
		}
	}
	writeMTASTSPolicyFor(d, filepath.Join(serviceInfoRoot, host))
	if mode != "none" {
		go func() {
			time.Sleep(20 * time.Second)
			NewACMEService().issueUncoveredServiceHosts(d, []string{host}, func(string) {})
		}()
	}
	return nil
}
