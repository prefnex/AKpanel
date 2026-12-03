package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goravel/app/facades"
	"goravel/app/paths"
)

type UserAccount struct {
	Username         string `json:"username"`
	Password         string `json:"password,omitempty"`
	PasswordHash     string `json:"password_hash,omitempty"`
	Email            string `json:"email"`
	MainDomain       string `json:"main_domain"`
	IPAddress        string `json:"ip_address"`
	IPv6Address      string `json:"ipv6_address,omitempty"`
	SetupTime        string `json:"setup_time"`
	PackageID        string `json:"package_id"`
	PackageName      string `json:"package_name"`
	IsReseller       bool   `json:"is_reseller"`
	Language         string `json:"language"`
	HomeDir          string `json:"home_dir"`
	Status           string `json:"status"` // active, suspended
	DiskUsedMB       int    `json:"disk_used_mb"`
	DiskQuotaMB      int    `json:"disk_quota_mb"`
	BandwidthUsedMB  int    `json:"bandwidth_used_mb"`
	BandwidthLimitMB int    `json:"bandwidth_limit_mb"`
	InodesUsed       int    `json:"inodes_used"`
	InodesLimit      int    `json:"inodes_limit"`
	RAMLimitMB       int    `json:"ram_limit_mb"`
	ActiveProcesses  int    `json:"active_processes"`
	MaxProcesses     int    `json:"max_processes"`
	OpenFilesLimit   int    `json:"open_files_limit"` // nofile
	AutoSSL          bool   `json:"autossl"`
	BackupEnabled    bool   `json:"backup_enabled"`
	DomainsCount     int    `json:"domains_count"`
	MaxDomains       int    `json:"max_domains"`
	DatabasesCount   int    `json:"databases_count"`
	MaxDatabases     int    `json:"max_databases"`
	FTPCount         int    `json:"ftp_count"`
	MaxFTP           int    `json:"max_ftp"`
	ShellAccess      bool   `json:"shell_access"`
	WebEngine        string `json:"web_engine"`
	PHPVersion       string `json:"php_version"`
	CreatedAt        string `json:"created_at"`
	SuspendedReason  string `json:"suspended_reason"`
	// SuspendKind says who suspended the account: "admin", or the limit that did it
	// ("quota", "inodes", "bandwidth") — those lift themselves once usage is back under.
	SuspendKind    string         `json:"suspend_kind,omitempty"`
	MemoryMB       int            `json:"memory_mb"`
	CPUPercent     int            `json:"cpu_percent"`
	IOMBps         int            `json:"io_mbps"`
	MaxPHPChildren int            `json:"max_php_children"`
	MaxEmails      int            `json:"max_emails"`
	Overrides      LimitOverrides `json:"overrides"`
	UsageCheckedAt string         `json:"usage_checked_at,omitempty"`
}

type UserAccountService struct {
	mu                  sync.RWMutex
	filePath            string
	packagesService     *PackagesService
	nginxService        *NginxService
	telemetryMu         sync.Mutex
	telemetryLastRun    time.Time
	telemetryRefreshing bool
}

const userTelemetryTTL = 90 * time.Second

var (
	userAccountServiceInstance *UserAccountService
	userAccountOnce            sync.Once
)

func NewUserAccountService() *UserAccountService {
	userAccountOnce.Do(func() {
		_ = os.MkdirAll(paths.EtcAKpanel, 0755)
		_ = os.MkdirAll("/var/www/vhosts", 0755)
		s := &UserAccountService{
			filePath:        paths.UsersJSON(),
			packagesService: NewPackagesService(),
			nginxService:    NewNginxService(),
		}
		s.initDefaultUsers()
		EnsureSSHJail()
		EnsureAccountStatusPage()
		userAccountServiceInstance = s
	})
	return userAccountServiceInstance
}

func (s *UserAccountService) getSystemIP() string {
	cmd := exec.Command("bash", "-c", "hostname -I 2>/dev/null | awk '{print $1}'")
	if out, err := cmd.Output(); err == nil {
		ip := strings.TrimSpace(string(out))
		if ip != "" {
			return ip
		}
	}
	return "127.0.0.1"
}

func (s *UserAccountService) initDefaultUsers() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(s.filePath); os.IsNotExist(err) {
		defaultUsers := []UserAccount{}
		bytes, _ := json.MarshalIndent(defaultUsers, "", "  ")
		_ = os.WriteFile(s.filePath, bytes, 0600)
	}
}

func (s *UserAccountService) readUsers() ([]UserAccount, error) {
	content, err := os.ReadFile(s.filePath)
	if err != nil {
		return nil, err
	}
	var list []UserAccount
	if err := json.Unmarshal(content, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *UserAccountService) writeUsers(list []UserAccount) error {
	bytes, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.filePath, bytes, 0600)
}

// ListUsers returns all users from JSON. Live telemetry refreshes in the background
// so admin API calls never block on du/find/nginx reload per request.
func (s *UserAccountService) ListUsers() []UserAccount {
	s.mu.RLock()
	list, err := s.readUsers()
	s.mu.RUnlock()
	if err != nil {
		return []UserAccount{}
	}
	s.maybeRefreshTelemetryAsync()
	return list
}

// ListUsersNoRefresh returns the accounts without starting a usage refresh.
func (s *UserAccountService) ListUsersNoRefresh() []UserAccount {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := s.readUsers()
	if err != nil {
		return nil
	}
	return list
}

// IsLimitSuspension reports an automatic suspension by a limit (the owner can still sign in
// to the portal to clean up).
func IsLimitSuspension(u *UserAccount) bool {
	return u != nil && strings.EqualFold(u.Status, "suspended") && limitKinds[u.SuspendKind]
}

func (s *UserAccountService) maybeRefreshTelemetryAsync() {
	s.telemetryMu.Lock()
	if time.Since(s.telemetryLastRun) < userTelemetryTTL || s.telemetryRefreshing {
		s.telemetryMu.Unlock()
		return
	}
	s.telemetryRefreshing = true
	s.telemetryMu.Unlock()
	go func() {
		defer func() {
			s.telemetryMu.Lock()
			s.telemetryRefreshing = false
			s.telemetryLastRun = time.Now()
			s.telemetryMu.Unlock()
		}()
		EnforceAllAccounts()
	}()
}

// UpdateRecord changes one account record under the users.json lock.
func (s *UserAccountService) UpdateRecord(username string, fn func(u *UserAccount)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.readUsers()
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].Username == username {
			fn(&list[i])
			return s.writeUsers(list)
		}
	}
	return fmt.Errorf("user '%s' not found", username)
}

func (s *UserAccountService) GetUser(username string) (*UserAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list, err := s.readUsers()
	if err != nil {
		return nil, err
	}
	for _, u := range list {
		if u.Username == username {
			cpy := u
			return &cpy, nil
		}
	}
	return nil, fmt.Errorf("user '%s' not found", username)
}

// FixPermissions fixes Linux file ownership and permissions for a user (user:user isolation model).
func (s *UserAccountService) FixPermissions(username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("username required")
	}

	homeDir := paths.UserHome(username)
	if _, err := os.Stat(homeDir); os.IsNotExist(err) {
		return fmt.Errorf("home directory not found: %s", homeDir)
	}

	// Never follows a symlink the account planted (a plain chown -R as root could).
	if t, err := LookupTenant(username); err == nil {
		_ = fixTreeOwnership(homeDir, homeDir, t.UID, t.GID)
	}
	_ = os.Chmod(homeDir, 0711)
	_ = exec.Command("find", "-P", homeDir+"/domains", "-type", "d", "-exec", "chmod", "755", "{}", "+").Run()
	_ = exec.Command("find", "-P", homeDir+"/domains", "-type", "f", "-exec", "chmod", "644", "{}", "+").Run()

	return nil
}

// ChangePackage moves an account to another package; its limits follow the new package
// (except the ones the account overrides) and its PHP version becomes the package default.
func (s *UserAccountService) ChangePackage(username, packageID string) error {
	pkg, err := s.packagesService.GetPackage(packageID)
	if err != nil {
		return err
	}
	ver := ""
	if err := s.UpdateRecord(username, func(u *UserAccount) {
		u.PackageID = pkg.ID
		u.PackageName = pkg.Name
		u.WebEngine = pkg.DefaultWebEngine
		u.PHPVersion = pkg.DefaultPHPVersion
		ver = u.PHPVersion
	}); err != nil {
		return err
	}
	// Moves pool, vhosts and the jailed CLI together, so the account's sites never point at
	// the socket of the version it just left.
	if _, err := ApplyAccountPHPVersion(username, paths.DetectInstalledPHPVersion(ver)); err != nil {
		return err
	}
	return ApplyAccountLimits(username)
}

// SuspendUser suspends an account by hand (it stays suspended until an admin lifts it).
func (s *UserAccountService) SuspendUser(username, reason string) error {
	return s.suspend(username, "admin", reason)
}

// suspend locks the Linux user, stops its cron jobs and puts its sites on hold. kind is
// "admin" or the limit that was exceeded.
func (s *UserAccountService) suspend(username, kind, reason string) error {
	var acc UserAccount
	if err := s.UpdateRecord(username, func(u *UserAccount) {
		u.Status = "suspended"
		u.SuspendKind = kind
		u.SuspendedReason = reason
		acc = *u
	}); err != nil {
		return err
	}
	RemoveTenantCrontab(username)
	if kind == "admin" {
		// Limit suspensions keep the panel open (to clean up); an admin suspension does not.
		RevokeSessions(TokenScopeClient, username, "", "")
	}
	_ = exec.Command("usermod", "-L", username).Run()
	_ = exec.Command("usermod", "-s", "/usr/sbin/nologin", username).Run()
	RefreshAccountHold(acc)
	return nil
}

// UnsuspendUser lifts a suspension (manual or automatic).
func (s *UserAccountService) UnsuspendUser(username string) error {
	var acc UserAccount
	if err := s.UpdateRecord(username, func(u *UserAccount) {
		u.Status = "active"
		u.SuspendKind = ""
		u.SuspendedReason = ""
		acc = *u
	}); err != nil {
		return err
	}
	_ = exec.Command("usermod", "-U", username).Run()
	ApplySSHJailToUser(username, acc.ShellAccess)
	RefreshAccountHold(acc)
	// Re-render cron outside the users lock: the client service reads users while holding its own.
	go GetClientService().ResyncCron(username)
	return nil
}

type UserUpdateRequest struct {
	Email     string `json:"email"`
	IPAddress string `json:"ip_address"`
	PackageID string `json:"package_id"`
	// Flags left out of the request keep their current value.
	IsReseller    *bool `json:"is_reseller"`
	ShellAccess   *bool `json:"shell_access"`
	AutoSSL       *bool `json:"autossl"`
	BackupEnabled *bool `json:"backup_enabled"`
	// Overrides replaces the account's own limits when present (0 = package, -1 = unlimited).
	Overrides *LimitOverrides `json:"overrides"`
}

// ResetPassword changes client user Linux password, MySQL password, FTP password, and AKpanel auth hash
func (s *UserAccountService) ResetPassword(username, newPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(newPassword) < 6 {
		return fmt.Errorf("password must be at least 6 characters")
	}

	// 1. Linux PAM / shadow (SSH, SFTP, Unix FTP)
	cmd := exec.Command("chpasswd")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s:%s\n", username, newPassword))
	_ = cmd.Run()

	// 2. MySQL / MariaDB account with the same password (no shell interpolation)
	if !IsValidMySQLIdent(username) {
		return fmt.Errorf("invalid account name")
	}
	escUser := username
	escPass := MySQLEscape(newPassword)
	_ = ExecMySQL(fmt.Sprintf(
		"CREATE USER IF NOT EXISTS '%s'@'localhost' IDENTIFIED BY '%s'; ALTER USER '%s'@'localhost' IDENTIFIED BY '%s'; CREATE USER IF NOT EXISTS '%s'@'127.0.0.1' IDENTIFIED BY '%s'; ALTER USER '%s'@'127.0.0.1' IDENTIFIED BY '%s'; GRANT ALL PRIVILEGES ON `%s\\_%%`.* TO '%s'@'localhost'; GRANT ALL PRIVILEGES ON `%s\\_%%`.* TO '%s'@'127.0.0.1'; FLUSH PRIVILEGES;",
		escUser, escPass, escUser, escPass, escUser, escPass, escUser, escPass, escUser, escUser, escUser, escUser,
	))

	// 3. Pure-FTPd virtual map + mkdb (UnixAuthentication still uses shadow from step 1)
	_ = GetFTPService().SetPrimaryPassword(username, newPassword)
	PersistAccountMySQLPassword(username, newPassword)
	// Browsers signed in with the old password are signed out.
	RevokeSessions(TokenScopeClient, username, "", "")

	// 4. Update AKpanel Client Portal auth hash in users.json
	list, _ := s.readUsers()
	passHash := ""
	if facades.Hash() != nil {
		if bHash, err := facades.Hash().Make(newPassword); err == nil {
			passHash = bHash
		}
	}
	if passHash == "" {
		hash := sha256.Sum256([]byte(newPassword))
		passHash = hex.EncodeToString(hash[:])
	}

	for i := range list {
		if list[i].Username == username {
			list[i].Password = "" // Never store plaintext
			list[i].PasswordHash = passHash
			break
		}
	}

	return s.writeUsers(list)
}

// UpdateUser changes account settings, its package and its own limit overrides, then
// re-applies the resolved limits.
func (s *UserAccountService) UpdateUser(username string, req UserUpdateRequest) (*UserAccount, error) {
	if req.Overrides != nil {
		if err := req.Overrides.Validate(); err != nil {
			return nil, err
		}
	}
	if req.PackageID != "" {
		if _, err := s.packagesService.GetPackage(req.PackageID); err != nil {
			return nil, err
		}
	}
	shellChanged := false
	err := s.UpdateRecord(username, func(u *UserAccount) {
		if req.Email != "" {
			u.Email = req.Email
		}
		if req.IPAddress != "" {
			u.IPAddress = req.IPAddress
		}
		if req.PackageID != "" && req.PackageID != u.PackageID {
			if pkg, err := s.packagesService.GetPackage(req.PackageID); err == nil && pkg != nil {
				u.PackageID, u.PackageName = pkg.ID, pkg.Name
			}
		}
		if req.Overrides != nil {
			u.Overrides = *req.Overrides
		}
		if req.IsReseller != nil {
			u.IsReseller = *req.IsReseller
		}
		if req.AutoSSL != nil {
			u.AutoSSL = *req.AutoSSL
		}
		if req.BackupEnabled != nil {
			u.BackupEnabled = *req.BackupEnabled
		}
		if req.ShellAccess != nil && u.ShellAccess != *req.ShellAccess {
			u.ShellAccess = *req.ShellAccess
			shellChanged = true
		}
	})
	if err != nil {
		return nil, err
	}
	if shellChanged {
		ApplySSHJailToUser(username, *req.ShellAccess)
	}
	applyErr := ApplyAccountLimits(username)
	updated, err := s.GetUser(username)
	if err != nil {
		return nil, err
	}
	if applyErr != nil {
		return updated, fmt.Errorf("saved, but applying the limits failed: %w", applyErr)
	}
	return updated, nil
}

// DeleteUser deletes account and system user
func (s *UserAccountService) DeleteUser(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if username == "root" || username == "admin" {
		return fmt.Errorf("cannot delete root/admin account")
	}

	list, _ := s.readUsers()
	var updated []UserAccount
	var homeDir string
	for _, u := range list {
		if u.Username == username {
			homeDir = u.HomeDir
		} else {
			updated = append(updated, u)
		}
	}

	// Delete Linux OS User & clean directories
	RevokeSessions(TokenScopeClient, username, "", "")
	RemoveTenantCrontab(username)
	// Node.js services run as the user, so they go before userdel.
	RemoveAccountNodeApps(username)
	RemoveAccountRedis(username)
	RemoveAccountResources(username)
	_ = os.Remove("/etc/security/limits.d/akpanel-" + filepath.Base(username) + ".conf")
	_ = os.Remove("/etc/security/limits.d/" + filepath.Base(username) + ".conf")
	_ = exec.Command("userdel", "-r", username).Run()
	// userdel keeps the account's group while www-data is in it (it always is).
	_ = exec.Command("groupdel", username).Run()
	// Databases, MySQL users, FTP sub-accounts and cron records; run outside this lock
	// because the client service reads users while holding its own.
	go func() {
		GetClientService().PurgeAccount(username)
		DropAccountPostgres(username)
		DropAccountMongo(username)
		ForgetAccountRecords(username)
	}()
	_ = GetRedisService().DeleteUser(username)
	NewIPService().ReleaseUserIPv6(username)
	if homeDir != "" && (strings.HasPrefix(homeDir, "/home/") || strings.HasPrefix(homeDir, "/var/www/vhosts/")) {
		_ = os.RemoveAll(homeDir)
	}
	if strings.HasPrefix(paths.UserHome(username), "/home/") {
		_ = os.RemoveAll(paths.UserHome(username))
	}

	return s.writeUsers(updated)
}

// SaveUser updates or appends a UserAccount record in users.json
func (s *UserAccountService) SaveUser(user UserAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, _ := s.readUsers()
	found := false
	for i := range list {
		if list[i].Username == user.Username {
			list[i] = user
			found = true
			break
		}
	}
	if !found {
		list = append(list, user)
	}

	return s.writeUsers(list)
}
