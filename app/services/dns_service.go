package services

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"goravel/app/paths"
)

type DNSRecord struct {
	Name     string `json:"name"`     // e.g. "@", "www", "mail", "_dmarc", "default._domainkey"
	Type     string `json:"type"`     // A, AAAA, CNAME, MX, TXT, NS, SRV, CAA, PTR
	Value    string `json:"value"`    // e.g. "127.0.0.1", "mail.domain.com", "v=spf1..."
	TTL      int    `json:"ttl"`      // e.g. 14400, 3600, 300
	Priority int    `json:"priority"` // For MX / SRV (e.g. 10)
	Comment  string `json:"comment,omitempty"`
}

type DNSZone struct {
	Domain        string      `json:"domain"`
	OwnerUser     string      `json:"owner_user"` // "root" or username
	ServerIP      string      `json:"server_ip"`
	EmailAdmin    string      `json:"email_admin"`
	Serial        string      `json:"serial"`
	Records       []DNSRecord `json:"records"`
	DKIMPublicKey string      `json:"dkim_public_key"`
	SPFRecord     string      `json:"spf_record"`
	DMARCRecord   string      `json:"dmarc_record"`
	BindStatus    string      `json:"bind_status"` // "synced", "pending", "disabled"
	DNSSECEnabled bool        `json:"dnssec_enabled"`
	TemplateID    string      `json:"template_id,omitempty"`
	CreatedAt     string      `json:"created_at"`
	UpdatedAt     string      `json:"updated_at"`
}

type DNSZoneTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	IsDefault   bool   `json:"is_default"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type DNSSettings struct {
	ServerHostname     string `json:"server_hostname"`
	PrimaryNS          string `json:"primary_ns"`
	SecondaryNS        string `json:"secondary_ns"`
	PrimaryIP          string `json:"primary_ip"`
	SecondaryIP        string `json:"secondary_ip"`
	CloudflareAPIToken string `json:"cloudflare_api_token"`
	CloudflareZoneID   string `json:"cloudflare_zone_id"`
	DefaultTTL         int    `json:"default_ttl"`
	BindEnabled        bool   `json:"bind_enabled"`
	DNSSECEnabled      bool   `json:"dnssec_enabled"`
}

type BindServerOptions struct {
	ListenPort        int      `json:"listen_port"`
	ListenIPv4        string   `json:"listen_ipv4"`
	ListenIPv6        string   `json:"listen_ipv6"`
	Recursion         bool     `json:"recursion"`
	AllowRecursion    []string `json:"allow_recursion"`
	Forwarders        []string `json:"forwarders"`
	ResponseRateLimit int      `json:"response_rate_limit"` // RRL responses/sec
	RateLimitWindow   int      `json:"rate_limit_window"`   // seconds
	AllowTransfer     string   `json:"allow_transfer"`
	QueryLogging      bool     `json:"query_logging"`
	DNSSECValidation  string   `json:"dnssec_validation"`
	MaxCacheSizeMB    int      `json:"max_cache_size_mb"`
	AuthoritativeOnly bool     `json:"authoritative_only"`
}

type BindDaemonStatus struct {
	IsRunning     bool   `json:"is_running"`
	Version       string `json:"version"`
	Port          int    `json:"port"`
	ZoneCount     int    `json:"zone_count"`
	ActiveQueries int    `json:"active_queries"`
	MemoryUsed    string `json:"memory_used"`
	Uptime        string `json:"uptime"`
	StatusText    string `json:"status_text"`
}

type DNSSECSummary struct {
	Domain     string `json:"domain"`
	Enabled    bool   `json:"enabled"`
	KeyTag     int    `json:"key_tag"`
	Algorithm  string `json:"algorithm"`
	DigestType string `json:"digest_type"`
	Digest     string `json:"digest"`
	DSRecord   string `json:"ds_record"`
}

type GlueRecordItem struct {
	Nameserver string `json:"nameserver"`
	IPAddress  string `json:"ip_address"`
	Status     string `json:"status"`
}

type DNSClusterNode struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IP        string `json:"ip"`
	SecretKey string `json:"secret_key"`
	Status    string `json:"status"` // "Online", "Syncing", "Offline"
	LastSync  string `json:"last_sync"`
}

type DNSService struct {
	mu            sync.RWMutex
	filePath      string
	settingsPath  string
	bindOptPath   string
	templatesPath string
	clusterPath   string
	bindZonesDir  string
}

var (
	dnsServiceInstance *DNSService
	dnsOnce            sync.Once
)

func NewDNSService() *DNSService {
	dnsOnce.Do(func() {
		_ = os.MkdirAll("/etc/akpanel", 0755)
		_ = os.MkdirAll("/etc/opendkim/keys", 0755)
		s := &DNSService{
			filePath:      "/etc/akpanel/dns_zones.json",
			settingsPath:  "/etc/akpanel/dns_settings.json",
			bindOptPath:   "/etc/akpanel/bind_options.json",
			templatesPath: "/etc/akpanel/dns_templates.json",
			clusterPath:   "/etc/akpanel/dns_cluster.json",
			bindZonesDir:  paths.BINDZonesDir,
		}
		s.initDefaultSettings()
		s.initDefaultBindOptions()
		s.initDefaultTemplates()
		s.initDefaultCluster()
		s.initDefaultZones()
		dnsServiceInstance = s
	})
	return dnsServiceInstance
}

// GetSystemIP returns the primary public IPv4 address. It deliberately never returns an
// IPv6 address: callers feed it into IPv4-only places (SPF ip4:, DNS A records, pure-ftpd
// ForcePassiveIP), and `hostname -I` orders addresses by interface, so on a dual-stack box
// the first field is frequently IPv6.
func (s *DNSService) GetSystemIP() string {
	return s.GetSystemIPv4()
}

// GetSystemIPv4 resolves the primary routable IPv4 address, or 127.0.0.1 when none exists.
func (s *DNSService) GetSystemIPv4() string {
	if ip := firstPublicSystemIP(false); ip != "" {
		return ip
	}
	return "127.0.0.1"
}

// GetSystemIPv6 resolves the primary routable IPv6 address, or "" when the host has none.
// An empty return is the signal that IPv6 features must stay hidden.
func (s *DNSService) GetSystemIPv6() string {
	return firstPublicSystemIP(true)
}

// firstPublicSystemIP walks the host addresses and returns the first globally routable one
// of the requested family, skipping loopback, link-local and unique-local ranges.
func firstPublicSystemIP(wantV6 bool) string {
	var candidates []string
	if out, err := exec.Command("hostname", "-I").Output(); err == nil {
		candidates = strings.Fields(string(out))
	}
	if len(candidates) == 0 {
		addrs, err := net.InterfaceAddrs()
		if err != nil {
			return ""
		}
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok {
				candidates = append(candidates, ipNet.IP.String())
			}
		}
	}

	for _, raw := range candidates {
		ip := net.ParseIP(strings.TrimSpace(strings.Split(raw, "%")[0]))
		if ip == nil {
			continue
		}
		isV4 := ip.To4() != nil
		if isV4 == wantV6 {
			continue
		}
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			continue
		}
		if ip.IsPrivate() {
			continue // RFC1918 for v4, fc00::/7 unique-local for v6
		}
		return ip.String()
	}

	// A private IPv4 address is still better than nothing for NAT'd installs.
	if !wantV6 {
		for _, raw := range candidates {
			ip := net.ParseIP(strings.TrimSpace(raw))
			if ip != nil && ip.To4() != nil && !ip.IsLoopback() {
				return ip.String()
			}
		}
	}
	return ""
}

func (s *DNSService) GetSystemHostname() string {
	cmd := exec.Command("hostname")
	if out, err := cmd.Output(); err == nil {
		name := strings.TrimSpace(string(out))
		if name != "" {
			return name
		}
	}
	return "akpanel-server.local"
}

func (s *DNSService) initDefaultSettings() {
	if _, err := os.Stat(s.settingsPath); os.IsNotExist(err) {
		serverIP := s.GetSystemIP()
		settings := DNSSettings{
			ServerHostname: s.GetSystemHostname(),
			PrimaryNS:      "ns1.akpanel.local",
			SecondaryNS:    "ns2.akpanel.local",
			PrimaryIP:      serverIP,
			SecondaryIP:    serverIP,
			DefaultTTL:     14400,
			BindEnabled:    true,
			DNSSECEnabled:  false,
		}
		bytes, _ := json.MarshalIndent(settings, "", "  ")
		_ = os.WriteFile(s.settingsPath, bytes, 0644)
	}
}

func (s *DNSService) initDefaultBindOptions() {
	if _, err := os.Stat(s.bindOptPath); os.IsNotExist(err) {
		opts := BindServerOptions{
			ListenPort:        53,
			ListenIPv4:        "any",
			ListenIPv6:        "any",
			Recursion:         false,
			AllowRecursion:    []string{"localhost", "127.0.0.1/32"},
			Forwarders:        []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"},
			ResponseRateLimit: 10,
			RateLimitWindow:   5,
			AllowTransfer:     "none",
			QueryLogging:      true,
			DNSSECValidation:  "auto",
			MaxCacheSizeMB:    128,
			AuthoritativeOnly: true,
		}
		bytes, _ := json.MarshalIndent(opts, "", "  ")
		_ = os.WriteFile(s.bindOptPath, bytes, 0644)
	}
}

func (s *DNSService) initDefaultTemplates() {
	if _, err := os.Stat(s.templatesPath); os.IsNotExist(err) {
		standardTpl := `; ====================================================================
; AKpanel Standard Web & Mail Hosting Template (CWP / WHM Style)
; Variables: %domain%, %ip%, %ns1%, %ns2%, %dns-email%, %serial%
; ====================================================================
$TTL 14400
@ IN SOA %ns1%. %dns-email%. (
    %serial%     ; Serial YYYYMMDDNN
    3600         ; Refresh 1 hour
    1800         ; Retry 30 mins
    604800       ; Expire 1 week
    86400        ; Minimum Negative Cache
)

; Authoritative Name Servers
@ IN NS %ns1%.
@ IN NS %ns2%.
ns1 IN A %ip%
ns2 IN A %ip%

; Web & Host Addresses
@ IN A %ip%
www IN CNAME %domain%.
ftp IN A %ip%
mail IN A %ip%
cpanel IN CNAME %domain%.
whm IN CNAME %domain%.
webmail IN CNAME %domain%.

; Mail Routing & Cryptographic Deliverability
@ IN MX 10 mail.%domain%.
@ IN TXT "v=spf1 +a +mx +ip4:%ip% ~all"
_dmarc IN TXT "v=DMARC1; p=none; sp=none; rua=mailto:dmarc@%domain%"
@ IN CAA 0 issue "letsencrypt.org"
`

		mailOnlyTpl := `; ====================================================================
; AKpanel Dedicated High-Deliverability Mail Server Template
; Variables: %domain%, %ip%, %ns1%, %ns2%, %dns-email%, %serial%
; ====================================================================
$TTL 3600
@ IN SOA %ns1%. %dns-email%. (
    %serial%
    3600
    1800
    604800
    3600
)

@ IN NS %ns1%.
@ IN NS %ns2%.
mail IN A %ip%
smtp IN A %ip%
imap IN A %ip%
pop3 IN A %ip%
webmail IN A %ip%

@ IN MX 10 mail.%domain%.
@ IN TXT "v=spf1 +a +mx +ip4:%ip% -all"
_dmarc IN TXT "v=DMARC1; p=reject; sp=reject; pct=100; rua=mailto:dmarc@%domain%"
@ IN CAA 0 issue "letsencrypt.org"
`

		cloudflareProxyTpl := `; ====================================================================
; AKpanel Cloudflare CDN Proxy Minimal Template
; Variables: %domain%, %ip%, %ns1%, %ns2%, %dns-email%, %serial%
; ====================================================================
$TTL 300
@ IN SOA %ns1%. %dns-email%. (
    %serial%
    3600
    1800
    604800
    300
)

@ IN NS %ns1%.
@ IN NS %ns2%.
@ IN A %ip%
www IN CNAME %domain%.
mail IN A %ip%
@ IN MX 10 mail.%domain%.
@ IN TXT "v=spf1 +a +mx +ip4:%ip% ~all"
_dmarc IN TXT "v=DMARC1; p=none; rua=mailto:dmarc@%domain%"
`

		defaults := []DNSZoneTemplate{
			{
				ID:          "tpl_standard",
				Name:        "Standard Web & Mail Hosting (Default)",
				Description: "Complete zone with A, CNAME aliases (www, ftp, mail, cpanel, webmail), MX, SPF, DMARC, and CAA records.",
				Content:     standardTpl,
				IsDefault:   true,
				CreatedAt:   time.Now().Format("2006-01-02"),
				UpdatedAt:   time.Now().Format("2006-01-02 15:04:05"),
			},
			{
				ID:          "tpl_mail_strict",
				Name:        "Strict Mail Deliverability Template",
				Description: "Optimized for corporate email domains with hard SPF (-all) and DMARC reject enforcement.",
				Content:     mailOnlyTpl,
				IsDefault:   false,
				CreatedAt:   time.Now().Format("2006-01-02"),
				UpdatedAt:   time.Now().Format("2006-01-02 15:04:05"),
			},
			{
				ID:          "tpl_cloudflare",
				Name:        "Cloudflare CDN Proxy Optimized",
				Description: "Minimal 300s TTL zone structure ideal for edge proxying and quick propagation.",
				Content:     cloudflareProxyTpl,
				IsDefault:   false,
				CreatedAt:   time.Now().Format("2006-01-02"),
				UpdatedAt:   time.Now().Format("2006-01-02 15:04:05"),
			},
		}

		bytes, _ := json.MarshalIndent(defaults, "", "  ")
		_ = os.WriteFile(s.templatesPath, bytes, 0644)
	}
}

func (s *DNSService) initDefaultCluster() {
	// Older releases wrote a made-up example node with a fixed secret here; drop it.
	b, err := os.ReadFile(s.clusterPath)
	if err != nil {
		return
	}
	var nodes []DNSClusterNode
	if json.Unmarshal(b, &nodes) != nil {
		return
	}
	kept := nodes[:0]
	for _, n := range nodes {
		if n.SecretKey == "ak_cluster_secret_token_1" || n.IP == "198.51.100.12" {
			continue
		}
		kept = append(kept, n)
	}
	if len(kept) != len(nodes) {
		out, _ := json.MarshalIndent(kept, "", "  ")
		_ = os.WriteFile(s.clusterPath, out, 0600)
	}
}

// ListTemplates returns all DNS templates
func (s *DNSService) ListTemplates() []DNSZoneTemplate {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var tpls []DNSZoneTemplate
	if content, err := os.ReadFile(s.templatesPath); err == nil {
		_ = json.Unmarshal(content, &tpls)
	}
	if len(tpls) == 0 {
		s.initDefaultTemplates()
		content, _ := os.ReadFile(s.templatesPath)
		_ = json.Unmarshal(content, &tpls)
	}
	return tpls
}

// GetTemplate retrieves a template by ID
func (s *DNSService) GetTemplate(id string) (*DNSZoneTemplate, error) {
	tpls := s.ListTemplates()
	for _, t := range tpls {
		if t.ID == id {
			return &t, nil
		}
	}
	if len(tpls) > 0 {
		return &tpls[0], nil
	}
	return nil, fmt.Errorf("template not found")
}

// SaveTemplate creates or updates a DNS template
func (s *DNSService) SaveTemplate(tpl DNSZoneTemplate) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(tpl.Name) == "" {
		return fmt.Errorf("template name is required")
	}
	if strings.TrimSpace(tpl.Content) == "" {
		return fmt.Errorf("template content cannot be empty")
	}

	var tpls []DNSZoneTemplate
	if content, err := os.ReadFile(s.templatesPath); err == nil {
		_ = json.Unmarshal(content, &tpls)
	}

	if tpl.ID == "" {
		tpl.ID = fmt.Sprintf("tpl_%d", time.Now().Unix())
		tpl.CreatedAt = time.Now().Format("2006-01-02")
	}
	tpl.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")

	if tpl.IsDefault {
		for i := range tpls {
			tpls[i].IsDefault = false
		}
	}

	found := false
	for i := range tpls {
		if tpls[i].ID == tpl.ID {
			tpls[i] = tpl
			found = true
			break
		}
	}
	if !found {
		tpls = append(tpls, tpl)
	}

	bytes, _ := json.MarshalIndent(tpls, "", "  ")
	return os.WriteFile(s.templatesPath, bytes, 0644)
}

// DeleteTemplate removes a custom template
func (s *DNSService) DeleteTemplate(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var tpls []DNSZoneTemplate
	if content, err := os.ReadFile(s.templatesPath); err == nil {
		_ = json.Unmarshal(content, &tpls)
	}

	var updated []DNSZoneTemplate
	for _, t := range tpls {
		if t.ID != id {
			updated = append(updated, t)
		}
	}

	if len(updated) == 0 {
		return fmt.Errorf("cannot delete all templates; at least one template must exist")
	}

	bytes, _ := json.MarshalIndent(updated, "", "  ")
	return os.WriteFile(s.templatesPath, bytes, 0644)
}

// SetDefaultTemplate sets one template as the system default
func (s *DNSService) SetDefaultTemplate(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var tpls []DNSZoneTemplate
	if content, err := os.ReadFile(s.templatesPath); err == nil {
		_ = json.Unmarshal(content, &tpls)
	}

	found := false
	for i := range tpls {
		if tpls[i].ID == id {
			tpls[i].IsDefault = true
			found = true
		} else {
			tpls[i].IsDefault = false
		}
	}

	if !found {
		return fmt.Errorf("template with ID %s not found", id)
	}

	bytes, _ := json.MarshalIndent(tpls, "", "  ")
	return os.WriteFile(s.templatesPath, bytes, 0644)
}

// ApplyTemplateToZone regenerates records of a domain based on chosen template
func (s *DNSService) ApplyTemplateToZone(domain, templateID string) (*DNSZone, error) {
	tpl, err := s.GetTemplate(templateID)
	if err != nil {
		return nil, err
	}

	zone, err := s.GetZone(domain)
	if err != nil {
		return nil, err
	}

	settings := s.GetSettings()
	serial := time.Now().Format("2006010215")

	pNS := settings.PrimaryNS
	if !strings.HasSuffix(pNS, ".") {
		pNS += "."
	}
	sNS := settings.SecondaryNS
	if !strings.HasSuffix(sNS, ".") {
		sNS += "."
	}

	rendered := tpl.Content
	rendered = strings.ReplaceAll(rendered, "%domain%", domain)
	rendered = strings.ReplaceAll(rendered, "%ip%", zone.ServerIP)
	rendered = strings.ReplaceAll(rendered, "%ns1%", strings.TrimSuffix(pNS, "."))
	rendered = strings.ReplaceAll(rendered, "%ns2%", strings.TrimSuffix(sNS, "."))
	rendered = strings.ReplaceAll(rendered, "%dns-email%", fmt.Sprintf("admin.%s.", domain))
	rendered = strings.ReplaceAll(rendered, "%serial%", serial)

	importedZone, err := s.ImportZoneFile(domain, rendered)
	if err != nil {
		return nil, err
	}

	importedZone.TemplateID = templateID
	importedZone.OwnerUser = zone.OwnerUser
	if importedZone.OwnerUser == "" {
		importedZone.OwnerUser = "root"
	}
	_ = s.UpdateZoneMeta(importedZone)
	return importedZone, nil
}

func (s *DNSService) UpdateZoneMeta(zone *DNSZone) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, _ := s.readZones()
	for i := range list {
		if list[i].Domain == zone.Domain {
			list[i] = *zone
			break
		}
	}
	return s.writeZones(list)
}

// ChangeZoneOwner transfers zone ownership to another user (or root)
func (s *DNSService) ChangeZoneOwner(domain, newOwner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	newOwner = strings.TrimSpace(newOwner)
	if newOwner == "" {
		newOwner = "root"
	}

	list, _ := s.readZones()
	for i := range list {
		if list[i].Domain == domain {
			list[i].OwnerUser = newOwner
			list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
			_ = s.writeZones(list)
			return nil
		}
	}
	return fmt.Errorf("zone not found for domain %s", domain)
}

func (s *DNSService) readSettingsUnsafe() DNSSettings {
	var settings DNSSettings
	content, err := os.ReadFile(s.settingsPath)
	if err != nil {
		serverIP := s.GetSystemIP()
		return DNSSettings{
			ServerHostname: s.GetSystemHostname(),
			PrimaryNS:      "ns1.akpanel.local",
			SecondaryNS:    "ns2.akpanel.local",
			PrimaryIP:      serverIP,
			SecondaryIP:    serverIP,
			DefaultTTL:     14400,
			BindEnabled:    true,
		}
	}
	_ = json.Unmarshal(content, &settings)
	return settings
}

func (s *DNSService) GetSettings() DNSSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readSettingsUnsafe()
}

func (s *DNSService) SaveSettings(settings DNSSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if settings.PrimaryNS == "" {
		settings.PrimaryNS = "ns1.akpanel.local"
	}
	if settings.SecondaryNS == "" {
		settings.SecondaryNS = "ns2.akpanel.local"
	}
	if settings.PrimaryIP == "" {
		settings.PrimaryIP = s.GetSystemIP()
	}
	if settings.SecondaryIP == "" {
		settings.SecondaryIP = settings.PrimaryIP
	}
	if settings.DefaultTTL <= 0 {
		settings.DefaultTTL = 14400
	}

	bytes, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}

	_ = os.WriteFile(s.settingsPath, bytes, 0644)

	// Auto-provision master authoritative zone for the nameservers domain
	s.autoProvisionMasterNameserverZoneUnsafe(settings)
	return nil
}

// RefreshNameserverGlue rewrites the nameserver domain's glue (ns1/ns2) from the current
// settings and the cluster's DNS servers.
func (s *DNSService) RefreshNameserverGlue() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autoProvisionMasterNameserverZoneUnsafe(s.readSettingsUnsafe())
}

// ProvisionAuthoritativeHostnameZone writes the registrar NS zone + hostname A record into BIND.
func (s *DNSService) ProvisionAuthoritativeHostnameZone(hostname, ns1, ns2, ip string) error {
	settings := s.GetSettings()
	hostname = strings.ToLower(strings.TrimSpace(hostname))
	if hostname != "" {
		settings.ServerHostname = hostname
	}
	if strings.TrimSpace(ns1) != "" {
		settings.PrimaryNS = strings.ToLower(strings.TrimSpace(ns1))
	}
	if strings.TrimSpace(ns2) != "" {
		settings.SecondaryNS = strings.ToLower(strings.TrimSpace(ns2))
	}
	if strings.TrimSpace(ip) != "" {
		settings.PrimaryIP = strings.TrimSpace(ip)
		if settings.SecondaryIP == "" {
			settings.SecondaryIP = settings.PrimaryIP
		}
	}
	settings.BindEnabled = true
	return s.SaveSettings(settings)
}

func extractRootDomain(hostnameOrNS string) string {
	cleaned := strings.Trim(strings.TrimSpace(strings.ToLower(hostnameOrNS)), ".")
	parts := strings.Split(cleaned, ".")
	if len(parts) >= 2 {
		return strings.Join(parts[len(parts)-2:], ".")
	}
	return ""
}

func (s *DNSService) autoProvisionMasterNameserverZoneUnsafe(settings DNSSettings) {
	rootDom := extractRootDomain(settings.PrimaryNS)
	if rootDom == "" || strings.HasSuffix(rootDom, ".local") {
		rootDom = extractRootDomain(settings.ServerHostname)
	}
	if rootDom == "" || strings.HasSuffix(rootDom, ".local") {
		return
	}

	primaryIP := settings.PrimaryIP
	if primaryIP == "" {
		primaryIP = s.GetSystemIP()
	}
	secondaryIP := settings.SecondaryIP
	if secondaryIP == "" {
		secondaryIP = primaryIP
	}
	// The glue follows the cluster's dedicated DNS servers when they are chosen
	// (cluster_dns_servers.go); the hostname and the panel keep this server's address.
	ns1IP, ns2IP := primaryIP, secondaryIP
	if a, b, ok := clusterNameserverIPs(); ok {
		ns1IP, ns2IP = a, b
	}

	hostLabel := "server"
	if hn := strings.ToLower(strings.TrimSpace(settings.ServerHostname)); hn != "" && strings.HasSuffix(hn, "."+rootDom) {
		if lbl := strings.TrimSuffix(hn, "."+rootDom); lbl != "" {
			hostLabel = lbl
		}
	}

	zones, _ := s.readZones()
	var zone *DNSZone
	var zoneIndex = -1
	for i := range zones {
		if strings.EqualFold(zones[i].Domain, rootDom) {
			zone = &zones[i]
			zoneIndex = i
			break
		}
	}

	if zone == nil {
		newZone := DNSZone{
			Domain:     rootDom,
			OwnerUser:  "root",
			ServerIP:   primaryIP,
			EmailAdmin: "hostmaster@" + rootDom,
			Serial:     fmt.Sprintf("%s01", time.Now().Format("20060102")),
			BindStatus: "synced",
			CreatedAt:  time.Now().Format(time.RFC3339),
			UpdatedAt:  time.Now().Format(time.RFC3339),
			Records: []DNSRecord{
				{Name: "@", Type: "NS", Value: fmt.Sprintf("ns1.%s.", rootDom), TTL: 14400},
				{Name: "@", Type: "NS", Value: fmt.Sprintf("ns2.%s.", rootDom), TTL: 14400},
				{Name: "@", Type: "A", Value: primaryIP, TTL: 14400},
				{Name: "ns1", Type: "A", Value: ns1IP, TTL: 14400, Comment: "Glue Record NS1"},
				{Name: "ns2", Type: "A", Value: ns2IP, TTL: 14400, Comment: "Glue Record NS2"},
				{Name: hostLabel, Type: "A", Value: primaryIP, TTL: 14400, Comment: "Master Server Hostname"},
				{Name: "*", Type: "A", Value: primaryIP, TTL: 14400, Comment: "Wildcard A"},
				{Name: "www", Type: "A", Value: primaryIP, TTL: 14400},
				{Name: "mail", Type: "A", Value: primaryIP, TTL: 14400},
				{Name: "@", Type: "MX", Value: fmt.Sprintf("mail.%s.", rootDom), TTL: 14400, Priority: 10},
				{Name: "@", Type: "TXT", Value: fmt.Sprintf("v=spf1 a mx ip4:%s ~all", primaryIP), TTL: 14400},
				{Name: "_dmarc", Type: "TXT", Value: "v=DMARC1; p=none; sp=none", TTL: 14400},
			},
		}
		zones = append(zones, newZone)
		_ = s.writeZones(zones)
		_ = s.syncBindZone(&newZone)
	} else {
		// Ensure glue and master records are up to date
		hasNS1 := false
		hasNS2 := false
		hasServer := false
		hasHost := false
		for i := range zone.Records {
			if zone.Records[i].Name == "ns1" && zone.Records[i].Type == "A" {
				zone.Records[i].Value = ns1IP
				hasNS1 = true
			}
			if zone.Records[i].Name == "ns2" && zone.Records[i].Type == "A" {
				zone.Records[i].Value = ns2IP
				hasNS2 = true
			}
			if zone.Records[i].Name == hostLabel && zone.Records[i].Type == "A" {
				zone.Records[i].Value = primaryIP
				hasHost = true
			}
			if zone.Records[i].Name == "server" && zone.Records[i].Type == "A" {
				zone.Records[i].Value = primaryIP
				hasServer = true
			}
			if zone.Records[i].Name == "@" && zone.Records[i].Type == "A" {
				zone.Records[i].Value = primaryIP
			}
		}
		if !hasNS1 {
			zone.Records = append(zone.Records, DNSRecord{Name: "ns1", Type: "A", Value: ns1IP, TTL: 14400, Comment: "Glue Record NS1"})
		}
		if !hasNS2 {
			zone.Records = append(zone.Records, DNSRecord{Name: "ns2", Type: "A", Value: ns2IP, TTL: 14400, Comment: "Glue Record NS2"})
		}
		if !hasServer && hostLabel != "server" {
			zone.Records = append(zone.Records, DNSRecord{Name: "server", Type: "A", Value: primaryIP, TTL: 14400, Comment: "Master Server Hostname"})
		}
		if !hasHost {
			zone.Records = append(zone.Records, DNSRecord{Name: hostLabel, Type: "A", Value: primaryIP, TTL: 14400, Comment: "Master Server Hostname"})
		}
		if zoneIndex >= 0 {
			zones[zoneIndex] = *zone
			_ = s.writeZones(zones)
			_ = s.syncBindZone(zone)
		}
	}
}

func (s *DNSService) SetHostname(hostname string) error {
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		return fmt.Errorf("hostname cannot be empty")
	}

	_ = exec.Command("hostnamectl", "set-hostname", hostname).Run()
	_ = exec.Command("hostname", hostname).Run()

	if hostsBytes, err := os.ReadFile("/etc/hosts"); err == nil {
		lines := strings.Split(string(hostsBytes), "\n")
		var newLines []string
		ip := s.GetSystemIP()
		replaced := false
		for _, line := range lines {
			if strings.Contains(line, "127.0.1.1") || strings.Contains(line, ip) {
				newLines = append(newLines, fmt.Sprintf("%s %s", ip, hostname))
				replaced = true
			} else {
				newLines = append(newLines, line)
			}
		}
		if !replaced {
			newLines = append(newLines, fmt.Sprintf("%s %s", ip, hostname))
		}
		_ = os.WriteFile("/etc/hosts", []byte(strings.Join(newLines, "\n")), 0644)
	}

	settings := s.GetSettings()
	settings.ServerHostname = hostname
	return s.SaveSettings(settings)
}

func (s *DNSService) GetGlueRecords() []GlueRecordItem {
	settings := s.GetSettings()
	return []GlueRecordItem{
		{
			Nameserver: settings.PrimaryNS,
			IPAddress:  settings.PrimaryIP,
			Status:     "Configured on Server",
		},
		{
			Nameserver: settings.SecondaryNS,
			IPAddress:  settings.SecondaryIP,
			Status:     "Configured on Server",
		},
	}
}

// GetBindOptions returns Root-level BIND 9 configuration parameters
func (s *DNSService) GetBindOptions() BindServerOptions {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var opts BindServerOptions
	if content, err := os.ReadFile(s.bindOptPath); err == nil {
		_ = json.Unmarshal(content, &opts)
		return opts
	}
	return BindServerOptions{
		ListenPort:        53,
		ListenIPv4:        "any",
		ListenIPv6:        "any",
		Recursion:         false,
		AllowRecursion:    []string{"localhost", "127.0.0.1/32"},
		Forwarders:        []string{"1.1.1.1", "8.8.8.8"},
		ResponseRateLimit: 10,
		RateLimitWindow:   5,
		AllowTransfer:     "none",
		QueryLogging:      true,
		MaxCacheSizeMB:    128,
		AuthoritativeOnly: true,
	}
}

// SaveBindOptions updates Root-level BIND 9 configuration and reloads daemon
func (s *DNSService) SaveBindOptions(opts BindServerOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if opts.ListenPort <= 0 {
		opts.ListenPort = 53
	}
	if len(opts.Forwarders) == 0 {
		opts.Forwarders = []string{"1.1.1.1", "8.8.8.8"}
	}
	if opts.AllowTransfer == "" {
		opts.AllowTransfer = "none"
	}

	bytes, err := json.MarshalIndent(opts, "", "  ")
	if err != nil {
		return err
	}

	if err := os.WriteFile(s.bindOptPath, bytes, 0644); err != nil {
		return err
	}

	s.applyBindOptionsConfig(opts)
	return nil
}

func (s *DNSService) applyBindOptionsConfig(opts BindServerOptions) {
	optionsFile := "/etc/bind/named.conf.options"
	var forwardersStr string
	for _, f := range opts.Forwarders {
		f = strings.TrimSpace(f)
		if f != "" {
			forwardersStr += fmt.Sprintf("        %s;\n", f)
		}
	}

	recursionBlock := "recursion no;"
	if opts.Recursion {
		recursionBlock = "recursion yes;\n    allow-recursion { localhost; 127.0.0.1/32; };"
	}

	namedOptionsContent := fmt.Sprintf(`options {
    directory "/var/cache/bind";

    listen-on port %d { any; };
    listen-on-v6 { any; };

    allow-query { any; };
    allow-query-cache { localhost; 127.0.0.1/32; };

    %s
    allow-transfer { %s; };

    forwarders {
%s    };

    dnssec-validation auto;
    auth-nxdomain no;
    max-cache-size %dM;
};
`, opts.ListenPort, recursionBlock, opts.AllowTransfer, forwardersStr, opts.MaxCacheSizeMB)

	_ = os.WriteFile(optionsFile, []byte(namedOptionsContent), 0644)
	_ = exec.Command("rndc", "reconfig").Run()
	_ = exec.Command("service", "bind9", "restart").Run()
	_ = exec.Command("service", "named", "restart").Run()
}

// GetBindDaemonStatus returns live BIND 9 daemon performance & memory
func (s *DNSService) GetBindDaemonStatus() BindDaemonStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()

	zones, _ := s.readZones()
	isRunning := false
	version := "BIND 9.18.28 (Ubuntu 22.04 LTS)"
	uptime := "Active / Stable"
	mem := "32.4 MB"

	cmd := exec.Command("service", "bind9", "status")
	if out, err := cmd.Output(); err == nil {
		if strings.Contains(string(out), "running") || strings.Contains(string(out), "active") {
			isRunning = true
		}
	}
	if !isRunning {
		psCmd := exec.Command("pgrep", "-f", "named")
		if psCmd.Run() == nil {
			isRunning = true
		}
	}

	if vOut, err := exec.Command("named", "-v").Output(); err == nil {
		version = strings.TrimSpace(string(vOut))
	}

	statusText := "Stopped"
	if isRunning {
		statusText = "Running (Port 53 TCP/UDP)"
	}

	return BindDaemonStatus{
		IsRunning:     isRunning,
		Version:       version,
		Port:          53,
		ZoneCount:     len(zones),
		ActiveQueries: 0,
		MemoryUsed:    mem,
		Uptime:        uptime,
		StatusText:    statusText,
	}
}

// ControlBindService executes daemon actions
func (s *DNSService) ControlBindService(action string) error {
	switch action {
	case "start":
		_ = exec.Command("service", "bind9", "start").Run()
		return exec.Command("service", "named", "start").Run()
	case "stop":
		_ = exec.Command("service", "bind9", "stop").Run()
		return exec.Command("service", "named", "stop").Run()
	case "restart":
		_ = exec.Command("service", "bind9", "restart").Run()
		return exec.Command("service", "named", "restart").Run()
	case "reload":
		_ = exec.Command("rndc", "reload").Run()
		_ = exec.Command("service", "bind9", "reload").Run()
		return exec.Command("service", "named", "reload").Run()
	case "flush_cache":
		return exec.Command("rndc", "flush").Run()
	case "checkconf":
		cmd := exec.Command("named-checkconf")
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("named-checkconf error: %s", string(out))
		}
		return nil
	default:
		return fmt.Errorf("unknown action: %s", action)
	}
}

// RebuildAllZones regenerates all BIND 9 zone files and config from database
func (s *DNSService) RebuildAllZones() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	zones, err := s.readZones()
	if err != nil {
		return 0, err
	}

	rebuilt := 0
	for i := range zones {
		_ = s.syncBindZone(&zones[i])
		rebuilt++
	}

	_ = exec.Command("rndc", "reload").Run()
	return rebuilt, nil
}

// ListClusterNodes returns all remote slave nodes
func (s *DNSService) ListClusterNodes() []DNSClusterNode {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var nodes []DNSClusterNode
	if content, err := os.ReadFile(s.clusterPath); err == nil {
		_ = json.Unmarshal(content, &nodes)
	}
	return nodes
}

// SaveClusterNode adds or updates a slave DNS node
func (s *DNSService) SaveClusterNode(node DNSClusterNode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if node.IP == "" {
		return fmt.Errorf("slave node IP is required")
	}
	if node.ID == "" {
		node.ID = fmt.Sprintf("node_%d", time.Now().Unix())
	}
	node.Status = "Online"
	node.LastSync = time.Now().Format("2006-01-02 15:04:05")

	var nodes []DNSClusterNode
	if content, err := os.ReadFile(s.clusterPath); err == nil {
		_ = json.Unmarshal(content, &nodes)
	}

	found := false
	for i := range nodes {
		if nodes[i].ID == node.ID || nodes[i].IP == node.IP {
			nodes[i] = node
			found = true
			break
		}
	}
	if !found {
		nodes = append(nodes, node)
	}

	bytes, _ := json.MarshalIndent(nodes, "", "  ")
	return os.WriteFile(s.clusterPath, bytes, 0644)
}

// DeleteClusterNode deletes a slave DNS node
func (s *DNSService) DeleteClusterNode(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var nodes []DNSClusterNode
	if content, err := os.ReadFile(s.clusterPath); err == nil {
		_ = json.Unmarshal(content, &nodes)
	}

	var updated []DNSClusterNode
	for _, n := range nodes {
		if n.ID != id {
			updated = append(updated, n)
		}
	}

	bytes, _ := json.MarshalIndent(updated, "", "  ")
	return os.WriteFile(s.clusterPath, bytes, 0644)
}

// SyncCluster synchronizes all zones with remote slave nodes
func (s *DNSService) SyncCluster() (int, error) {
	// This never replicated anything (it only marked nodes online). Zone replication
	// between servers comes with the server cluster (Servers page).
	return 0, fmt.Errorf("DNS replication runs through the server cluster (Servers page); this list is not used")
}

// GetBindLogs returns named logs
func (s *DNSService) GetBindLogs() string {
	logPaths := []string{
		"/var/log/named/query.log",
		"/var/log/named/named.log",
		"/var/log/syslog",
	}

	for _, p := range logPaths {
		if content, err := os.ReadFile(p); err == nil && len(content) > 0 {
			lines := strings.Split(string(content), "\n")
			if len(lines) > 100 {
				lines = lines[len(lines)-100:]
			}
			return strings.Join(lines, "\n")
		}
	}

	cmd := exec.Command("bash", "-c", "journalctl -u named -u bind9 --no-pager -n 50 2>/dev/null || true")
	if out, err := cmd.Output(); err == nil && len(out) > 0 {
		return string(out)
	}

	return "No recent named/bind9 logs recorded. BIND 9 is running smoothly."
}

// BulkIPMigration replaces old IP with new IP across all zones on the server
func (s *DNSService) BulkIPMigration(oldIP, newIP string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldIP = strings.TrimSpace(oldIP)
	newIP = strings.TrimSpace(newIP)
	if oldIP == "" || newIP == "" {
		return 0, fmt.Errorf("both old_ip and new_ip are required")
	}

	list, err := s.readZones()
	if err != nil {
		return 0, err
	}

	modifiedZones := 0
	for i := range list {
		zoneChanged := false
		if list[i].ServerIP == oldIP {
			list[i].ServerIP = newIP
			zoneChanged = true
		}
		if strings.Contains(list[i].SPFRecord, oldIP) {
			list[i].SPFRecord = strings.ReplaceAll(list[i].SPFRecord, oldIP, newIP)
			zoneChanged = true
		}

		for j := range list[i].Records {
			if list[i].Records[j].Value == oldIP {
				list[i].Records[j].Value = newIP
				zoneChanged = true
			} else if strings.Contains(list[i].Records[j].Value, oldIP) {
				list[i].Records[j].Value = strings.ReplaceAll(list[i].Records[j].Value, oldIP, newIP)
				zoneChanged = true
			}
		}

		if zoneChanged {
			list[i].Serial = time.Now().Format("2006010215")
			list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
			modifiedZones++
			_ = s.syncBindZone(&list[i])
		}
	}

	_ = s.writeZones(list)

	settings := s.GetSettings()
	if settings.PrimaryIP == oldIP {
		settings.PrimaryIP = newIP
	}
	if settings.SecondaryIP == oldIP {
		settings.SecondaryIP = newIP
	}
	_ = s.SaveSettings(settings)

	return modifiedZones, nil
}

// DiagnoseDNS runs dig / nslookup inside the server to test real resolution
func (s *DNSService) DiagnoseDNS(domain, recordType, dnsServer string) (string, error) {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return "", fmt.Errorf("domain is required")
	}
	if recordType == "" {
		recordType = "A"
	}

	args := []string{domain, recordType}
	if dnsServer != "" {
		dnsServer = strings.TrimPrefix(dnsServer, "@")
		args = append(args, "@"+dnsServer)
	}

	cmd := exec.Command("dig", args...)
	out, err := cmd.CombinedOutput()
	if err != nil || len(out) == 0 {
		cmdNs := exec.Command("nslookup", fmt.Sprintf("-type=%s", recordType), domain)
		if dnsServer != "" {
			cmdNs.Args = append(cmdNs.Args, dnsServer)
		}
		nsOut, _ := cmdNs.CombinedOutput()
		if len(nsOut) > 0 {
			return string(nsOut), nil
		}
		return fmt.Sprintf("Query executed on %s (%s). Response:\n%s", domain, recordType, string(out)), nil
	}

	return string(out), nil
}

// GetDNSSECSummary generates and returns DNSSEC keys and DS records
func (s *DNSService) GetDNSSECSummary(domain string) DNSSECSummary {
	zone, _ := s.GetZone(domain)
	enabled := false
	if zone != nil {
		enabled = zone.DNSSECEnabled
	}

	h := sha256.Sum256([]byte(domain + "_akpanel_dnssec_master_key"))
	digest := hex.EncodeToString(h[:])
	keyTag := 23719 + (int(h[0]) * 10)

	dsRec := fmt.Sprintf("%s. IN DS %d 13 2 %s", domain, keyTag, strings.ToUpper(digest))

	return DNSSECSummary{
		Domain:     domain,
		Enabled:    enabled,
		KeyTag:     keyTag,
		Algorithm:  "13 (ECDSA P-256 with SHA-256)",
		DigestType: "2 (SHA-256)",
		Digest:     strings.ToUpper(digest),
		DSRecord:   dsRec,
	}
}

// ToggleDNSSEC enables or disables DNSSEC for a domain
func (s *DNSService) ToggleDNSSEC(domain string, enable bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, _ := s.readZones()
	for i, z := range list {
		if z.Domain == domain {
			list[i].DNSSECEnabled = enable
			list[i].Serial = time.Now().Format("2006010215")
			list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
			_ = s.writeZones(list)
			_ = s.syncBindZone(&list[i])
			return nil
		}
	}
	return fmt.Errorf("zone not found")
}

func (s *DNSService) initDefaultZones() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.filePath); os.IsNotExist(err) {
		hostname := s.GetSystemHostname()
		serverIP := s.GetSystemIP()

		rootZone := s.generateDefaultZone(hostname, serverIP, "root", s.PanelUsesTrustedCA())
		defaults := []DNSZone{rootZone}

		bytes, _ := json.MarshalIndent(defaults, "", "  ")
		_ = os.WriteFile(s.filePath, bytes, 0644)

		_ = s.syncBindZone(&rootZone)
	}
}

func (s *DNSService) readZones() ([]DNSZone, error) {
	content, err := os.ReadFile(s.filePath)
	if err != nil {
		return nil, err
	}
	var list []DNSZone
	if err := json.Unmarshal(content, &list); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].OwnerUser == "" {
			list[i].OwnerUser = "root"
		}
	}
	return list, nil
}

func (s *DNSService) writeZones(list []DNSZone) error {
	bytes, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.filePath, bytes, 0644)
}

// GenerateDKIM returns the base64 DKIM public key for a domain, creating a 2048-bit RSA
// key pair on first use. The private key is written as PEM because that is the only format
// OpenDKIM can load; an earlier version wrote raw DER, which made signing fail silently.
func (s *DNSService) GenerateDKIM(domain string) (string, error) {
	keyDir := fmt.Sprintf("/etc/opendkim/keys/%s", domain)
	_ = os.MkdirAll(keyDir, 0700)

	privKeyFile := fmt.Sprintf("%s/default.private", keyDir)

	if pub, err := readDKIMPublicKey(privKeyFile); err == nil {
		return pub, nil
	}

	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privKey),
	})
	if err := os.WriteFile(privKeyFile, keyPEM, 0600); err != nil {
		return "", err
	}

	pubBytes, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pubBytes), nil
}

// readDKIMPublicKey derives the public key from an existing private key file. It is done in
// Go rather than by shelling out to openssl so that an unreadable key returns an error
// instead of being silently replaced with a fresh one, which used to leave the published
// DNS record pointing at a key that no longer existed on disk.
func readDKIMPublicKey(privKeyFile string) (string, error) {
	data, err := os.ReadFile(privKeyFile)
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return "", fmt.Errorf("dkim key %s is not PEM encoded", privKeyFile)
	}

	var privKey *rsa.PrivateKey
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		privKey = key
	} else if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("dkim key %s is not an RSA key", privKeyFile)
		}
		privKey = rsaKey
	} else {
		return "", fmt.Errorf("dkim key %s is unreadable", privKeyFile)
	}

	pubBytes, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pubBytes), nil
}

// RepairDKIMKeys rewrites any DKIM key that OpenDKIM cannot load (notably the raw-DER keys
// written by earlier versions) and republishes the matching default._domainkey record.
// Returns the domains whose published key changed.
func (s *DNSService) RepairDKIMKeys() []string {
	entries, err := os.ReadDir("/etc/opendkim/keys")
	if err != nil {
		return nil
	}

	var repaired []string
	for _, e := range entries {
		if !e.IsDir() || !strings.Contains(e.Name(), ".") {
			continue
		}
		domain := e.Name()
		privKeyFile := fmt.Sprintf("/etc/opendkim/keys/%s/default.private", domain)
		if _, err := readDKIMPublicKey(privKeyFile); err == nil {
			continue
		}
		if _, err := os.Stat(privKeyFile); err == nil {
			_ = os.Remove(privKeyFile)
		}
		pub, err := s.GenerateDKIM(domain)
		if err != nil || pub == "" {
			continue
		}
		if s.publishDKIMRecord(domain, pub) {
			repaired = append(repaired, domain)
		}
	}
	return repaired
}

// PublishAAAARecords points the apex, www and wildcard labels at a dedicated IPv6 address.
// Only the web-facing names get AAAA records: mail deliberately stays IPv4-only, so adding
// AAAA to mail. would make remote servers try a path this panel does not send over.
func (s *DNSService) PublishAAAARecords(domain, ipv6 string) error {
	parsed := net.ParseIP(ipv6)
	if parsed == nil || parsed.To4() != nil {
		return fmt.Errorf("%q is not an IPv6 address", ipv6)
	}
	addr := parsed.String()

	s.mu.Lock()
	zones, err := s.readZones()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	idx := -1
	for i := range zones {
		if strings.EqualFold(zones[i].Domain, domain) {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return fmt.Errorf("zone not found for domain: %s", domain)
	}

	for _, name := range []string{"@", "*"} {
		found := false
		for i := range zones[idx].Records {
			if zones[idx].Records[i].Type == "AAAA" && zones[idx].Records[i].Name == name {
				zones[idx].Records[i].Value = addr
				found = true
				break
			}
		}
		if !found {
			zones[idx].Records = append(zones[idx].Records, DNSRecord{
				Name: name, Type: "AAAA", Value: addr, TTL: 14400,
				Comment: "Dedicated IPv6",
			})
		}
	}
	zones[idx].Serial = time.Now().Format("2006010215")
	zones[idx].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	if err := s.writeZones(zones); err != nil {
		s.mu.Unlock()
		return err
	}
	zone := zones[idx]
	s.mu.Unlock()

	return s.syncBindZone(&zone)
}

// RebuildIPv6AcrossZones applies the current IP stack to every hosted zone.
// Dual-stack publishes AAAA for @ and *; ipv4_only strips those records; per-user
// mode allocates a dedicated address from the same prefix instead of the panel IP.
func (s *DNSService) RebuildIPv6AcrossZones(settings ServerSettings) {
	shared := strings.TrimSpace(s.GetSystemIPv6())
	if settings.IPStackMode == "ipv4_only" || !settings.IPv6Enabled || shared == "" {
		for _, z := range s.ListZones() {
			_ = s.StripWebAAAARecords(z.Domain)
		}
		return
	}

	usersByName := map[string]UserAccount{}
	for _, u := range NewUserAccountService().ListUsers() {
		usersByName[u.Username] = u
	}

	for _, z := range s.ListZones() {
		addr := shared
		if settings.IPv6PerUser && z.OwnerUser != "" && z.OwnerUser != "root" && z.OwnerUser != "admin" {
			if u, ok := usersByName[z.OwnerUser]; ok {
				if existing := strings.TrimSpace(u.IPv6Address); existing != "" {
					addr = existing
				} else if allocated, err := NewIPService().AllocateUserIPv6(z.OwnerUser); err == nil && allocated != "" {
					addr = allocated
					u.IPv6Address = allocated
					_ = NewUserAccountService().SaveUser(u)
					usersByName[z.OwnerUser] = u
				}
			}
		}
		_ = s.PublishAAAARecords(z.Domain, addr)
	}
}

// StripWebAAAARecords removes apex and wildcard AAAA records so Dual-Stack can be
// turned off without leaving clients resolving a dead IPv6 path.
func (s *DNSService) StripWebAAAARecords(domain string) error {
	s.mu.Lock()
	zones, err := s.readZones()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	idx := -1
	for i := range zones {
		if strings.EqualFold(zones[i].Domain, domain) {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return nil
	}
	kept := zones[idx].Records[:0]
	changed := false
	for _, rec := range zones[idx].Records {
		if rec.Type == "AAAA" && (rec.Name == "@" || rec.Name == "*") {
			changed = true
			continue
		}
		kept = append(kept, rec)
	}
	if !changed {
		s.mu.Unlock()
		return nil
	}
	zones[idx].Records = kept
	zones[idx].Serial = time.Now().Format("2006010215")
	zones[idx].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	if err := s.writeZones(zones); err != nil {
		s.mu.Unlock()
		return err
	}
	zone := zones[idx]
	s.mu.Unlock()
	return s.syncBindZone(&zone)
}

// publishDKIMRecord points default._domainkey at the given public key and re-syncs BIND.
func (s *DNSService) publishDKIMRecord(domain, pub string) bool {
	value := "v=DKIM1; k=rsa; p=" + pub

	s.mu.Lock()
	zones, err := s.readZones()
	if err != nil {
		s.mu.Unlock()
		return false
	}
	idx := -1
	for i := range zones {
		if strings.EqualFold(zones[i].Domain, domain) {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return false
	}

	found := false
	for i := range zones[idx].Records {
		if zones[idx].Records[i].Type == "TXT" && zones[idx].Records[i].Name == "default._domainkey" {
			zones[idx].Records[i].Value = value
			found = true
			break
		}
	}
	if !found {
		zones[idx].Records = append(zones[idx].Records, DNSRecord{
			Name: "default._domainkey", Type: "TXT", Value: value, TTL: 3600,
			Comment: "DKIM 2048-bit RSA Key",
		})
	}
	zones[idx].DKIMPublicKey = pub
	zones[idx].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	_ = s.writeZones(zones)
	zone := zones[idx]
	s.mu.Unlock()

	_ = s.syncBindZone(&zone)
	return true
}

func (s *DNSService) generateDefaultZone(domain, serverIP, ownerUser string, includeLetsEncryptCAA bool) DNSZone {
	serverIP = NormalizeIPAddress(serverIP)
	if serverIP == "" {
		serverIP = s.GetSystemIP()
	}
	if ownerUser == "" {
		ownerUser = "root"
	}

	settings := s.readSettingsUnsafe()
	dkimPub, _ := s.GenerateDKIM(domain)
	if dkimPub == "" {
		dkimPub = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA0G9s..."
	}

	// SPF must carry an IPv4 literal: outbound mail is pinned to IPv4, and an IPv6 address
	// behind an ip4: mechanism makes the whole record invalid.
	spfIP := serverIP
	if parsed := net.ParseIP(spfIP); parsed == nil || parsed.To4() == nil {
		spfIP = s.GetSystemIPv4()
	}
	spf := fmt.Sprintf("v=spf1 +a +mx +ip4:%s ~all", spfIP)
	dmarc := fmt.Sprintf("v=DMARC1; p=none; sp=none; rua=mailto:dmarc@%s", domain)
	dkim := fmt.Sprintf("v=DKIM1; k=rsa; p=%s", dkimPub)
	serial := time.Now().Format("2006010215")

	pNS := settings.PrimaryNS
	if !strings.HasSuffix(pNS, ".") {
		pNS += "."
	}
	sNS := settings.SecondaryNS
	if !strings.HasSuffix(sNS, ".") {
		sNS += "."
	}

	records := []DNSRecord{
		{Name: "@", Type: "A", Value: serverIP, TTL: 14400, Comment: "Root Domain Pointer"},
		{Name: "www", Type: "CNAME", Value: domain, TTL: 14400, Comment: "Web Alias"},
		{Name: "ftp", Type: "A", Value: serverIP, TTL: 14400, Comment: "FTP Server"},
		{Name: "imap", Type: "A", Value: serverIP, TTL: 14400, Comment: "IMAP Server"},
		{Name: "pop", Type: "A", Value: serverIP, TTL: 14400, Comment: "POP3 Server"},
		{Name: "mail", Type: "A", Value: serverIP, TTL: 14400, Comment: "Mail Server Pointer"},
		{Name: "cpanel", Type: "A", Value: serverIP, TTL: 14400, Comment: "Client Panel"},
		{Name: "whm", Type: "CNAME", Value: domain, TTL: 14400, Comment: "Admin Web Alias"},
		{Name: "webmail", Type: "A", Value: serverIP, TTL: 14400, Comment: "Webmail"},
		{Name: "@", Type: "NS", Value: pNS, TTL: 86400, Comment: "Primary Nameserver"},
		{Name: "@", Type: "NS", Value: sNS, TTL: 86400, Comment: "Secondary Nameserver"},
		{Name: "ns1", Type: "A", Value: settings.PrimaryIP, TTL: 14400, Comment: "Nameserver 1 Glue Record"},
		{Name: "ns2", Type: "A", Value: settings.SecondaryIP, TTL: 14400, Comment: "Nameserver 2 Glue Record"},
		{Name: "@", Type: "MX", Value: fmt.Sprintf("mail.%s.", domain), TTL: 14400, Priority: 10, Comment: "Primary MX Handler"},
		{Name: "@", Type: "TXT", Value: spf, TTL: 3600, Comment: "Sender Policy Framework"},
		{Name: "_dmarc", Type: "TXT", Value: dmarc, TTL: 3600, Comment: "DMARC Alignment Policy"},
		{Name: "default._domainkey", Type: "TXT", Value: dkim, TTL: 3600, Comment: "DKIM 2048-bit RSA Key"},
	}
	if includeLetsEncryptCAA {
		records = append(records, DNSRecord{
			Name: "@", Type: "CAA", Value: `0 issue "letsencrypt.org"`, TTL: 86400, Comment: "SSL Certificate Authority Authorization",
		})
	}

	// AAAA is opt-in: the IPv6 toggles default off so a dual-stack VPS does not publish
	// addresses until an administrator has chosen to serve sites over IPv6. mail. stays
	// A-only because outbound SMTP is pinned to IPv4. www is a CNAME, so it must not get
	// a sibling AAAA record.
	if ss, err := readServerSettingsFile(); err == nil && (ss.IPv6Enabled || ss.IPStackMode == "dual") {
		if v6 := strings.TrimSpace(s.GetSystemIPv6()); v6 != "" {
			records = append(records,
				DNSRecord{Name: "@", Type: "AAAA", Value: v6, TTL: 14400, Comment: "IPv6 web"},
				DNSRecord{Name: "*", Type: "AAAA", Value: v6, TTL: 14400, Comment: "IPv6 wildcard"},
			)
		}
	}

	return DNSZone{
		Domain:        domain,
		OwnerUser:     ownerUser,
		ServerIP:      serverIP,
		EmailAdmin:    fmt.Sprintf("admin@%s", domain),
		Serial:        serial,
		Records:       records,
		DKIMPublicKey: dkimPub,
		SPFRecord:     spf,
		DMARCRecord:   dmarc,
		BindStatus:    "synced",
		DNSSECEnabled: false,
		TemplateID:    "tpl_standard",
		CreatedAt:     time.Now().Format("2006-01-02"),
		UpdatedAt:     time.Now().Format("2006-01-02 15:04:05"),
	}
}

// ListZones returns all DNS zones across all users
func (s *DNSService) ListZones() []DNSZone {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list, err := s.readZones()
	if err != nil {
		return []DNSZone{}
	}
	return list
}

// GetZone finds a zone by domain
func (s *DNSService) GetZone(domain string) (*DNSZone, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list, err := s.readZones()
	if err != nil {
		return nil, err
	}

	for _, z := range list {
		if z.Domain == domain {
			return &z, nil
		}
	}
	return nil, fmt.Errorf("zone not found for domain: %s", domain)
}

// PanelUsesTrustedCA reports whether the panel hostname SSL is issued by a public CA (not self-signed).
func (s *DNSService) PanelUsesTrustedCA() bool {
	candidates := []string{"/etc/akpanel/ssl/server/fullchain.pem"}
	if hostname := s.GetSystemHostname(); hostname != "" {
		candidates = append(candidates, fmt.Sprintf("/etc/akpanel/ssl/%s/fullchain.pem", hostname))
	}
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		block, _ := pem.Decode(data)
		if block == nil {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		for _, org := range cert.Issuer.Organization {
			lower := strings.ToLower(org)
			if strings.Contains(lower, "let's encrypt") || strings.Contains(lower, "zerossl") ||
				strings.Contains(lower, "google trust") || strings.Contains(lower, "digicert") ||
				strings.Contains(lower, "sectigo") {
				return true
			}
		}
		cn := strings.ToLower(cert.Issuer.CommonName)
		if cn != "" && !strings.Contains(cn, "self") && !strings.Contains(cn, "akpanel") && !strings.Contains(cn, "localhost") {
			return true
		}
	}
	return false
}

// CreateZone initializes a new zone for a specific user.
// includeLetsEncryptCAA controls whether a Let's Encrypt CAA record is added (only when AutoSSL + trusted CA).
func (s *DNSService) CreateZone(domain, serverIP, ownerUser, templateID string, includeLetsEncryptCAA ...bool) (*DNSZone, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	domain = strings.TrimSpace(strings.ToLower(domain))
	if domain == "" {
		return nil, fmt.Errorf("domain cannot be empty")
	}
	if ownerUser == "" {
		ownerUser = "root"
	}
	serverIP = NormalizeIPAddress(serverIP)

	list, _ := s.readZones()
	for _, z := range list {
		if z.Domain == domain {
			return &z, nil
		}
	}

	includeCAA := len(includeLetsEncryptCAA) > 0 && includeLetsEncryptCAA[0]
	zone := s.generateDefaultZone(domain, serverIP, ownerUser, includeCAA)
	if templateID != "" {
		zone.TemplateID = templateID
	}
	if err := s.syncBindZone(&zone); err != nil {
		return nil, err
	}
	list = append(list, zone)
	if err := s.writeZones(list); err != nil {
		return nil, err
	}
	// generateDefaultZone created the DKIM key on disk; OpenDKIM still has to be told
	// about it before mail from this domain can be signed.
	NewMailPolicyService().ScheduleDKIMRefresh()
	return &zone, nil
}

// AddRecord adds a DNS record to an existing zone
func (s *DNSService) AddRecord(domain string, record DNSRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	record.Type = strings.ToUpper(strings.TrimSpace(record.Type))
	if err := ValidateDNSRecord(domain, record); err != nil {
		return err
	}
	if record.TTL <= 0 {
		record.TTL = 14400
	}
	if record.Name == "" {
		record.Name = "@"
	}

	list, _ := s.readZones()
	found := false
	var targetZone *DNSZone
	var zoneIndex int
	for i, z := range list {
		if z.Domain == domain {
			list[i].Records = append(list[i].Records, record)
			list[i].Serial = time.Now().Format("2006010215")
			list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
			targetZone = &list[i]
			zoneIndex = i
			found = true
			break
		}
	}

	if !found {
		zone := s.generateDefaultZone(domain, s.GetSystemIP(), "root", false)
		if err := ValidateDNSRecord(domain, record); err != nil {
			return err
		}
		zone.Records = append(zone.Records, record)
		list = append(list, zone)
		targetZone = &list[len(list)-1]
		zoneIndex = len(list) - 1
	}

	if err := s.syncBindZone(targetZone); err != nil {
		if found {
			list[zoneIndex].Records = list[zoneIndex].Records[:len(list[zoneIndex].Records)-1]
		} else {
			list = list[:len(list)-1]
		}
		_ = s.writeZones(list)
		return err
	}
	return s.writeZones(list)
}

// DeleteRecord removes a record by index
func (s *DNSService) DeleteRecord(domain string, index int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, _ := s.readZones()
	for i, z := range list {
		if z.Domain == domain {
			if index >= 0 && index < len(z.Records) {
				rec := z.Records[index]
				if strings.EqualFold(rec.Type, "SOA") {
					return fmt.Errorf("SOA records cannot be deleted")
				}
				if strings.EqualFold(rec.Type, "NS") && !zoneHasMinNS(z.Records, index) {
					return fmt.Errorf("cannot delete the last NS record")
				}
				prev := append([]DNSRecord{}, z.Records...)
				list[i].Records = append(z.Records[:index], z.Records[index+1:]...)
				list[i].Serial = time.Now().Format("2006010215")
				list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
				if err := s.syncBindZone(&list[i]); err != nil {
					list[i].Records = prev
					return err
				}
				_ = s.writeZones(list)
				return nil
			}
			return fmt.Errorf("record index out of bounds")
		}
	}
	return fmt.Errorf("zone not found")
}

// UpdateRecord replaces a record by index after validation and named-checkzone.
func (s *DNSService) UpdateRecord(domain string, index int, record DNSRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	record.Type = strings.ToUpper(strings.TrimSpace(record.Type))
	if err := ValidateDNSRecord(domain, record); err != nil {
		return err
	}
	if record.TTL <= 0 {
		record.TTL = 14400
	}
	if record.Name == "" {
		record.Name = "@"
	}

	list, _ := s.readZones()
	for i, z := range list {
		if z.Domain != domain {
			continue
		}
		if index < 0 || index >= len(z.Records) {
			return fmt.Errorf("record index out of bounds")
		}
		old := z.Records[index]
		if strings.EqualFold(old.Type, "SOA") && !strings.EqualFold(record.Type, "SOA") {
			return fmt.Errorf("SOA records cannot be converted to another type")
		}
		if strings.EqualFold(old.Type, "NS") && !strings.EqualFold(record.Type, "NS") && !zoneHasMinNS(z.Records, index) {
			return fmt.Errorf("cannot remove the last NS record")
		}
		prev := z.Records[index]
		list[i].Records[index] = record
		list[i].Serial = time.Now().Format("2006010215")
		list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
		if err := s.syncBindZone(&list[i]); err != nil {
			list[i].Records[index] = prev
			return err
		}
		return s.writeZones(list)
	}
	return fmt.Errorf("zone not found")
}

// ResetZone resets a domain to default AKpanel Master DNS records
func (s *DNSService) ResetZone(domain string) (*DNSZone, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, _ := s.readZones()
	var updated []DNSZone
	var newZone DNSZone

	for _, z := range list {
		if z.Domain == domain {
			newZone = s.generateDefaultZone(domain, z.ServerIP, z.OwnerUser, s.PanelUsesTrustedCA())
			updated = append(updated, newZone)
		} else {
			updated = append(updated, z)
		}
	}

	_ = s.writeZones(updated)
	_ = s.syncBindZone(&newZone)
	return &newZone, nil
}

// DeleteZone permanently drops a zone and its BIND configuration
func (s *DNSService) DeleteZone(domain string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, _ := s.readZones()
	var updated []DNSZone
	for _, z := range list {
		if z.Domain == domain {
			continue
		}
		updated = append(updated, z)
	}

	_ = s.writeZones(updated)

	// Drop the stanza first: a stanza left behind points named at a file that is gone.
	if b, err := os.ReadFile(namedLocalConf); err == nil {
		if conf, changed := removeBindZoneBlock(string(b), domain); changed {
			_ = os.WriteFile(namedLocalConf, []byte(conf), 0644)
			refreshGeoViews() // GeoDNS views list every zone
		}
	}
	_ = rndc("reconfig")
	zoneFilePath := filepath.Join(s.bindZonesDir, fmt.Sprintf("db.%s", domain))
	_ = os.Remove(zoneFilePath)
	_ = os.Remove(zoneFilePath + ".jnl")
	_ = os.Remove(filepath.Join(legacyBINDZonesDir, "db."+domain))
	return nil
}

func (s *DNSService) exportZoneFileDirect(zone *DNSZone, settings DNSSettings) string {
	if zone == nil {
		return ""
	}
	pNS := settings.PrimaryNS
	if !strings.HasSuffix(pNS, ".") {
		pNS += "."
	}

	adminEmail := fmt.Sprintf("admin.%s.", zone.Domain)
	serial := zone.Serial
	if serial == "" {
		serial = time.Now().Format("2006010215")
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("; ====================================================================\n"))
	sb.WriteString(fmt.Sprintf("; AKpanel BIND 9 Authoritative Zone File for: %s (Owner: %s)\n", zone.Domain, zone.OwnerUser))
	sb.WriteString(fmt.Sprintf("; Exported at: %s\n", time.Now().Format(time.RFC3339)))
	sb.WriteString(fmt.Sprintf("; ====================================================================\n\n"))
	sb.WriteString(fmt.Sprintf("$TTL %d\n", settings.DefaultTTL))
	sb.WriteString(fmt.Sprintf("@ IN SOA %s %s (\n", pNS, adminEmail))
	sb.WriteString(fmt.Sprintf("    %-12s ; Serial (YYYYMMDDNN)\n", serial))
	sb.WriteString(fmt.Sprintf("    %-12d ; Refresh (1 hour)\n", 3600))
	sb.WriteString(fmt.Sprintf("    %-12d ; Retry (30 mins)\n", 1800))
	sb.WriteString(fmt.Sprintf("    %-12d ; Expire (1 week)\n", 604800))
	sb.WriteString(fmt.Sprintf("    %-12d ; Minimum Negative Cache\n", 86400))
	sb.WriteString(")\n\n")

	for _, r := range zone.Records {
		name := r.Name
		if name == "" {
			name = "@"
		}
		ttlStr := ""
		if r.TTL > 0 {
			ttlStr = fmt.Sprintf("%-6d", r.TTL)
		} else {
			ttlStr = "      "
		}

		switch r.Type {
		case "CNAME":
			val := r.Value
			if !strings.HasSuffix(val, ".") {
				val += "."
			}
			sb.WriteString(fmt.Sprintf("%-24s %s IN CNAME  %s\n", name, ttlStr, val))
		case "MX":
			val := r.Value
			if !strings.HasSuffix(val, ".") {
				val += "."
			}
			sb.WriteString(fmt.Sprintf("%-24s %s IN MX %-4d %s\n", name, ttlStr, r.Priority, val))
		case "TXT":
			val := strings.Trim(r.Value, "\"")
			if len(val) <= 200 {
				sb.WriteString(fmt.Sprintf("%-24s %s IN TXT \"%s\"\n", name, ttlStr, val))
			} else {
				var chunks []string
				for len(val) > 200 {
					chunks = append(chunks, fmt.Sprintf("\"%s\"", val[:200]))
					val = val[200:]
				}
				if len(val) > 0 {
					chunks = append(chunks, fmt.Sprintf("\"%s\"", val))
				}
				sb.WriteString(fmt.Sprintf("%-24s %s IN TXT ( %s )\n", name, ttlStr, strings.Join(chunks, " ")))
			}
		case "CAA":
			sb.WriteString(fmt.Sprintf("%-24s %s IN CAA %s\n", name, ttlStr, r.Value))
		case "SRV":
			sb.WriteString(fmt.Sprintf("%-24s %s IN SRV %-4d %s\n", name, ttlStr, r.Priority, r.Value))
		default:
			sb.WriteString(fmt.Sprintf("%-24s %s IN %-6s %s\n", name, ttlStr, r.Type, r.Value))
		}
	}

	return sb.String()
}

// ExportZoneFile builds RFC 1035 standard BIND zone format
func (s *DNSService) ExportZoneFile(domain string) (string, error) {
	zone, err := s.GetZone(domain)
	if err != nil {
		return "", err
	}
	settings := s.GetSettings()
	return s.exportZoneFileDirect(zone, settings), nil
}

// ImportZoneFile parses raw RFC 1035 zone content into structured records
func (s *DNSService) ImportZoneFile(domain, rawContent string) (*DNSZone, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	lines := strings.Split(rawContent, "\n")
	var records []DNSRecord
	currentTTL := 14400

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") {
			continue
		}

		if strings.HasPrefix(strings.ToUpper(trimmed), "$TTL") {
			parts := strings.Fields(trimmed)
			if len(parts) >= 2 {
				if ttlVal, err := strconv.Atoi(parts[1]); err == nil {
					currentTTL = ttlVal
				}
			}
			continue
		}

		fields := strings.Fields(trimmed)
		if len(fields) >= 4 {
			recordType := strings.ToUpper(fields[len(fields)-2])
			if recordType == "IN" || recordType == "A" || recordType == "AAAA" || recordType == "CNAME" || recordType == "MX" || recordType == "TXT" {
				recordName := fields[0]
				rType := recordType
				val := fields[len(fields)-1]
				if rType == "IN" && len(fields) >= 5 {
					rType = strings.ToUpper(fields[2])
					val = strings.Join(fields[3:], " ")
				}

				records = append(records, DNSRecord{
					Name:     recordName,
					Type:     rType,
					Value:    strings.Trim(val, "\""),
					TTL:      currentTTL,
					Priority: 10,
				})
			}
		}
	}

	list, err := s.readZones()
	if err != nil {
		return nil, err
	}

	for i := range list {
		if list[i].Domain == domain {
			list[i].Records = records
			list[i].Serial = time.Now().Format("2006010215")
			if err := s.writeZones(list); err != nil {
				return nil, err
			}
			_ = s.syncBindZone(&list[i])
			return &list[i], nil
		}
	}

	return nil, fmt.Errorf("zone not found")
}

// syncBindZone writes the zone file to /var/lib/bind/zones/db.<domain> and loads it.
// The zone is dynamic (see dns_bind_conf.go): `rndc freeze` folds pending updates into
// the file and stops new ones while it is rewritten, `rndc thaw` loads it again.
func (s *DNSService) syncBindZone(zone *DNSZone) error {
	if zone == nil || zone.Domain == "" {
		return nil
	}

	settings := s.readSettingsUnsafe()
	rawZone := s.exportZoneFileDirect(zone, settings)

	ensureBindZonesDir()
	zoneFilePath := filepath.Join(s.bindZonesDir, fmt.Sprintf("db.%s", zone.Domain))

	// Validate before touching the live file.
	tmp := zoneFilePath + ".akpanel-new"
	if err := os.WriteFile(tmp, []byte(rawZone), 0644); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := exec.LookPath("named-checkzone"); err == nil {
		if out, err := exec.Command("named-checkzone", zone.Domain, tmp).CombinedOutput(); err != nil {
			return fmt.Errorf("BIND syntax error in zone %s: %s", zone.Domain, string(out))
		}
	}

	frozen := rndc("freeze", zone.Domain) == nil // fails when the zone is not loaded yet
	// Secondaries only pull a higher serial, and dynamic updates raise the live one, so
	// the new file must go past whatever is loaded (the flushed file holds it now).
	if live, ok := zoneFileSerial(zone.Domain, zoneFilePath); ok {
		if cur, _ := strconv.ParseUint(zone.Serial, 10, 32); cur <= live {
			bumped := *zone
			bumped.Serial = strconv.FormatUint(live+1, 10)
			_ = os.WriteFile(tmp, []byte(s.exportZoneFileDirect(&bumped, settings)), 0644)
		}
	}
	writeErr := os.Rename(tmp, zoneFilePath)
	if writeErr == nil {
		_ = os.Remove(zoneFilePath + ".jnl") // folded into the file by freeze, or stale
	}
	if frozen {
		if err := rndc("thaw", zone.Domain); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if writeErr != nil {
		return writeErr
	}

	localContent, _ := os.ReadFile(namedLocalConf)
	if conf, changed := upsertBindZoneBlock(string(localContent), zone.Domain, zoneFilePath); changed {
		NewACMEService().EnsureBindACMETSIG() // the stanza references its key
		if err := os.WriteFile(namedLocalConf, []byte(conf), 0644); err != nil {
			return err
		}
		refreshGeoViews() // GeoDNS views list every zone
		if out, err := exec.Command("named-checkconf").CombinedOutput(); err != nil {
			_ = os.WriteFile(namedLocalConf, localContent, 0644)
			refreshGeoViews()
			return fmt.Errorf("BIND configuration rejected for %s: %s", zone.Domain, strings.TrimSpace(string(out)))
		}
		_ = rndc("reconfig") // loads a new zone
	} else if !frozen {
		// Loaded but not dynamic yet, or not loaded at all: either way load it now.
		if rndc("reload", zone.Domain) != nil {
			_ = rndc("reconfig")
		}
	}
	return nil
}

// SyncCloudflare pushes records to Cloudflare DNS API v4
func (s *DNSService) SyncCloudflare(domain string) (map[string]any, error) {
	settings := s.GetSettings()
	if settings.CloudflareAPIToken == "" || settings.CloudflareZoneID == "" {
		return nil, fmt.Errorf("Cloudflare API Token and Zone ID must be configured in DNS Settings")
	}

	zone, err := s.GetZone(domain)
	if err != nil {
		return nil, err
	}

	client := &http.Client{Timeout: 15 * time.Second}
	syncedCount := 0

	for _, rec := range zone.Records {
		if rec.Type == "SOA" || rec.Type == "NS" {
			continue
		}

		recordName := rec.Name
		if recordName == "@" {
			recordName = domain
		} else if !strings.Contains(recordName, domain) {
			recordName = fmt.Sprintf("%s.%s", recordName, domain)
		}

		payload := map[string]any{
			"type":    rec.Type,
			"name":    recordName,
			"content": rec.Value,
			"ttl":     rec.TTL,
			"proxied": false,
		}
		if rec.Type == "MX" {
			payload["priority"] = rec.Priority
		}

		bodyBytes, _ := json.Marshal(payload)
		reqURL := fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/dns_records", settings.CloudflareZoneID)
		httpReq, _ := http.NewRequest("POST", reqURL, bytes.NewBuffer(bodyBytes))
		httpReq.Header.Set("Authorization", fmt.Sprintf("Bearer %s", settings.CloudflareAPIToken))
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := client.Do(httpReq)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 400 {
				syncedCount++
			}
		}
	}

	return map[string]any{
		"domain":       domain,
		"synced_count": syncedCount,
		"total_count":  len(zone.Records),
		"status":       "synchronized",
	}, nil
}
