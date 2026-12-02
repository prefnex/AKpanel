package provisioning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"goravel/app/domain"
	"goravel/app/facades"
	"goravel/app/models"
	"goravel/app/paths"
	"goravel/app/services"
	"goravel/app/services/dbengines"
	"goravel/app/services/tasks"
)

func progressLog(plan *UserProvisionPlan, step string, pct int, msg string) {
	if plan.TaskID == "" {
		return
	}
	_ = tasks.GetRegistry().UpdateProgress(plan.TaskID, step, pct, msg)
}

// ── 1. ValidateUserPlan ───────────────────────────────────────────────────────

type ValidateUserPlanStep struct{}

func (s *ValidateUserPlanStep) Name() string { return "ValidateUserPlan" }

func (s *ValidateUserPlanStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	plan.Username = strings.TrimSpace(strings.ToLower(plan.Username))
	if !services.IsValidNewAccountUsername(plan.Username) {
		return fmt.Errorf("username must be 3-16 lowercase letters/digits, start with a letter, and not be a reserved system name")
	}
	if _, err := user.Lookup(plan.Username); err == nil {
		return fmt.Errorf("a Linux system user named '%s' already exists", plan.Username)
	}
	if plan.Password == "" {
		return fmt.Errorf("password is required")
	}

	uas := services.NewUserAccountService()
	if _, err := uas.GetUser(plan.Username); err == nil {
		return fmt.Errorf("user '%s' already exists", plan.Username)
	}

	pkgSvc := services.NewPackagesService()
	pkg, err := pkgSvc.GetPackage(plan.PackageID)
	if err != nil {
		pkg, _ = pkgSvc.GetPackage("standard")
		if pkg == nil {
			pkg, _ = pkgSvc.GetPackage("starter")
		}
	}
	if plan.Overrides != nil {
		if err := plan.Overrides.Validate(); err != nil {
			return err
		}
	}
	if pkg != nil {
		plan.PackageID = pkg.ID
		plan.PackageName = pkg.Name
		plan.PHPVersion = pkg.DefaultPHPVersion
		plan.WebEngine = pkg.DefaultWebEngine
	}
	// Limits come from the package; the account's own overrides (if any) win.
	probe := &services.UserAccount{PackageID: plan.PackageID}
	if plan.Overrides != nil {
		probe.Overrides = *plan.Overrides
	}
	lim := services.ResolveAccountLimits(probe)
	plan.ProcessLimit, plan.OpenFilesLimit, plan.InodeLimit = lim.MaxProcesses, lim.OpenFiles, lim.Inodes
	plan.MaxPHPChildren, plan.RAMLimitMB = lim.MaxPHPChildren, lim.PHPMemoryMB
	// The package's engine is the account's request; the mode decides what is allowed.
	// No package version → server default for the backend that will run the main domain.
	if paths.PHPFPMInstalled(plan.PHPVersion) {
		// keep
	} else {
		backend, _ := domain.ParseBackend(plan.WebEngine)
		eff := domain.ResolveStack(services.CurrentMode(), domain.SiteStack{SiteType: domain.SiteTypePHP, Backend: backend}, false)
		plan.PHPVersion = paths.DefaultPHPVersionFor(string(eff.Backend))
	}
	if plan.MaxPHPChildren <= 0 {
		plan.MaxPHPChildren = 5
	}
	if plan.Language == "" {
		plan.Language = "en"
	}
	if plan.ServerIP != "" {
		plan.ServerIP = services.NormalizeIPAddress(plan.ServerIP)
	}
	if plan.ServerIP == "" {
		plan.ServerIP = services.NewDNSService().GetSystemIPv4()
	}
	resolveUserIPv6(plan)

	plan.HomeDir = paths.UserHome(plan.Username)
	if plan.MainDomain != "" {
		plan.RootPath = paths.UserDomainRoot(plan.Username, plan.MainDomain)
	} else {
		plan.RootPath = paths.UserLegacyDomainRoot(plan.Username)
	}

	progressLog(plan, s.Name(), 5, fmt.Sprintf("Validated plan for user %s", plan.Username))
	return nil
}

func (s *ValidateUserPlanStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.ServerIPv6 != "" {
		services.NewIPService().ReleaseUserIPv6(plan.Username)
		plan.ServerIPv6 = ""
	}
	return nil
}

// resolveUserIPv6 hands the account a dedicated IPv6 address when the administrator has
// turned per-user IPv6 on. Allocation always comes from the server's own prefix, because an
// address outside it is not routed here and the site bound to it would never answer.
// Failure is never fatal: the account stays reachable over IPv4.
func resolveUserIPv6(plan *UserProvisionPlan) {
	plan.ServerIPv6 = ""

	settings, err := services.NewServerSettingsService().GetSettings()
	if err != nil || !settings.IPv6Enabled || !settings.IPv6PerUser {
		return
	}
	if !plan.WantIPv6 {
		return
	}

	addr, err := services.NewIPService().AllocateUserIPv6(plan.Username)
	if err != nil {
		progressLog(plan, "ValidateUserPlan", 5, fmt.Sprintf("IPv6 allocation skipped: %v", err))
		return
	}
	plan.ServerIPv6 = addr
}

// ── 2. DetectEngines ──────────────────────────────────────────────────────────

type DetectEnginesStep struct{}

func (s *DetectEnginesStep) Name() string { return "DetectEngines" }

func (s *DetectEnginesStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	engines := dbengines.DetectAvailable()
	var names []string
	for _, e := range engines {
		if e.Available {
			names = append(names, e.Name)
		}
	}
	progressLog(plan, s.Name(), 10, fmt.Sprintf("Detected DB engines: %v", names))
	return nil
}

func (s *DetectEnginesStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}

// ── 3. CreateLinuxUser ────────────────────────────────────────────────────────

type CreateLinuxUserStep struct {
	created bool
}

func (s *CreateLinuxUserStep) Name() string { return "CreateLinuxUser" }

func (s *CreateLinuxUserStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	shell := "/usr/sbin/nologin"
	if plan.ShellAccess {
		shell = "/usr/local/bin/akpanel-ssh-shell"
	}

	if plan.UID > 0 && exec.Command("id", plan.Username).Run() != nil {
		// The cluster's UID: the same number on every server (shared storage).
		if services.UIDTaken(plan.UID) {
			return fmt.Errorf("UID %d is already used on this server", plan.UID)
		}
		if out, err := exec.Command("groupadd", "-g", strconv.Itoa(plan.UID), plan.Username).CombinedOutput(); err != nil {
			return fmt.Errorf("groupadd failed: %s", strings.TrimSpace(string(out)))
		}
		if out, err := exec.Command("useradd", "-m", "-d", plan.HomeDir, "-s", shell, "-u", strconv.Itoa(plan.UID), "-g", plan.Username, plan.Username).CombinedOutput(); err != nil {
			_ = exec.Command("groupdel", plan.Username).Run()
			return fmt.Errorf("useradd failed: %s", strings.TrimSpace(string(out)))
		}
		s.created = true
	}
	_ = exec.Command("groupadd", "-f", plan.Username).Run()
	if exec.Command("id", plan.Username).Run() != nil {
		if err := exec.Command("useradd", "-m", "-d", plan.HomeDir, "-s", shell, "-g", plan.Username, plan.Username).Run(); err != nil {
			return fmt.Errorf("useradd failed: %w", err)
		}
		s.created = true
	}

	if plan.Password != "" {
		cmd := exec.Command("chpasswd")
		cmd.Stdin = strings.NewReader(fmt.Sprintf("%s:%s\n", plan.Username, plan.Password))
		_ = cmd.Run()
		services.PersistAccountMySQLPassword(plan.Username, plan.Password)
	}

	// Harden /home — no listing of other users
	_ = exec.Command("chmod", "711", paths.UserHomes).Run()
	// Nginx/Apache (www-data) must read sites owned by user:user.
	_ = exec.Command("usermod", "-aG", plan.Username, "www-data").Run()
	services.ApplySSHJailToUser(plan.Username, plan.ShellAccess)

	progressLog(plan, s.Name(), 18, fmt.Sprintf("Linux user %s created", plan.Username))
	return nil
}

func (s *CreateLinuxUserStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	if s.created {
		_ = exec.Command("userdel", "-r", plan.Username).Run()
	}
	return nil
}

// ── 4. CreateUserDirectories ──────────────────────────────────────────────────

type CreateUserDirectoriesStep struct{}

func (s *CreateUserDirectoriesStep) Name() string { return "CreateDirectories" }

func (s *CreateUserDirectoriesStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	dirs := []string{
		plan.RootPath,
		filepath.Join(plan.HomeDir, "logs"),
		filepath.Join(plan.HomeDir, "ssl"),
		filepath.Join(plan.HomeDir, "backups"),
		filepath.Join(plan.HomeDir, "tmp"),
		filepath.Join(plan.HomeDir, "mail"),
		filepath.Join(plan.HomeDir, "domains"),
	}
	for _, d := range dirs {
		_ = os.MkdirAll(d, 0755)
	}

	indexPhp := filepath.Join(plan.RootPath, "index.php")
	_ = services.WriteWelcomeIndex(indexPhp, plan.MainDomain, plan.Username)

	_ = exec.Command("chown", "-R", fmt.Sprintf("%s:%s", plan.Username, plan.Username), plan.HomeDir).Run()
	_ = exec.Command("chmod", "711", plan.HomeDir).Run()
	_ = exec.Command("chmod", "755", plan.RootPath).Run()
	_ = exec.Command("setfacl", "-m", "u:www-data:--x", plan.HomeDir).Run()
	_ = exec.Command("setfacl", "-R", "-m", "u:www-data:r-X", plan.RootPath).Run()
	_ = exec.Command("setfacl", "-d", "-m", "u:www-data:r-X", plan.RootPath).Run()
	_ = services.ChrootHome(plan.Username)

	progressLog(plan, s.Name(), 25, fmt.Sprintf("Directories created at %s", plan.RootPath))
	return nil
}

func (s *CreateUserDirectoriesStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	_ = os.RemoveAll(plan.HomeDir)
	return nil
}

// ── 5. CreatePHPFMPPool ───────────────────────────────────────────────────────

type CreatePHPFMPPoolStep struct {
	poolFile string
}

func (s *CreatePHPFMPPoolStep) Name() string { return "CreatePHPFMPPool" }

func (s *CreatePHPFMPPoolStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	ver := plan.PHPVersion
	if err := services.NewPHPManagerService().WriteUserFPMPool(plan.Username, ver, plan.HomeDir, plan.MaxPHPChildren, plan.RAMLimitMB); err != nil {
		return err
	}
	s.poolFile = paths.AccountFPMConf(ver, plan.Username)
	sock := paths.PHPSocketForUser(ver, plan.Username)
	for i := 0; i < 20; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if _, err := os.Stat(sock); err != nil {
		services.WriteAccountCLIVersion(plan.Username, ver)
		progressLog(plan, s.Name(), 32, fmt.Sprintf("PHP-FPM pool wrote %s (socket not up yet)", sock))
		return nil
	}
	services.WriteAccountCLIVersion(plan.Username, ver)
	progressLog(plan, s.Name(), 32, fmt.Sprintf("PHP-FPM pool created (%s)", sock))
	return nil
}

func (s *CreatePHPFMPPoolStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	if s.poolFile != "" {
		services.RemoveAccountResources(plan.Username)
		_ = os.Remove(s.poolFile)
	}
	return nil
}

// ── 6. CreateDBUsers ──────────────────────────────────────────────────────────

type CreateDBUsersStep struct {
	mysqlDone bool
	pgDone    bool
}

func (s *CreateDBUsersStep) Name() string { return "CreateDBUsers" }

func (s *CreateDBUsersStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	for _, eng := range dbengines.DetectAvailable() {
		if !eng.Available {
			continue
		}
		switch eng.Name {
		case "mysql":
			if err := dbengines.ProvisionMySQLUser(plan.Username, plan.Password); err != nil {
				progressLog(plan, s.Name(), 38, fmt.Sprintf("MySQL user warning: %v", err))
			} else {
				s.mysqlDone = true
				progressLog(plan, s.Name(), 38, "MySQL/MariaDB user provisioned")
			}
			if plan.CreateMySQL {
				dbName := plan.Username + "_db"
				_ = services.ExecMySQL(fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4;", dbName))
			}
			// PostgreSQL and MongoDB databases are created by the account itself (its panel),
			// isolated per account; nothing is pre-created here.
		}
	}
	return nil
}

func (s *CreateDBUsersStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	if s.mysqlDone {
		dbengines.DropMySQLUser(plan.Username)
	}
	if s.pgDone {
		dbengines.DropPostgreSQLUser(plan.Username)
	}
	return nil
}

// ── 7. CreateFTPAccount ───────────────────────────────────────────────────────

type CreateFTPAccountStep struct{}

func (s *CreateFTPAccountStep) Name() string { return "CreateFTPAccount" }

func (s *CreateFTPAccountStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	ftp := services.GetFTPService()
	_ = ftp.EnsurePrimaryAccount(plan.Username)
	if plan.Password != "" {
		if err := ftp.SetPrimaryPassword(plan.Username, plan.Password); err != nil {
			progressLog(plan, s.Name(), 45, fmt.Sprintf("FTP warning: %v", err))
			return nil
		}
	}
	progressLog(plan, s.Name(), 45, "FTP account synced with Linux password")
	return nil
}

func (s *CreateFTPAccountStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}

// ── 8. CreateMainVhost ────────────────────────────────────────────────────────

type CreateMainVhostStep struct {
	domain string
}

func (s *CreateMainVhostStep) Name() string { return "CreateMainVhost" }

func (s *CreateMainVhostStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.MainDomain == "" {
		return nil
	}
	s.domain = plan.MainDomain
	nginx := services.NewNginxService()
	sock := "unix:" + paths.PHPSocketForUser(plan.PHPVersion, plan.Username)
	cfg := services.WebsiteConfig{
		Domain:           plan.MainDomain,
		RootPath:         plan.RootPath,
		ServerEngine:     plan.WebEngine,
		PHPVersion:       plan.PHPVersion,
		SiteType:         "php",
		OwnerUsername:    plan.Username,
		PHPSocket:        sock,
		SkipOwnershipFix: true,
	}
	if err := nginx.CreateWebsite(cfg); err != nil {
		return err
	}
	progressLog(plan, s.Name(), 52, fmt.Sprintf("Vhost created for %s", plan.MainDomain))
	return nil
}

func (s *CreateMainVhostStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	if s.domain != "" {
		_ = services.NewNginxService().DeleteWebsite(s.domain)
	}
	return nil
}

// ── 9. CreateDNSZone ──────────────────────────────────────────────────────────

type CreateUserDNSZoneStep struct {
	domain string
}

func (s *CreateUserDNSZoneStep) Name() string { return "CreateDNSZone" }

func (s *CreateUserDNSZoneStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.MainDomain == "" {
		return nil
	}
	s.domain = plan.MainDomain
	dns := services.NewDNSService()
	includeCAA := plan.AutoSSL && dns.PanelUsesTrustedCA()
	_, err := dns.CreateZone(plan.MainDomain, plan.ServerIP, plan.Username, plan.PackageID, includeCAA)
	if err != nil {
		return err
	}
	if plan.ServerIPv6 != "" {
		if err := dns.PublishAAAARecords(plan.MainDomain, plan.ServerIPv6); err != nil {
			progressLog(plan, s.Name(), 58, fmt.Sprintf("AAAA records skipped: %v", err))
		}
	}
	progressLog(plan, s.Name(), 58, fmt.Sprintf("DNS zone created for %s", plan.MainDomain))
	return nil
}

func (s *CreateUserDNSZoneStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	if s.domain != "" {
		_ = services.NewDNSService().DeleteZone(s.domain)
	}
	return nil
}

// ── 10. CreateServiceSubdomains ───────────────────────────────────────────────

// CreateServiceSubdomainsStep is kept so task logs keep their step numbering. The service
// subdomains themselves (webmail. mail. cpanel. ftp.) are derived from the site every time it
// is rendered (services.syncSiteServices), so they follow the domain's settings and go away
// with it.
type CreateServiceSubdomainsStep struct{}

func (s *CreateServiceSubdomainsStep) Name() string { return "CreateServiceSubdomains" }

func (s *CreateServiceSubdomainsStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.MainDomain == "" {
		return nil
	}
	progressLog(plan, s.Name(), 65, fmt.Sprintf("Service subdomains (webmail, mail, cpanel, ftp) follow %s", plan.MainDomain))
	return nil
}

func (s *CreateServiceSubdomainsStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}

// ── 11. IssueWildcardSSL ──────────────────────────────────────────────────────

type IssueWildcardSSLStep struct {
	issued bool
}

func (s *IssueWildcardSSLStep) Name() string { return "IssueWildcardSSL" }

func (s *IssueWildcardSSLStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if !plan.AutoSSL || plan.MainDomain == "" {
		progressLog(plan, s.Name(), 72, "AutoSSL skipped")
		return nil
	}
	acme := services.NewACMEService()
	status, err := acme.IssueWildcard(plan.MainDomain, plan.RootPath)
	if err != nil {
		progressLog(plan, s.Name(), 72, fmt.Sprintf("SSL warning: %v (self-signed may be used)", err))
		return nil
	}
	s.issued = true
	if facades.Orm() != nil {
		_, _ = facades.Orm().Query().Model(&models.Website{}).Where("domain = ?", plan.MainDomain).Update("ssl_active", true)
	}
	progressLog(plan, s.Name(), 72, fmt.Sprintf("SSL issued: %s", status.Message))
	return nil
}

func (s *IssueWildcardSSLStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}

// ── 12. RegenerateVhosts ──────────────────────────────────────────────────────

type RegenerateVhostsStep struct{}

func (s *RegenerateVhostsStep) Name() string { return "RegenerateVhosts" }

func (s *RegenerateVhostsStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.MainDomain == "" {
		return nil
	}
	nginx := services.NewNginxService()
	sock := "unix:" + paths.PHPSocketForUser(plan.PHPVersion, plan.Username)
	_ = nginx.CreateWebsite(services.WebsiteConfig{
		Domain: plan.MainDomain, RootPath: plan.RootPath, ServerEngine: plan.WebEngine,
		PHPVersion: plan.PHPVersion, SiteType: "php", PHPSocket: sock, SkipOwnershipFix: true,
		OwnerUsername: plan.Username,
	})
	// Service subdomains (cpanel. webmail. …) were rendered before the certificate existed.
	_ = services.GetWebStack().RefreshDomainAndServices(plan.MainDomain)
	progressLog(plan, s.Name(), 78, "Vhosts regenerated with SSL paths")
	return nil
}

func (s *RegenerateVhostsStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}

// ── 13. CreateMailbox ─────────────────────────────────────────────────────────

type CreateMailboxStep struct{}

func (s *CreateMailboxStep) Name() string { return "CreateMailbox" }

func (s *CreateMailboxStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.MainDomain == "" || plan.Email == "" {
		return nil
	}
	email := plan.Email
	if !strings.Contains(email, "@") {
		email = fmt.Sprintf("%s@%s", plan.Username, plan.MainDomain)
	}
	es := services.NewEmailService()
	_ = es.CreateAccount(email, plan.Password, 1024)
	_ = services.GetMailAuthService().SetMailboxPassword(email, plan.Password)
	_ = services.GetMailAuthService().EnsurePostfixVirtualConfig()
	progressLog(plan, s.Name(), 85, fmt.Sprintf("Mailbox created: %s", email))
	return nil
}

func (s *CreateMailboxStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}

// ── 14. PersistUserRecord ─────────────────────────────────────────────────────

type PersistUserRecordStep struct{}

func (s *PersistUserRecordStep) Name() string { return "PersistUserRecord" }

func (s *PersistUserRecordStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	passHash := ""
	if facades.Hash() != nil {
		if h, err := facades.Hash().Make(plan.Password); err == nil {
			passHash = h
		}
	}
	if passHash == "" {
		sum := sha256.Sum256([]byte(plan.Password))
		passHash = hex.EncodeToString(sum[:])
	}

	dbCount := 0
	if plan.CreateMySQL {
		dbCount = 1
	}

	plan.ResultUser = &services.UserAccount{
		Username: plan.Username, PasswordHash: passHash, Email: plan.Email,
		MainDomain: plan.MainDomain, IPAddress: plan.ServerIP, IPv6Address: plan.ServerIPv6,
		SetupTime: time.Now().Format("2006-01-02 15:04:05"),
		PackageID: plan.PackageID, PackageName: plan.PackageName,
		IsReseller: plan.IsReseller, Language: plan.Language, HomeDir: plan.HomeDir,
		Status: "active", AutoSSL: plan.AutoSSL, BackupEnabled: plan.BackupEnabled,
		DomainsCount: 1, DatabasesCount: dbCount, FTPCount: 1, ShellAccess: plan.ShellAccess,
		WebEngine: plan.WebEngine, PHPVersion: plan.PHPVersion,
		MaxProcesses: plan.ProcessLimit, OpenFilesLimit: plan.OpenFilesLimit, InodesLimit: plan.InodeLimit,
		RAMLimitMB: plan.RAMLimitMB,
		CreatedAt:  time.Now().Format("2006-01-02"),
	}

	if plan.Overrides != nil {
		plan.ResultUser.Overrides = *plan.Overrides
	}
	if err := services.NewUserAccountService().SaveUser(*plan.ResultUser); err != nil {
		return err
	}
	// Resolve and apply the package limits (slice, pool, ulimits, quota) now the record exists.
	_ = services.ApplyAccountLimits(plan.Username)
	if u, err := services.NewUserAccountService().GetUser(plan.Username); err == nil {
		plan.ResultUser = u
	}

	if plan.MainDomain != "" && facades.Orm() != nil {
		backend, varnish := domain.ParseBackend(plan.WebEngine)
		engine := string(backend)
		if engine == "" {
			engine = "default"
		}
		count, _ := facades.Orm().Query().Model(&models.Website{}).Where("domain = ?", plan.MainDomain).Count()
		if count == 0 {
			_ = facades.Orm().Query().Create(&models.Website{
				Domain: plan.MainDomain, ServerEngine: engine, Backend: string(backend), Varnish: varnish, TemplateID: "custom",
				PHPVersion: plan.PHPVersion, SiteType: "php", RootPath: plan.RootPath,
				SSLActive: plan.AutoSSL, OwnerUsername: plan.Username, PackageID: plan.PackageID, Status: "active",
			})
		}
	}

	progressLog(plan, s.Name(), 92, "User record persisted")
	return nil
}

func (s *PersistUserRecordStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	_ = services.NewUserAccountService().DeleteUser(plan.Username)
	return nil
}

// ── 15. VerifyProvision ───────────────────────────────────────────────────────

type VerifyProvisionStep struct{}

func (s *VerifyProvisionStep) Name() string { return "VerifyProvision" }

func (s *VerifyProvisionStep) Execute(ctx context.Context, plan *UserProvisionPlan) error {
	if plan.MainDomain != "" {
		cmd := exec.Command("curl", "-sf", "-H", "Host: "+plan.MainDomain, "http://127.0.0.1/")
		if out, err := cmd.CombinedOutput(); err != nil {
			progressLog(plan, s.Name(), 98, fmt.Sprintf("HTTP verify warning: %v", err))
		} else if !strings.Contains(string(out), plan.MainDomain) && len(out) < 50 {
			progressLog(plan, s.Name(), 98, "HTTP verify: response received")
		} else {
			progressLog(plan, s.Name(), 98, "HTTP verify OK")
		}
	}
	progressLog(plan, s.Name(), 100, "Provisioning complete")
	return nil
}

func (s *VerifyProvisionStep) Rollback(ctx context.Context, plan *UserProvisionPlan) error {
	return nil
}
