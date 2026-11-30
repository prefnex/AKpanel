package services

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"goravel/app/paths"
	"goravel/app/services/tasks"
)

// Package updates and server maintenance. Upgrades keep existing configuration files
// (--force-confold), never touch packages held by the panel (exact PHP builds), and are
// followed by a check that the web servers still accept their configuration.

// UpgradablePackage is one pending update.
type UpgradablePackage struct {
	Name      string `json:"name"`
	Current   string `json:"current"`
	Candidate string `json:"candidate"`
	Security  bool   `json:"security"`
	Held      bool   `json:"held"`
}

// UpdateSummary is the updates overview.
type UpdateSummary struct {
	Total          int                 `json:"total"`
	Security       int                 `json:"security"`
	Packages       []UpgradablePackage `json:"packages"`
	RebootRequired bool                `json:"reboot_required"`
	RebootPackages []string            `json:"reboot_packages"`
	AutoSecurity   bool                `json:"auto_security"`
	ListUpdated    string              `json:"list_updated"`
}

var upgradableRe = regexp.MustCompile(`^([^/\s]+)/(\S+)\s+(\S+)\s+\S+\s+\[upgradable from: ([^\]]+)\]`)

var (
	updMu    sync.Mutex
	updCache *UpdateSummary
	updAt    time.Time
)

// GetUpdateSummary lists pending updates (cached for 10 minutes unless fresh is asked).
func GetUpdateSummary(fresh bool) UpdateSummary {
	updMu.Lock()
	defer updMu.Unlock()
	if !fresh && updCache != nil && time.Since(updAt) < 10*time.Minute {
		return *updCache
	}
	s := UpdateSummary{Packages: []UpgradablePackage{}, RebootPackages: []string{}}
	held := map[string]bool{}
	if out, err := exec.Command("apt-mark", "showhold").Output(); err == nil {
		for _, n := range strings.Fields(string(out)) {
			held[n] = true
		}
	}
	cmd := exec.Command("apt", "list", "--upgradable")
	cmd.Env = append(os.Environ(), "LANG=C")
	out, _ := cmd.Output()
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		m := upgradableRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		p := UpgradablePackage{Name: m[1], Candidate: m[3], Current: m[4], Security: strings.Contains(m[2], "-security"), Held: held[m[1]]}
		s.Packages = append(s.Packages, p)
		if !p.Held {
			s.Total++
			if p.Security {
				s.Security++
			}
		}
	}
	sort.Slice(s.Packages, func(i, j int) bool {
		if s.Packages[i].Security != s.Packages[j].Security {
			return s.Packages[i].Security
		}
		return s.Packages[i].Name < s.Packages[j].Name
	})
	if _, err := os.Stat("/var/run/reboot-required"); err == nil {
		s.RebootRequired = true
		if b, err := os.ReadFile("/var/run/reboot-required.pkgs"); err == nil {
			s.RebootPackages = strings.Fields(string(b))
		}
	}
	s.AutoSecurity = autoSecurityUpdatesOn()
	if fi, err := os.Stat("/var/lib/apt/periodic/update-success-stamp"); err == nil {
		s.ListUpdated = fi.ModTime().Format("2006-01-02 15:04")
	} else if fi, err := os.Stat("/var/lib/apt/lists"); err == nil {
		s.ListUpdated = fi.ModTime().Format("2006-01-02 15:04")
	}
	updCache, updAt = &s, time.Now()
	return s
}

const autoUpgradesConf = "/etc/apt/apt.conf.d/20auto-upgrades"

func autoSecurityUpdatesOn() bool {
	if _, err := exec.LookPath("unattended-upgrade"); err != nil {
		return false
	}
	b, err := os.ReadFile(autoUpgradesConf)
	return err == nil && regexp.MustCompile(`Unattended-Upgrade\s+"1"`).Match(b)
}

// SetAutoSecurityUpdates turns daily unattended security upgrades on or off.
func SetAutoSecurityUpdates(on bool) error {
	if on {
		if _, err := exec.LookPath("unattended-upgrade"); err != nil {
			if err := aptInstall(func(string) {}, "unattended-upgrades"); err != nil {
				return err
			}
		}
		conf := "// Managed by AKpanel\nAPT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\nAPT::Periodic::AutocleanInterval \"7\";\n"
		if err := os.WriteFile(autoUpgradesConf, []byte(conf), 0644); err != nil {
			return err
		}
		_ = exec.Command("systemctl", "enable", "--now", "unattended-upgrades").Run()
	} else {
		conf := "// Managed by AKpanel\nAPT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"0\";\n"
		if err := os.WriteFile(autoUpgradesConf, []byte(conf), 0644); err != nil {
			return err
		}
	}
	updMu.Lock()
	updCache = nil
	updMu.Unlock()
	return nil
}

func aptEnv() []string {
	return append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=a", "LANG=C")
}

// StartUpdateTask runs refresh | security | all | packages (names) in the background.
var updRunning atomic.Bool

func StartUpdateTask(mode string, names []string) (string, error) {
	title := map[string]string{"refresh": "Refresh package lists", "security": "Install security updates", "all": "Install all updates", "packages": "Update selected packages"}[mode]
	if title == "" {
		return "", fmt.Errorf("unknown update mode")
	}
	nameRe := regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]{0,100}$`)
	for _, n := range names {
		if !nameRe.MatchString(n) {
			return "", fmt.Errorf("invalid package name %q", n)
		}
	}
	// apt holds a lock: a second run at the same time would only fail half-way.
	if !updRunning.CompareAndSwap(false, true) {
		return "", fmt.Errorf("an update is already running")
	}
	t, err := tasks.GetRegistry().Create("updates", "root:updates", title)
	if err != nil {
		updRunning.Store(false)
		return "", err
	}
	go func() {
		defer updRunning.Store(false)
		reg := tasks.GetRegistry()
		logf := func(s string) { _ = reg.UpdateProgress(t.ID, "", -1, s) }
		run := func(pct int, step string, args ...string) error {
			_ = reg.UpdateProgress(t.ID, step, pct, "$ "+strings.Join(args, " "))
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Env = aptEnv()
			out, err := runWithTimeout(cmd, 60*time.Minute)
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) > 40 {
				lines = lines[len(lines)-40:]
			}
			for _, l := range lines {
				logf(l)
			}
			if err != nil {
				return fmt.Errorf("%s failed: %s", args[0], lastLine(string(out)))
			}
			return nil
		}
		dpkgOpts := []string{"-o", "Dpkg::Options::=--force-confold", "-o", "Dpkg::Options::=--force-confdef"}
		var err error
		if err = run(5, "Refresh", "apt-get", "update"); err == nil {
			switch mode {
			case "security":
				sum := GetUpdateSummary(true)
				var sec []string
				for _, p := range sum.Packages {
					if p.Security && !p.Held {
						sec = append(sec, p.Name)
					}
				}
				if len(sec) == 0 {
					logf("No security updates are waiting.")
				} else {
					err = run(30, "Install", append(append([]string{"apt-get", "install", "-y", "--only-upgrade"}, dpkgOpts...), sec...)...)
				}
			case "all":
				err = run(30, "Install", append([]string{"apt-get", "upgrade", "-y"}, dpkgOpts...)...)
			case "packages":
				if len(names) > 0 {
					err = run(30, "Install", append(append([]string{"apt-get", "install", "-y", "--only-upgrade"}, dpkgOpts...), names...)...)
				}
			}
		}
		updMu.Lock()
		updCache = nil
		updMu.Unlock()
		if err != nil {
			_ = reg.Fail(t.ID, err.Error(), "")
			return
		}
		if mode != "refresh" {
			_ = reg.UpdateProgress(t.ID, "Verify", 90, "Checking the web server configuration")
			if err := NewNginxService().TestConfig(); err != nil {
				_ = reg.Fail(t.ID, "updates installed, but the web server configuration test fails: "+err.Error(), "")
				return
			}
		}
		s := GetUpdateSummary(true)
		msg := fmt.Sprintf("Done. %d updates still waiting.", s.Total)
		if s.RebootRequired {
			msg += " A restart is needed to finish."
		}
		_ = reg.Complete(t.ID, msg)
	}()
	return t.ID, nil
}

// ── Services ─────────────────────────────────────────────────────────────────

// ServiceStatus is one system service.
type ServiceStatus struct {
	Unit    string `json:"unit"`
	Name    string `json:"name"`
	Active  string `json:"active"`
	Enabled bool   `json:"enabled"`
	Memory  int64  `json:"memory_mb"`
	Since   string `json:"since"`
}

var managedServices = []struct{ unit, name string }{
	{"nginx", "Nginx"}, {"apache2", "Apache"}, {"varnish", "Varnish"}, {"mariadb", "MariaDB"}, {"mysql", "MySQL"},
	{"postgresql", "PostgreSQL"}, {"mongod", "MongoDB"}, {"redis-server", "Redis"}, {"postfix", "Postfix"},
	{"dovecot", "Dovecot"}, {"named", "BIND DNS"}, {"pure-ftpd", "Pure-FTPd"}, {"proftpd", "ProFTPD"},
	{"vsftpd", "vsftpd"}, {"fail2ban", "fail2ban"}, {"ufw", "Firewall (ufw)"}, {"spamd", "SpamAssassin"},
	{"opendkim", "OpenDKIM"}, {"clamav-daemon", "ClamAV"}, {"cron", "Cron"}, {"ssh", "SSH"},
}

// ListServices reports the services that exist on this server, plus every PHP-FPM.
func ListServices() []ServiceStatus {
	units := []struct{ unit, name string }{}
	units = append(units, managedServices...)
	for _, v := range InstalledPHPVersionsList() {
		units = append(units, struct{ unit, name string }{"php" + v + "-fpm", "PHP " + v + " FPM"})
	}
	out := []ServiceStatus{}
	seenID := map[string]bool{}
	for _, u := range units {
		props, err := exec.Command("systemctl", "show", u.unit, "-p", "Id,LoadState,ActiveState,UnitFileState,MemoryCurrent,ActiveEnterTimestamp").Output()
		if err != nil {
			continue
		}
		m := map[string]string{}
		for _, line := range strings.Split(string(props), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				m[k] = v
			}
		}
		if m["LoadState"] != "loaded" || seenID[m["Id"]] {
			continue // missing, or an alias of a unit already listed (mysql → mariadb)
		}
		seenID[m["Id"]] = true
		s := ServiceStatus{Unit: u.unit, Name: u.name, Active: m["ActiveState"], Enabled: m["UnitFileState"] == "enabled", Since: m["ActiveEnterTimestamp"]}
		if n, err := strconv.ParseInt(m["MemoryCurrent"], 10, 64); err == nil {
			s.Memory = n / 1048576
		}
		out = append(out, s)
	}
	return out
}

// InstalledPHPVersionsList lists the PHP versions that have FPM.
func InstalledPHPVersionsList() []string {
	var vs []string
	for _, v := range paths.InstalledPHPVersions() {
		if paths.PHPFPMInstalled(v) {
			vs = append(vs, v)
		}
	}
	return vs
}

// ServiceAction restarts, starts, stops or reloads a known service.
func ServiceAction(unit, action string) error {
	known := false
	for _, s := range ListServices() {
		if s.Unit == unit {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("unknown service")
	}
	switch action {
	case "restart", "start", "stop", "reload":
	default:
		return fmt.Errorf("unknown action")
	}
	if (unit == "ssh" || unit == "akpanel") && action == "stop" {
		return fmt.Errorf("stopping %s from the panel is not allowed", unit)
	}
	if unit == "nginx" || unit == "apache2" {
		if err := NewNginxService().TestConfig(); err != nil && action != "stop" {
			return fmt.Errorf("configuration test failed, not restarting: %w", err)
		}
	}
	out, err := exec.Command("systemctl", action, unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %s", action, unit, lastLine(string(out)))
	}
	return nil
}

// ── Clean-up ─────────────────────────────────────────────────────────────────

// DiskUsage is one filesystem.
type DiskUsage struct {
	Mount   string  `json:"mount"`
	SizeGB  float64 `json:"size_gb"`
	UsedGB  float64 `json:"used_gb"`
	Percent int     `json:"percent"`
}

// GetDiskUsage lists real filesystems.
func GetDiskUsage() []DiskUsage {
	out, _ := exec.Command("df", "-B1", "-x", "tmpfs", "-x", "devtmpfs", "-x", "overlay", "-x", "squashfs", "--output=target,size,used,pcent").Output()
	list := []DiskUsage{}
	for i, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 4 {
			continue
		}
		if fi, err := os.Stat(f[0]); err != nil || !fi.IsDir() {
			continue // file bind mounts (containers)
		}
		size, _ := strconv.ParseFloat(f[1], 64)
		used, _ := strconv.ParseFloat(f[2], 64)
		pct, _ := strconv.Atoi(strings.TrimSuffix(f[3], "%"))
		list = append(list, DiskUsage{Mount: f[0], SizeGB: float64(int(size/1e9*10)) / 10, UsedGB: float64(int(used/1e9*10)) / 10, Percent: pct})
	}
	return list
}

// StartCleanupTask frees space: apt cache, unused packages, old journal and rotated logs.
func StartCleanupTask() (string, error) {
	t, err := tasks.GetRegistry().Create("cleanup", "root:cleanup", "Free disk space")
	if err != nil {
		return "", err
	}
	go func() {
		reg := tasks.GetRegistry()
		steps := [][]string{
			{"apt-get", "clean"},
			{"apt-get", "autoremove", "-y", "--purge"},
			{"journalctl", "--vacuum-size=300M"},
			{"find", "/var/log", "-type", "f", "-name", "*.gz", "-mtime", "+30", "-delete"},
			{"find", "/var/log", "-type", "f", "-regex", `.*\.[0-9]+$`, "-mtime", "+30", "-delete"},
		}
		before := GetDiskUsage()
		for i, s := range steps {
			_ = reg.UpdateProgress(t.ID, "Clean", 10+i*18, "$ "+strings.Join(s, " "))
			cmd := exec.Command(s[0], s[1:]...)
			cmd.Env = aptEnv()
			out, _ := runWithTimeout(cmd, 20*time.Minute)
			if l := lastLine(string(out)); l != "" {
				_ = reg.UpdateProgress(t.ID, "", -1, l)
			}
		}
		after := GetDiskUsage()
		freed := 0.0
		for i := range before {
			if i < len(after) && before[i].Mount == after[i].Mount {
				freed += before[i].UsedGB - after[i].UsedGB
			}
		}
		_ = reg.Complete(t.ID, fmt.Sprintf("Freed about %.1f GB", freed))
	}()
	return t.ID, nil
}

// RebootServer restarts the machine after a short delay (so the response gets out).
func RebootServer() {
	go func() {
		time.Sleep(3 * time.Second)
		_ = exec.Command("systemctl", "reboot").Run()
	}()
}
