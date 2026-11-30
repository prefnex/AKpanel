package services

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"goravel/app/paths"
)

// Per-account resource isolation (cgroups v2 through systemd).
//
// Every hosting account gets a slice, akpuser-<user>.slice, holding its PHP-FPM: each PHP
// version an account uses runs as its own FPM master (akpanel-php<ver>-<user>.service)
// inside that slice, so the account's RAM, CPU, process count and disk I/O are capped by the
// kernel no matter what its php.ini or .user.ini asks for — a script that wants 100 GB gets
// what the slice allows and no more. Its SSH/SFTP sessions (user-<uid>.slice, created by
// logind) get the same caps through a drop-in.
//
// The account FPM services are PartOf the version's main php<ver>-fpm service: restarting
// or stopping PHP <ver> from the panel takes the accounts on it along, and a reload of the
// main service (php.ini or extension changes) reloads them too.

const (
	accountSliceDir = "/etc/systemd/system"
	fpmLogDir       = "/var/log/akpanel/php-fpm"
)

func accountSlice(username string) string { return "akpuser-" + username + ".slice" }

// AccountFPMUnit is the systemd service running one account's FPM on one PHP version.
func AccountFPMUnit(version, username string) string {
	return fmt.Sprintf("akpanel-php%s-%s.service", version, username)
}

func accountFPMUnitPath(version, username string) string {
	return filepath.Join(accountSliceDir, AccountFPMUnit(version, username))
}

// sliceProperties renders the [Slice] limits for an account (empty limits = unlimited).
func sliceProperties(u UserAccount) string {
	var b strings.Builder
	b.WriteString("MemoryAccounting=yes\nCPUAccounting=yes\nTasksAccounting=yes\nIOAccounting=yes\n")
	if u.MemoryMB > 0 {
		high := u.MemoryMB * 9 / 10
		fmt.Fprintf(&b, "MemoryHigh=%dM\nMemoryMax=%dM\nMemorySwapMax=0\n", high, u.MemoryMB)
	} else {
		b.WriteString("MemoryHigh=infinity\nMemoryMax=infinity\nMemorySwapMax=infinity\n")
	}
	if u.CPUPercent > 0 {
		fmt.Fprintf(&b, "CPUQuota=%d%%\n", u.CPUPercent)
	} else {
		b.WriteString("CPUQuota=\n")
	}
	if u.MaxProcesses > 0 {
		fmt.Fprintf(&b, "TasksMax=%d\n", u.MaxProcesses)
	} else {
		b.WriteString("TasksMax=infinity\n")
	}
	b.WriteString("IOReadBandwidthMax=\nIOWriteBandwidthMax=\n")
	if u.IOMBps > 0 {
		dev := ioDevice()
		if dev != "" {
			fmt.Fprintf(&b, "IOReadBandwidthMax=%s %dM\nIOWriteBandwidthMax=%s %dM\n", dev, u.IOMBps, dev, u.IOMBps)
		}
	}
	return b.String()
}

// ioDevice is the block device holding the account homes (systemd resolves a path to its
// backing device; the device node is used when it exists).
func ioDevice() string {
	out, err := exec.Command("findmnt", "-n", "-o", "SOURCE", "--target", paths.UserHomes).Output()
	if err == nil {
		src := strings.TrimSpace(string(out))
		if strings.HasPrefix(src, "/dev/") {
			if i := strings.Index(src, "["); i > 0 { // btrfs: /dev/sda1[/@home]
				src = src[:i]
			}
			return src
		}
	}
	return ""
}

// writeIfChanged writes path only when the content differs; reports whether it did.
func writeFileIfChanged(path, content string, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(content), mode)
}

func systemdAvailable() bool {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return false
	}
	_, err := exec.LookPath("systemctl")
	return err == nil
}

// ApplyAccountResources writes the account's slice (and its SSH session drop-in) and makes
// systemd apply the limits to everything already running in them.
func ApplyAccountResources(u UserAccount) error {
	if !IsValidAccountUsername(u.Username) || !systemdAvailable() {
		return nil
	}
	props := sliceProperties(u)
	slice := fmt.Sprintf("# Managed by AKpanel — resource limits of account %s\n[Unit]\nDescription=AKpanel account %s\n\n[Slice]\n%s", u.Username, u.Username, props)
	changed, err := writeFileIfChanged(filepath.Join(accountSliceDir, accountSlice(u.Username)), slice, 0644)
	if err != nil {
		return err
	}
	if lu, err := user.Lookup(u.Username); err == nil {
		drop := fmt.Sprintf("# Managed by AKpanel — SSH/SFTP sessions of %s share the account limits\n[Slice]\n%s", u.Username, props)
		c, err := writeFileIfChanged(filepath.Join(accountSliceDir, "user-"+lu.Uid+".slice.d", "50-akpanel.conf"), drop, 0644)
		if err == nil && c {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// RemoveAccountResources deletes an account's slice, FPM services and session drop-in.
func RemoveAccountResources(username string) {
	if !IsValidAccountUsername(username) {
		return
	}
	units, _ := filepath.Glob(filepath.Join(accountSliceDir, fmt.Sprintf("akpanel-php*-%s.service", username)))
	for _, unit := range units {
		name := filepath.Base(unit)
		_ = exec.Command("systemctl", "disable", "--now", name).Run()
		_ = os.Remove(unit)
	}
	_ = os.Remove(filepath.Join(accountSliceDir, accountSlice(username)))
	if lu, err := user.Lookup(username); err == nil {
		_ = os.RemoveAll(filepath.Join(accountSliceDir, "user-"+lu.Uid+".slice.d", "50-akpanel.conf"))
	}
	confs, _ := filepath.Glob(filepath.Join(paths.AccountFPMDir, "*", username+".conf"))
	for _, c := range confs {
		_ = os.Remove(c)
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
}

// accountFPMConfig wraps a rendered pool in the [global] section of its own FPM master.
func accountFPMConfig(version, username, pool string) string {
	return fmt.Sprintf(`; Managed by AKpanel — PHP %[1]s FPM master for account %[2]s (runs in %[3]s)
[global]
pid = /run/php/akpanel-php%[1]s-%[2]s.pid
error_log = %[4]s/%[2]s-php%[1]s.log
log_level = warning
daemonize = no
emergency_restart_threshold = 10
emergency_restart_interval = 1m
process_control_timeout = 10s

%[5]s`, version, username, accountSlice(username), fpmLogDir, pool)
}

func accountFPMUnitFile(version, username string) string {
	bin := fpmBinary(version)
	conf := paths.AccountFPMConf(version, username)
	main := fmt.Sprintf("php%s-fpm.service", version)
	return fmt.Sprintf(`# Managed by AKpanel — PHP %[1]s for account %[2]s
[Unit]
Description=PHP %[1]s FPM for account %[2]s
After=network.target %[5]s
PartOf=%[5]s
ReloadPropagatedFrom=%[5]s

[Service]
Type=simple
Slice=%[3]s
ExecStartPre=%[4]s -t -y %[6]s
ExecStart=%[4]s --nodaemonize --fpm-config %[6]s
ExecReload=/bin/kill -USR2 $MAINPID
Restart=on-failure
RestartSec=2
KillMode=mixed
TimeoutStopSec=15
# The account's PHP gets its own /tmp, so files one site leaves there are not readable by
# another account's scripts.
PrivateTmp=yes

[Install]
WantedBy=multi-user.target %[5]s
`, version, username, accountSlice(username), bin, main, conf)
}

// startAccountFPM writes the account's FPM master for one version and (re)starts it.
// A pool left in the version's shared pool.d by an older panel is moved out first, since
// both would listen on the same socket.
func startAccountFPM(version, username, pool string) error {
	if fpmBinary(version) == "" {
		return fmt.Errorf("PHP %s FPM is not installed", version)
	}
	_ = os.MkdirAll(fpmLogDir, 0755)
	_ = os.MkdirAll("/run/php", 0755)
	conf := paths.AccountFPMConf(version, username)
	content := accountFPMConfig(version, username, pool)
	prev, hadPrev := os.ReadFile(conf)
	confChanged, err := writeFileIfChanged(conf, content, 0644)
	if err != nil {
		return err
	}
	if confChanged {
		if out, err := exec.Command(fpmBinary(version), "-t", "-y", conf).CombinedOutput(); err != nil {
			if hadPrev == nil {
				_ = os.WriteFile(conf, prev, 0644)
			} else {
				_ = os.Remove(conf)
			}
			return fmt.Errorf("php-fpm %s config test failed: %s", version, lastLines(string(out), 6))
		}
	}
	unit := AccountFPMUnit(version, username)
	unitChanged, err := writeFileIfChanged(accountFPMUnitPath(version, username), accountFPMUnitFile(version, username), 0644)
	if err != nil {
		return err
	}
	if unitChanged {
		_ = exec.Command("systemctl", "daemon-reload").Run()
	}

	legacy := paths.LegacyAccountPoolFile(version, username)
	migrated := false
	if _, err := os.Stat(legacy); err == nil {
		_ = os.Remove(legacy)
		_ = NewPHPManagerService().reloadMainFPM(version)
		waitForSocketGone(paths.PHPSocketForUser(version, username), 5*time.Second)
		migrated = true
	}

	_ = exec.Command("systemctl", "enable", unit).Run()
	active := exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil
	switch {
	case !active || migrated || unitChanged:
		if out, err := exec.Command("systemctl", "restart", unit).CombinedOutput(); err != nil {
			return fmt.Errorf("starting %s failed: %s %s", unit, strings.TrimSpace(string(out)), unitJournal(unit))
		}
	case confChanged:
		if err := exec.Command("systemctl", "reload", unit).Run(); err != nil {
			_ = exec.Command("systemctl", "restart", unit).Run()
		}
	}
	waitForSocket(paths.PHPSocketForUser(version, username), 10*time.Second)
	if exec.Command("systemctl", "is-active", "--quiet", unit).Run() != nil {
		return fmt.Errorf("%s is not running: %s", unit, unitJournal(unit))
	}
	return nil
}

// stopAccountFPM stops and removes one account FPM master (and an older shared pool).
func stopAccountFPM(version, username string) {
	unit := AccountFPMUnit(version, username)
	_ = exec.Command("systemctl", "disable", "--now", unit).Run()
	_ = os.Remove(accountFPMUnitPath(version, username))
	_ = os.Remove(paths.AccountFPMConf(version, username))
	if os.Remove(paths.LegacyAccountPoolFile(version, username)) == nil && paths.PHPFPMInstalled(version) {
		_ = NewPHPManagerService().reloadMainFPM(version)
	}
}

// accountFPMVersions lists the versions an account has an FPM master (or old pool) on.
func accountFPMVersions(username string) []string {
	seen := map[string]bool{}
	var out []string
	for _, pattern := range []string{paths.AccountFPMConf("*", username), paths.LegacyAccountPoolFile("*", username)} {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			v := paths.VersionFromPoolPath(m)
			if v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}

func waitForSocketGone(path string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err != nil {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	_ = os.Remove(path)
}

func unitJournal(unit string) string {
	out, _ := exec.Command("journalctl", "-u", unit, "-n", "6", "--no-pager", "-o", "cat").Output()
	return lastLines(string(out), 6)
}

// AccountResourceUsage is live usage of an account's slice.
type AccountResourceUsage struct {
	MemoryMB   int     `json:"memory_mb"`
	MemoryPeak int     `json:"memory_peak_mb"`
	CPUSeconds float64 `json:"cpu_seconds"`
	Tasks      int     `json:"tasks"`
	OOMKills   int     `json:"oom_kills"`
}

// ReadAccountResourceUsage reads the account slice's cgroup counters.
func ReadAccountResourceUsage(username string) AccountResourceUsage {
	var r AccountResourceUsage
	if !IsValidAccountUsername(username) {
		return r
	}
	dir := filepath.Join("/sys/fs/cgroup", "akpuser.slice", accountSlice(username))
	// systemd knows where the slice really is (nested under a scope inside containers).
	if out, err := exec.Command("systemctl", "show", "-P", "ControlGroup", accountSlice(username)).Output(); err == nil {
		if cg := strings.TrimSpace(string(out)); cg != "" && !strings.Contains(cg, "..") {
			dir = filepath.Join("/sys/fs/cgroup", cg)
		}
	}
	readInt := func(name string) int64 {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return 0
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		return n
	}
	r.MemoryMB = int(readInt("memory.current") / (1024 * 1024))
	r.MemoryPeak = int(readInt("memory.peak") / (1024 * 1024))
	r.Tasks = int(readInt("pids.current"))
	if b, err := os.ReadFile(filepath.Join(dir, "cpu.stat")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "usage_usec" {
				n, _ := strconv.ParseFloat(f[1], 64)
				r.CPUSeconds = n / 1e6
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.events")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "oom_kill" {
				r.OOMKills, _ = strconv.Atoi(f[1])
			}
		}
	}
	return r
}
