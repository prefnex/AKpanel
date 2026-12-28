package services

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/net/publicsuffix"

	"goravel/app/models"
	"goravel/app/paths"
)

// The domains of a hosting account, built from the site rows (owner_username): the main
// domain, addon domains, subdomains (a name under another site of the account) and parked
// domains (aliases: their own vhost, certificate and DNS zone, serving the target's
// document root). Per-domain web extras — redirects and "force HTTPS" — are kept in
// /etc/akpanel/site_extras.json and rendered into include files every web server profile
// already loads (nginx: custom/<domain>.conf*, apache: custom/<domain>.conf*).

const siteExtrasPath = "/etc/akpanel/site_extras.json"

// SiteRedirect sends requests for a path of the domain somewhere else.
type SiteRedirect struct {
	ID       string `json:"id"`
	Path     string `json:"path"`      // "/old" or "/" for the whole site
	Match    string `json:"match"`     // exact | prefix
	Target   string `json:"target"`    // absolute URL
	Code     int    `json:"code"`      // 301 | 302 | 307 | 308
	KeepPath bool   `json:"keep_path"` // append the rest of the request path and query
	Hosts    string `json:"hosts"`     // both | bare | www
}

// SiteExtras are the per-domain settings that are not part of the stack.
type SiteExtras struct {
	AliasOf    string         `json:"alias_of,omitempty"`
	ForceHTTPS bool           `json:"force_https,omitempty"`
	Redirects  []SiteRedirect `json:"redirects,omitempty"`
}

var siteExtrasMu sync.Mutex

func readSiteExtras() map[string]SiteExtras {
	out := map[string]SiteExtras{}
	if b, err := os.ReadFile(siteExtrasPath); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func writeSiteExtras(m map[string]SiteExtras) error {
	for k, v := range m {
		if v.AliasOf == "" && !v.ForceHTTPS && len(v.Redirects) == 0 {
			delete(m, k)
		}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(siteExtrasPath), 0755)
	return os.WriteFile(siteExtrasPath, b, 0644)
}

// GetSiteExtras returns the stored extras of one domain.
func GetSiteExtras(domainName string) SiteExtras {
	siteExtrasMu.Lock()
	defer siteExtrasMu.Unlock()
	return readSiteExtras()[domainName]
}

var domainLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidateDomainName accepts a lower-case hostname with at least two labels.
func ValidateDomainName(d string) error {
	if len(d) > 253 || !strings.Contains(d, ".") {
		return fmt.Errorf("%q is not a valid domain name", d)
	}
	labels := strings.Split(d, ".")
	for _, l := range labels {
		if !domainLabelRe.MatchString(l) {
			return fmt.Errorf("%q is not a valid domain name", d)
		}
	}
	if tld := labels[len(labels)-1]; len(tld) < 2 || strings.Trim(tld, "0123456789") == "" {
		return fmt.Errorf("%q has no valid top-level domain", d)
	}
	return nil
}

// ClientDomain is one row of the account's domain list.
type ClientDomain struct {
	Domain       string        `json:"domain"`
	Kind         string        `json:"kind"` // main | addon | subdomain | alias
	Parent       string        `json:"parent,omitempty"`
	AliasOf      string        `json:"alias_of,omitempty"`
	DocumentRoot string        `json:"document_root"`
	PHPVersion   string        `json:"php_version,omitempty"`
	PHPOverride  string        `json:"php_override,omitempty"`
	SiteType     string        `json:"site_type"`
	Status       string        `json:"status"`
	ForceHTTPS   bool          `json:"force_https"`
	Redirects    int           `json:"redirects"`
	SSL          ClientSSLInfo `json:"ssl"`
	CreatedAt    string        `json:"created_at,omitempty"`
}

// ClientSSLInfo summarises the certificate a domain is served with.
type ClientSSLInfo struct {
	Status    string   `json:"status"` // valid | expiring | self_signed | none
	Issuer    string   `json:"issuer,omitempty"`
	Names     []string `json:"names,omitempty"`
	Expires   string   `json:"expires,omitempty"`
	DaysLeft  int      `json:"days_left"`
	Custom    bool     `json:"custom"`
	Pending   bool     `json:"pending"` // a request is running now
	LastError string   `json:"last_error,omitempty"`
}

func domainSSLInfo(d string) ClientSSLInfo {
	cert := filepath.Join(paths.SSLBase, d, "fullchain.pem")
	info, ok := InspectCertificateFile(cert)
	if !ok {
		s := ClientSSLInfo{Status: "none"}
		s.Pending, s.LastError = sslIssueState(d)
		return s
	}
	s := ClientSSLInfo{Issuer: info.Issuer, Names: info.DNSNames, DaysLeft: info.DaysLeft, Expires: info.ExpiryDate}
	_, err := os.Stat(filepath.Join(paths.SSLBase, d, ".custom"))
	s.Custom = err == nil
	s.Pending, s.LastError = sslIssueState(d)
	switch {
	case info.SelfSigned:
		s.Status = "self_signed"
	case info.DaysLeft < 0:
		s.Status = "expired"
	case info.DaysLeft < 15:
		s.Status = "expiring"
	default:
		s.Status = "valid"
	}
	return s
}

// accountSiteRows lists the site rows the account owns.
func accountSiteRows(username string) []models.Website {
	var rows []models.Website
	if panelOrm() == nil {
		return nil
	}
	_ = panelOrm().Query().Where("owner_username = ?", username).Order("domain").Find(&rows)
	return rows
}

// ownedSite returns the account's site row for d, or an error.
func ownedSite(username, d string) (*models.Website, error) {
	d = strings.ToLower(strings.TrimSpace(d))
	row := lookupWebsiteRow(d)
	if row == nil || row.OwnerUsername != username {
		return nil, fmt.Errorf("%s is not a domain of this account", d)
	}
	return row, nil
}

// ListClientDomains returns every domain of the account, main domain first.
func (c *ClientService) ListClientDomains(username string) []ClientDomain {
	user := c.findUser(username)
	main := ""
	accountVer := ""
	if user != nil {
		main = user.MainDomain
		accountVer = user.PHPVersion
	}
	rows := accountSiteRows(username)
	names := map[string]bool{}
	for _, r := range rows {
		names[r.Domain] = true
	}
	siteExtrasMu.Lock()
	extras := readSiteExtras()
	siteExtrasMu.Unlock()

	out := make([]ClientDomain, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		ex := extras[r.Domain]
		d := ClientDomain{
			Domain: r.Domain, DocumentRoot: r.RootPath, SiteType: r.SiteType, Status: r.Status,
			ForceHTTPS: ex.ForceHTTPS, Redirects: len(ex.Redirects), SSL: domainSSLInfo(r.Domain),
			AliasOf: ex.AliasOf,
		}
		if d.SiteType == "" {
			d.SiteType = "php"
		}
		if d.SiteType != "proxy" {
			d.PHPVersion = effectiveSitePHP(r, accountVer)
			d.PHPOverride = strings.TrimSpace(r.PHPOverride)
		}
		if r.CreatedAt != nil {
			d.CreatedAt = r.CreatedAt.ToDateTimeString()
		}
		switch {
		case r.Domain == main:
			d.Kind = "main"
		case ex.AliasOf != "":
			d.Kind = "alias"
		default:
			if p := parentSite(r.Domain, names); p != "" {
				d.Kind, d.Parent = "subdomain", p
			} else {
				d.Kind = "addon"
			}
		}
		out = append(out, d)
	}
	rank := map[string]int{"main": 0, "addon": 1, "subdomain": 2, "alias": 3}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Kind] != rank[out[j].Kind] {
			return rank[out[i].Kind] < rank[out[j].Kind]
		}
		return out[i].Domain < out[j].Domain
	})
	return out
}

// clientDocroot resolves a document root the client asked for (relative to the home, or
// absolute inside it); "" gives the default for the domain.
func clientDocroot(username, d, requested string) (string, error) {
	home := paths.UserHome(username)
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return paths.UserDomainRoot(username, d), nil
	}
	if !strings.HasPrefix(requested, "/") {
		requested = filepath.Join(home, requested)
	}
	clean := filepath.Clean(requested)
	if clean == home || !strings.HasPrefix(clean, home+"/") {
		return "", fmt.Errorf("the document root must be a folder inside %s", home)
	}
	for _, reserved := range []string{"mail", ".ssh", "logs", "tmp", ".akpanel"} {
		if clean == filepath.Join(home, reserved) || strings.HasPrefix(clean, filepath.Join(home, reserved)+"/") {
			return "", fmt.Errorf("%s cannot be a document root", clean)
		}
	}
	// The path is written into the web server configuration.
	if !safeConfigPath(clean) {
		return "", fmt.Errorf("the document root may not contain spaces or any of ; { } \" ' $ # %% < > * ? [ ] |")
	}
	return clean, nil
}

func (c *ClientService) accountPHP(username string) (string, string) {
	user := c.findUser(username)
	ver := paths.DefaultPHPVersion()
	engine := "nginx"
	pkgID := "default"
	if user != nil {
		ver = paths.DetectInstalledPHPVersion(user.PHPVersion)
		if user.PackageID != "" {
			pkgID = user.PackageID
		}
	}
	if pkg, err := NewPackagesService().GetPackage(pkgID); err == nil && pkg.DefaultWebEngine != "" {
		engine = pkg.DefaultWebEngine
	}
	return ver, engine
}

// provisionClientSite creates the vhost and the site row of one domain of the account.
func (c *ClientService) provisionClientSite(username, d, root string, starter bool) error {
	tenant, err := LookupTenant(username)
	if err != nil {
		return err
	}
	if err := tenant.Do(func() error { return os.MkdirAll(root, 0755) }); err != nil {
		return fmt.Errorf("create %s: %w", root, err)
	}
	if starter {
		index := filepath.Join(root, "index.php")
		if _, err := os.Stat(index); os.IsNotExist(err) {
			if entries, _ := os.ReadDir(root); len(entries) == 0 {
				// As the account: the folder is its own, and root must not follow a link in it.
				_ = tenant.Do(func() error { return WriteWelcomeIndex(index, d, username) })
			}
		}
	}
	ver, engine := c.accountPHP(username)
	cfg := WebsiteConfig{
		Domain: d, RootPath: root, ServerEngine: engine, PHPVersion: ver, OwnerUsername: username,
		PHPSocket: "unix:" + paths.PHPSocketForUser(ver, username), SiteType: "php", SkipOwnershipFix: true,
		TemplateID: "custom",
	}
	UpsertWebsiteRecord(cfg)
	if err := c.nginxService.CreateWebsite(cfg); err != nil {
		if panelOrm() != nil {
			_, _ = panelOrm().Query().Where("domain = ?", d).Delete(&models.Website{})
		}
		return err
	}
	return nil
}

// accountDomainCount is what the package's domain limit counts: the main domain, addon
// domains and parked domains. Subdomains live under one of those and are not counted.
func (c *ClientService) accountDomainCount(username string) int {
	n := 0
	for _, d := range c.ListClientDomains(username) {
		if d.Kind != "subdomain" {
			n++
		}
	}
	return n
}

// siteOwners maps every hosted domain to its account.
func siteOwners() map[string]string {
	m := map[string]string{}
	for _, r := range allSiteRows() {
		m[strings.ToLower(r.Domain)] = r.OwnerUsername
	}
	return m
}

// publicMailDomains are never hosted for an account: mail from every other account to them
// would be delivered here, to that account, instead of to the real provider.
var publicMailDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "google.com": true, "outlook.com": true, "hotmail.com": true,
	"live.com": true, "msn.com": true, "microsoft.com": true, "yahoo.com": true, "ymail.com": true,
	"icloud.com": true, "me.com": true, "mac.com": true, "apple.com": true, "aol.com": true, "proton.me": true,
	"protonmail.com": true, "gmx.com": true, "gmx.net": true, "gmx.de": true, "web.de": true, "mail.com": true,
	"mail.ru": true, "yandex.ru": true, "yandex.com": true, "zoho.com": true, "qq.com": true, "163.com": true,
}

// domainConflict refuses names that would take over another account's domain (a name above
// or below it), a public suffix such as com.eg, or a public mail provider.
func domainConflict(username, d string, owners map[string]string) error {
	labels := strings.Split(d, ".")
	for i := range labels {
		if publicMailDomains[strings.Join(labels[i:], ".")] {
			return fmt.Errorf("%s belongs to a public provider and cannot be hosted here", d)
		}
	}
	if suffix, icann := publicsuffix.PublicSuffix(d); icann && suffix == d {
		return fmt.Errorf("%s is a public domain ending, not a domain name", d)
	}
	for other, owner := range owners {
		if owner == username || other == "" {
			continue
		}
		if strings.HasSuffix(d, "."+other) || strings.HasSuffix(other, "."+d) {
			return fmt.Errorf("%s conflicts with a domain of another account on this server", d)
		}
	}
	return nil
}

func (c *ClientService) checkNewDomain(username, d string, counted bool) error {
	if err := ValidateDomainName(d); err != nil {
		return err
	}
	if lookupWebsiteRow(d) != nil {
		return fmt.Errorf("%s is already hosted on this server", d)
	}
	if err := domainConflict(username, d, siteOwners()); err != nil {
		return err
	}
	if h := strings.ToLower(panelHostname()); d == h || GetWebStack().isRegisteredService(d) {
		return fmt.Errorf("%s is used by the server itself", d)
	}
	for _, z := range c.dnsService.ListZones() {
		if strings.EqualFold(z.Domain, d) && isAccountOwner(z.OwnerUser) && z.OwnerUser != username {
			return fmt.Errorf("%s is already hosted on this server", d)
		}
	}
	if counted {
		if err := CheckCountLimit(username, "domains", c.accountDomainCount(username)); err != nil {
			return err
		}
	}
	return nil
}

// AddAddonDomain hosts a new domain with its own document root and DNS zone.
func (c *ClientService) AddAddonDomain(username, d, docroot string) (string, error) {
	d = strings.ToLower(strings.TrimSpace(d))
	if err := c.checkNewDomain(username, d, true); err != nil {
		return "", err
	}
	if parentSite(d, siteNameSet()) != "" {
		return "", fmt.Errorf("%s is under a domain hosted here: add it as a subdomain", d)
	}
	root, err := clientDocroot(username, d, docroot)
	if err != nil {
		return "", err
	}
	if err := c.provisionClientSite(username, d, root, true); err != nil {
		return "", err
	}
	_, _ = c.dnsService.CreateZone(d, c.dnsService.GetSystemIPv4(), username, "default")
	requestCertificate(d)
	return fmt.Sprintf("%s is live at %s. A certificate is being requested in the background.", d, root), nil
}

func siteNameSet() map[string]bool {
	names := map[string]bool{}
	for _, r := range allSiteRows() {
		names[r.Domain] = true
	}
	return names
}

// AddSubdomain hosts label.parent, where parent is one of the account's domains.
func (c *ClientService) AddSubdomain(username, label, parent, docroot string) (string, error) {
	label = strings.ToLower(strings.Trim(strings.TrimSpace(label), "."))
	parent = strings.ToLower(strings.TrimSpace(parent))
	if _, err := ownedSite(username, parent); err != nil {
		return "", err
	}
	if label == "" || label == "www" {
		return "", fmt.Errorf("enter a subdomain name other than www")
	}
	for _, l := range strings.Split(label, ".") {
		if !domainLabelRe.MatchString(l) {
			return "", fmt.Errorf("%q is not a valid subdomain name", label)
		}
	}
	for _, reserved := range []string{"cpanel", "webmail", "mail", "ftp", "imap", "pop", "smtp", "autoconfig", "autodiscover"} {
		if label == reserved {
			return "", fmt.Errorf("%s.%s is a service name of the domain", label, parent)
		}
	}
	d := label + "." + parent
	if err := c.checkNewDomain(username, d, false); err != nil {
		return "", err
	}
	if strings.TrimSpace(docroot) == "" {
		docroot = filepath.Join(filepath.Dir(paths.UserDomainRoot(username, parent)), label)
	}
	root, err := clientDocroot(username, d, docroot)
	if err != nil {
		return "", err
	}
	if err := c.provisionClientSite(username, d, root, true); err != nil {
		return "", err
	}
	note := AddSubdomainRecord(parent, label)
	requestCertificate(d)
	return fmt.Sprintf("%s is live at %s (%s).", d, root, note), nil
}

// AddAliasDomain parks d on target: same document root and PHP, its own vhost, zone and
// certificate.
func (c *ClientService) AddAliasDomain(username, d, target string) (string, error) {
	d = strings.ToLower(strings.TrimSpace(d))
	t, err := ownedSite(username, target)
	if err != nil {
		return "", err
	}
	if ex := GetSiteExtras(t.Domain); ex.AliasOf != "" {
		return "", fmt.Errorf("%s is itself parked on %s: park on %s instead", t.Domain, ex.AliasOf, ex.AliasOf)
	}
	if err := c.checkNewDomain(username, d, true); err != nil {
		return "", err
	}
	if t.SiteType == "proxy" {
		return "", fmt.Errorf("%s runs an application; point a domain at it from its application settings", t.Domain)
	}
	siteExtrasMu.Lock()
	m := readSiteExtras()
	ex := m[d]
	ex.AliasOf = t.Domain
	m[d] = ex
	err = writeSiteExtras(m)
	siteExtrasMu.Unlock()
	if err != nil {
		return "", err
	}
	if err := c.provisionClientSite(username, d, t.RootPath, false); err != nil {
		c.dropSiteExtras(d)
		return "", err
	}
	_ = setSiteServicesNone(d)
	_, _ = c.dnsService.CreateZone(d, c.dnsService.GetSystemIPv4(), username, "default")
	requestCertificate(d)
	return fmt.Sprintf("%s now shows %s.", d, t.Domain), nil
}

// setSiteServicesNone turns off cpanel./webmail./… for a parked domain.
func setSiteServicesNone(d string) error {
	if panelOrm() == nil {
		return nil
	}
	_, err := panelOrm().Query().Model(&models.Website{}).Where("domain = ?", d).Update("services", "none")
	if err == nil {
		if row := lookupWebsiteRow(d); row != nil {
			_, err = GetWebStack().ApplySite(websiteConfigFromRow(row))
		}
	}
	return err
}

func (c *ClientService) dropSiteExtras(d string) {
	siteExtrasMu.Lock()
	m := readSiteExtras()
	delete(m, d)
	_ = writeSiteExtras(m)
	siteExtrasMu.Unlock()
	writeRedirectIncludes(d, SiteExtras{})
}

// RemoveClientDomain deletes a domain of the account. The main domain stays; a domain
// with parked aliases or subdomains must lose those first. Files are kept unless asked.
func (c *ClientService) RemoveClientDomain(username, d string, deleteFiles bool) error {
	row, err := ownedSite(username, d)
	if err != nil {
		return err
	}
	if user := c.findUser(username); user != nil && user.MainDomain == row.Domain {
		return fmt.Errorf("%s is the main domain of the account", row.Domain)
	}
	for _, other := range c.ListClientDomains(username) {
		if other.AliasOf == row.Domain || other.Parent == row.Domain {
			return fmt.Errorf("remove %s first (it depends on %s)", other.Domain, row.Domain)
		}
	}
	ex := GetSiteExtras(row.Domain)
	if err := c.nginxService.DeleteWebsite(row.Domain); err != nil {
		return err
	}
	if panelOrm() != nil {
		_, _ = panelOrm().Query().Where("domain = ?", row.Domain).Delete(&models.Website{})
	}
	c.dropSiteExtras(row.Domain)
	if p := parentSite(row.Domain, siteNameSet()); p != "" {
		RemoveSubdomainRecord(p, strings.TrimSuffix(row.Domain, "."+p))
	} else {
		_ = c.dnsService.DeleteZone(row.Domain)
	}
	_ = os.RemoveAll(filepath.Join(paths.SSLBase, row.Domain))
	if deleteFiles && ex.AliasOf == "" && row.RootPath != "" {
		home := paths.UserHome(username)
		if strings.HasPrefix(row.RootPath, home+"/") && row.RootPath != filepath.Join(home, "public_html") && !rootSharedWithOtherSite(username, row) {
			if t, err := LookupTenant(username); err == nil {
				_ = t.Command("rm", "-rf", "--one-file-system", row.RootPath).Run()
			}
		}
	}
	return nil
}

// DomainFolderShared reports whether d's document root is also used by another site of the
// account (so deleting d with its files keeps the folder).
func (c *ClientService) DomainFolderShared(username, d string) bool {
	row, err := ownedSite(username, d)
	return err == nil && rootSharedWithOtherSite(username, row)
}

// rootSharedWithOtherSite reports whether another site of the account serves files from
// row's document root, a folder inside it or a folder that contains it: deleting the
// folder would take that site's files too.
func rootSharedWithOtherSite(username string, row *models.Website) bool {
	root := filepath.Clean(row.RootPath)
	for _, other := range accountSiteRows(username) {
		if other.Domain == row.Domain || other.RootPath == "" {
			continue
		}
		o := filepath.Clean(other.RootPath)
		if o == root || strings.HasPrefix(o, root+"/") || strings.HasPrefix(root, o+"/") {
			return true
		}
	}
	return false
}

// ── Redirects and force HTTPS ────────────────────────────────────────────────

var siteRedirectPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@%/-]*$`)

func validateRedirect(r *SiteRedirect) error {
	r.Path = strings.TrimSpace(r.Path)
	if r.Path == "" {
		r.Path = "/"
	}
	if !siteRedirectPathRe.MatchString(r.Path) {
		return fmt.Errorf("path %q must start with / and contain only URL characters", r.Path)
	}
	if strings.HasPrefix(r.Path, "/.well-known/acme-challenge") {
		return fmt.Errorf("/.well-known/acme-challenge is needed for certificates")
	}
	r.Target = strings.TrimSpace(r.Target)
	if !(strings.HasPrefix(r.Target, "https://") || strings.HasPrefix(r.Target, "http://")) || strings.ContainsAny(r.Target, " \"'`\\{}<>\n\r\t") {
		return fmt.Errorf("the destination must be a full http:// or https:// URL")
	}
	switch r.Code {
	case 301, 302, 307, 308:
	case 0:
		r.Code = 301
	default:
		return fmt.Errorf("redirect code must be 301, 302, 307 or 308")
	}
	if r.Match != "prefix" {
		r.Match = "exact"
	}
	if r.Path == "/" {
		r.Match = "prefix"
	}
	switch r.Hosts {
	case "bare", "www":
	default:
		r.Hosts = "both"
	}
	return nil
}

// SetSiteRedirects replaces the redirects and force-HTTPS setting of a domain.
func (c *ClientService) SetSiteRedirects(username, d string, forceHTTPS bool, list []SiteRedirect) error {
	row, err := ownedSite(username, d)
	if err != nil {
		return err
	}
	if len(list) > 200 {
		return fmt.Errorf("at most 200 redirects per domain")
	}
	seen := map[string]bool{}
	for i := range list {
		if err := validateRedirect(&list[i]); err != nil {
			return err
		}
		key := list[i].Hosts + " " + list[i].Match + " " + list[i].Path
		if seen[key] {
			return fmt.Errorf("two redirects for %s", list[i].Path)
		}
		seen[key] = true
		if list[i].ID == "" {
			list[i].ID = fmt.Sprintf("r%d", i+1)
		}
	}
	siteExtrasMu.Lock()
	m := readSiteExtras()
	prev := m[row.Domain]
	ex := prev
	ex.ForceHTTPS, ex.Redirects = forceHTTPS, list
	m[row.Domain] = ex
	if err := writeSiteExtras(m); err != nil {
		siteExtrasMu.Unlock()
		return err
	}
	siteExtrasMu.Unlock()
	if err := writeRedirectIncludes(row.Domain, ex); err != nil {
		siteExtrasMu.Lock()
		m = readSiteExtras()
		m[row.Domain] = prev
		_ = writeSiteExtras(m)
		siteExtrasMu.Unlock()
		_ = writeRedirectIncludes(row.Domain, prev)
		return err
	}
	return nil
}

func redirectIncludePaths(d string) (string, string) {
	return filepath.Join(nginxCustomDir, d+".conf.akp-redirects"), filepath.Join(apacheCustomDir, d+".conf.akp-redirects")
}

// hostPattern is the regular expression of the hosts a redirect applies to.
func hostPattern(d, hosts string) string {
	q := regexp.QuoteMeta(d)
	switch hosts {
	case "bare":
		return "^" + q + "$"
	case "www":
		return "^www\\." + q + "$"
	}
	return "^(www\\.)?" + q + "$"
}

func pathPattern(r SiteRedirect) string {
	q := regexp.QuoteMeta(r.Path)
	if r.Match == "exact" {
		return "^" + q + "$"
	}
	if r.Path == "/" {
		return "^/"
	}
	return "^" + strings.TrimSuffix(q, "/") + "(/|$)"
}

// renderNginxSiteRedirects: server-level rules (they run before location matching, so they
// work with any location the vhost has). The ACME challenge path is never redirected.
func renderNginxSiteRedirects(d string, ex SiteExtras) string {
	var b strings.Builder
	b.WriteString("# Managed by AKpanel (Domains → Redirects). Edits are overwritten.\n")
	b.WriteString("set $akp_acme \"\";\n")
	b.WriteString("if ($uri ~ \"^/\\.well-known/acme-challenge/\") { set $akp_acme 1; }\n")
	if ex.ForceHTTPS {
		b.WriteString("set $akp_https \"$scheme$akp_acme\";\n")
		b.WriteString("if ($http_x_forwarded_proto = https) { set $akp_https https; }\n")
		b.WriteString("if ($akp_https = http) { return 301 https://$host$request_uri; }\n")
	}
	for i, r := range ex.Redirects {
		v := fmt.Sprintf("$akp_r%d", i)
		fmt.Fprintf(&b, "set %s \"$akp_acme\";\n", v)
		fmt.Fprintf(&b, "if ($host ~* \"%s\") { set %s \"${akp_r%d}h\"; }\n", hostPattern(d, r.Hosts), v, i)
		fmt.Fprintf(&b, "if ($uri ~ \"%s\") { set %s \"${akp_r%d}p\"; }\n", pathPattern(r), v, i)
		target := r.Target
		if r.KeepPath {
			if r.Match == "exact" || r.Path == "/" {
				target = strings.TrimSuffix(target, "/") + "$request_uri"
			} else {
				// Keep what follows the matched prefix.
				fmt.Fprintf(&b, "if ($request_uri ~ \"^%s(.*)$\") { set $akp_rest%d $1; }\n", regexp.QuoteMeta(strings.TrimSuffix(r.Path, "/")), i)
				target = strings.TrimSuffix(target, "/") + fmt.Sprintf("$akp_rest%d", i)
			}
		}
		fmt.Fprintf(&b, "if (%s = hp) { return %d \"%s\"; }\n", v, r.Code, target)
	}
	return b.String()
}

func renderApacheSiteRedirects(d string, ex SiteExtras) string {
	var b strings.Builder
	b.WriteString("# Managed by AKpanel (Domains → Redirects). Edits are overwritten.\n")
	b.WriteString("<IfModule mod_rewrite.c>\nRewriteEngine On\n")
	if ex.ForceHTTPS {
		b.WriteString("RewriteCond %{HTTPS} !=on\nRewriteCond %{HTTP:X-Forwarded-Proto} !=https\n")
		b.WriteString("RewriteCond %{REQUEST_URI} !^/\\.well-known/acme-challenge/\n")
		b.WriteString("RewriteRule ^ https://%{HTTP_HOST}%{REQUEST_URI} [R=301,L]\n")
	}
	for _, r := range ex.Redirects {
		fmt.Fprintf(&b, "RewriteCond %%{HTTP_HOST} %s [NC]\n", hostPattern(d, r.Hosts))
		b.WriteString("RewriteCond %{REQUEST_URI} !^/\\.well-known/acme-challenge/\n")
		target := r.Target
		flags := fmt.Sprintf("R=%d,L", r.Code)
		pattern := pathPattern(r)
		if r.KeepPath {
			if r.Match == "exact" || r.Path == "/" {
				target = strings.TrimSuffix(target, "/") + "%{REQUEST_URI}"
				flags += ",NE"
			} else {
				pattern = "^" + regexp.QuoteMeta(strings.TrimSuffix(r.Path, "/")) + "(/.*)?$"
				target = strings.TrimSuffix(target, "/") + "$1"
				flags += ",QSA"
			}
		} else {
			flags += ",QSD"
		}
		fmt.Fprintf(&b, "RewriteRule %s \"%s\" [%s]\n", pattern, strings.ReplaceAll(target, "\"", ""), flags)
	}
	b.WriteString("</IfModule>\n")
	return b.String()
}

// writeRedirectIncludes renders the include files of d and reloads; on a failed test the
// previous files are put back.
func writeRedirectIncludes(d string, ex SiteExtras) error {
	return GetWebStack().applyIncludes(func(t *fsTxn) error {
		nginxPath, apachePath := redirectIncludePaths(d)
		if !ex.ForceHTTPS && len(ex.Redirects) == 0 {
			t.Remove(nginxPath)
			t.Remove(apachePath)
			return nil
		}
		if err := t.Write(nginxPath, renderNginxSiteRedirects(d, ex), 0644); err != nil {
			return err
		}
		return t.Write(apachePath, renderApacheSiteRedirects(d, ex), 0644)
	})
}

// applyIncludes runs write in a file transaction, then tests and reloads the web servers
// of the current mode; any failure rolls the files back.
func (w *WebStackService) applyIncludes(write func(t *fsTxn) error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = os.MkdirAll(nginxCustomDir, 0755)
	_ = os.MkdirAll(apacheCustomDir, 0755)
	t := newFSTxn()
	if err := write(t); err != nil {
		t.Rollback()
		return err
	}
	if !t.dirty {
		return nil
	}
	if err := w.verifyAndReload(CurrentMode(), t); err != nil {
		t.Rollback()
		_ = w.verifyAndReload(CurrentMode(), newFSTxn())
		return err
	}
	return nil
}

// ── Custom SSL ───────────────────────────────────────────────────────────────

// InstallClientCertificate installs a certificate the client brings for one of its
// domains (validated: the key must match and the certificate must name the domain).
func (c *ClientService) InstallClientCertificate(username, d, cert, key, chain string) error {
	row, err := ownedSite(username, d)
	if err != nil {
		return err
	}
	if err := NewSecurityService().InstallCustomCertificate(row.Domain, cert, key, chain); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(paths.SSLBase, row.Domain, ".custom"), nil, 0644)
	return nil
}

// Certificate requests take a minute or more, longer than the proxy in front of the
// client portal waits, so they run in the background; the domain list shows the state.
var (
	sslIssueMu    sync.Mutex
	sslIssuing    = map[string]bool{}
	sslIssueError = map[string]string{}
)

func sslIssueState(d string) (bool, string) {
	sslIssueMu.Lock()
	defer sslIssueMu.Unlock()
	return sslIssuing[d], sslIssueError[d]
}

// requestCertificate starts a Let's Encrypt request for d unless one is running.
func requestCertificate(d string) bool {
	sslIssueMu.Lock()
	if sslIssuing[d] {
		sslIssueMu.Unlock()
		return false
	}
	sslIssuing[d] = true
	delete(sslIssueError, d)
	sslIssueMu.Unlock()
	go func() {
		res, err := NewSecurityService().IssueSSL(d, "")
		sslIssueMu.Lock()
		defer sslIssueMu.Unlock()
		delete(sslIssuing, d)
		switch {
		case err != nil:
			sslIssueError[d] = err.Error()
		case res != nil && res.IsSelfSigned:
			sslIssueError[d] = res.Message
		}
	}()
	return true
}

// IssueClientCertificate starts a Let's Encrypt request for one of the domains.
func (c *ClientService) IssueClientCertificate(username, d string) error {
	row, err := ownedSite(username, d)
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(paths.SSLBase, row.Domain, ".custom"))
	if !requestCertificate(row.Domain) {
		return fmt.Errorf("a certificate request for %s is already running", row.Domain)
	}
	return nil
}

// ClientCertificatePEM returns the domain's certificate chain (never the key).
func (c *ClientService) ClientCertificatePEM(username, d string) (string, error) {
	row, err := ownedSite(username, d)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(paths.SSLBase, row.Domain, "fullchain.pem"))
	if err != nil {
		return "", fmt.Errorf("%s has no certificate yet", row.Domain)
	}
	return string(b), nil
}
