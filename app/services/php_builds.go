package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"goravel/app/paths"
)

// Exact PHP versions (8.3.13 rather than "whatever 8.3 apt has").
//
// The PHP repository only carries the newest patch release of each branch, so an exact
// older (or newer-than-packaged) patch release is compiled from the php.net source tarball
// (its SHA-256 checked against php.net) into /opt/akpanel/php/<x.y.z>. The build uses the
// same compiled-in module set and extension API as the packaged PHP, so it reuses everything
// around the branch: /etc/php/<x.y> php.ini and conf.d, the packaged shared extensions
// (mysqli, gd, intl, …), the php<x.y>-fpm service, account pools and sockets.
//
// Activating a build diverts the packaged /usr/sbin/php-fpm<x.y> and /usr/bin/php<x.y>
// (dpkg-divert) and puts small wrappers in their place, then holds the branch's packages
// so apt cannot replace the binaries underneath. Every step is tested; a build that cannot
// load the branch's extensions cleanly is never activated, and deactivating restores the
// packaged binaries exactly.
//
// Separately, any branch can be "held" at its installed packaged release (apt-mark hold).

const phpBuildRoot = "/opt/akpanel/php"

var phpFullVersionRe = regexp.MustCompile(`^([5-9]\.[0-9]+)\.([0-9]+)$`)

// PHPBranchStatus is what the PHP page shows for one branch (x.y).
type PHPBranchStatus struct {
	Version       string   `json:"version"`
	FPMInstalled  bool     `json:"fpm_installed"`
	CLIInstalled  bool     `json:"cli_installed"`
	FPMPackage    string   `json:"fpm_package_version"` // dpkg version, e.g. 8.3.37-3+debsury…
	CLIPackage    string   `json:"cli_package_version"`
	Running       string   `json:"running_version"` // what the FPM binary reports, e.g. 8.3.13
	CLIRunning    string   `json:"cli_running_version"`
	Candidate     string   `json:"candidate"` // newest packaged release apt would install
	UpdateReady   bool     `json:"update_available"`
	Held          bool     `json:"held"`
	ActiveBuild   string   `json:"active_build"` // x.y.z when a source build is active
	Builds        []string `json:"builds"`       // source builds present for this branch
	ExtensionsAPI string   `json:"extension_dir"`
}

func dpkgVersion(pkg string) string {
	out, err := exec.Command("dpkg-query", "-W", "-f=${Status}|${Version}", pkg).Output()
	if err != nil {
		return ""
	}
	parts := strings.SplitN(string(out), "|", 2)
	if len(parts) != 2 || !strings.Contains(parts[0], "install ok installed") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

var phpVersionLineRe = regexp.MustCompile(`PHP ([0-9]+\.[0-9]+\.[0-9]+)`)

func binaryPHPVersion(bin string, args ...string) string {
	if _, err := os.Stat(bin); err != nil {
		return ""
	}
	out, _ := exec.Command(bin, append(args, "-v")...).CombinedOutput()
	if m := phpVersionLineRe.FindStringSubmatch(string(out)); m != nil {
		return m[1]
	}
	return ""
}

func aptCandidate(pkg string) string {
	out, err := exec.Command("apt-cache", "policy", pkg).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Candidate:") {
			v := strings.TrimSpace(strings.TrimPrefix(line, "Candidate:"))
			if v == "(none)" {
				return ""
			}
			return v
		}
	}
	return ""
}

func heldPackages() map[string]bool {
	out, _ := exec.Command("apt-mark", "showhold").Output()
	m := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			m[l] = true
		}
	}
	return m
}

// branchPackages lists the installed php<x.y>-* packages.
func branchPackages(version string) []string {
	out, _ := exec.Command("dpkg-query", "-W", "-f=${Package} ${Status}\n", "php"+version+"-*").Output()
	var pkgs []string
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		// "install ok installed", or "hold ok installed" once held
		if len(f) >= 2 && strings.HasSuffix(strings.TrimSpace(l), "ok installed") {
			pkgs = append(pkgs, f[0])
		}
	}
	return pkgs
}

func upstreamOf(debVersion string) string {
	// 8.3.37-3+debsury… → 8.3.37 (an epoch "1:" is dropped too)
	v := debVersion
	if i := strings.Index(v, ":"); i >= 0 {
		v = v[i+1:]
	}
	if i := strings.IndexAny(v, "-+~"); i >= 0 {
		v = v[:i]
	}
	return v
}

// PHPBranches reports every installed branch (and the ones only a build exists for).
func PHPBranches() []PHPBranchStatus {
	held := heldPackages()
	set := map[string]bool{}
	for _, v := range paths.InstalledPHPVersions() {
		set[v] = true
	}
	cli, _ := filepath.Glob("/usr/bin/php[0-9].[0-9]")
	for _, c := range cli {
		set[strings.TrimPrefix(filepath.Base(c), "php")] = true
	}
	builds := listPHPBuilds()
	for full := range builds {
		set[branchOf(full)] = true
	}
	// Each branch runs a few binaries and apt queries; do the branches in parallel.
	var (
		out []PHPBranchStatus
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	for v := range set {
		if !paths.IsPHPVersionString(v) {
			continue
		}
		wg.Add(1)
		go func(v string) {
			defer wg.Done()
			st := branchStatus(v, held, builds)
			mu.Lock()
			out = append(out, st)
			mu.Unlock()
		}(v)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return paths.PHPVersionKey(out[i].Version) > paths.PHPVersionKey(out[j].Version) })
	return out
}

func branchStatus(v string, held map[string]bool, builds map[string]string) PHPBranchStatus {
	st := PHPBranchStatus{
		Version:      v,
		FPMInstalled: paths.PHPFPMInstalled(v),
		CLIInstalled: paths.PHPCLIInstalled(v),
		FPMPackage:   dpkgVersion("php" + v + "-fpm"),
		CLIPackage:   dpkgVersion("php" + v + "-cli"),
		Running:      binaryPHPVersion(fpmBinaryPath(v)),
		CLIRunning:   binaryPHPVersion("/usr/bin/php" + v),
		Held:         held["php"+v+"-fpm"] || held["php"+v+"-cli"],
		ActiveBuild:  activePHPBuild(v),
	}
	pkg := "php" + v + "-fpm"
	if st.FPMPackage == "" {
		pkg = "php" + v + "-cli"
	}
	st.Candidate = upstreamOf(aptCandidate(pkg))
	installed := upstreamOf(st.FPMPackage)
	if installed == "" {
		installed = upstreamOf(st.CLIPackage)
	}
	st.UpdateReady = st.Candidate != "" && installed != "" && st.Candidate != installed && st.ActiveBuild == ""
	for full := range builds {
		if branchOf(full) == v {
			st.Builds = append(st.Builds, full)
		}
	}
	sortFullVersions(st.Builds)
	return st
}

func fpmBinaryPath(v string) string { return "/usr/sbin/php-fpm" + v }

func branchOf(full string) string {
	if m := phpFullVersionRe.FindStringSubmatch(full); m != nil {
		return m[1]
	}
	return ""
}

func sortFullVersions(vs []string) {
	key := func(v string) int {
		m := phpFullVersionRe.FindStringSubmatch(v)
		if m == nil {
			return 0
		}
		p, _ := strconv.Atoi(m[2])
		return paths.PHPVersionKey(m[1])*1000 + p
	}
	sort.Slice(vs, func(i, j int) bool { return key(vs[i]) > key(vs[j]) })
}

// listPHPBuilds returns the completed source builds (x.y.z → install dir).
func listPHPBuilds() map[string]string {
	out := map[string]string{}
	entries, _ := os.ReadDir(phpBuildRoot)
	for _, e := range entries {
		dir := filepath.Join(phpBuildRoot, e.Name())
		if e.IsDir() && phpFullVersionRe.MatchString(e.Name()) {
			if _, err := os.Stat(filepath.Join(dir, ".akpanel-complete")); err == nil {
				out[e.Name()] = dir
			}
		}
	}
	return out
}

// activePHPBuild returns the x.y.z build the branch's binaries point at ("" = packaged).
func activePHPBuild(v string) string {
	b, err := os.ReadFile(filepath.Join(phpBuildRoot, "active-"+v))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// SetPHPHold holds (or releases) a branch's packages at their installed release.
func SetPHPHold(version string, hold bool) error {
	if !paths.IsPHPVersionString(version) {
		return fmt.Errorf("invalid PHP version")
	}
	if !hold && activePHPBuild(version) != "" {
		return fmt.Errorf("PHP %s runs a source build; switch back to the packaged release first", version)
	}
	pkgs := branchPackages(version)
	if len(pkgs) == 0 {
		return fmt.Errorf("PHP %s has no installed packages", version)
	}
	verb := "hold"
	if !hold {
		verb = "unhold"
	}
	if out, err := exec.Command("apt-mark", append([]string{verb}, pkgs...)...).CombinedOutput(); err != nil {
		return fmt.Errorf("apt-mark %s: %s", verb, lastLines(string(out), 3))
	}
	return nil
}

// ── php.net releases ────────────────────────────────────────────────────────────────────

// PHPRelease is one patch release on php.net.
type PHPRelease struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	SHA256  string `json:"sha256"`
	File    string `json:"file"`
	Built   bool   `json:"built"`
	Active  bool   `json:"active"`
}

var (
	releasesMu    sync.Mutex
	releasesCache = map[string]struct {
		at   time.Time
		list []PHPRelease
	}{}
)

// PHPReleases lists the patch releases of a branch from php.net (cached for six hours).
func PHPReleases(branch string) ([]PHPRelease, error) {
	if !paths.IsPHPVersionString(branch) {
		return nil, fmt.Errorf("invalid PHP version")
	}
	releasesMu.Lock()
	c, ok := releasesCache[branch]
	releasesMu.Unlock()
	var list []PHPRelease
	if ok && time.Since(c.at) < 6*time.Hour {
		list = append(list, c.list...)
	} else {
		body, code, err := httpGet("https://www.php.net/releases/index.php?json&max=200&version="+branch, 30*time.Second)
		if err != nil || code != 200 {
			return nil, fmt.Errorf("php.net release list unavailable (HTTP %d): %v", code, err)
		}
		var raw map[string]struct {
			Date   string `json:"date"`
			Source []struct {
				Filename string `json:"filename"`
				SHA256   string `json:"sha256"`
			} `json:"source"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, fmt.Errorf("php.net release list: %w", err)
		}
		for v, r := range raw {
			if branchOf(v) != branch {
				continue
			}
			rel := PHPRelease{Version: v, Date: r.Date}
			for _, s := range r.Source {
				if strings.HasSuffix(s.Filename, ".tar.xz") || (rel.File == "" && strings.HasSuffix(s.Filename, ".tar.gz")) {
					rel.File, rel.SHA256 = s.Filename, s.SHA256
				}
			}
			if rel.File != "" && rel.SHA256 != "" {
				list = append(list, rel)
			}
		}
		byVersion := map[string]PHPRelease{}
		var keys []string
		for _, r := range list {
			byVersion[r.Version] = r
			keys = append(keys, r.Version)
		}
		sortFullVersions(keys)
		list = list[:0]
		for _, k := range keys {
			list = append(list, byVersion[k])
		}
		releasesMu.Lock()
		releasesCache[branch] = struct {
			at   time.Time
			list []PHPRelease
		}{time.Now(), append([]PHPRelease{}, list...)}
		releasesMu.Unlock()
	}
	builds := listPHPBuilds()
	active := activePHPBuild(branch)
	for i := range list {
		_, list[i].Built = builds[list[i].Version]
		list[i].Active = list[i].Version == active
	}
	return list, nil
}

// ── Source builds ───────────────────────────────────────────────────────────────────────

var phpBuildDeps = []string{"build-essential", "pkg-config", "xz-utils", "libxml2-dev", "libssl-dev", "zlib1g-dev",
	"libsodium-dev", "libargon2-dev", "libpcre2-dev", "libsystemd-dev", "libsqlite3-dev"}

// bundledExt says how to build a php.net-bundled extension as a shared module, and which
// -dev packages it needs. Extensions not listed here (PECL: redis, imagick, …) cannot be
// built from the PHP source; the build falls back to the packaged module and tests it.
type bundledExt struct {
	flags []string
	deps  []string
}

var bundledExts = map[string]bundledExt{
	"bcmath": {flags: []string{"--enable-bcmath=shared"}}, "calendar": {flags: []string{"--enable-calendar=shared"}},
	"ctype": {flags: []string{"--enable-ctype=shared"}}, "curl": {flags: []string{"--with-curl=shared"}, deps: []string{"libcurl4-openssl-dev"}},
	"dom": {flags: []string{"--enable-dom=shared"}}, "exif": {flags: []string{"--enable-exif=shared"}},
	"ffi": {flags: []string{"--with-ffi=shared"}, deps: []string{"libffi-dev"}}, "fileinfo": {flags: []string{"--enable-fileinfo=shared"}},
	"ftp":     {flags: []string{"--enable-ftp=shared"}},
	"gd":      {flags: []string{"--enable-gd=shared", "--with-freetype", "--with-jpeg", "--with-webp"}, deps: []string{"libpng-dev", "libjpeg-dev", "libfreetype-dev", "libwebp-dev"}},
	"gettext": {flags: []string{"--with-gettext=shared"}}, "gmp": {flags: []string{"--with-gmp=shared"}, deps: []string{"libgmp-dev"}},
	"iconv": {flags: []string{"--with-iconv=shared"}}, "intl": {flags: []string{"--enable-intl=shared"}, deps: []string{"libicu-dev"}},
	"mbstring": {flags: []string{"--enable-mbstring=shared"}, deps: []string{"libonig-dev"}},
	"mysqlnd":  {flags: []string{"--enable-mysqlnd=shared"}}, "mysqli": {flags: []string{"--with-mysqli=shared,mysqlnd"}},
	"opcache": {flags: []string{"--enable-opcache=shared"}}, "pdo": {flags: []string{"--enable-pdo=shared"}},
	"pdo_mysql": {flags: []string{"--with-pdo-mysql=shared,mysqlnd"}}, "pdo_sqlite": {flags: []string{"--with-pdo-sqlite=shared"}},
	"pdo_pgsql": {flags: []string{"--with-pdo-pgsql=shared"}, deps: []string{"libpq-dev"}}, "pgsql": {flags: []string{"--with-pgsql=shared"}, deps: []string{"libpq-dev"}},
	"phar": {flags: []string{"--enable-phar=shared"}}, "posix": {flags: []string{"--enable-posix=shared"}},
	"readline": {flags: []string{"--with-libedit=shared"}, deps: []string{"libedit-dev"}},
	"shmop":    {flags: []string{"--enable-shmop=shared"}}, "simplexml": {flags: []string{"--enable-simplexml=shared"}},
	"soap": {flags: []string{"--enable-soap=shared"}}, "sockets": {flags: []string{"--enable-sockets=shared"}},
	"sqlite3": {flags: []string{"--with-sqlite3=shared"}}, "sysvmsg": {flags: []string{"--enable-sysvmsg=shared"}},
	"sysvsem": {flags: []string{"--enable-sysvsem=shared"}}, "sysvshm": {flags: []string{"--enable-sysvshm=shared"}},
	"tokenizer": {flags: []string{"--enable-tokenizer=shared"}}, "xml": {flags: []string{"--enable-xml=shared"}},
	"xmlreader": {flags: []string{"--enable-xmlreader=shared"}}, "xmlwriter": {flags: []string{"--enable-xmlwriter=shared"}},
	"xsl": {flags: []string{"--with-xsl=shared"}, deps: []string{"libxslt1-dev"}}, "zip": {flags: []string{"--with-zip=shared"}, deps: []string{"libzip-dev"}},
	"bz2": {flags: []string{"--with-bz2=shared"}, deps: []string{"libbz2-dev"}}, "tidy": {flags: []string{"--with-tidy=shared"}, deps: []string{"libtidy-dev"}},
	"ldap": {flags: []string{"--with-ldap=shared"}, deps: []string{"libldap-dev"}},
	"imap": {flags: []string{"--with-imap=shared", "--with-imap-ssl", "--with-kerberos"}, deps: []string{"libc-client2007e-dev", "libkrb5-dev"}},
}

var iniExtRe = regexp.MustCompile(`(?m)^\s*(?:zend_)?extension\s*=\s*"?([A-Za-z0-9_./-]+?)(?:\.so)?"?\s*$`)

// enabledExtensions lists the modules the branch's CLI and FPM configuration load.
func enabledExtensions(branch string) []string {
	seen := map[string]bool{}
	var out []string
	for _, sapi := range []string{"cli", "fpm"} {
		files, _ := filepath.Glob(filepath.Join("/etc/php", branch, sapi, "conf.d", "*.ini"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			for _, m := range iniExtRe.FindAllStringSubmatch(string(b), -1) {
				name := filepath.Base(m[1])
				if !seen[name] {
					seen[name] = true
					out = append(out, name)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// buildExtDir is where a build keeps its shared extensions (its compiled-in extension_dir).
func buildExtDir(prefix string) string { return filepath.Join(prefix, "ext") }

var phpBuildMu sync.Mutex

// StartPHPSourceBuild compiles x.y.z from php.net as a background task.
func (p *PHPManagerService) StartPHPSourceBuild(full string) (string, error) {
	branch := branchOf(full)
	if branch == "" {
		return "", fmt.Errorf("give a full version such as 8.3.13")
	}
	if !paths.PHPFPMInstalled(branch) && !paths.PHPCLIInstalled(branch) {
		return "", fmt.Errorf("install the packaged PHP %s first: the build reuses its configuration and extensions", branch)
	}
	if _, ok := listPHPBuilds()[full]; ok {
		return "", fmt.Errorf("PHP %s is already built", full)
	}
	releases, err := PHPReleases(branch)
	if err != nil {
		return "", err
	}
	var rel *PHPRelease
	for i := range releases {
		if releases[i].Version == full {
			rel = &releases[i]
		}
	}
	if rel == nil {
		return "", fmt.Errorf("php.net has no release %s", full)
	}
	if !phpBuildMu.TryLock() {
		return "", fmt.Errorf("another PHP build is running; wait for it to finish")
	}
	taskID := p.newTask(fmt.Sprintf("Build PHP %s from source", full))
	go func() {
		defer phpBuildMu.Unlock()
		if err := p.buildPHP(taskID, *rel); err != nil {
			p.failTask(taskID, err.Error())
			return
		}
		p.appendLog(taskID, fmt.Sprintf("✅ PHP %s is built. Use it from the PHP page (Activate) — PHP %s keeps running the packaged release until then.", full, branch))
		p.setTaskStatus(taskID, "completed", 100)
	}()
	return taskID, nil
}

func (p *PHPManagerService) buildPHP(taskID string, rel PHPRelease) error {
	full, branch := rel.Version, branchOf(rel.Version)
	logf := func(s string) { p.appendLog(taskID, "  "+s) }

	// Build every bundled extension the server has enabled for this branch, from the same
	// source: packaged modules are compiled against the packaged patch release and do not
	// load into another one.
	exts := enabledExtensions(full[:strings.LastIndex(full, ".")])
	deps := append([]string{}, phpBuildDeps...)
	var extFlags, built, foreign []string
	for _, e := range exts {
		if b, ok := bundledExts[e]; ok {
			if e == "opcache" && paths.PHPVersionKey(branchOf(full)) >= 805 {
				continue // built in since PHP 8.5
			}
			if e == "imap" && paths.PHPVersionKey(branchOf(full)) >= 804 {
				foreign = append(foreign, e) // moved to PECL in PHP 8.4
				continue
			}
			extFlags = append(extFlags, b.flags...)
			deps = append(deps, b.deps...)
			built = append(built, e)
		} else {
			foreign = append(foreign, e)
		}
	}
	logf("Extensions built from source: " + strings.Join(built, " "))
	if len(foreign) > 0 {
		logf("Not part of PHP itself, the packaged module is tried: " + strings.Join(foreign, " "))
	}

	p.appendLog(taskID, "📦 [1/5] Installing build tools and libraries")
	p.setProgress(taskID, 5)
	if err := p.runStreaming(taskID, "apt-get", append(append([]string{}, aptInstallArgs...), deps...)...); err != nil {
		return fmt.Errorf("installing build tools failed: %v", err)
	}

	p.appendLog(taskID, "⬇️ [2/5] Downloading "+rel.File)
	p.setProgress(taskID, 15)
	work, err := os.MkdirTemp("", "akpanel-php-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	tarball := filepath.Join(work, rel.File)
	major := strings.SplitN(full, ".", 2)[0]
	var dlErr error
	for _, url := range []string{
		"https://www.php.net/distributions/" + rel.File,
		"https://museum.php.net/php" + major + "/" + rel.File,
	} {
		if dlErr = downloadFile(url, tarball, 15*time.Minute); dlErr == nil {
			break
		}
		logf(fmt.Sprintf("%s: %v", url, dlErr))
	}
	if dlErr != nil {
		return fmt.Errorf("download failed: %v", dlErr)
	}
	sum, err := fileSHA256(tarball)
	if err != nil {
		return err
	}
	if !strings.EqualFold(sum, rel.SHA256) {
		return fmt.Errorf("checksum mismatch for %s (got %s, php.net says %s) — not building", rel.File, sum, rel.SHA256)
	}
	logf("SHA-256 verified against php.net")
	if out, err := exec.Command("tar", "-xf", tarball, "-C", work).CombinedOutput(); err != nil {
		return fmt.Errorf("extracting failed: %s", lastLines(string(out), 3))
	}
	src := filepath.Join(work, "php-"+full)

	packagedExtDir := phpExtensionDir(branch)
	prefix := filepath.Join(phpBuildRoot, full)
	_ = os.RemoveAll(prefix)
	extDir := buildExtDir(prefix)

	p.appendLog(taskID, "⚙️ [3/5] Configuring (same built-in modules as the packaged PHP "+branch+")")
	p.setProgress(taskID, 25)
	args := []string{
		"--prefix=" + prefix,
		"--with-config-file-path=/etc/php/" + branch + "/cli",
		"--with-config-file-scan-dir=/etc/php/" + branch + "/cli/conf.d",
		"--disable-all", "--disable-cgi", "--disable-phpdbg",
		"--enable-cli", "--enable-fpm", "--with-fpm-user=www-data", "--with-fpm-group=www-data", "--with-fpm-systemd",
		"--enable-filter", "--enable-session", "--enable-pcntl", "--with-openssl", "--with-zlib", "--with-sodium",
		"--with-password-argon2", "--with-external-pcre", "--with-libxml",
	}
	args = append(args, extFlags...)
	configure := exec.Command("./configure", args...)
	configure.Dir = src
	configure.Env = append(os.Environ(), "EXTENSION_DIR="+extDir)
	if err := p.runCmdStreaming(taskID, configure); err != nil {
		return fmt.Errorf("configure failed: %v", err)
	}

	jobs := runtime.NumCPU()
	p.appendLog(taskID, fmt.Sprintf("🔨 [4/5] Compiling with %d jobs (several minutes)", jobs))
	p.setProgress(taskID, 35)
	mk := exec.Command("make", fmt.Sprintf("-j%d", jobs))
	mk.Dir = src
	if err := p.runCmdStreaming(taskID, mk); err != nil {
		return fmt.Errorf("compiling failed: %v", err)
	}
	p.setProgress(taskID, 85)
	inst := exec.Command("make", "install")
	inst.Dir = src
	if err := p.runCmdStreaming(taskID, inst); err != nil {
		_ = os.RemoveAll(prefix)
		return fmt.Errorf("make install failed: %v", err)
	}

	// Modules PHP does not ship (PECL) come from the packaged build; link them in and let the
	// test below decide whether they load into this release.
	for _, e := range foreign {
		dst := filepath.Join(extDir, e+".so")
		if src := filepath.Join(packagedExtDir, e+".so"); packagedExtDir != "" && fileExists(src) && !fileExists(dst) {
			_ = os.Symlink(src, dst)
		}
	}

	p.appendLog(taskID, "🧪 [5/5] Testing the build with PHP "+branch+"'s configuration and extensions")
	p.setProgress(taskID, 92)
	if err := testPHPBuild(branch, prefix, full); err != nil {
		_ = os.RemoveAll(prefix)
		return err
	}
	return os.WriteFile(filepath.Join(prefix, ".akpanel-complete"), []byte(time.Now().Format(time.RFC3339)+"\n"), 0644)
}

// runCmdStreaming runs a prepared command and streams its output into the task log.
func (p *PHPManagerService) runCmdStreaming(taskID string, cmd *exec.Cmd) error {
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 0, 4096)
		tmp := make([]byte, 4096)
		lines := 0
		for {
			n, err := pr.Read(tmp)
			buf = append(buf, tmp[:n]...)
			for {
				i := strings.IndexByte(string(buf), '\n')
				if i < 0 {
					break
				}
				line := strings.TrimSpace(string(buf[:i]))
				buf = buf[i+1:]
				lines++
				// Compiler output is long: keep errors and a heartbeat, not every line.
				lower := strings.ToLower(line)
				if strings.Contains(lower, "error") || strings.Contains(lower, "checking for php") || lines%200 == 0 {
					p.appendLog(taskID, "  "+line)
				}
			}
			if err != nil {
				break
			}
		}
		close(done)
	}()
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		<-done
		return err
	}
	err := cmd.Wait()
	_ = pw.Close()
	<-done
	return err
}

func phpExtensionDir(branch string) string {
	for _, bin := range []string{"/usr/bin/php" + branch, fpmBinaryPath(branch)} {
		real := bin
		if d := distribPath(bin); fileExists(d) {
			real = d
		}
		if !fileExists(real) {
			continue
		}
		out, err := exec.Command(real, "-n", "-r", "echo ini_get('extension_dir');").Output()
		if err == nil {
			if dir := strings.TrimSpace(string(out)); filepath.IsAbs(dir) {
				return dir
			}
		}
		if strings.Contains(bin, "fpm") {
			if out, err := exec.Command(real, "-n", "-i").Output(); err == nil {
				for _, l := range strings.Split(string(out), "\n") {
					if strings.HasPrefix(l, "extension_dir") {
						f := strings.Split(l, "=>")
						if len(f) >= 2 {
							return strings.TrimSpace(f[1])
						}
					}
				}
			}
		}
	}
	return ""
}

// testPHPBuild runs the build with the branch's CLI and FPM configuration (every enabled
// extension loads) and fails on any startup warning.
func testPHPBuild(branch, prefix, full string) error {
	cli := exec.Command(filepath.Join(prefix, "bin", "php"), "-c", "/etc/php/"+branch+"/cli/php.ini", "-r", "echo PHP_VERSION;")
	cli.Env = append(os.Environ(), "PHP_INI_SCAN_DIR=/etc/php/"+branch+"/cli/conf.d")
	out, err := cli.CombinedOutput()
	text := string(out)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(text), full) || startupProblem(text) {
		if bad := failedModules(text); len(bad) > 0 {
			return fmt.Errorf("these enabled PHP %s extensions do not load into %s: %s. Disable them for PHP %s (Extensions page) or keep the packaged release", branch, full, strings.Join(bad, ", "), branch)
		}
		return fmt.Errorf("the build does not run cleanly with PHP %s's CLI configuration: %s", branch, lastLines(text, 6))
	}
	if paths.PHPFPMInstalled(branch) {
		fpm := exec.Command(filepath.Join(prefix, "sbin", "php-fpm"), "-c", "/etc/php/"+branch+"/fpm/php.ini",
			"-t", "-y", "/etc/php/"+branch+"/fpm/php-fpm.conf")
		fpm.Env = append(os.Environ(), "PHP_INI_SCAN_DIR=/etc/php/"+branch+"/fpm/conf.d")
		out, err := fpm.CombinedOutput()
		if err != nil || startupProblem(string(out)) {
			return fmt.Errorf("the build's FPM does not accept PHP %s's configuration: %s", branch, lastLines(string(out), 6))
		}
	}
	return nil
}

var failedModuleRe = regexp.MustCompile(`Unable to load dynamic library '([^']+?)(?:\.so)?'`)

func failedModules(out string) []string {
	seen := map[string]bool{}
	var bad []string
	for _, m := range failedModuleRe.FindAllStringSubmatch(out, -1) {
		n := filepath.Base(m[1])
		if !seen[n] {
			seen[n] = true
			bad = append(bad, n)
		}
	}
	return bad
}

func startupProblem(out string) bool {
	l := strings.ToLower(out)
	for _, bad := range []string{"unable to load", "already loaded", "startup:", "fatal error", "undefined symbol", "api="} {
		if strings.Contains(l, bad) {
			return true
		}
	}
	return false
}

// ── Activation ──────────────────────────────────────────────────────────────────────────

func distribPath(p string) string { return p + ".distrib" }

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func phpWrapper(kind, branch, prefix, full string) string {
	if kind == "fpm" {
		return fmt.Sprintf(`#!/bin/sh
# Managed by AKpanel — PHP %[3]s source build in place of the packaged php-fpm%[1]s.
# The packaged binary is at /usr/sbin/php-fpm%[1]s.distrib (dpkg-divert).
PHP_INI_SCAN_DIR=/etc/php/%[1]s/fpm/conf.d exec %[2]s/sbin/php-fpm -c /etc/php/%[1]s/fpm/php.ini "$@"
`, branch, prefix, full)
	}
	return fmt.Sprintf(`#!/bin/sh
# Managed by AKpanel — PHP %[3]s source build in place of the packaged php%[1]s.
# The packaged binary is at /usr/bin/php%[1]s.distrib (dpkg-divert).
if [ -z "$PHP_INI_SCAN_DIR" ]; then PHP_INI_SCAN_DIR=/etc/php/%[1]s/cli/conf.d; export PHP_INI_SCAN_DIR; fi
exec %[2]s/bin/php -c /etc/php/%[1]s/cli/php.ini "$@"
`, branch, prefix, full)
}

func divert(path string) error {
	if fileExists(distribPath(path)) {
		return nil
	}
	out, err := exec.Command("dpkg-divert", "--package", "akpanel", "--divert", distribPath(path), "--rename", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("dpkg-divert %s: %s", path, lastLines(string(out), 3))
	}
	return nil
}

func undivert(path string) error {
	if !fileExists(distribPath(path)) {
		return nil
	}
	_ = os.Remove(path)
	out, err := exec.Command("dpkg-divert", "--package", "akpanel", "--rename", "--remove", path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("dpkg-divert --remove %s: %s", path, lastLines(string(out), 3))
	}
	return nil
}

// ActivatePHPBuild switches a branch to a built x.y.z (FPM and CLI), restarting PHP x.y.
func (p *PHPManagerService) ActivatePHPBuild(full string) error {
	branch := branchOf(full)
	dir, ok := listPHPBuilds()[full]
	if !ok {
		return fmt.Errorf("PHP %s is not built", full)
	}
	if err := testPHPBuild(branch, dir, full); err != nil {
		return err
	}
	prev := activePHPBuild(branch)
	targets := map[string]string{}
	if paths.PHPFPMInstalled(branch) {
		targets["fpm"] = fpmBinaryPath(branch)
	}
	if paths.PHPCLIInstalled(branch) {
		targets["cli"] = "/usr/bin/php" + branch
	}
	if len(targets) == 0 {
		return fmt.Errorf("PHP %s has no packaged FPM or CLI to replace", branch)
	}
	for kind, bin := range targets {
		if err := divert(bin); err != nil {
			_ = p.DeactivatePHPBuild(branch)
			return err
		}
		if err := os.WriteFile(bin, []byte(phpWrapper(kind, branch, dir, full)), 0755); err != nil {
			_ = p.DeactivatePHPBuild(branch)
			return err
		}
	}
	_ = os.WriteFile(filepath.Join(phpBuildRoot, "active-"+branch), []byte(full+"\n"), 0644)
	_ = SetPHPHold(branch, true)
	if _, ok := targets["fpm"]; ok {
		if err := p.restartBranchFPM(branch); err != nil {
			// Put back what ran before (the previous build or the packaged binaries).
			if prev != "" {
				_ = p.ActivatePHPBuild(prev)
			} else {
				_ = p.DeactivatePHPBuild(branch)
			}
			return fmt.Errorf("PHP %s FPM did not start on build %s, switched back: %w", branch, full, err)
		}
	}
	return nil
}

// DeactivatePHPBuild puts the packaged binaries of a branch back.
func (p *PHPManagerService) DeactivatePHPBuild(branch string) error {
	if !paths.IsPHPVersionString(branch) {
		return fmt.Errorf("invalid PHP version")
	}
	var errs []string
	for _, bin := range []string{fpmBinaryPath(branch), "/usr/bin/php" + branch} {
		if err := undivert(bin); err != nil {
			errs = append(errs, err.Error())
		}
	}
	_ = os.Remove(filepath.Join(phpBuildRoot, "active-"+branch))
	_ = SetPHPHold(branch, false)
	if paths.PHPFPMInstalled(branch) {
		if err := p.restartBranchFPM(branch); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// RemovePHPBuild deletes a build that is not active.
func RemovePHPBuild(full string) error {
	branch := branchOf(full)
	if branch == "" {
		return fmt.Errorf("invalid version")
	}
	if activePHPBuild(branch) == full {
		return fmt.Errorf("PHP %s is active; switch PHP %s back to another release first", full, branch)
	}
	dir, ok := listPHPBuilds()[full]
	if !ok {
		return fmt.Errorf("PHP %s is not built", full)
	}
	return os.RemoveAll(dir)
}

// restartBranchFPM restarts php<x.y>-fpm and (PartOf) every account FPM on it.
func (p *PHPManagerService) restartBranchFPM(branch string) error {
	unit := "php" + branch + "-fpm"
	if out, err := exec.Command("systemctl", "restart", unit).CombinedOutput(); err != nil {
		return fmt.Errorf("restarting %s: %s %s", unit, strings.TrimSpace(string(out)), unitJournal(unit))
	}
	// The restart reaches every account FPM on the branch (PartOf); wait until each one is
	// serving again before reporting success, and fail if one did not come back.
	if err := p.ReloadFPM(branch); err != nil {
		return err
	}
	var down []string
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		if !fileExists(paths.AccountFPMConf(branch, u.Username)) {
			continue
		}
		sock := paths.PHPSocketForUser(branch, u.Username)
		waitForSocket(sock, 15*time.Second)
		if !fileExists(sock) {
			down = append(down, u.Username)
		}
	}
	if len(down) > 0 {
		return fmt.Errorf("PHP %s did not come back for: %s", branch, strings.Join(down, ", "))
	}
	return nil
}

func downloadFile(url, dest string, timeout time.Duration) error {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 200<<20)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
