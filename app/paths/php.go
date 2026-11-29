package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// PHP version policy — the SINGLE source of truth for "which PHP".
//
//   - A version is usable for websites only when its FPM binary is installed.
//   - Two server defaults, like the web server modes need: one for sites whose PHP runs under
//     Nginx (php_default_fpm.conf, also the CLI / panel tools default) and one for sites whose
//     PHP runs under Apache (php_default_apache.conf, falls back to the Nginx one). When a file
//     is missing or points at a removed version, the newest installed FPM wins.
//   - The system `php` CLI is pinned to the same default (php_default_cli.conf records it).
//   - Each client account runs one PHP version (users.json php_version): its FPM pool, every
//     vhost it owns, and the `php` it gets in the SSH jail all follow that value.
const (
	PHPDefaultFPMConf = "/etc/akpanel/php_default_fpm.conf"
	PHPDefaultCLIConf = "/etc/akpanel/php_default_cli.conf"
	// PHPDefaultApacheConf is the default version for sites whose PHP runs under Apache.
	PHPDefaultApacheConf = "/etc/akpanel/php_default_apache.conf"
	// PHPAccountCLIDir holds one root-owned file per account with the PHP version its jailed
	// shell runs as `php`. Root-owned so the account cannot point it at another binary.
	PHPAccountCLIDir = "/etc/akpanel/php-cli"
)

var phpVersionRe = regexp.MustCompile(`^[5-9]\.[0-9]$`)

// IsPHPVersionString reports whether v looks like "8.3" (guards paths built from user input).
func IsPHPVersionString(v string) bool {
	return phpVersionRe.MatchString(v)
}

// PHPFPMInstalled reports whether the FPM binary for version is present.
func PHPFPMInstalled(version string) bool {
	if !IsPHPVersionString(version) {
		return false
	}
	_, err := os.Stat(fmt.Sprintf("/usr/sbin/php-fpm%s", version))
	return err == nil
}

// PHPCLIInstalled reports whether /usr/bin/php<version> is present.
func PHPCLIInstalled(version string) bool {
	if !IsPHPVersionString(version) {
		return false
	}
	_, err := os.Stat(fmt.Sprintf("/usr/bin/php%s", version))
	return err == nil
}

// InstalledPHPVersions returns every version with an installed FPM, newest first.
func InstalledPHPVersions() []string {
	matches, _ := filepath.Glob("/usr/sbin/php-fpm*")
	var out []string
	for _, m := range matches {
		v := strings.TrimPrefix(filepath.Base(m), "php-fpm")
		if IsPHPVersionString(v) {
			out = append(out, v)
		}
	}
	sortPHPVersionsDesc(out)
	return out
}

// SortPHPVersionsDesc sorts versions newest first ("8.10" after "8.9").
func SortPHPVersionsDesc(vs []string) { sortPHPVersionsDesc(vs) }

func sortPHPVersionsDesc(vs []string) {
	key := func(v string) int {
		parts := strings.SplitN(v, ".", 2)
		major, _ := strconv.Atoi(parts[0])
		minor := 0
		if len(parts) == 2 {
			minor, _ = strconv.Atoi(parts[1])
		}
		return major*100 + minor
	}
	sort.Slice(vs, func(i, j int) bool { return key(vs[i]) > key(vs[j]) })
}

func readVersionFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// DefaultPHPVersion is the server-wide PHP version for new sites, accounts, panel tools
// (Roundcube, phpMyAdmin) and the system CLI.
func DefaultPHPVersion() string {
	if v := readVersionFile(PHPDefaultFPMConf); PHPFPMInstalled(v) {
		return v
	}
	if installed := InstalledPHPVersions(); len(installed) > 0 {
		return installed[0]
	}
	if v := readVersionFile(PHPDefaultFPMConf); IsPHPVersionString(v) {
		return v
	}
	return "8.3"
}

// DefaultApachePHPVersion is the default for sites whose PHP runs under Apache.
func DefaultApachePHPVersion() string {
	if v := readVersionFile(PHPDefaultApacheConf); PHPFPMInstalled(v) {
		return v
	}
	return DefaultPHPVersion()
}

// DefaultPHPVersionFor picks the server default for a PHP backend ("apache" or "nginx").
func DefaultPHPVersionFor(backend string) string {
	if backend == "apache" {
		return DefaultApachePHPVersion()
	}
	return DefaultPHPVersion()
}

// DetectInstalledPHPVersion returns preferred when its FPM is installed, else the server default.
// Use it wherever a requested/stored version is turned into something that will actually run.
func DetectInstalledPHPVersion(preferred string) string {
	preferred = strings.TrimSpace(preferred)
	if PHPFPMInstalled(preferred) {
		return preferred
	}
	return DefaultPHPVersion()
}

// PHPSocket returns the shared (www-data) FPM socket for a version.
func PHPSocket(version string) string {
	if !IsPHPVersionString(version) {
		version = DefaultPHPVersion()
	}
	return filepath.Join(PHPSocketDir, fmt.Sprintf("php%s-fpm.sock", version))
}

// PHPSocketForUser returns the per-account FPM socket path.
func PHPSocketForUser(version, username string) string {
	if !IsPHPVersionString(version) {
		version = DefaultPHPVersion()
	}
	return filepath.Join(PHPSocketDir, fmt.Sprintf("php%s-fpm-%s.sock", version, username))
}

// AccountCLIVersionFile is where the jailed shell reads an account's `php` version.
func AccountCLIVersionFile(username string) string {
	return filepath.Join(PHPAccountCLIDir, username)
}

// ── Panel tools (Roundcube, phpMyAdmin) PHP version ─────────────────────────────
//
// The tools run on their own pinned PHP version, independent of the server default, so
// changing the default for websites never breaks webmail or phpMyAdmin. The pin survives
// default changes and is only re-picked when the pinned version disappears or loses an
// extension the tools need.

// PHPToolsConf records the PHP version Roundcube and phpMyAdmin run on.
const PHPToolsConf = "/etc/akpanel/php_tools.conf"

// PHPToolsCeiling is the newest PHP the bundled tools are known to run on unmodified
// (Roundcube 1.6.11 redeclares array_first(), which PHP 8.5 made a built-in). Newer
// versions are used only when nothing at or below it is installed.
const PHPToolsCeiling = "8.4"

// PHPToolsExtensions are the modules Roundcube and phpMyAdmin need.
var PHPToolsExtensions = []string{"pdo_mysql", "mysqli", "intl", "mbstring", "dom"}

// PHPVersionKey turns "8.4" into a sortable number (804).
func PHPVersionKey(v string) int {
	parts := strings.SplitN(v, ".", 2)
	major, _ := strconv.Atoi(parts[0])
	minor := 0
	if len(parts) == 2 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major*100 + minor
}

// PHPHasExtensions reports whether every extension has its module ini for version
// (Debian packages ship /etc/php/<v>/mods-available/<ext>.ini with the module).
func PHPHasExtensions(version string, exts ...string) bool {
	if !IsPHPVersionString(version) {
		return false
	}
	for _, e := range exts {
		if _, err := os.Stat(filepath.Join("/etc/php", version, "mods-available", e+".ini")); err != nil {
			return false
		}
	}
	return true
}

// phpToolsUsable: FPM installed and every tools extension present.
func phpToolsUsable(v string) bool {
	return PHPFPMInstalled(v) && PHPHasExtensions(v, PHPToolsExtensions...)
}

// PanelToolsPHPCandidates lists the versions the tools may run on, best first:
// installed versions at or below the ceiling (newest first), then newer ones, then any
// installed FPM even without all extensions. exclude is skipped (a version being removed).
func PanelToolsPHPCandidates(exclude string) []string {
	return panelToolsCandidates(InstalledPHPVersions(), phpToolsUsable, exclude)
}

func panelToolsCandidates(installed []string, usable func(string) bool, exclude string) []string {
	ceiling := PHPVersionKey(PHPToolsCeiling)
	var under, over, partial []string
	for _, v := range installed {
		if v == exclude {
			continue
		}
		switch {
		case !usable(v):
			partial = append(partial, v)
		case PHPVersionKey(v) <= ceiling:
			under = append(under, v)
		default:
			over = append(over, v)
		}
	}
	// Over the ceiling, the oldest is the safest.
	sort.Slice(over, func(i, j int) bool { return PHPVersionKey(over[i]) < PHPVersionKey(over[j]) })
	out := append(append(under, over...), partial...)
	return out
}

// PanelToolsPHPVersion is the version Roundcube and phpMyAdmin run on: the pinned one
// while it is still usable, else the best candidate, else the server default.
func PanelToolsPHPVersion() string {
	c := PanelToolsPHPCandidates("")
	if v := readVersionFile(PHPToolsConf); phpToolsUsable(v) {
		// A pin above the ceiling (taken when nothing older was installed) moves down as
		// soon as a version at or below the ceiling becomes usable.
		if PHPVersionKey(v) <= PHPVersionKey(PHPToolsCeiling) || len(c) == 0 ||
			PHPVersionKey(c[0]) > PHPVersionKey(PHPToolsCeiling) || !phpToolsUsable(c[0]) {
			return v
		}
	}
	if len(c) > 0 {
		return c[0]
	}
	return DefaultPHPVersion()
}

// PinnedToolsPHPVersion returns the raw pin ("" when none).
func PinnedToolsPHPVersion() string { return readVersionFile(PHPToolsConf) }

// ── Account FPM masters ───────────────────────────────────────────────────────────────
//
// Each hosting account runs its own PHP-FPM master per PHP version, in the account's
// cgroup slice (services.ApplyAccountResources). Its config — one [global] section plus the
// account pool — lives here; the socket path is unchanged (PHPSocketForUser).

// AccountFPMDir holds /etc/akpanel/fpm/<version>/<user>.conf.
const AccountFPMDir = "/etc/akpanel/fpm"

// AccountFPMConf is the FPM master config of one account on one version ("*" globs).
func AccountFPMConf(version, username string) string {
	return filepath.Join(AccountFPMDir, version, username+".conf")
}

// LegacyAccountPoolFile is where older panels put the account pool, inside the version's
// shared FPM (migrated away on the next pool write).
func LegacyAccountPoolFile(version, username string) string {
	return filepath.Join("/etc/php", version, "fpm", "pool.d", username+".conf")
}

// VersionFromPoolPath extracts the PHP version from either config path ("" if neither).
func VersionFromPoolPath(p string) string {
	clean := filepath.Clean(p)
	if strings.HasPrefix(clean, AccountFPMDir+"/") {
		v := filepath.Base(filepath.Dir(clean))
		if IsPHPVersionString(v) {
			return v
		}
		return ""
	}
	// /etc/php/<v>/fpm/pool.d/<user>.conf
	v := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(clean))))
	if IsPHPVersionString(v) {
		return v
	}
	return ""
}
