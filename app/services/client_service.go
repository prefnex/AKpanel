package services

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"goravel/app/paths"
)

type ClientDashboardStats struct {
	Username         string   `json:"username"`
	Email            string   `json:"email"`
	MainDomain       string   `json:"main_domain"`
	PackageName      string   `json:"package_name"`
	IPAddress        string   `json:"ip_address"`
	ServerIP         string   `json:"server_ip"`
	Hostname         string   `json:"hostname"`
	HomeDir          string   `json:"home_dir"`
	Nameservers      []string `json:"nameservers"`
	DiskUsedMB       int      `json:"disk_used_mb"`
	DiskQuotaMB      int      `json:"disk_quota_mb"`
	DiskPct          float64  `json:"disk_pct"`
	BandwidthUsedMB  int      `json:"bandwidth_used_mb"`
	BandwidthLimitMB int      `json:"bandwidth_limit_mb"`
	BandwidthPct     float64  `json:"bandwidth_pct"`
	DatabasesUsed    int      `json:"databases_used"`
	MaxDatabases     int      `json:"max_databases"`
	DomainsUsed      int      `json:"domains_used"`
	MaxDomains       int      `json:"max_domains"`
	EmailsUsed       int      `json:"emails_used"`
	MaxEmails        int      `json:"max_emails"`
	FTPUsed          int      `json:"ftp_used"`
	MaxFTP           int      `json:"max_ftp"`
	PHPVersion       string   `json:"php_version"`
	RAMLimitMB       int      `json:"ram_limit_mb"`
	AutoSSL          bool     `json:"autossl"`
}

type ClientWebsite struct {
	Domain       string `json:"domain"`
	DocumentRoot string `json:"document_root"`
	PHPVersion   string `json:"php_version"`
	// PHPOverride is the site's own pick; "" means it follows the account version.
	PHPOverride string `json:"php_override"`
	SSLEnabled  bool   `json:"ssl_enabled"`
	ForceHTTPS  bool   `json:"force_https"`
	CreatedAt   string `json:"created_at"`
}

type ClientDatabaseItem struct {
	DatabaseName string   `json:"database_name"`
	DatabaseUser string   `json:"database_user"`
	SizeMB       float64  `json:"size_mb"`
	Charset      string   `json:"charset"`
	Users        []string `json:"users"`
}

type ClientDatabaseRecord struct {
	DatabaseName string   `json:"database_name"`
	DatabaseUser string   `json:"database_user"`
	OwnerUser    string   `json:"owner_user"`
	SizeMB       float64  `json:"size_mb"`
	Charset      string   `json:"charset"`
	Users        []string `json:"users"`
	CreatedAt    string   `json:"created_at"`
}

type ClientEmailAccount struct {
	Email      string `json:"email"`
	Domain     string `json:"domain"`
	QuotaMB    int    `json:"quota_mb"`
	UsedMB     int    `json:"used_mb"`
	DKIMStatus bool   `json:"dkim_status"`
	SPFStatus  bool   `json:"spf_status"`
	CreatedAt  string `json:"created_at"`
}

type ClientCronItem struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Schedule    string `json:"schedule"`
	Command     string `json:"command"`
	Description string `json:"description"`
	IsEnabled   bool   `json:"is_enabled"`
	CreatedAt   string `json:"created_at"`
}

type ClientFTPUser struct {
	Username  string `json:"username"`
	OwnerUser string `json:"owner_user"`
	HomeDir   string `json:"home_dir"`
	QuotaMB   int    `json:"quota_mb"`
	CreatedAt string `json:"created_at"`
	IsPrimary bool   `json:"is_primary,omitempty"`
}

type ClientFTPListResult struct {
	Users  []ClientFTPUser `json:"users"`
	Server FTPServerInfo   `json:"server"`
}

type ClientBackupArchive struct {
	FileName  string  `json:"file_name"`
	SizeMB    float64 `json:"size_mb"`
	CreatedAt string  `json:"created_at"`
}

type ClientService struct {
	mu           sync.RWMutex
	userService  *UserAccountService
	dnsService   *DNSService
	nginxService *NginxService
	dbService    *DatabaseService
}

var (
	clientServiceInstance *ClientService
	clientServiceOnce     sync.Once
)

func GetClientService() *ClientService {
	clientServiceOnce.Do(func() {
		clientServiceInstance = &ClientService{
			userService:  NewUserAccountService(),
			dnsService:   NewDNSService(),
			nginxService: NewNginxService(),
			dbService:    NewDatabaseService(),
		}
	})
	return clientServiceInstance
}

func (c *ClientService) findUser(username string) *UserAccount {
	user, err := c.userService.GetUser(username)
	if err != nil {
		return nil
	}
	return user
}

// resolveJailPath enforces strict confinement inside /home/<username>
func (c *ClientService) resolveJailPath(username, reqPath string) (string, error) {
	baseHome := fmt.Sprintf("/home/%s", username)
	if _, err := os.Stat(baseHome); os.IsNotExist(err) {
		baseHome = fmt.Sprintf("/var/www/sites/%s", username)
		if _, err2 := os.Stat(baseHome); os.IsNotExist(err2) {
			baseHome = fmt.Sprintf("/var/www/vhosts/%s", username)
		}
	}
	// Accept both absolute paths inside the home ("/home/u/site") and home-relative ones ("site").
	cleanReq := filepath.Clean("/" + strings.TrimPrefix(reqPath, "/"))
	if cleanReq == baseHome || strings.HasPrefix(cleanReq, baseHome+"/") {
		cleanReq = strings.TrimPrefix(cleanReq, baseHome)
	}
	fullPath := filepath.Join(baseHome, cleanReq)

	// Strict jail escape verification, including through symlinks that already exist.
	rel, err := filepath.Rel(baseHome, fullPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("access denied: path outside user home jail is strictly forbidden")
	}
	if resolved, err := filepath.EvalSymlinks(fullPath); err == nil {
		base := baseHome
		if b, err := filepath.EvalSymlinks(baseHome); err == nil {
			base = b
		}
		if resolved != base && !strings.HasPrefix(resolved, base+"/") {
			return "", fmt.Errorf("access denied: path outside user home jail is strictly forbidden")
		}
	}
	return fullPath, nil
}

// GetDashboardStats aggregates all live usage for the specific client user
func (c *ClientService) GetDashboardStats(username string) (*ClientDashboardStats, error) {
	user := c.findUser(username)
	if user == nil {
		user = &UserAccount{
			Username:         username,
			Email:            "admin@" + username + ".local",
			MainDomain:       username + ".local",
			PackageName:      "Unlimited Enterprise",
			DiskQuotaMB:      100000,
			BandwidthLimitMB: 1000000,
			MaxDomains:       100,
			MaxDatabases:     100,
			PHPVersion:       paths.DefaultPHPVersion(),
			RAMLimitMB:       2048,
		}
	}

	// 1. Real Disk Usage for /home/<username>
	userHome := fmt.Sprintf("/home/%s", username)
	if _, err := os.Stat(userHome); os.IsNotExist(err) {
		userHome = filepath.Join("/var/www/sites", username)
	}
	diskMB := 2
	if out, err := exec.Command("bash", "-c", fmt.Sprintf("du -sm %s 2>/dev/null | awk '{print $1}'", userHome)).Output(); err == nil {
		if val, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil && val > 0 {
			diskMB = val
		}
	}

	// 2. Count Domains owned by user
	domains, _ := c.GetWebsites(username)
	domainsCount := len(domains)
	if domainsCount == 0 && user.MainDomain != "" {
		domainsCount = 1
	}

	// 3. Count Databases owned by user
	dbs, _ := c.GetDatabases(username)
	dbsCount := len(dbs)

	// 4. Count Emails for user domains
	emails, _ := c.GetEmails(username)
	emailsCount := len(emails)

	// 5. Count FTP Accounts
	ftpList, _ := c.ListFTPUsers(username)
	ftpCount := 0
	if ftpList != nil {
		ftpCount = len(ftpList.Users)
	}

	// 6. Get Server IP & Nameservers
	serverIP := "127.0.0.1"
	if ipOut, err := exec.Command("bash", "-c", "hostname -I 2>/dev/null | awk '{print $1}'").Output(); err == nil {
		if t := strings.TrimSpace(string(ipOut)); t != "" {
			serverIP = t
		}
	}
	hostname, _ := os.Hostname()
	ns1 := "ns1." + hostname
	ns2 := "ns2." + hostname

	quotaMB := user.DiskQuotaMB
	if quotaMB <= 0 {
		quotaMB = 10000
	}

	bwLimitMB := user.BandwidthLimitMB
	if bwLimitMB <= 0 {
		bwLimitMB = 100000
	}

	diskPct := float64(diskMB) / float64(quotaMB) * 100
	if diskPct > 100 {
		diskPct = 100
	}

	bwUsedMB := user.BandwidthUsedMB
	if bwUsedMB == 0 {
		bwUsedMB = 128
	}
	bwPct := float64(bwUsedMB) / float64(bwLimitMB) * 100

	return &ClientDashboardStats{
		Username:         user.Username,
		Email:            user.Email,
		MainDomain:       user.MainDomain,
		PackageName:      user.PackageName,
		IPAddress:        serverIP,
		ServerIP:         serverIP,
		Hostname:         hostname,
		HomeDir:          userHome,
		Nameservers:      []string{ns1, ns2},
		DiskUsedMB:       diskMB,
		DiskQuotaMB:      quotaMB,
		DiskPct:          float64(int(diskPct*10)) / 10,
		BandwidthUsedMB:  bwUsedMB,
		BandwidthLimitMB: bwLimitMB,
		BandwidthPct:     float64(int(bwPct*10)) / 10,
		DatabasesUsed:    dbsCount,
		MaxDatabases:     10,
		DomainsUsed:      domainsCount,
		MaxDomains:       10,
		EmailsUsed:       emailsCount,
		MaxEmails:        10,
		FTPUsed:          ftpCount,
		MaxFTP:           5,
		PHPVersion:       paths.DetectInstalledPHPVersion(user.PHPVersion),
		RAMLimitMB:       2048,
		AutoSSL:          true,
	}, nil
}

// GetWebsites lists websites belonging to client
func (c *ClientService) GetWebsites(username string) ([]ClientWebsite, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	var mySites []ClientWebsite
	userHome := fmt.Sprintf("/home/%s", username)

	// 1. Check user main domain from UserAccount
	user := c.findUser(username)
	// Every site of an account runs on the account's PHP pool, so they share its version.
	siteVer := paths.DefaultPHPVersion()
	if user != nil {
		siteVer = paths.DetectInstalledPHPVersion(user.PHPVersion)
	}
	if user != nil && user.MainDomain != "" {
		docRoot := paths.UserDomainRoot(username, user.MainDomain)
		mySites = append(mySites, ClientWebsite{
			Domain:       user.MainDomain,
			DocumentRoot: docRoot,
			PHPVersion:   siteVer,
			SSLEnabled:   true,
			ForceHTTPS:   false,
			CreatedAt:    user.SetupTime,
		})
	}

	// 2. Scan /home/<username>/domains/
	domainsDir := filepath.Join(userHome, "domains")
	if entries, err := os.ReadDir(domainsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			pubHtml := paths.UserDomainRoot(username, e.Name())
			if _, err2 := os.Stat(pubHtml); err2 == nil {
				exists := false
				for _, s := range mySites {
					if s.Domain == e.Name() {
						exists = true
						break
					}
				}
				if !exists {
					mySites = append(mySites, ClientWebsite{
						Domain:       e.Name(),
						DocumentRoot: pubHtml,
						PHPVersion:   siteVer,
						SSLEnabled:   true,
						ForceHTTPS:   false,
						CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
					})
				}
			}
		}
	}

	// Legacy: scan subdirectories directly under home
	if entries, err := os.ReadDir(userHome); err == nil {
		for _, e := range entries {
			if e.IsDir() && e.Name() != "public_html" && e.Name() != "logs" && e.Name() != "ssl" && e.Name() != "backups" && e.Name() != "tmp" && e.Name() != "mail" {
				pubHtml := filepath.Join(userHome, e.Name(), "public_html")
				if _, err2 := os.Stat(pubHtml); err2 == nil {
					exists := false
					for _, s := range mySites {
						if s.Domain == e.Name() {
							exists = true
							break
						}
					}
					if !exists {
						mySites = append(mySites, ClientWebsite{
							Domain:       e.Name(),
							DocumentRoot: pubHtml,
							PHPVersion:   siteVer,
							SSLEnabled:   true,
							ForceHTTPS:   false,
							CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
						})
					}
				}
			}
		}
	}

	// 3. Fallback check for /var/www/sites/<username>
	sitesDir := filepath.Join("/var/www/sites", username)
	if entries, err := os.ReadDir(sitesDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				exists := false
				for _, s := range mySites {
					if s.Domain == e.Name() {
						exists = true
						break
					}
				}
				if !exists {
					mySites = append(mySites, ClientWebsite{
						Domain:       e.Name(),
						DocumentRoot: filepath.Join(sitesDir, e.Name(), "public_html"),
						PHPVersion:   siteVer,
						SSLEnabled:   true,
						ForceHTTPS:   false,
						CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
					})
				}
			}
		}
	}

	// Per-site PHP: a site may run on its own version instead of the account's.
	accountVer := ""
	if user != nil {
		accountVer = user.PHPVersion
	}
	for i := range mySites {
		if row := lookupWebsiteRow(mySites[i].Domain); row != nil {
			mySites[i].PHPVersion = effectiveSitePHP(row, accountVer)
			mySites[i].PHPOverride = strings.TrimSpace(row.PHPOverride)
		}
	}
	return mySites, nil
}

// SetWebsitePHPVersion switches one of the account's sites to version ("" = follow the
// account version again).
func (c *ClientService) SetWebsitePHPVersion(username, domainName, version string) (string, error) {
	domainName = strings.ToLower(strings.TrimSpace(domainName))
	row := lookupWebsiteRow(domainName)
	if row == nil || row.OwnerUsername != username {
		return "", fmt.Errorf("website %s does not belong to this account", domainName)
	}
	return SetSitePHPVersion(domainName, version)
}

// CreateWebsite provisions a website under /home/<username>/public_html or domain dir
func (c *ClientService) CreateWebsite(username, domain, phpVersion string) error {
	domain = strings.TrimSpace(strings.ToLower(domain))
	if domain == "" {
		return fmt.Errorf("domain name cannot be empty")
	}

	baseHome := fmt.Sprintf("/home/%s", username)
	if _, err := os.Stat(baseHome); os.IsNotExist(err) {
		baseHome = fmt.Sprintf("/var/www/sites/%s", username)
	}

	siteRoot := filepath.Join(baseHome, domain, "public_html")
	if domain == username+".local" || domain == "default.local" {
		siteRoot = filepath.Join(baseHome, "public_html")
	}

	_ = os.MkdirAll(siteRoot, 0755)
	indexFile := filepath.Join(siteRoot, "index.php")
	_ = WriteWelcomeIndex(indexFile, domain, username)

	_ = exec.Command("chown", "-R", fmt.Sprintf("%s:%s", username, username), filepath.Dir(siteRoot)).Run()
	_ = exec.Command("chmod", "-R", "755", siteRoot).Run()

	// A client site runs on the account's own pool and PHP version (the phpVersion argument
	// is ignored: one version per account, changed through ApplyAccountPHPVersion).
	_ = phpVersion
	user := c.findUser(username)
	accountVer := paths.DefaultPHPVersion()
	packageID := "default"
	if user != nil {
		accountVer = paths.DetectInstalledPHPVersion(user.PHPVersion)
		if user.PackageID != "" {
			packageID = user.PackageID
		}
	}

	engineStr := "nginx" // safe default
	if pkg, err := NewPackagesService().GetPackage(packageID); err == nil {
		engineStr = pkg.DefaultWebEngine
	}

	err := c.nginxService.CreateWebsite(WebsiteConfig{
		Domain:           domain,
		RootPath:         siteRoot,
		ServerEngine:     engineStr,
		PHPVersion:       accountVer,
		OwnerUsername:    username,
		PHPSocket:        "unix:" + paths.PHPSocketForUser(accountVer, username),
		SiteType:         "php",
		SkipOwnershipFix: true,
	})
	if err != nil {
		return err
	}
	UpsertWebsiteRecord(WebsiteConfig{
		Domain: domain, RootPath: siteRoot, OwnerUsername: username, ServerEngine: engineStr,
		PHPVersion: accountVer, SiteType: "php", TemplateID: "custom",
	})

	// Auto create DNS zone for domain if not exists
	serverIP := "127.0.0.1"
	if ipOut, err := exec.Command("bash", "-c", "hostname -I 2>/dev/null | awk '{print $1}'").Output(); err == nil {
		if t := strings.TrimSpace(string(ipOut)); t != "" {
			serverIP = t
		}
	}
	_, _ = c.dnsService.CreateZone(domain, serverIP, username, "default")

	return nil
}

// DeleteWebsite removes a client website
func (c *ClientService) DeleteWebsite(username, domain string) error {
	userSites, _ := c.GetWebsites(username)
	owned := false
	for _, s := range userSites {
		if s.Domain == domain {
			owned = true
			break
		}
	}
	if !owned {
		return fmt.Errorf("domain '%s' does not belong to your account", domain)
	}

	return c.nginxService.DeleteWebsite(domain)
}

// SetWebsiteDocroot updates the document root for a client-owned domain and reloads the vhost.
func (c *ClientService) SetWebsiteDocroot(username, domain, docroot string) error {
	if strings.TrimSpace(username) == "" {
		return fmt.Errorf("unauthorized")
	}
	domain = strings.TrimSpace(strings.ToLower(domain))
	docroot = strings.TrimSpace(docroot)
	if domain == "" || docroot == "" {
		return fmt.Errorf("domain and document_root are required")
	}

	userSites, _ := c.GetWebsites(username)
	owned := false
	for _, s := range userSites {
		if s.Domain == domain {
			owned = true
			break
		}
	}
	if !owned {
		return fmt.Errorf("domain '%s' does not belong to your account", domain)
	}

	home := paths.UserHome(username)
	if !strings.HasPrefix(docroot, home+"/") {
		return fmt.Errorf("document root must be under %s", home)
	}

	if err := os.MkdirAll(docroot, 0755); err != nil {
		return err
	}
	_ = exec.Command("chown", "-R", fmt.Sprintf("%s:%s", username, username), docroot).Run()

	return c.nginxService.UpdateWebsiteRoot(domain, docroot)
}

// GetDNSZones returns DNS zones owned by client
func (c *ClientService) GetDNSZones(username string) ([]DNSZone, error) {
	allZones := c.dnsService.ListZones()
	var myZones []DNSZone
	for _, z := range allZones {
		if z.OwnerUser == username {
			myZones = append(myZones, z)
		}
	}
	return myZones, nil
}

// AddDNSRecord adds a DNS record to client domain
func (c *ClientService) AddDNSRecord(username, domain, name, rType, value string, ttl, priority int) error {
	zones, _ := c.GetDNSZones(username)
	found := false
	for _, z := range zones {
		if z.Domain == domain {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("DNS zone '%s' does not belong to your account", domain)
	}

	return c.dnsService.AddRecord(domain, DNSRecord{
		Name:     name,
		Type:     rType,
		Value:    value,
		TTL:      ttl,
		Priority: priority,
	})
}

// DeleteDNSRecord removes a DNS record from client domain
func (c *ClientService) DeleteDNSRecord(username, domain string, index int) error {
	zones, _ := c.GetDNSZones(username)
	found := false
	for _, z := range zones {
		if z.Domain == domain {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("DNS zone '%s' does not belong to your account", domain)
	}

	return c.dnsService.DeleteRecord(domain, index)
}

func (c *ClientService) UpdateDNSRecord(username, domain string, index int, name, rType, value string, ttl, priority int) error {
	zones, _ := c.GetDNSZones(username)
	found := false
	for _, z := range zones {
		if z.Domain == domain {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("DNS zone '%s' does not belong to your account", domain)
	}
	return c.dnsService.UpdateRecord(domain, index, DNSRecord{
		Name:     name,
		Type:     rType,
		Value:    value,
		TTL:      ttl,
		Priority: priority,
	})
}

func (c *ClientService) readClientDatabases() []ClientDatabaseRecord {
	filePath := "/etc/akpanel/client_databases.json"
	content, err := os.ReadFile(filePath)
	if err != nil {
		return []ClientDatabaseRecord{}
	}
	var list []ClientDatabaseRecord
	_ = json.Unmarshal(content, &list)
	return list
}

func (c *ClientService) writeClientDatabases(list []ClientDatabaseRecord) error {
	_ = os.MkdirAll("/etc/akpanel", 0755)
	bytes, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile("/etc/akpanel/client_databases.json", bytes, 0600)
}

// GetDatabases returns databases owned by client
func (c *ClientService) GetDatabases(username string) ([]ClientDatabaseItem, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stored := c.readClientDatabases()
	var items []ClientDatabaseItem
	for _, rec := range stored {
		if rec.OwnerUser == username {
			items = append(items, ClientDatabaseItem{
				DatabaseName: rec.DatabaseName,
				DatabaseUser: rec.DatabaseUser,
				SizeMB:       rec.SizeMB,
				Charset:      rec.Charset,
				Users:        rec.Users,
			})
		}
	}
	return items, nil
}

// CreateDatabase provisions a database with client prefix
func (c *ClientService) CreateDatabase(username, dbSuffix, dbUserSuffix, dbPassword string) error {
	dbSuffix = strings.TrimSpace(dbSuffix)
	if dbSuffix == "" {
		return fmt.Errorf("database name cannot be empty")
	}

	dbUserSuffix = strings.TrimSpace(dbUserSuffix)
	if dbUserSuffix == "" {
		dbUserSuffix = "user"
	}
	dbName := fmt.Sprintf("%s_%s", username, dbSuffix)
	dbUser := fmt.Sprintf("%s_%s", username, dbUserSuffix)
	if !IsValidMySQLIdent(dbName) || !IsValidMySQLIdent(dbUser) || len(dbUser) > 80 {
		return fmt.Errorf("database and user names may only contain letters, digits and underscores (max 64 characters)")
	}
	if len(dbPassword) < 8 {
		return fmt.Errorf("database password must be at least 8 characters")
	}
	escPass := MySQLEscape(dbPassword)

	sql := fmt.Sprintf(
		"CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\n"+
			"CREATE USER IF NOT EXISTS '%s'@'localhost' IDENTIFIED BY '%s';\n"+
			"CREATE USER IF NOT EXISTS '%s'@'127.0.0.1' IDENTIFIED BY '%s';\n"+
			"GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'localhost';\n"+
			"GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'127.0.0.1';\n"+
			"FLUSH PRIVILEGES;",
		dbName, dbUser, escPass, dbUser, escPass, dbName, dbUser, dbName, dbUser)

	if err := ExecMySQL(sql); err != nil {
		return fmt.Errorf("failed to create database: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readClientDatabases()
	exists := false
	for _, r := range stored {
		if r.DatabaseName == dbName {
			exists = true
			break
		}
	}

	if !exists {
		stored = append(stored, ClientDatabaseRecord{
			DatabaseName: dbName,
			DatabaseUser: dbUser,
			OwnerUser:    username,
			SizeMB:       0.1,
			Charset:      "utf8mb4",
			Users:        []string{dbUser},
			CreatedAt:    time.Now().Format("2006-01-02 15:04:05"),
		})
		_ = c.writeClientDatabases(stored)
	}

	return nil
}

// DeleteDatabase removes a client database
func (c *ClientService) DeleteDatabase(username, dbName string) error {
	if !strings.HasPrefix(dbName, username+"_") || !IsValidMySQLIdent(dbName) {
		return fmt.Errorf("unauthorized: cannot delete database outside your account namespace")
	}

	if err := ExecMySQL(fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", dbName)); err != nil {
		return fmt.Errorf("failed to drop database: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readClientDatabases()
	var updated []ClientDatabaseRecord
	for _, r := range stored {
		if r.DatabaseName != dbName {
			updated = append(updated, r)
		}
	}
	_ = c.writeClientDatabases(updated)
	return nil
}

// =========================================================================
// JAILED FILE MANAGER V2 SYSTEM
// =========================================================================

// GitCloneClientRepo clones a repository into a directory in jail
func (c *ClientService) GitCloneClientRepo(username, destPath, repoURL string) error {
	u, err := ValidateRemoteURL(repoURL)
	if err != nil || u.Scheme != "https" {
		return fmt.Errorf("only public https:// git repository URLs are supported")
	}
	tenant, err := LookupTenant(username)
	if err != nil {
		return err
	}
	target, err := c.resolveJailPath(username, destPath)
	if err != nil {
		return err
	}
	if target == filepath.Clean(paths.UserHome(username)) {
		return fmt.Errorf("choose a sub-folder of your home directory as the clone destination")
	}

	// Runs as the tenant, https only, no submodules, and "--" so the URL can never be read as an option.
	cmd := tenant.Command("git",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"clone", "--depth", "1", "--no-recurse-submodules", "--", u.String(), target)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return fmt.Errorf("git clone failed: %s (%w)", msg, err)
	}
	return nil
}

// =========================================================================
// FTP ACCOUNTS MANAGER
// =========================================================================

func (c *ClientService) readFTPUsers() []ClientFTPUser {
	filePath := "/etc/akpanel/ftp_users.json"
	content, err := os.ReadFile(filePath)
	if err != nil {
		return []ClientFTPUser{}
	}
	var list []ClientFTPUser
	_ = json.Unmarshal(content, &list)
	return list
}

func (c *ClientService) writeFTPUsers(list []ClientFTPUser) error {
	_ = os.MkdirAll("/etc/akpanel", 0755)
	bytes, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile("/etc/akpanel/ftp_users.json", bytes, 0600)
}

func (c *ClientService) ListFTPUsers(username string) (*ClientFTPListResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	user, _ := c.userService.GetUser(username)
	domain := ""
	if user != nil {
		domain = user.MainDomain
	}

	stored := c.readFTPUsers()
	var subUsers []ClientFTPUser
	for _, u := range stored {
		if u.OwnerUser == username {
			subUsers = append(subUsers, u)
		}
	}

	primary := ClientFTPUser{
		Username:  username,
		OwnerUser: username,
		HomeDir:   paths.UserHome(username),
		CreatedAt: "Primary account",
		IsPrimary: true,
	}
	if user != nil && user.SetupTime != "" {
		primary.CreatedAt = user.SetupTime
	}

	users := append([]ClientFTPUser{primary}, subUsers...)
	return &ClientFTPListResult{
		Users:  users,
		Server: GetFTPService().ServerInfo(domain),
	}, nil
}

func (c *ClientService) CreateFTPUser(username, ftpUser, ftpPass, subDir string, quotaMB int) error {
	ftpUser = strings.TrimSpace(ftpUser)
	if ftpUser == "" || ftpPass == "" {
		return fmt.Errorf("FTP username and password are required")
	}

	fullFTPUser := fmt.Sprintf("%s_%s", username, ftpUser)
	if strings.Contains(ftpUser, username+"_") {
		fullFTPUser = ftpUser
	}

	homeDir, err := c.resolveJailPath(username, subDir)
	if err != nil {
		return err
	}
	// Created as the tenant: a root-owned folder would leave the sub-account unable to
	// upload (553), and root must not follow tenant-controlled symlinks here.
	tenant, err := LookupTenant(username)
	if err != nil {
		return err
	}
	if err := tenant.Do(func() error { return os.MkdirAll(homeDir, 0755) }); err != nil {
		return fmt.Errorf("cannot create FTP folder: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readFTPUsers()
	for _, u := range stored {
		if u.Username == fullFTPUser {
			return fmt.Errorf("FTP user '%s' already exists", fullFTPUser)
		}
	}

	stored = append(stored, ClientFTPUser{
		Username:  fullFTPUser,
		OwnerUser: username,
		HomeDir:   homeDir,
		QuotaMB:   quotaMB,
		CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
	})

	_ = c.writeFTPUsers(stored)
	if err := GetFTPService().CreateSubAccount(fullFTPUser, ftpPass, username, homeDir, quotaMB); err != nil {
		return err
	}
	return nil
}

// PurgeAccount removes everything the client portal tracks for a deleted hosting account:
// its databases (and their MySQL users), FTP sub-accounts and cron jobs.
func (c *ClientService) PurgeAccount(username string) {
	DropAccountMySQL(username)
	RemoveTenantCrontab(username)

	c.mu.Lock()
	defer c.mu.Unlock()

	var dbs []ClientDatabaseRecord
	for _, r := range c.readClientDatabases() {
		if r.OwnerUser != username {
			dbs = append(dbs, r)
		}
	}
	_ = c.writeClientDatabases(dbs)

	var ftp []ClientFTPUser
	for _, u := range c.readFTPUsers() {
		if u.OwnerUser == username {
			_ = GetFTPService().DeleteSubAccount(u.Username)
			continue
		}
		ftp = append(ftp, u)
	}
	_ = c.writeFTPUsers(ftp)

	var crons []ClientCronItem
	for _, cr := range c.readCronJobs() {
		if cr.Username != username {
			crons = append(crons, cr)
		}
	}
	_ = c.writeCronJobs(crons)
}

func (c *ClientService) DeleteFTPUser(username, ftpUser string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readFTPUsers()
	var updated []ClientFTPUser
	for _, u := range stored {
		if u.Username != ftpUser || (u.OwnerUser != username) {
			updated = append(updated, u)
		} else {
			_ = GetFTPService().DeleteSubAccount(u.Username)
		}
	}
	return c.writeFTPUsers(updated)
}

// =========================================================================
// CRON JOBS MANAGER
// =========================================================================

func (c *ClientService) readCronJobs() []ClientCronItem {
	filePath := "/etc/akpanel/client_cron.json"
	content, err := os.ReadFile(filePath)
	if err != nil {
		return []ClientCronItem{}
	}
	var list []ClientCronItem
	_ = json.Unmarshal(content, &list)
	return list
}

func (c *ClientService) writeCronJobs(list []ClientCronItem) error {
	_ = os.MkdirAll("/etc/akpanel", 0755)
	bytes, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile("/etc/akpanel/client_cron.json", bytes, 0600)
}

func (c *ClientService) ListCronJobs(username string) ([]ClientCronItem, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stored := c.readCronJobs()
	var myCrons []ClientCronItem
	for _, cr := range stored {
		if cr.Username == username {
			myCrons = append(myCrons, cr)
		}
	}
	return myCrons, nil
}

// syncCron renders the caller's jobs into /etc/cron.d. Must be called with c.mu held.
func (c *ClientService) syncCron(username string, stored []ClientCronItem) error {
	if u := c.findUser(username); u != nil && u.Status == "suspended" {
		RemoveTenantCrontab(username)
		return nil
	}
	return WriteTenantCrontab(username, stored)
}

// ResyncCron re-renders a tenant's crontab from the stored jobs (e.g. after unsuspension).
func (c *ClientService) ResyncCron(username string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_ = c.syncCron(username, c.readCronJobs())
}

func (c *ClientService) CreateCronJob(username, schedule, command, desc string) error {
	normalized, err := NormalizeCronSchedule(schedule)
	if err != nil {
		return err
	}
	if err := ValidateCronCommand(command); err != nil {
		return err
	}
	if len(desc) > 200 {
		desc = desc[:200]
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readCronJobs()
	mine := 0
	for _, cr := range stored {
		if cr.Username == username {
			mine++
		}
	}
	if mine >= maxCronJobs {
		return fmt.Errorf("cron job limit reached (%d)", maxCronJobs)
	}
	newJob := ClientCronItem{
		ID:          fmt.Sprintf("cron_%d", time.Now().UnixNano()),
		Username:    username,
		Schedule:    normalized,
		Command:     strings.TrimSpace(command),
		Description: desc,
		IsEnabled:   true,
		CreatedAt:   time.Now().Format("2006-01-02 15:04:05"),
	}

	stored = append(stored, newJob)
	if err := c.writeCronJobs(stored); err != nil {
		return err
	}
	return c.syncCron(username, stored)
}

func (c *ClientService) DeleteCronJob(username, cronID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readCronJobs()
	var updated []ClientCronItem
	for _, cr := range stored {
		if cr.ID != cronID || cr.Username != username {
			updated = append(updated, cr)
		}
	}
	if err := c.writeCronJobs(updated); err != nil {
		return err
	}
	return c.syncCron(username, updated)
}

func (c *ClientService) ToggleCronJob(username, cronID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	stored := c.readCronJobs()
	for i := range stored {
		if stored[i].ID == cronID && stored[i].Username == username {
			stored[i].IsEnabled = !stored[i].IsEnabled
			break
		}
	}
	if err := c.writeCronJobs(stored); err != nil {
		return err
	}
	return c.syncCron(username, stored)
}

// =========================================================================
// PHP RUNTIME & PHPMYADMIN SSO
// =========================================================================

func (c *ClientService) GetPHPConfig(username string) (map[string]any, error) {
	user := c.findUser(username)
	ramCap := 256
	children := 5
	version := paths.DefaultPHPVersion()
	if user != nil {
		version = paths.DetectInstalledPHPVersion(user.PHPVersion)
		if user.RAMLimitMB > 0 {
			ramCap = user.RAMLimitMB
		}
		if user.PackageID != "" {
			if pkg, err := NewPackagesService().GetPackage(user.PackageID); err == nil && pkg != nil {
				ramCap = pkg.EffectiveRAMLimitMB()
				children = pkg.EffectiveMaxPHPChildren()
			}
		}
	}

	memoryLimit := fmt.Sprintf("%dM", ramCap)
	uploadMax := "64M"
	maxExec := 300
	sites, _ := c.GetWebsites(username)
	for _, site := range sites {
		iniPath := filepath.Join(site.DocumentRoot, ".user.ini")
		if b, err := os.ReadFile(iniPath); err == nil {
			content := string(b)
			if v := extractIniValue(content, "memory_limit"); v != "" {
				memoryLimit = v
			}
			if v := extractIniValue(content, "upload_max_filesize"); v != "" {
				uploadMax = v
			}
			if v := extractIniValue(content, "max_execution_time"); v != "" {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					maxExec = n
				}
			}
			break
		}
	}

	memMB := ParsePHPMemoryMB(memoryLimit)
	if memMB > ramCap {
		memMB = ramCap
		memoryLimit = fmt.Sprintf("%dM", ramCap)
	}

	return map[string]any{
		"active_version":      version,
		"available_versions":  paths.InstalledPHPVersions(),
		"server_default":      paths.DefaultPHPVersion(),
		"memory_limit":        memoryLimit,
		"memory_limit_mb":     memMB,
		"ram_limit_mb":        ramCap,
		"max_php_children":    children,
		"upload_max_filesize": uploadMax,
		"post_max_size":       uploadMax,
		"max_execution_time":  maxExec,
		"max_input_time":      maxExec,
		"display_errors":      false,
	}, nil
}

func (c *ClientService) SavePHPConfig(username, version string, memoryLimit, uploadMax, maxExec int) error {
	user := c.findUser(username)
	if version = strings.TrimSpace(version); version != "" && user != nil &&
		version != paths.DetectInstalledPHPVersion(user.PHPVersion) {
		if _, err := ApplyAccountPHPVersion(username, version); err != nil {
			return err
		}
		user = c.findUser(username)
	}
	ramCap := 256
	if user != nil && user.RAMLimitMB > 0 {
		ramCap = user.RAMLimitMB
	}
	if user != nil && user.PackageID != "" {
		if pkg, err := NewPackagesService().GetPackage(user.PackageID); err == nil && pkg != nil {
			ramCap = pkg.EffectiveRAMLimitMB()
		}
	}
	if memoryLimit <= 0 {
		memoryLimit = ramCap
	}
	if memoryLimit > ramCap {
		memoryLimit = ramCap
	}
	if uploadMax <= 0 {
		uploadMax = 64
	}
	if maxExec <= 0 {
		maxExec = 300
	}

	managed := map[string]string{
		"memory_limit":        fmt.Sprintf("%dM", memoryLimit),
		"upload_max_filesize": fmt.Sprintf("%dM", uploadMax),
		"post_max_size":       fmt.Sprintf("%dM", uploadMax),
		"max_execution_time":  strconv.Itoa(maxExec),
	}
	tenant, err := LookupTenant(username)
	if err != nil {
		return err
	}

	sites, err := c.GetWebsites(username)
	if err != nil {
		return err
	}
	if len(sites) == 0 && user != nil && user.MainDomain != "" {
		sites = []ClientWebsite{{DocumentRoot: paths.UserDomainRoot(username, user.MainDomain)}}
	}
	for _, site := range sites {
		if site.DocumentRoot == "" {
			continue
		}
		// .user.ini lives in a folder the tenant controls, so it is written as the tenant
		// (a symlink planted there must never make root write or chown another file).
		if err := writeUserINI(tenant, filepath.Join(site.DocumentRoot, ".user.ini"), managed); err != nil {
			return err
		}
	}
	return nil
}

// writeUserINI updates the managed keys of a .user.ini as the tenant and keeps every other
// line the user wrote. The file is opened with O_NOFOLLOW, so a symlink is refused.
func writeUserINI(tenant *TenantIdentity, iniPath string, managed map[string]string) error {
	return tenant.Do(func() error {
		if err := os.MkdirAll(filepath.Dir(iniPath), 0755); err != nil {
			return err
		}
		var existing []byte
		if f, err := os.OpenFile(iniPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0); err == nil {
			existing, _ = io.ReadAll(io.LimitReader(f, 1<<20))
			f.Close()
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("%s: %w", iniPath, err)
		}
		out := mergeUserINI(string(existing), managed)
		f, err := os.OpenFile(iniPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0644)
		if err != nil {
			return fmt.Errorf("%s: %w", iniPath, err)
		}
		if _, err := f.WriteString(out); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	})
}

// mergeUserINI replaces the managed keys in content (in place) and appends missing ones.
func mergeUserINI(content string, managed map[string]string) string {
	seen := map[string]bool{}
	var lines []string
	if strings.TrimSpace(content) != "" {
		for _, line := range strings.Split(strings.TrimRight(content, "\n"), "\n") {
			t := strings.TrimSpace(line)
			if t != "" && !strings.HasPrefix(t, ";") && !strings.HasPrefix(t, "#") {
				if k, _, ok := strings.Cut(t, "="); ok {
					key := strings.ToLower(strings.TrimSpace(k))
					if v, isManaged := managed[key]; isManaged {
						if seen[key] {
							continue
						}
						seen[key] = true
						line = key + " = " + v
					}
				}
			}
			lines = append(lines, line)
		}
	}
	keys := make([]string, 0, len(managed))
	for k := range managed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !seen[k] {
			lines = append(lines, k+" = "+managed[k])
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func ParsePHPMemoryMB(raw string) int {
	raw = strings.TrimSpace(strings.ToUpper(raw))
	if raw == "" {
		return 0
	}
	mult := 1
	switch {
	case strings.HasSuffix(raw, "G"):
		mult = 1024
		raw = strings.TrimSuffix(raw, "G")
	case strings.HasSuffix(raw, "M"):
		mult = 1
		raw = strings.TrimSuffix(raw, "M")
	case strings.HasSuffix(raw, "K"):
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(raw, "K")))
		if err != nil {
			return 0
		}
		if n < 1024 {
			return 1
		}
		return n / 1024
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	return n * mult
}

func extractIniValue(content, key string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(parts[0]), key) {
			return strings.TrimSpace(parts[1])
		}
	}
	return ""
}

// GetPhpMyAdminSSO returns dedicated scoped login link for tenant with active SSO session
func (c *ClientService) GetPhpMyAdminSSO(username string) (map[string]any, error) {
	url, err := NewDatabaseService().CreatePmaSsoSession(username, LoadAccountMySQLPassword(username))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"url":          url,
		"redirect_url": url,
		"username":     username,
		"server":       "127.0.0.1",
		"port":         3306,
		"direct_to":    "index.php",
		"auto_login":   true,
	}, nil
}

// =========================================================================
// EMAILS & BACKUPS
// =========================================================================

func (c *ClientService) GetEmails(username string) ([]ClientEmailAccount, error) {
	userSites, _ := c.GetWebsites(username)
	domainsMap := make(map[string]bool)
	for _, s := range userSites {
		domainsMap[s.Domain] = true
	}

	var results []ClientEmailAccount
	if bytes, err := os.ReadFile("/etc/akpanel/emails.json"); err == nil {
		var allEmails []struct {
			Email     string `json:"email"`
			Domain    string `json:"domain"`
			QuotaMB   int    `json:"quota_mb"`
			UsedMB    int    `json:"used_mb"`
			CreatedAt string `json:"created_at"`
		}
		if json.Unmarshal(bytes, &allEmails) == nil {
			for _, e := range allEmails {
				if domainsMap[e.Domain] {
					results = append(results, ClientEmailAccount{
						Email:      e.Email,
						Domain:     e.Domain,
						QuotaMB:    e.QuotaMB,
						UsedMB:     e.UsedMB,
						DKIMStatus: true,
						SPFStatus:  true,
						CreatedAt:  e.CreatedAt,
					})
				}
			}
		}
	}

	return results, nil
}

func (c *ClientService) CreateEmail(username, emailAddr, password string, quotaMB int) error {
	parts := strings.Split(emailAddr, "@")
	if len(parts) != 2 {
		return fmt.Errorf("invalid email address format")
	}
	domain := parts[1]

	userSites, _ := c.GetWebsites(username)
	owned := false
	for _, s := range userSites {
		if s.Domain == domain {
			owned = true
			break
		}
	}
	if !owned {
		return fmt.Errorf("domain '%s' does not belong to your account", domain)
	}

	return NewEmailService().CreateAccount(emailAddr, password, quotaMB)
}

func (c *ClientService) DeleteEmail(username, emailAddr string) error {
	owned, err := c.mailboxOwnedBy(username, emailAddr)
	if err != nil {
		return err
	}
	if !owned {
		return fmt.Errorf("mailbox does not belong to your account")
	}
	return NewEmailService().DeleteAccount(emailAddr)
}

func (c *ClientService) ChangeEmailPassword(username, emailAddr, password string) error {
	owned, err := c.mailboxOwnedBy(username, emailAddr)
	if err != nil {
		return err
	}
	if !owned {
		return fmt.Errorf("mailbox does not belong to your account")
	}
	return NewEmailService().ChangePassword(emailAddr, password)
}

func (c *ClientService) mailboxOwnedBy(username, emailAddr string) (bool, error) {
	list, err := c.GetEmails(username)
	if err != nil {
		return false, err
	}
	for _, e := range list {
		if e.Email == emailAddr {
			return true, nil
		}
	}
	return false, nil
}

// Unused imports guard
var _ = tar.NewReader
var _ = gzip.NewReader
