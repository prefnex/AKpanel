package services

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"goravel/app/paths"
)

// PHP package source policy.
//
// Every PHP branch comes from Ondřej Surý's packages.sury.org/php, which publishes the
// same set (5.6 … 8.x) for Ubuntu LTS and Debian stable releases. The old Launchpad PPA
// (ppa:ondrej/php) is frozen and never got builds for Ubuntu 26.04, so it is migrated away
// from: its entries are removed and replaced with ours.
//
// Support is decided by what the repository actually publishes for THIS release and
// architecture (its Packages index), not by whether a Release file exists. When it
// publishes nothing (Ubuntu interim releases, Debian testing) our entry is removed and the
// distro's own PHP branch is the only installable version.

const (
	phpRepoList      = "/etc/apt/sources.list.d/akpanel-php.list"
	phpRepoKey       = "/etc/apt/keyrings/akpanel-php.gpg"
	suryBase         = "https://packages.sury.org/php"
	suryKeyURL       = suryBase + "/apt.gpg"
	phpRepoStateFile = "/etc/akpanel/php_repo.json"
	aptSourcesDir    = "/etc/apt/sources.list.d"
)

var (
	phpPkgNameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]{0,63}$`)
	repoFPMLineRe = regexp.MustCompile(`(?m)^Package: php(\d+\.\d+)-fpm\s*$`)
	distroDepRe   = regexp.MustCompile(`php(\d+\.\d+)-fpm`)
	// Hosts of PHP repositories we replace with our own entry.
	legacyPHPRepoHosts = []string{"ppa.launchpadcontent.net/ondrej/php", "ppa.launchpad.net/ondrej/php", "packages.sury.org/php"}
	phpRepoMu          sync.Mutex
)

// OSInfo is the apt-relevant identity of this server.
type OSInfo struct {
	ID       string `json:"id"`       // os-release ID (ubuntu, debian, linuxmint…)
	Family   string `json:"family"`   // ubuntu | debian | "" (not apt-based / unknown)
	Codename string `json:"codename"` // the Ubuntu/Debian codename repositories are keyed by
	Version  string `json:"version"`  // VERSION_ID
	Name     string `json:"name"`     // PRETTY_NAME
}

// parseOSRelease maps /etc/os-release to OSInfo. Derivatives (Mint, Pop!_OS, Zorin…)
// carry UBUNTU_CODENAME, which is what Ubuntu repositories must be addressed with.
func parseOSRelease(content string) OSInfo {
	kv := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		kv[k] = strings.Trim(v, `"'`)
	}
	info := OSInfo{ID: kv["ID"], Version: kv["VERSION_ID"], Name: kv["PRETTY_NAME"]}
	like := " " + kv["ID"] + " " + kv["ID_LIKE"] + " "
	switch {
	case kv["ID"] == "ubuntu" || (strings.Contains(like, " ubuntu ") && kv["UBUNTU_CODENAME"] != ""):
		info.Family = "ubuntu"
		info.Codename = kv["UBUNTU_CODENAME"]
		if info.Codename == "" {
			info.Codename = kv["VERSION_CODENAME"]
		}
	case strings.Contains(like, " debian "):
		info.Family = "debian"
		info.Codename = kv["DEBIAN_CODENAME"]
		if info.Codename == "" {
			info.Codename = kv["VERSION_CODENAME"]
		}
	}
	if info.Name == "" {
		info.Name = strings.TrimSpace(info.ID + " " + info.Version)
	}
	return info
}

func detectOS() OSInfo {
	b, _ := os.ReadFile("/etc/os-release")
	return parseOSRelease(string(b))
}

// debArch is the Debian architecture name of this build.
func debArch() string {
	switch runtime.GOARCH {
	case "arm":
		return "armhf"
	case "386":
		return "i386"
	default:
		return runtime.GOARCH // amd64, arm64
	}
}

func httpGet(url string, timeout time.Duration) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return body, resp.StatusCode, err
}

// parseRepoPHPVersions lists the PHP branches a Packages index carries (by phpX.Y-fpm).
func parseRepoPHPVersions(packages string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range repoFPMLineRe.FindAllStringSubmatch(packages, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	paths.SortPHPVersionsDesc(out)
	return out
}

// probeSury returns the PHP branches packages.sury.org publishes for codename/arch.
// A release it does not serve yields (nil, nil); only network trouble is an error.
func probeSury(codename, arch string) ([]string, error) {
	if codename == "" {
		return nil, nil
	}
	url := fmt.Sprintf("%s/dists/%s/main/binary-%s/Packages.gz", suryBase, codename, arch)
	body, code, err := httpGet(url, 60*time.Second)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, nil
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("%s answered HTTP %d", suryBase, code)
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("bad Packages index: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("bad Packages index: %w", err)
	}
	return parseRepoPHPVersions(string(raw)), nil
}

// parseDistroPHP reads the PHP branch out of `apt-cache depends php-fpm`.
func parseDistroPHP(out string) string {
	if m := distroDepRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// distroPHPVersion is the branch the OS archive's php-fpm meta package points at.
func distroPHPVersion() string {
	out, _ := exec.Command("apt-cache", "depends", "php-fpm").Output()
	return parseDistroPHP(string(out))
}

// legacyRepoFile reports whether a sources.list.d entry is a PHP repository we replace.
func legacyRepoFile(name, content string) bool {
	if filepath.Join(aptSourcesDir, name) == phpRepoList {
		return false
	}
	lower := strings.ToLower(name)
	if (strings.Contains(lower, "ondrej") || strings.Contains(lower, "sury")) && strings.Contains(lower, "php") {
		return true
	}
	for _, h := range legacyPHPRepoHosts {
		if strings.Contains(content, h) {
			return true
		}
	}
	return false
}

// commentLegacyLines disables one-line PHP repo entries inside a shared file
// (/etc/apt/sources.list) without touching anything else in it.
func commentLegacyLines(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	changed := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		for _, h := range legacyPHPRepoHosts {
			if strings.Contains(t, h) {
				lines[i] = "# disabled by AKpanel (PHP now comes from " + suryBase + "): " + l
				changed = true
				break
			}
		}
	}
	return strings.Join(lines, "\n"), changed
}

// removeLegacyPHPRepos drops every PHP repository entry that is not ours: the frozen
// Launchpad PPA (add-apt-repository files, older AKpanel installers) and hand-made sury
// entries, whose keys or suites may be wrong and would break `apt-get update`.
func removeLegacyPHPRepos(logf func(string)) bool {
	removed := false
	entries, _ := os.ReadDir(aptSourcesDir)
	for _, e := range entries {
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".list") || strings.HasSuffix(e.Name(), ".sources")) {
			continue
		}
		p := filepath.Join(aptSourcesDir, e.Name())
		b, _ := os.ReadFile(p)
		if legacyRepoFile(e.Name(), string(b)) {
			if os.Remove(p) == nil {
				logf("Removed old PHP repository entry " + p)
				removed = true
			}
		}
	}
	if b, err := os.ReadFile("/etc/apt/sources.list"); err == nil {
		if out, changed := commentLegacyLines(string(b)); changed {
			if os.WriteFile("/etc/apt/sources.list", []byte(out), 0644) == nil {
				logf("Disabled old PHP repository lines in /etc/apt/sources.list")
				removed = true
			}
		}
	}
	for _, pattern := range []string{"/etc/apt/keyrings/akpanel-php.asc", "/etc/apt/trusted.gpg.d/ondrej*"} {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
	return removed
}

// aptUpdate runs apt-get update and returns its combined output.
func aptUpdate(extra ...string) (string, error) {
	args := append([]string{"update", "-y", "-o", "DPkg::Lock::Timeout=120"}, extra...)
	cmd := exec.Command("apt-get", args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var (
	suryAptErrRe = regexp.MustCompile(`(?m)^(E:|Err:|W:).*packages\.sury\.org`)
	aptSigErrRe  = regexp.MustCompile(`NO_PUBKEY|EXPKEYSIG|BADSIG|not signed|Signed-By`)
)

// classifySuryUpdate reads apt-get update output: "ok" when packages.sury.org was fetched
// cleanly, "bad" for signature/key problems, "transient" for CDN mid-sync mismatches.
func classifySuryUpdate(out string) string {
	if !suryAptErrRe.MatchString(out) {
		return "ok"
	}
	if aptSigErrRe.MatchString(out) {
		return "bad"
	}
	return "transient"
}

// PHPRepoStatus describes where PHP packages come from on this server.
type PHPRepoStatus struct {
	OS            OSInfo    `json:"os"`
	Arch          string    `json:"arch"`
	Source        string    `json:"source"`         // "sury" | "distro"
	RepoURL       string    `json:"repo_url"`       // set when Source == "sury"
	Supported     bool      `json:"supported"`      // sury publishes PHP for this release
	Reachable     bool      `json:"reachable"`      // the last probe reached packages.sury.org
	RepoVersions  []string  `json:"repo_versions"`  // branches sury publishes for this release
	DistroVersion string    `json:"distro_version"` // the OS archive's own branch
	Installable   []string  `json:"installable"`    // what apt can install right now
	Migrated      bool      `json:"migrated"`       // old PPA/sury entries were replaced
	Pending       []string  `json:"pending"`        // installer versions waiting for the repository
	Message       string    `json:"message"`
	CheckedAt     time.Time `json:"checked_at"`
}

func saveRepoStatus(st PHPRepoStatus) {
	if b, err := json.MarshalIndent(st, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(phpRepoStateFile), 0755)
		_ = os.WriteFile(phpRepoStateFile, b, 0644)
	}
}

func (p *PHPManagerService) installableVersions() []string {
	var out []string
	for v, ok := range p.AvailablePHPVersions() {
		if ok {
			out = append(out, v)
		}
	}
	paths.SortPHPVersionsDesc(out)
	return out
}

// GetPHPRepoStatus returns the last saved check, refreshed with what apt can install now.
// It never touches the network or apt sources.
func (p *PHPManagerService) GetPHPRepoStatus() PHPRepoStatus {
	var st PHPRepoStatus
	if b, err := os.ReadFile(phpRepoStateFile); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.OS.ID == "" {
		st.OS = detectOS()
		st.Arch = debArch()
		if b, err := os.ReadFile(phpRepoList); err == nil && strings.Contains(string(b), suryBase) {
			st.Source, st.RepoURL = "sury", suryBase
		} else {
			st.Source = "distro"
		}
		st.Message = "Not checked yet. Run a repository check to see which PHP versions this server can get."
	}
	st.DistroVersion = distroPHPVersion()
	st.Installable = p.installableVersions()
	st.Pending = nil
	if pd, ok := readPHPPending(); ok {
		st.Pending = pd.Versions
	}
	return st
}

// EnsurePHPRepository points apt at packages.sury.org when it publishes PHP for this
// release, migrates old PPA entries away, and always ends with a working apt-get update
// (dropping our entry if that is what breaks it). The result is saved for the PHP pages.
func (p *PHPManagerService) EnsurePHPRepository(logf func(string)) PHPRepoStatus {
	if logf == nil {
		logf = func(string) {}
	}
	phpRepoMu.Lock()
	defer phpRepoMu.Unlock()

	st := PHPRepoStatus{OS: detectOS(), Arch: debArch(), Source: "distro", CheckedAt: time.Now().UTC()}
	defer func() {
		st.DistroVersion = distroPHPVersion()
		st.Installable = p.installableVersions()
		saveRepoStatus(st)
	}()

	logf(fmt.Sprintf("System: %s (%s, %s/%s)", st.OS.Name, st.Arch, st.OS.Family, st.OS.Codename))
	st.Migrated = removeLegacyPHPRepos(logf)

	if st.OS.Family == "" || st.OS.Codename == "" {
		_ = os.Remove(phpRepoList)
		st.Message = fmt.Sprintf("%s is not an Ubuntu/Debian release AKpanel knows; only the distro PHP packages are used.", st.OS.Name)
		p.refreshAptAfterRepoChange(logf, &st)
		return st
	}

	logf(fmt.Sprintf("Checking what %s publishes for %s/%s", suryBase, st.OS.Codename, st.Arch))
	versions, err := probeSury(st.OS.Codename, st.Arch)
	wantLine := fmt.Sprintf("deb [signed-by=%s] %s %s main", phpRepoKey, suryBase, st.OS.Codename)
	cur, _ := os.ReadFile(phpRepoList)
	haveOurs := strings.TrimSpace(string(cur)) == wantLine

	switch {
	case err != nil:
		// Offline: never tear down a working entry because of a network hiccup.
		st.Message = "Could not reach packages.sury.org (" + err.Error() + "); the current package source is kept."
		logf(st.Message)
		if haveOurs {
			st.Source, st.RepoURL, st.Supported = "sury", suryBase, true
		}
		p.refreshAptAfterRepoChange(logf, &st)
		return st
	case len(versions) == 0:
		st.Reachable = true
		_ = os.Remove(phpRepoList)
		st.Message = fmt.Sprintf("packages.sury.org does not publish PHP for %s (%s) yet, so only the distro PHP version can be installed. Ubuntu LTS (22.04, 24.04, 26.04) and Debian stable (11, 12, 13) are fully supported.", st.OS.Name, st.OS.Codename)
		logf(st.Message)
		p.refreshAptAfterRepoChange(logf, &st)
		return st
	}

	st.Reachable, st.Supported, st.RepoVersions = true, true, versions
	logf("Published PHP versions: " + strings.Join(versions, ", "))

	// Refresh the signing key every time (it rotates); keep the old one if the download fails.
	if key, code, kerr := httpGet(suryKeyURL, 30*time.Second); kerr == nil && code == 200 && len(key) > 0 {
		_ = os.MkdirAll(filepath.Dir(phpRepoKey), 0755)
		if werr := os.WriteFile(phpRepoKey, key, 0644); werr != nil {
			logf("Could not write the signing key: " + werr.Error())
		}
	} else {
		logf("Could not download the signing key; keeping the existing one")
	}
	if _, kerr := os.Stat(phpRepoKey); kerr != nil {
		_ = os.Remove(phpRepoList)
		st.Supported = false
		st.Message = "The packages.sury.org signing key is missing and could not be downloaded; only the distro PHP version can be installed."
		p.refreshAptAfterRepoChange(logf, &st)
		return st
	}
	if !haveOurs {
		if werr := os.WriteFile(phpRepoList, []byte(wantLine+"\n"), 0644); werr != nil {
			st.Message = "Could not write " + phpRepoList + ": " + werr.Error()
			p.refreshAptAfterRepoChange(logf, &st)
			return st
		}
		logf("Added " + suryBase + " (" + st.OS.Codename + ")")
	}
	st.Source, st.RepoURL = "sury", suryBase
	st.Message = fmt.Sprintf("PHP %s are available from packages.sury.org for %s.", strings.Join(versions, ", "), st.OS.Name)
	p.refreshAptAfterRepoChange(logf, &st)
	return st
}

// refreshAptAfterRepoChange runs apt-get update. packages.sury.org's CDN sometimes serves
// an index from mid-sync (size/hash mismatch), so those are retried bypassing the cache
// and never cause the entry to be dropped; only a signature/key failure removes it.
func (p *PHPManagerService) refreshAptAfterRepoChange(logf func(string), st *PHPRepoStatus) {
	logf("Refreshing package lists (apt-get update)")
	var out string
	var err error
	verdict := "ok"
	// Right after each publish the CDN can serve a stale InRelease next to new Packages
	// files for a few minutes; retry bypassing caches, alternating xz/gz.
	waits := []time.Duration{10, 20, 30, 40, 60, 60}
	for attempt := 0; ; attempt++ {
		var extra []string
		if attempt > 0 {
			extra = []string{"-o", "Acquire::http::No-Cache=true", "-o", "Acquire::https::No-Cache=true"}
			if attempt%2 == 1 {
				extra = append(extra, "-o", "Acquire::CompressionTypes::Order::=xz")
			}
		}
		out, err = aptUpdate(extra...)
		verdict = "ok"
		if st.Source == "sury" {
			verdict = classifySuryUpdate(out)
		}
		if verdict != "transient" || attempt >= len(waits) {
			break
		}
		logf(fmt.Sprintf("packages.sury.org mirror sync in progress, retrying in %ds (%d/%d)", waits[attempt], attempt+1, len(waits)))
		time.Sleep(waits[attempt] * time.Second)
	}
	switch verdict {
	case "bad":
		logf("apt rejects the packages.sury.org signature; removing the entry")
		logTail(logf, out)
		_ = os.Remove(phpRepoList)
		st.Source, st.RepoURL, st.Supported = "distro", "", false
		st.Message = "apt rejected the packages.sury.org signature (see the log); only the distro PHP version can be installed. Run the check again to retry."
		if out2, err2 := aptUpdate(); err2 != nil {
			logTail(logf, out2)
		}
		return
	case "transient":
		logf("packages.sury.org is still syncing; the entry is kept and will work on the next refresh")
		st.Message += " (the repository index was mid-sync; re-check in a few minutes if a version is missing)"
		return
	}
	if err != nil {
		logf("apt-get update reported errors not caused by the PHP repository:")
		logTail(logf, out)
	}
}

// StartRepoCheck re-checks the PHP repository as a live task (log in the task dialog).
func (p *PHPManagerService) StartRepoCheck() (taskID, title string) {
	title = "PHP repository check"
	taskID = p.newTask(title)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				p.failTask(taskID, fmt.Sprintf("internal error: %v", r))
			}
		}()
		p.setProgress(taskID, 10)
		st := p.EnsurePHPRepository(func(s string) { p.appendLog(taskID, s) })
		p.setProgress(taskID, 90)
		if len(st.Installable) > 0 {
			p.appendLog(taskID, "Installable now: PHP "+strings.Join(st.Installable, ", "))
		}
		p.appendLog(taskID, st.Message)
		p.setTaskStatus(taskID, "completed", 100)
	}()
	return taskID, title
}

// phpPendingFile lists PHP versions the installer wanted but could not get yet (the
// packages.sury.org CDN can serve a stale index for up to an hour after each publish).
// The watcher installs them once apt can, then removes the file.
const phpPendingFile = "/etc/akpanel/php_pending.json"

type phpPending struct {
	Versions []string `json:"versions"` // requested, primary first
	Primary  string   `json:"primary"`
	Fallback string   `json:"fallback"` // what the installer used instead (current default)
}

func readPHPPending() (phpPending, bool) {
	var pd phpPending
	b, err := os.ReadFile(phpPendingFile)
	if err != nil || json.Unmarshal(b, &pd) != nil {
		return pd, false
	}
	return pd, true
}

// WatchPHPRepository re-checks the repository shortly after boot and then daily (every
// 10 minutes while installer versions are pending), so servers still on the frozen PPA
// are migrated, new releases are picked up as soon as packages.sury.org publishes them,
// and versions the installer could not get are installed when they become available.
func (p *PHPManagerService) WatchPHPRepository() {
	go func() {
		defer func() { _ = recover() }()
		time.Sleep(30 * time.Second)
		for {
			p.periodicRepoCheck()
			pending := p.installPendingPHP()
			if pending {
				time.Sleep(10 * time.Minute)
			} else {
				time.Sleep(24 * time.Hour)
			}
		}
	}()
}

// installPendingPHP installs pending installer versions that apt can now get. It reports
// whether anything is still pending.
func (p *PHPManagerService) installPendingPHP() bool {
	pd, ok := readPHPPending()
	if !ok {
		return false
	}
	log := func(s string) { fmt.Println("php pending:", s) }
	st := p.EnsurePHPRepository(log)
	avail := map[string]bool{}
	for _, v := range st.Installable {
		avail[v] = true
	}
	var left []string
	for _, v := range pd.Versions {
		if !paths.IsPHPVersionString(v) || paths.PHPFPMInstalled(v) {
			continue
		}
		if !avail[v] {
			left = append(left, v)
			continue
		}
		log("installing PHP " + v)
		if err := p.InstallVersion(v); err != nil {
			log("PHP " + v + ": " + err.Error())
			left = append(left, v)
		}
	}
	// The installer's choice becomes the default only if nobody changed it meanwhile.
	if pd.Primary != "" && paths.PHPFPMInstalled(pd.Primary) && p.getDefaultFPMVersion() == pd.Fallback && pd.Fallback != pd.Primary {
		if err := p.SetDefaultFPM(pd.Primary); err == nil {
			_ = p.SetDefaultCLI(pd.Primary)
			log("PHP " + pd.Primary + " is now the default")
		}
		pd.Fallback = pd.Primary
	}
	if len(left) == 0 {
		_ = os.Remove(phpPendingFile)
		return false
	}
	pd.Versions = left
	if b, err := json.MarshalIndent(pd, "", "  "); err == nil {
		_ = os.WriteFile(phpPendingFile, b, 0644)
	}
	return true
}

func (p *PHPManagerService) periodicRepoCheck() {
	info := detectOS()
	needsFix := false
	entries, _ := os.ReadDir(aptSourcesDir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(aptSourcesDir, e.Name()))
		if !e.IsDir() && legacyRepoFile(e.Name(), string(b)) {
			needsFix = true
		}
	}
	versions, err := probeSury(info.Codename, debArch())
	if err != nil {
		return
	}
	cur, _ := os.ReadFile(phpRepoList)
	want := fmt.Sprintf("deb [signed-by=%s] %s %s main", phpRepoKey, suryBase, info.Codename)
	haveOurs := strings.TrimSpace(string(cur)) == want
	if (len(versions) > 0) != haveOurs {
		needsFix = true
	}
	if _, serr := os.Stat(phpRepoStateFile); serr != nil {
		needsFix = true
	}
	if needsFix {
		log := func(s string) { fmt.Println("php repo:", s) }
		p.EnsurePHPRepository(log)
		return
	}
	// Nothing to change: just record the fresh probe.
	st := p.GetPHPRepoStatus()
	st.OS, st.Arch, st.Reachable = info, debArch(), true
	st.Supported, st.RepoVersions, st.CheckedAt = len(versions) > 0, versions, time.Now().UTC()
	saveRepoStatus(st)
}

func logTail(logf func(string), out string) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			logf("  " + l)
		}
	}
}

// aptCandidates returns pkg -> available for each package (one apt-cache call).
func aptCandidates(pkgs []string) map[string]bool {
	res := make(map[string]bool, len(pkgs))
	if len(pkgs) == 0 {
		return res
	}
	out, _ := exec.Command("apt-cache", append([]string{"policy"}, pkgs...)...).Output()
	parseAptPolicy(string(out), res)
	return res
}

// parseAptPolicy fills res from `apt-cache policy` output (unknown packages print nothing).
func parseAptPolicy(out string, res map[string]bool) {
	var cur string
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, " ") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			cur = strings.TrimSuffix(strings.TrimSpace(line), ":")
			continue
		}
		t := strings.TrimSpace(line)
		if cur != "" && strings.HasPrefix(t, "Candidate:") {
			c := strings.TrimSpace(strings.TrimPrefix(t, "Candidate:"))
			res[cur] = c != "" && c != "(none)"
		}
	}
}

// AvailablePHPVersions returns which supported versions apt can install right now.
func (p *PHPManagerService) AvailablePHPVersions() map[string]bool {
	vers := p.getSupportedVersions()
	pkgs := make([]string, 0, len(vers))
	for _, v := range vers {
		pkgs = append(pkgs, "php"+v+"-fpm")
	}
	cands := aptCandidates(pkgs)
	out := make(map[string]bool, len(vers))
	for _, v := range vers {
		out[v] = cands["php"+v+"-fpm"]
	}
	return out
}

// runStreaming runs a command and streams each output line into the task log.
func (p *PHPManagerService) runStreaming(taskID string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return err
	}
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			if l := strings.TrimRight(sc.Text(), "\r"); strings.TrimSpace(l) != "" {
				p.appendLog(taskID, "  "+l)
			}
		}
		_, _ = io.Copy(io.Discard, pr)
		close(done)
	}()
	err := cmd.Wait()
	_ = pw.Close()
	<-done
	return err
}

var aptInstallArgs = []string{"install", "-y", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}

// DefaultPHPInstallPackages is what "Install PHP x.y" pulls when no list is given.
var DefaultPHPInstallPackages = []string{"cli", "fpm", "cgi", "common", "mysql", "curl", "mbstring", "xml", "zip", "gd", "intl", "bcmath", "sqlite3", "opcache"}

// LiveInstallRequest is a validated install job from the PHP pages.
type LiveInstallRequest struct {
	Type     string   // version | extension | addon | ffmpeg
	Version  string   // "8.3"
	Name     string   // extension / addon name
	Packages []string // package suffixes for Type=version
}

// StartLiveInstall validates the request and starts it as a background task.
func (p *PHPManagerService) StartLiveInstall(req LiveInstallRequest) (taskID, title string, err error) {
	needsVersion := req.Type != "ffmpeg"
	if needsVersion && !paths.IsPHPVersionString(req.Version) {
		return "", "", fmt.Errorf("invalid PHP version %q", req.Version)
	}
	switch req.Type {
	case "version":
		title = fmt.Sprintf("PHP %s Installation", req.Version)
		if len(req.Packages) == 0 {
			req.Packages = DefaultPHPInstallPackages
		}
		for _, pk := range req.Packages {
			if !phpPkgNameRe.MatchString(pk) {
				return "", "", fmt.Errorf("invalid package name %q", pk)
			}
		}
	case "extension", "addon":
		req.Name = strings.ToLower(strings.TrimSpace(req.Name))
		if !phpPkgNameRe.MatchString(req.Name) {
			return "", "", fmt.Errorf("invalid extension name %q", req.Name)
		}
		if req.Type == "extension" {
			title = fmt.Sprintf("Extension '%s' for PHP %s", req.Name, req.Version)
		} else {
			title = fmt.Sprintf("PHP Addon '%s'", req.Name)
		}
	case "ffmpeg":
		title = "FFMPEG & Media Transcoding Engine"
	default:
		return "", "", fmt.Errorf("invalid type")
	}

	taskID = p.newTask(title)
	go p.runInstallTask(taskID, req)
	return taskID, title, nil
}

func (p *PHPManagerService) newTask(title string) string {
	taskID := fmt.Sprintf("task_%d", time.Now().UnixNano())
	p.tasksMutex.Lock()
	p.tasks[taskID] = &LiveInstallTask{
		ID:        taskID,
		Title:     title,
		Status:    "running",
		Progress:  5,
		Logs:      []string{fmt.Sprintf("🚀 [1/4] Starting %s...", title)},
		StartTime: time.Now(),
	}
	p.tasksMutex.Unlock()
	return taskID
}

func (p *PHPManagerService) failTask(taskID, msg string) {
	p.appendLog(taskID, "❌ "+msg)
	p.setTaskStatus(taskID, "failed", 100)
}

func (p *PHPManagerService) runInstallTask(taskID string, req LiveInstallRequest) {
	logf := func(s string) { p.appendLog(taskID, "  "+s) }

	if req.Type == "addon" && req.Name == "ioncube" {
		if err := p.installIonCube(taskID, req.Version); err != nil {
			p.failTask(taskID, err.Error())
			return
		}
		p.appendLog(taskID, "✅ [4/4] IonCube Loader enabled for PHP "+req.Version)
		p.setTaskStatus(taskID, "completed", 100)
		return
	}

	p.appendLog(taskID, "📦 [2/4] Checking PHP package repository...")
	p.setProgress(taskID, 15)
	st := p.EnsurePHPRepository(logf)
	if st.Message != "" {
		p.appendLog(taskID, "  "+st.Message)
	}
	p.setProgress(taskID, 35)

	var pkgs []string
	switch req.Type {
	case "version":
		fpm := "php" + req.Version + "-fpm"
		want := make([]string, 0, len(req.Packages))
		for _, s := range req.Packages {
			want = append(want, fmt.Sprintf("php%s-%s", req.Version, s))
		}
		cands := aptCandidates(append(want, fpm))
		if !cands[fpm] && !cands["php"+req.Version+"-cli"] {
			var avail []string
			for v, ok := range p.AvailablePHPVersions() {
				if ok {
					avail = append(avail, v)
				}
			}
			paths.SortPHPVersionsDesc(avail)
			msg := fmt.Sprintf("PHP %s is not available for %s %s.", req.Version, st.OS.Name, st.OS.Codename)
			if len(avail) > 0 {
				msg += " Installable versions: " + strings.Join(avail, ", ")
			}
			p.failTask(taskID, msg)
			return
		}
		for _, pk := range want {
			if cands[pk] {
				pkgs = append(pkgs, pk)
			} else {
				p.appendLog(taskID, "  ⚠️ "+pk+" is not available for this PHP version, skipped")
			}
		}
	case "extension", "addon":
		pk := fmt.Sprintf("php%s-%s", req.Version, req.Name)
		generic := "php-" + req.Name // some PECL builds only ship as php-<name>
		cands := aptCandidates([]string{pk, generic})
		switch {
		case cands[pk]:
			pkgs = []string{pk}
		case cands[generic]:
			pkgs = []string{generic}
		default:
			p.failTask(taskID, fmt.Sprintf("No package %s available for %s %s", pk, st.OS.Name, st.OS.Codename))
			return
		}
	case "ffmpeg":
		pkgs = []string{"ffmpeg"}
	}

	p.appendLog(taskID, "⚙️ [3/4] Installing: "+strings.Join(pkgs, " "))
	p.setProgress(taskID, 45)
	if err := p.runStreaming(taskID, "apt-get", append(append([]string{}, aptInstallArgs...), pkgs...)...); err != nil {
		p.failTask(taskID, fmt.Sprintf("apt-get install failed: %v", err))
		return
	}
	p.setProgress(taskID, 90)

	if req.Version != "" {
		unit := fmt.Sprintf("php%s-fpm", req.Version)
		if req.Type == "version" {
			_ = exec.Command("systemctl", "enable", "--now", unit).Run()
			p.EnsureCLIDefault()
		} else {
			_ = exec.Command("systemctl", "restart", unit).Run()
		}
	}
	p.appendLog(taskID, "✅ [4/4] Process completed successfully! Services reloaded.")
	p.setTaskStatus(taskID, "completed", 100)
}

// installIonCube downloads the vendor loader bundle and enables the loader matching version.
// IonCube is not packaged for apt, so it is installed as a zend_extension that loads first.
func (p *PHPManagerService) installIonCube(taskID, version string) error {
	if !paths.PHPCLIInstalled(version) {
		return fmt.Errorf("PHP %s is not installed", version)
	}
	arch := "x86-64"
	if out, _ := exec.Command("uname", "-m").Output(); strings.Contains(string(out), "aarch64") {
		arch = "aarch64"
	}
	url := fmt.Sprintf("https://downloads.ioncube.com/loader_downloads/ioncube_loaders_lin_%s.tar.gz", arch)
	p.appendLog(taskID, "📦 [2/4] Downloading "+url)
	p.setProgress(taskID, 20)
	body, code, err := httpGet(url, 120*time.Second)
	if err != nil || code != 200 {
		return fmt.Errorf("download failed (HTTP %d): %v", code, err)
	}
	dir, err := os.MkdirTemp("", "akpanel-ioncube-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tarPath := filepath.Join(dir, "ioncube.tar.gz")
	if err := os.WriteFile(tarPath, body, 0600); err != nil {
		return err
	}
	if out, err := exec.Command("tar", "-xzf", tarPath, "-C", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("extract failed: %s", lastLines(string(out), 3))
	}
	src := filepath.Join(dir, "ioncube", fmt.Sprintf("ioncube_loader_lin_%s.so", version))
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("IonCube has no loader for PHP %s yet", version)
	}
	p.setProgress(taskID, 60)

	extDirOut, err := exec.Command("/usr/bin/php"+version, "-r", "echo ini_get('extension_dir');").Output()
	extDir := strings.TrimSpace(string(extDirOut))
	if err != nil || extDir == "" || !filepath.IsAbs(extDir) {
		return fmt.Errorf("cannot find the PHP %s extension directory", version)
	}
	dst := filepath.Join(extDir, "ioncube_loader.so")
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0644); err != nil {
		return err
	}
	p.appendLog(taskID, "⚙️ [3/4] Installed "+dst)
	ini := fmt.Sprintf("; priority=00\n; Managed by AKpanel\nzend_extension=%s\n", dst)
	if err := os.WriteFile(fmt.Sprintf("/etc/php/%s/mods-available/ioncube.ini", version), []byte(ini), 0644); err != nil {
		return err
	}
	if out, err := exec.Command("phpenmod", "-v", version, "ioncube").CombinedOutput(); err != nil {
		return fmt.Errorf("phpenmod failed: %s", lastLines(string(out), 3))
	}
	if out, err := exec.Command("/usr/bin/php"+version, "-v").CombinedOutput(); err != nil || !strings.Contains(string(out), "ionCube") {
		_ = exec.Command("phpdismod", "-v", version, "ioncube").Run()
		return fmt.Errorf("PHP %s did not load the IonCube loader, disabled again: %s", version, lastLines(string(out), 3))
	}
	reloadFPM(version)
	return nil
}
