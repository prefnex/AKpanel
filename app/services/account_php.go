package services

import (
	"fmt"
	"os"
	"strings"

	"github.com/goravel/framework/facades"

	"goravel/app/models"
	"goravel/app/paths"
)

// ApplyAccountPHPVersion changes an account's PHP version: the version its sites run on
// unless a site picked its own (per-site PHP), and the `php` its SSH jail runs.
//
// Order matters so no site is ever pointed at a socket that does not exist: the new pool
// is written and reloaded first, then the vhosts switch, and only then are pools no site
// uses any more removed. A failed vhost switch puts everything back on the old version.
func ApplyAccountPHPVersion(username, version string) (string, error) {
	username = strings.TrimSpace(username)
	version = strings.TrimSpace(version)
	if !IsValidAccountUsername(username) {
		return "", fmt.Errorf("invalid account")
	}
	if !paths.PHPFPMInstalled(version) {
		return "", fmt.Errorf("PHP %s is not installed on this server", version)
	}

	users := NewUserAccountService()
	user, err := users.GetUser(username)
	if err != nil || user == nil {
		return "", fmt.Errorf("account %q not found", username)
	}
	previous := user.PHPVersion
	home, maxChildren, ramMB := accountPoolCaps(user)

	// Pool first: the new socket must exist before vhosts point at it.
	php := NewPHPManagerService()
	if err := php.writeUserPoolVersion(username, version, home, maxChildren, ramMB); err != nil {
		return "", err
	}

	user.PHPVersion = version
	if err := users.SaveUser(*user); err != nil {
		return "", err
	}

	if err := rebuildAccountVhosts(user); err != nil {
		// Roll back: old version in users.json, vhosts back on the old pool (still there).
		if paths.PHPFPMInstalled(previous) {
			user.PHPVersion = previous
			_ = users.SaveUser(*user)
			_ = rebuildAccountVhosts(user)
		}
		php.PruneUserFPMPools(username)
		return previous, fmt.Errorf("switching the websites to PHP %s failed, kept PHP %s: %w", version, previous, err)
	}
	php.PruneUserFPMPools(username)
	WriteAccountCLIVersion(username, version)
	return version, nil
}

// accountPoolCaps returns the home directory and the package's FPM caps for an account.
func accountPoolCaps(user *UserAccount) (home string, maxChildren, ramMB int) {
	maxChildren, ramMB = 5, user.RAMLimitMB
	if user.PackageID != "" {
		if pkg, err := NewPackagesService().GetPackage(user.PackageID); err == nil && pkg != nil {
			maxChildren, ramMB = pkg.EffectiveMaxPHPChildren(), pkg.EffectiveRAMLimitMB()
		}
	}
	home = strings.TrimSpace(user.HomeDir)
	if home == "" {
		home = paths.UserHome(user.Username)
	}
	return home, maxChildren, ramMB
}

// AccountPHPVersionsInUse lists the installed PHP versions an account's sites run on: the
// account version plus every per-site override.
func AccountPHPVersionsInUse(username string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if paths.PHPFPMInstalled(v) && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if acc, err := NewUserAccountService().GetUser(username); err == nil && acc != nil {
		add(paths.DetectInstalledPHPVersion(acc.PHPVersion))
	}
	if o := panelOrm(); o != nil {
		var rows []models.Website
		if o.Query().Where("owner_username = ?", username).Where("php_override != ?", "").Find(&rows) == nil {
			for _, r := range rows {
				add(strings.TrimSpace(r.PHPOverride))
			}
		}
	}
	return out
}

// effectiveSitePHP is the version an account site runs on: its own pick when installed,
// else the account version.
func effectiveSitePHP(row *models.Website, accountVersion string) string {
	if row != nil {
		if v := strings.TrimSpace(row.PHPOverride); paths.PHPFPMInstalled(v) {
			return v
		}
	}
	return paths.DetectInstalledPHPVersion(accountVersion)
}

// SetSitePHPVersion gives one site its own PHP version ("" = follow the account again).
// Same order as the account switch: pool, vhost, then prune; the vhost is put back on the
// old version when applying it fails.
func SetSitePHPVersion(domainName, version string) (string, error) {
	domainName = strings.ToLower(strings.TrimSpace(domainName))
	version = strings.TrimSpace(version)
	row := lookupWebsiteRow(domainName)
	if row == nil {
		return "", fmt.Errorf("website %s not found", domainName)
	}
	if version != "" && !paths.PHPFPMInstalled(version) {
		return "", fmt.Errorf("PHP %s is not installed on this server", version)
	}
	owner := strings.TrimSpace(row.OwnerUsername)
	previous := row.PHPOverride
	o := panelOrm()
	if o == nil {
		return "", fmt.Errorf("panel database unavailable")
	}

	if !isAccountOwner(owner) {
		// Root sites already have their own version (websites.php_version).
		target := version
		if target == "" {
			target = paths.DefaultPHPVersion()
		}
		old := row.PHPVersion
		if _, err := o.Query().Model(&models.Website{}).Where("domain = ?", domainName).Update("php_version", target); err != nil {
			return "", err
		}
		row.PHPVersion = target
		if _, err := GetWebStack().ApplySite(websiteConfigFromRow(row)); err != nil {
			_, _ = o.Query().Model(&models.Website{}).Where("domain = ?", domainName).Update("php_version", old)
			row.PHPVersion = old
			_, _ = GetWebStack().ApplySite(websiteConfigFromRow(row))
			return old, fmt.Errorf("switching %s to PHP %s failed, kept PHP %s: %w", domainName, target, old, err)
		}
		return target, nil
	}

	users := NewUserAccountService()
	acc, err := users.GetUser(owner)
	if err != nil || acc == nil {
		return "", fmt.Errorf("account %q not found", owner)
	}
	if version == acc.PHPVersion {
		version = "" // same as the account: follow it instead of pinning
	}
	target := effectiveSitePHP(&models.Website{PHPOverride: version}, acc.PHPVersion)
	home, maxChildren, ramMB := accountPoolCaps(acc)
	php := NewPHPManagerService()
	if err := php.writeUserPoolVersion(owner, target, home, maxChildren, ramMB); err != nil {
		return "", err
	}

	setOverride := func(v string) error {
		_, err := o.Query().Model(&models.Website{}).Where("domain = ?", domainName).
			Update(map[string]any{"php_override": v, "php_version": effectiveSitePHP(&models.Website{PHPOverride: v}, acc.PHPVersion)})
		return err
	}
	if err := setOverride(version); err != nil {
		return "", err
	}
	row.PHPOverride = version
	if _, err := GetWebStack().ApplySite(websiteConfigFromRow(row)); err != nil {
		_ = setOverride(previous)
		row.PHPOverride = previous
		_, _ = GetWebStack().ApplySite(websiteConfigFromRow(row))
		php.PruneUserFPMPools(owner)
		return effectiveSitePHP(row, acc.PHPVersion), fmt.Errorf("switching %s to PHP %s failed: %w", domainName, target, err)
	}
	php.PruneUserFPMPools(owner)
	return target, nil
}

// rebuildAccountVhosts regenerates nginx/apache vhosts for every site the account owns so
// each passes PHP to the account's pool on the site's version.
func rebuildAccountVhosts(user *UserAccount) error {
	sites, _ := GetClientService().GetWebsites(user.Username)
	nginx := NewNginxService()
	defaultEngine := user.WebEngine

	var firstErr error
	for _, site := range sites {
		if site.Domain == "" || site.DocumentRoot == "" {
			continue
		}
		engine, siteType, templateID := defaultEngine, "php", "custom"
		var row models.Website
		haveRow := facades.Orm() != nil &&
			facades.Orm().Query().Where("domain = ?", site.Domain).First(&row) == nil && row.ID != 0
		version := user.PHPVersion
		if haveRow {
			if row.ServerEngine != "" {
				engine = row.ServerEngine
			}
			if row.SiteType != "" {
				siteType = row.SiteType
			}
			if row.TemplateID != "" {
				templateID = row.TemplateID
			}
			version = effectiveSitePHP(&row, user.PHPVersion)
		}
		if _, err := os.Stat(site.DocumentRoot); err != nil {
			continue
		}
		err := nginx.CreateWebsite(WebsiteConfig{
			Domain:           site.Domain,
			RootPath:         site.DocumentRoot,
			ServerEngine:     engine,
			PHPVersion:       version,
			PHPSocket:        "unix:" + paths.PHPSocketForUser(version, user.Username),
			OwnerUsername:    user.Username,
			SiteType:         siteType,
			TemplateID:       templateID,
			SkipOwnershipFix: true,
		})
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", site.Domain, err)
			}
			continue
		}
		if haveRow {
			_, _ = facades.Orm().Query().Model(&models.Website{}).Where("domain = ?", site.Domain).
				Update("php_version", version)
		}
	}
	return firstErr
}

// WriteAccountCLIVersion records the version the account's jailed `php` wrapper runs.
func WriteAccountCLIVersion(username, version string) {
	if !IsValidAccountUsername(username) || !paths.IsPHPVersionString(version) {
		return
	}
	_ = os.MkdirAll(paths.PHPAccountCLIDir, 0755)
	_ = os.WriteFile(paths.AccountCLIVersionFile(username), []byte(version+"\n"), 0644)
}

// RemoveAccountCLIVersion drops the account's jailed `php` version marker.
func RemoveAccountCLIVersion(username string) {
	if !IsValidAccountUsername(username) {
		return
	}
	_ = os.Remove(paths.AccountCLIVersionFile(username))
}

// SyncAccountCLIVersions writes the jailed `php` version marker for every account
// (backfills accounts created before markers existed).
func SyncAccountCLIVersions() {
	for _, u := range NewUserAccountService().ListUsers() {
		WriteAccountCLIVersion(u.Username, paths.DetectInstalledPHPVersion(u.PHPVersion))
	}
}
