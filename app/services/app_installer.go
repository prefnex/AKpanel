package services

import (
	"archive/zip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"goravel/app/paths"
	"goravel/app/services/tasks"
)

// One-click applications for hosting accounts. Every install runs as the account with the
// site's PHP version, creates its own database, and is recorded so the panel can manage
// it later (updates, plugins, admin login, artisan…) and remove it cleanly.

const appInstallsPath = "/etc/akpanel/app_installs.json"

// AppDefinition describes an application the installer offers.
type AppDefinition struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	NeedsDB     bool   `json:"needs_db"`
	NeedsAdmin  bool   `json:"needs_admin"`
	Framework   bool   `json:"framework"` // installs next to the web root; the domain serves its public folder
	PublicDir   string `json:"public_dir"`
	MinPHP      string `json:"min_php"`
	Folder      string `json:"folder"` // framework install folder name
	Website     string `json:"website"`
}

// AppCatalog is the list of installable applications.
var AppCatalog = []AppDefinition{
	{ID: "wordpress", Name: "WordPress", Category: "CMS & blogs", Description: "The most popular website and blog platform.", NeedsDB: true, NeedsAdmin: true, MinPHP: "7.4", Website: "https://wordpress.org"},
	{ID: "joomla", Name: "Joomla", Category: "CMS & blogs", Description: "Flexible content management for sites of any size.", NeedsDB: true, NeedsAdmin: true, MinPHP: "8.1", Website: "https://www.joomla.org"},
	{ID: "drupal", Name: "Drupal", Category: "CMS & blogs", Description: "Enterprise-grade CMS built with Composer.", NeedsDB: true, NeedsAdmin: true, Framework: true, PublicDir: "web", MinPHP: "8.3", Folder: "drupal", Website: "https://www.drupal.org"},
	{ID: "laravel", Name: "Laravel", Category: "Frameworks", Description: "The PHP framework for web artisans, ready with its database configured.", NeedsDB: true, Framework: true, PublicDir: "public", MinPHP: "8.2", Folder: "laravel", Website: "https://laravel.com"},
	{ID: "symfony", Name: "Symfony", Category: "Frameworks", Description: "Symfony web application skeleton.", NeedsDB: false, Framework: true, PublicDir: "public", MinPHP: "8.2", Folder: "symfony", Website: "https://symfony.com"},
	{ID: "codeigniter", Name: "CodeIgniter 4", Category: "Frameworks", Description: "Small, fast PHP framework.", NeedsDB: false, Framework: true, PublicDir: "public", MinPHP: "8.1", Folder: "codeigniter", Website: "https://codeigniter.com"},
}

func appDef(id string) *AppDefinition {
	for i := range AppCatalog {
		if AppCatalog[i].ID == id {
			return &AppCatalog[i]
		}
	}
	return nil
}

// AppInstall is one installed application.
type AppInstall struct {
	ID         string `json:"id"`
	Owner      string `json:"owner"`
	App        string `json:"app"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Domain     string `json:"domain"`
	Path       string `json:"path"` // URL path ("" = domain root)
	Dir        string `json:"dir"`  // install folder
	URL        string `json:"url"`
	PHP        string `json:"php"`
	DBName     string `json:"db_name,omitempty"`
	DBUser     string `json:"db_user,omitempty"`
	AdminUser  string `json:"admin_user,omitempty"`
	AdminEmail string `json:"admin_email,omitempty"`
	OldDocroot string `json:"old_docroot,omitempty"` // frameworks: the docroot before install
	Status     string `json:"status"`                // installing | ready | failed
	CreatedAt  string `json:"created_at"`
}

var appMu sync.Mutex

func readAppInstalls() []AppInstall {
	var out []AppInstall
	if b, err := os.ReadFile(appInstallsPath); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func writeAppInstalls(list []AppInstall) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(appInstallsPath, b, 0600)
}

func saveAppInstall(a AppInstall) {
	appMu.Lock()
	defer appMu.Unlock()
	list := readAppInstalls()
	for i := range list {
		if list[i].ID == a.ID {
			list[i] = a
			_ = writeAppInstalls(list)
			return
		}
	}
	_ = writeAppInstalls(append(list, a))
}

func dropAppInstall(id string) {
	appMu.Lock()
	defer appMu.Unlock()
	list := readAppInstalls()
	kept := list[:0]
	for _, a := range list {
		if a.ID != id {
			kept = append(kept, a)
		}
	}
	_ = writeAppInstalls(kept)
}

// ListAppInstalls returns the account's applications.
func (c *ClientService) ListAppInstalls(username string) []AppInstall {
	out := []AppInstall{}
	for _, a := range readAppInstalls() {
		if a.Owner == username {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

func (c *ClientService) accountApp(username, id string) (*AppInstall, error) {
	for _, a := range readAppInstalls() {
		if a.ID == id && a.Owner == username {
			a := a
			return &a, nil
		}
	}
	return nil, fmt.Errorf("application not found")
}

// ── Tools (Composer, WP-CLI) ─────────────────────────────────────────────────

var appToolsMu sync.Mutex

var appHTTP = &http.Client{Timeout: 5 * time.Minute}

func fetchBytes(url string, max int64) ([]byte, error) {
	resp, err := appHTTP.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, max))
}

// installVerifiedTool downloads url to dest after checking it against the published digest.
func installVerifiedTool(url, sumURL string, h hash.Hash, dest string) error {
	body, err := fetchBytes(url, 64<<20)
	if err != nil {
		return err
	}
	sum, err := fetchBytes(sumURL, 4096)
	if err != nil {
		return err
	}
	want := strings.Fields(string(sum))
	if len(want) == 0 {
		return fmt.Errorf("empty checksum from %s", sumURL)
	}
	h.Write(body)
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, want[0]) {
		return fmt.Errorf("%s failed its checksum", filepath.Base(dest))
	}
	tmp := dest + ".new"
	if err := os.WriteFile(tmp, body, 0755); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// EnsureAppTools installs Composer and WP-CLI once (root-owned, checksum-verified).
func EnsureAppTools(logf func(string)) error {
	appToolsMu.Lock()
	defer appToolsMu.Unlock()
	if _, err := os.Stat("/usr/local/bin/composer"); err != nil {
		logf("Installing Composer")
		if err := installVerifiedTool("https://getcomposer.org/download/latest-stable/composer.phar",
			"https://getcomposer.org/download/latest-stable/composer.phar.sha256sum", sha256.New(), "/usr/local/bin/composer"); err != nil {
			return fmt.Errorf("composer: %w", err)
		}
	}
	if _, err := os.Stat("/usr/local/bin/wp"); err != nil {
		logf("Installing WP-CLI")
		if err := installVerifiedTool("https://raw.githubusercontent.com/wp-cli/builds/gh-pages/phar/wp-cli.phar",
			"https://raw.githubusercontent.com/wp-cli/builds/gh-pages/phar/wp-cli.phar.sha512", sha512.New(), "/usr/local/bin/wp"); err != nil {
			return fmt.Errorf("wp-cli: %w", err)
		}
	}
	return nil
}

// ── Running commands as the account ──────────────────────────────────────────

type appRunner struct {
	t       *TenantIdentity
	php     string
	taskID  string
	timeout time.Duration
}

func (r *appRunner) phpBin() string { return "/usr/bin/php" + r.php }

// run executes a command as the account; output goes to the task log.
func (r *appRunner) run(dir string, name string, args ...string) (string, error) {
	cmd := r.t.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(cmd.Env,
		"COMPOSER_HOME="+filepath.Join(r.t.Home, ".composer"),
		"COMPOSER_NO_INTERACTION=1",
		"COMPOSER_MEMORY_LIMIT=-1",
		"PATH="+filepath.Dir(r.phpBin())+":/usr/local/bin:/usr/bin:/bin",
	)
	timeout := r.timeout
	if timeout == 0 {
		timeout = 20 * time.Minute
	}
	out, err := runWithTimeout(cmd, timeout)
	s := strings.TrimSpace(string(out))
	if r.taskID != "" && s != "" {
		lines := strings.Split(s, "\n")
		if len(lines) > 15 {
			lines = lines[len(lines)-15:]
		}
		for _, l := range lines {
			_ = tasks.GetRegistry().UpdateProgress(r.taskID, "", -1, l)
		}
	}
	if err != nil {
		return s, fmt.Errorf("%s failed: %s", filepath.Base(name), lastLine(s))
	}
	return s, nil
}

// php runs a PHP script (phar) with the site's PHP version.
func (r *appRunner) phpRun(dir string, args ...string) (string, error) {
	return r.run(dir, r.phpBin(), append([]string{"-d", "memory_limit=1536M", "-d", "max_execution_time=0"}, args...)...)
}

func (r *appRunner) wp(dir string, args ...string) (string, error) {
	return r.phpRun(dir, append([]string{"/usr/local/bin/wp", "--path=" + dir}, args...)...)
}

func (r *appRunner) composer(dir string, args ...string) (string, error) {
	return r.phpRun(dir, append([]string{"/usr/local/bin/composer", "--no-interaction", "--no-ansi"}, args...)...)
}

// ── Install ──────────────────────────────────────────────────────────────────

// AppInstallRequest is what the install form sends.
type AppInstallRequest struct {
	App        string `json:"app"`
	Domain     string `json:"domain"`
	Path       string `json:"path"` // subfolder for CMS installs
	SiteTitle  string `json:"site_title"`
	AdminUser  string `json:"admin_user"`
	AdminPass  string `json:"admin_password"`
	AdminEmail string `json:"admin_email"`
	Locale     string `json:"locale"`
	DBSuffix   string `json:"db_name"`
	DBUser     string `json:"db_user"`
	DBPass     string `json:"db_password"`
}

var (
	appPathRe   = regexp.MustCompile(`^[a-zA-Z0-9._-]+(/[a-zA-Z0-9._-]+)*$`)
	appUserRe   = regexp.MustCompile(`^[A-Za-z0-9._@-]{3,60}$`)
	appLocaleRe = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)
	appIdentRe  = regexp.MustCompile(`^[a-z0-9_]{1,16}$`)
)

// dirEmptyEnough: empty, or holding only the panel's welcome page.
func dirEmptyEnough(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return os.IsNotExist(err)
	}
	for _, e := range entries {
		if e.Name() == "index.php" {
			if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil && isWelcomePage(b) {
				continue
			}
		}
		if e.Name() == ".well-known" || e.Name() == "cgi-bin" {
			continue
		}
		return false
	}
	return true
}

func isWelcomePage(b []byte) bool {
	s := string(b)
	return strings.Contains(s, "AKpanel") && len(b) < 64<<10
}

// StartAppInstall validates the request and installs in the background.
func (c *ClientService) StartAppInstall(username string, req AppInstallRequest) (string, error) {
	def := appDef(req.App)
	if def == nil {
		return "", fmt.Errorf("unknown application")
	}
	row, err := ownedSite(username, req.Domain)
	if err != nil {
		return "", err
	}
	if row.SiteType == "proxy" {
		return "", fmt.Errorf("%s runs an application server; pick another domain", row.Domain)
	}
	t, err := LookupTenant(username)
	if err != nil {
		return "", err
	}
	user := c.findUser(username)
	accountVer := ""
	if user != nil {
		accountVer = user.PHPVersion
	}
	php := effectiveSitePHP(row, accountVer)
	if !paths.PHPCLIInstalled(php) {
		return "", fmt.Errorf("PHP %s has no command-line binary on this server", php)
	}
	if def.MinPHP != "" && compareVersions(php, def.MinPHP) < 0 {
		return "", fmt.Errorf("%s needs PHP %s or newer; %s runs PHP %s (change it on the Domains page)", def.Name, def.MinPHP, row.Domain, php)
	}

	req.Path = strings.Trim(strings.TrimSpace(req.Path), "/")
	if req.Path != "" && (def.Framework || !appPathRe.MatchString(req.Path) || strings.Contains(req.Path, "..")) {
		if def.Framework {
			return "", fmt.Errorf("%s installs at the root of a domain; use a subdomain for a separate copy", def.Name)
		}
		return "", fmt.Errorf("%q is not a folder name", req.Path)
	}
	for _, a := range readAppInstalls() {
		if a.Domain == row.Domain && (a.Path == req.Path || a.Path == "" && def.Framework) && a.Status != "failed" {
			return "", fmt.Errorf("%s already runs %s at this address", row.Domain, a.Name)
		}
	}

	in := AppInstall{
		ID: fmt.Sprintf("app%d", time.Now().UnixNano()), Owner: username, App: def.ID, Name: def.Name,
		Domain: row.Domain, Path: req.Path, PHP: php, Status: "installing",
		CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	in.URL = "https://" + row.Domain + "/" + req.Path
	if def.Framework {
		in.Dir = filepath.Join(filepath.Dir(paths.UserDomainRoot(username, row.Domain)), def.Folder)
		in.OldDocroot = row.RootPath
		in.URL = "https://" + row.Domain + "/"
	} else {
		in.Dir = filepath.Join(row.RootPath, req.Path)
	}
	if !strings.HasPrefix(in.Dir, t.Home+"/") {
		return "", fmt.Errorf("the install folder must be inside your home")
	}
	if !dirEmptyEnough(in.Dir) {
		return "", fmt.Errorf("%s is not empty: choose another folder or empty it first", in.Dir)
	}

	if def.NeedsAdmin {
		req.AdminUser = strings.TrimSpace(req.AdminUser)
		req.AdminEmail = strings.TrimSpace(req.AdminEmail)
		if !appUserRe.MatchString(req.AdminUser) {
			return "", fmt.Errorf("the admin user name needs 3–60 letters, digits or . _ @ -")
		}
		if len(req.AdminPass) < 8 {
			return "", fmt.Errorf("the admin password needs at least 8 characters")
		}
		if !emailAddrRe.MatchString(req.AdminEmail) {
			return "", fmt.Errorf("enter a valid admin email")
		}
		in.AdminUser, in.AdminEmail = req.AdminUser, req.AdminEmail
	}
	if req.SiteTitle = strings.TrimSpace(req.SiteTitle); req.SiteTitle == "" {
		req.SiteTitle = "My " + def.Name + " site"
	}
	if req.Locale != "" && !appLocaleRe.MatchString(req.Locale) {
		return "", fmt.Errorf("invalid language code")
	}
	if def.NeedsDB {
		if req.DBSuffix == "" {
			req.DBSuffix = def.ID[:2] + randomHex(2)
		}
		if req.DBUser == "" {
			req.DBUser = req.DBSuffix
		}
		if !appIdentRe.MatchString(req.DBSuffix) || !appIdentRe.MatchString(req.DBUser) {
			return "", fmt.Errorf("database and user names may use a–z, 0–9 and _ only")
		}
		if req.DBPass == "" {
			req.DBPass = randomHex(12) + "Aa1!"
		}
		in.DBName, in.DBUser = username+"_"+req.DBSuffix, username+"_"+req.DBUser
	}

	task, err := tasks.GetRegistry().Create("app_install", username+":"+in.ID, "Install "+def.Name+" on "+strings.TrimSuffix(in.URL, "/"))
	if err != nil {
		return "", err
	}
	saveAppInstall(in)
	go c.runAppInstall(task.ID, def, in, req, t)
	return task.ID, nil
}

// compareVersions compares dotted versions numerically.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			fmt.Sscanf(pa[i], "%d", &x)
		}
		if i < len(pb) {
			fmt.Sscanf(pb[i], "%d", &y)
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (c *ClientService) runAppInstall(taskID string, def *AppDefinition, in AppInstall, req AppInstallRequest, t *TenantIdentity) {
	reg := tasks.GetRegistry()
	step := func(name string, pct int, msg string) { _ = reg.UpdateProgress(taskID, name, pct, msg) }
	fail := func(err error) {
		in.Status = "failed"
		saveAppInstall(in)
		_ = reg.Fail(taskID, err.Error(), "")
	}
	r := &appRunner{t: t, php: in.PHP, taskID: taskID}

	step("Tools", 5, "Preparing Composer and WP-CLI")
	if err := EnsureAppTools(func(s string) { step("Tools", 8, s) }); err != nil {
		fail(err)
		return
	}
	if def.NeedsDB {
		step("Database", 12, "Creating database "+in.DBName+" and user "+in.DBUser)
		if _, err := CreateAccountDatabase(in.Owner, strings.TrimPrefix(in.DBName, in.Owner+"_"), strings.TrimPrefix(in.DBUser, in.Owner+"_"), req.DBPass, []string{"ALL"}); err != nil {
			fail(err)
			return
		}
	}
	// Clear the panel's welcome page.
	_ = t.Do(func() error {
		if err := os.MkdirAll(in.Dir, 0755); err != nil {
			return err
		}
		if b, err := os.ReadFile(filepath.Join(in.Dir, "index.php")); err == nil && isWelcomePage(b) {
			_ = os.Remove(filepath.Join(in.Dir, "index.php"))
		}
		return nil
	})

	var err error
	step("Install", 20, "Installing "+def.Name+" (this takes a few minutes)")
	switch def.ID {
	case "wordpress":
		err = installWordPress(r, in, req)
	case "joomla":
		err = installJoomla(r, in, req)
	case "laravel":
		err = installLaravel(r, in, req)
	case "drupal":
		err = installDrupal(r, in, req)
	case "symfony":
		_, err = r.composer(filepath.Dir(in.Dir), "create-project", "symfony/skeleton", in.Dir)
	case "codeigniter":
		_, err = r.composer(filepath.Dir(in.Dir), "create-project", "codeigniter4/appstarter", in.Dir)
	}
	if err != nil {
		fail(err)
		return
	}
	if def.Framework {
		step("Domain", 92, fmt.Sprintf("Serving %s from %s/%s", in.Domain, in.Dir, def.PublicDir))
		if err := c.SetWebsiteDocroot(in.Owner, in.Domain, filepath.Join(in.Dir, def.PublicDir)); err != nil {
			fail(fmt.Errorf("%s is installed, but switching the domain to it failed: %w", def.Name, err))
			return
		}
	}
	in.Version = appVersion(r, def.ID, in.Dir)
	in.Status = "ready"
	saveAppInstall(in)
	_ = reg.Complete(taskID, fmt.Sprintf("%s %s is ready at %s", def.Name, in.Version, in.URL))
}

func installWordPress(r *appRunner, in AppInstall, req AppInstallRequest) error {
	args := []string{"core", "download"}
	if req.Locale != "" && req.Locale != "en_US" {
		args = append(args, "--locale="+req.Locale)
	}
	if _, err := r.wp(in.Dir, args...); err != nil {
		return err
	}
	if _, err := r.wp(in.Dir, "config", "create", "--dbname="+in.DBName, "--dbuser="+in.DBUser, "--dbpass="+req.DBPass, "--dbhost="+AccountDBHost(in.Owner), "--dbprefix=wp_"+randomHex(2)+"_", "--skip-check"); err != nil {
		return err
	}
	if _, err := r.wp(in.Dir, "core", "install", "--url="+strings.TrimSuffix(in.URL, "/"), "--title="+req.SiteTitle,
		"--admin_user="+req.AdminUser, "--admin_password="+req.AdminPass, "--admin_email="+req.AdminEmail, "--skip-email"); err != nil {
		return err
	}
	_, _ = r.wp(in.Dir, "rewrite", "structure", "/%postname%/")
	return writeWPLoginHelper(r.t, in.Dir)
}

func installLaravel(r *appRunner, in AppInstall, req AppInstallRequest) error {
	if _, err := r.composer(filepath.Dir(in.Dir), "create-project", "--prefer-dist", "laravel/laravel", in.Dir); err != nil {
		return err
	}
	env := filepath.Join(in.Dir, ".env")
	err := r.t.Do(func() error {
		b, err := os.ReadFile(env)
		if err != nil {
			return err
		}
		vals := map[string]string{
			"APP_NAME": `"` + strings.ReplaceAll(req.SiteTitle, `"`, "") + `"`, "APP_ENV": "production", "APP_DEBUG": "false",
			"APP_URL": strings.TrimSuffix(in.URL, "/"), "DB_CONNECTION": "mysql", "DB_HOST": tcpDBHost(in.Owner), "DB_PORT": "3306",
			"DB_DATABASE": in.DBName, "DB_USERNAME": in.DBUser, "DB_PASSWORD": `"` + req.DBPass + `"`,
		}
		return os.WriteFile(env, []byte(setEnvValues(string(b), vals)), 0640)
	})
	if err != nil {
		return err
	}
	if _, err := r.phpRun(in.Dir, "artisan", "migrate", "--force"); err != nil {
		return err
	}
	_, _ = r.phpRun(in.Dir, "artisan", "storage:link")
	return nil
}

// setEnvValues sets KEY=value lines in a .env file, uncommenting or adding them.
func setEnvValues(content string, vals map[string]string) string {
	lines := strings.Split(content, "\n")
	done := map[string]bool{}
	for i, l := range lines {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "#"))
		for k, v := range vals {
			if strings.HasPrefix(trimmed, k+"=") && !done[k] {
				lines[i] = k + "=" + v
				done[k] = true
			}
		}
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		if !done[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines = append(lines, k+"="+vals[k])
	}
	return strings.Join(lines, "\n")
}

func installDrupal(r *appRunner, in AppInstall, req AppInstallRequest) error {
	if _, err := r.composer(filepath.Dir(in.Dir), "create-project", "drupal/recommended-project", in.Dir); err != nil {
		return err
	}
	if _, err := r.composer(in.Dir, "require", "drush/drush"); err != nil {
		return err
	}
	dbURL := fmt.Sprintf("mysql://%s:%s@%s/%s", in.DBUser, req.DBPass, AccountDBHost(in.Owner), in.DBName)
	_, err := r.phpRun(in.Dir, "vendor/bin/drush", "site:install", "standard", "-y", "--db-url="+dbURL,
		"--account-name="+req.AdminUser, "--account-pass="+req.AdminPass, "--account-mail="+req.AdminEmail,
		"--site-name="+req.SiteTitle, "--site-mail="+req.AdminEmail)
	return err
}

func installJoomla(r *appRunner, in AppInstall, req AppInstallRequest) error {
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	b, err := fetchBytes("https://api.github.com/repos/joomla/joomla-cms/releases/latest", 1<<20)
	if err != nil {
		return fmt.Errorf("looking up the latest Joomla: %w", err)
	}
	if err := json.Unmarshal(b, &rel); err != nil {
		return err
	}
	pkg := ""
	for _, a := range rel.Assets {
		if strings.Contains(a.Name, "Full_Package") && strings.HasSuffix(a.Name, ".zip") {
			pkg = a.URL
		}
	}
	if pkg == "" {
		return fmt.Errorf("no Joomla full package in release %s", rel.TagName)
	}
	zipData, err := fetchBytes(pkg, 200<<20)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "joomla-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, _ = tmp.Write(zipData)
	tmp.Close()
	if err := extractZipAs(r.t, tmp.Name(), in.Dir); err != nil {
		return err
	}
	_, err = r.phpRun(in.Dir, "installation/joomla.php", "install", "--no-interaction",
		"--site-name="+req.SiteTitle, "--admin-user="+req.AdminUser, "--admin-username="+req.AdminUser,
		"--admin-password="+req.AdminPass, "--admin-email="+req.AdminEmail, "--db-type=mysqli",
		"--db-host="+AccountDBHost(in.Owner), "--db-user="+in.DBUser, "--db-pass="+req.DBPass, "--db-name="+in.DBName,
		"--db-prefix=jm"+randomHex(2)+"_", "--db-encryption=0")
	if err != nil {
		return err
	}
	_ = r.t.Do(func() error { return os.RemoveAll(filepath.Join(in.Dir, "installation")) })
	return nil
}

// extractZipAs unpacks a zip into dest as the account, refusing paths that leave dest.
func extractZipAs(t *TenantIdentity, zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	return t.Do(func() error {
		for _, f := range zr.File {
			target := filepath.Join(dest, f.Name)
			if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) {
				return fmt.Errorf("unsafe path in archive: %s", f.Name)
			}
			if f.FileInfo().IsDir() {
				if err := os.MkdirAll(target, 0755); err != nil {
					return err
				}
				continue
			}
			if f.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if err != nil {
				rc.Close()
				return err
			}
			_, err = io.Copy(out, io.LimitReader(rc, 512<<20))
			rc.Close()
			out.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// appVersion reads the installed version of an application.
func appVersion(r *appRunner, app, dir string) string {
	var out string
	switch app {
	case "wordpress":
		out, _ = r.wp(dir, "core", "version")
	case "laravel", "symfony":
		out, _ = r.phpRun(dir, filepath.Join(dir, map[string]string{"laravel": "artisan", "symfony": "bin/console"}[app]), "--version")
	case "drupal":
		out, _ = r.phpRun(dir, "vendor/bin/drush", "status", "--field=drupal-version")
	case "joomla":
		if b, err := os.ReadFile(filepath.Join(dir, "libraries/src/Version.php")); err == nil {
			m := regexp.MustCompile(`MAJOR_VERSION\s*=\s*(\d+)[\s\S]*?MINOR_VERSION\s*=\s*(\d+)[\s\S]*?PATCH_VERSION\s*=\s*(\d+)`).FindStringSubmatch(string(b))
			if m != nil {
				return m[1] + "." + m[2] + "." + m[3]
			}
		}
	case "codeigniter":
		if b, err := os.ReadFile(filepath.Join(dir, "vendor/codeigniter4/framework/system/CodeIgniter.php")); err == nil {
			if m := regexp.MustCompile(`CI_VERSION\s*=\s*'([^']+)'`).FindStringSubmatch(string(b)); m != nil {
				return m[1]
			}
		}
	}
	if m := regexp.MustCompile(`\d+\.\d+(\.\d+)?`).FindString(lastLine(out)); m != "" {
		return m
	}
	return ""
}

// wpLoginHelper is a must-use plugin that turns a one-time token file (written by the
// panel, valid for two minutes) into an administrator session.
const wpLoginHelper = `<?php
/* AKpanel one-time administrator login. Managed by AKpanel. */
add_action('init', function () {
    if (empty($_GET['akpanel_sso'])) { return; }
    $f = WP_CONTENT_DIR . '/akpanel-sso.json';
    if (!is_file($f)) { wp_die('This login link has expired.', 403); }
    $d = json_decode((string) file_get_contents($f), true);
    @unlink($f);
    if (!is_array($d) || empty($d['token']) || time() > (int) $d['expires'] || !hash_equals((string) $d['token'], (string) $_GET['akpanel_sso'])) {
        wp_die('This login link has expired.', 403);
    }
    $u = !empty($d['user']) ? get_user_by('login', $d['user']) : null;
    if (!$u || !user_can($u, 'manage_options')) {
        $admins = get_users(array('role' => 'administrator', 'number' => 1));
        $u = $admins ? $admins[0] : null;
    }
    if (!$u) { wp_die('No administrator account found.', 403); }
    wp_set_current_user($u->ID);
    wp_set_auth_cookie($u->ID, false, is_ssl());
    wp_safe_redirect(admin_url());
    exit;
}, 1);
`

func writeWPLoginHelper(t *TenantIdentity, dir string) error {
	return t.Do(func() error {
		mu := filepath.Join(dir, "wp-content", "mu-plugins")
		if err := os.MkdirAll(mu, 0755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(mu, "akpanel-login.php"), []byte(wpLoginHelper), 0644)
	})
}

// ── Manage ───────────────────────────────────────────────────────────────────

func (c *ClientService) appRunnerFor(a *AppInstall) (*appRunner, error) {
	t, err := LookupTenant(a.Owner)
	if err != nil {
		return nil, err
	}
	php := a.PHP
	if row := lookupWebsiteRow(a.Domain); row != nil {
		accountVer := ""
		if u := c.findUser(a.Owner); u != nil {
			accountVer = u.PHPVersion
		}
		php = effectiveSitePHP(row, accountVer)
	}
	return &appRunner{t: t, php: php, timeout: 10 * time.Minute}, nil
}

// WPItem is a plugin or theme.
type WPItem struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Version string `json:"version"`
	Update  string `json:"update"`
	UpdateV string `json:"update_version"`
}

// AppDetails is the management view of one install.
type AppDetails struct {
	Install     AppInstall `json:"install"`
	Version     string     `json:"version"`
	CoreUpdate  string     `json:"core_update,omitempty"`
	Plugins     []WPItem   `json:"plugins,omitempty"`
	Themes      []WPItem   `json:"themes,omitempty"`
	Maintenance bool       `json:"maintenance"`
	Debug       bool       `json:"debug"`
	Scheduler   bool       `json:"scheduler"`
	Error       string     `json:"error,omitempty"`
}

// AppDetails reads the live state of an install.
func (c *ClientService) AppDetails(username, id string) (*AppDetails, error) {
	a, err := c.accountApp(username, id)
	if err != nil {
		return nil, err
	}
	d := &AppDetails{Install: *a}
	if a.Status != "ready" {
		return d, nil
	}
	if _, err := os.Stat(a.Dir); err != nil {
		d.Error = "the application folder is missing"
		return d, nil
	}
	r, err := c.appRunnerFor(a)
	if err != nil {
		return nil, err
	}
	d.Version = appVersion(r, a.App, a.Dir)
	switch a.App {
	case "wordpress":
		if out, err := r.wp(a.Dir, "core", "check-update", "--format=json"); err == nil && strings.HasPrefix(out, "[") {
			var ups []struct {
				Version string `json:"version"`
			}
			if json.Unmarshal([]byte(out), &ups) == nil && len(ups) > 0 {
				d.CoreUpdate = ups[0].Version
			}
		}
		for _, kind := range []string{"plugin", "theme"} {
			out, err := r.wp(a.Dir, kind, "list", "--fields=name,title,status,version,update,update_version", "--format=json")
			if err != nil {
				continue
			}
			var items []WPItem
			_ = json.Unmarshal([]byte(out[strings.Index(out, "["):]), &items)
			if kind == "plugin" {
				d.Plugins = items
			} else {
				d.Themes = items
			}
		}
		if out, err := r.wp(a.Dir, "maintenance-mode", "is-active"); err == nil || strings.Contains(out, "is active") {
			d.Maintenance = err == nil
		}
		if out, err := r.wp(a.Dir, "config", "get", "WP_DEBUG"); err == nil {
			d.Debug = out == "1" || out == "true"
		}
	case "laravel":
		_, err := os.Stat(filepath.Join(a.Dir, "storage/framework/down"))
		d.Maintenance = err == nil
		d.Scheduler = c.hasSchedulerCron(username, a.Dir)
	}
	return d, nil
}

func schedulerCommand(dir, php string) string {
	return fmt.Sprintf("cd %s && /usr/bin/php%s artisan schedule:run >> /dev/null 2>&1", dir, php)
}

func (c *ClientService) hasSchedulerCron(username, dir string) bool {
	jobs, _ := c.ListCronJobs(username)
	for _, j := range jobs {
		if strings.Contains(j.Command, "cd "+dir+" && ") && strings.Contains(j.Command, "schedule:run") {
			return true
		}
	}
	return false
}

var wpSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,80}$`)

// AppAction runs one management action on an install and returns its output.
func (c *ClientService) AppAction(username, id, action, target, value string) (string, error) {
	a, err := c.accountApp(username, id)
	if err != nil {
		return "", err
	}
	if a.Status != "ready" {
		return "", fmt.Errorf("%s is not installed yet", a.Name)
	}
	r, err := c.appRunnerFor(a)
	if err != nil {
		return "", err
	}
	if target != "" && !wpSlugRe.MatchString(target) {
		return "", fmt.Errorf("invalid name %q", target)
	}
	switch a.App + ":" + action {
	case "wordpress:core-update":
		out, err := r.wp(a.Dir, "core", "update")
		if err == nil {
			_, _ = r.wp(a.Dir, "core", "update-db")
		}
		return out, err
	case "wordpress:plugin-update", "wordpress:theme-update":
		kind := strings.Split(action, "-")[0]
		if target == "" {
			return r.wp(a.Dir, kind, "update", "--all")
		}
		return r.wp(a.Dir, kind, "update", target)
	case "wordpress:plugin-activate", "wordpress:plugin-deactivate", "wordpress:plugin-delete",
		"wordpress:theme-activate", "wordpress:theme-delete":
		parts := strings.Split(action, "-")
		if target == "" {
			return "", fmt.Errorf("choose a %s", parts[0])
		}
		if parts[1] == "delete" && parts[0] == "plugin" {
			_, _ = r.wp(a.Dir, "plugin", "deactivate", target)
		}
		return r.wp(a.Dir, parts[0], parts[1], target)
	case "wordpress:plugin-install", "wordpress:theme-install":
		if target == "" {
			return "", fmt.Errorf("enter the slug from wordpress.org, such as contact-form-7")
		}
		args := []string{strings.Split(action, "-")[0], "install", target}
		if value == "activate" {
			args = append(args, "--activate")
		}
		return r.wp(a.Dir, args...)
	case "wordpress:maintenance-on":
		return r.wp(a.Dir, "maintenance-mode", "activate")
	case "wordpress:maintenance-off":
		return r.wp(a.Dir, "maintenance-mode", "deactivate")
	case "wordpress:debug-on", "wordpress:debug-off":
		on := "false"
		if action == "debug-on" {
			on = "true"
		}
		if _, err := r.wp(a.Dir, "config", "set", "WP_DEBUG", on, "--raw"); err != nil {
			return "", err
		}
		return r.wp(a.Dir, "config", "set", "WP_DEBUG_LOG", on, "--raw")
	case "wordpress:reset-password":
		if len(value) < 8 {
			return "", fmt.Errorf("the new password needs at least 8 characters")
		}
		user := a.AdminUser
		if user == "" {
			return "", fmt.Errorf("unknown administrator")
		}
		return r.wp(a.Dir, "user", "update", user, "--user_pass="+value, "--skip-email")
	case "wordpress:cache-flush":
		return r.wp(a.Dir, "cache", "flush")
	case "laravel:artisan":
		allowed := map[string][]string{
			"migrate": {"migrate", "--force"}, "optimize": {"optimize"}, "optimize:clear": {"optimize:clear"},
			"cache:clear": {"cache:clear"}, "config:cache": {"config:cache"}, "config:clear": {"config:clear"},
			"route:cache": {"route:cache"}, "view:clear": {"view:clear"}, "storage:link": {"storage:link"},
			"down": {"down"}, "up": {"up"}, "queue:restart": {"queue:restart"}, "about": {"about"},
		}
		args, ok := allowed[value]
		if !ok {
			return "", fmt.Errorf("command not available")
		}
		return r.phpRun(a.Dir, append([]string{"artisan"}, args...)...)
	case "laravel:scheduler-on":
		if c.hasSchedulerCron(username, a.Dir) {
			return "already on", nil
		}
		return "Scheduler cron added", c.CreateCronJob(username, "* * * * *", schedulerCommand(a.Dir, r.php), "Laravel scheduler for "+a.Domain)
	case "laravel:scheduler-off":
		jobs, _ := c.ListCronJobs(username)
		for _, j := range jobs {
			if strings.Contains(j.Command, "cd "+a.Dir+" && ") && strings.Contains(j.Command, "schedule:run") {
				_ = c.DeleteCronJob(username, j.ID)
			}
		}
		return "Scheduler cron removed", nil
	case "drupal:cache-rebuild":
		return r.phpRun(a.Dir, "vendor/bin/drush", "cache:rebuild")
	case "drupal:update-db":
		return r.phpRun(a.Dir, "vendor/bin/drush", "updatedb", "-y")
	}
	return "", fmt.Errorf("action %s is not available for %s", action, a.Name)
}

// AppLoginURL returns a one-time administrator login link (WordPress) or the admin URL.
func (c *ClientService) AppLoginURL(username, id string) (string, error) {
	a, err := c.accountApp(username, id)
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(a.URL, "/")
	switch a.App {
	case "wordpress":
		t, err := LookupTenant(username)
		if err != nil {
			return "", err
		}
		if err := writeWPLoginHelper(t, a.Dir); err != nil {
			return "", err
		}
		token := randomHex(24)
		payload, _ := json.Marshal(map[string]any{"token": token, "user": a.AdminUser, "expires": time.Now().Add(2 * time.Minute).Unix()})
		if err := t.Do(func() error {
			return os.WriteFile(filepath.Join(a.Dir, "wp-content", "akpanel-sso.json"), payload, 0600)
		}); err != nil {
			return "", err
		}
		return base + "/?akpanel_sso=" + token, nil
	case "joomla":
		return base + "/administrator/", nil
	case "drupal":
		return base + "/user/login", nil
	}
	return base + "/", nil
}

// ReadAppEnv / WriteAppEnv edit a framework's .env file.
func (c *ClientService) ReadAppEnv(username, id string) (string, error) {
	a, err := c.accountApp(username, id)
	if err != nil {
		return "", err
	}
	if a.App != "laravel" && a.App != "symfony" && a.App != "codeigniter" {
		return "", fmt.Errorf("%s has no .env file", a.Name)
	}
	t, err := LookupTenant(username)
	if err != nil {
		return "", err
	}
	var out string
	err = t.Do(func() error {
		b, err := os.ReadFile(filepath.Join(a.Dir, ".env"))
		if os.IsNotExist(err) && a.App == "codeigniter" {
			b, err = os.ReadFile(filepath.Join(a.Dir, "env")) // the starter ships it as "env"
		}
		if os.IsNotExist(err) {
			return nil
		}
		out = string(b)
		return err
	})
	return out, err
}

func (c *ClientService) WriteAppEnv(username, id, content string) error {
	a, err := c.accountApp(username, id)
	if err != nil {
		return err
	}
	if a.App != "laravel" && a.App != "symfony" && a.App != "codeigniter" {
		return fmt.Errorf("%s has no .env file", a.Name)
	}
	if len(content) > 256<<10 {
		return fmt.Errorf("the file is too large")
	}
	t, err := LookupTenant(username)
	if err != nil {
		return err
	}
	return t.Do(func() error { return os.WriteFile(filepath.Join(a.Dir, ".env"), []byte(content), 0640) })
}

// RemoveApp uninstalls: files, database and user, and the domain's document root.
func (c *ClientService) RemoveApp(username, id string, keepFiles, keepDB bool) error {
	a, err := c.accountApp(username, id)
	if err != nil {
		return err
	}
	def := appDef(a.App)
	if def != nil && def.Framework && a.OldDocroot != "" {
		if row := lookupWebsiteRow(a.Domain); row != nil && strings.HasPrefix(row.RootPath, a.Dir) {
			_ = c.SetWebsiteDocroot(username, a.Domain, a.OldDocroot)
		}
	}
	if a.App == "laravel" {
		_, _ = c.AppAction(username, id, "scheduler-off", "", "")
	}
	if !keepDB && a.DBName != "" {
		_ = DeleteAccountDatabase(username, a.DBName)
		if a.DBUser != "" {
			_ = DeleteAccountDBUser(username, a.DBUser)
		}
	}
	if !keepFiles && a.Dir != "" {
		t, err := LookupTenant(username)
		if err == nil && strings.HasPrefix(a.Dir, t.Home+"/") {
			if def != nil && !def.Framework && a.Path == "" {
				// A CMS at the domain root: empty the web root, keep the folder.
				entries, _ := os.ReadDir(a.Dir)
				for _, e := range entries {
					_ = t.Command("rm", "-rf", "--one-file-system", "--", filepath.Join(a.Dir, e.Name())).Run()
				}
				_ = t.Do(func() error { return WriteWelcomeIndex(filepath.Join(a.Dir, "index.php"), a.Domain, username) })
			} else {
				_ = t.Command("rm", "-rf", "--one-file-system", "--", a.Dir).Run()
			}
		}
	}
	dropAppInstall(id)
	return nil
}

// tcpDBHost is AccountDBHost for clients that connect over TCP only.
func tcpDBHost(owner string) string {
	if h := AccountDBHost(owner); h != "localhost" {
		return h
	}
	return "127.0.0.1"
}
