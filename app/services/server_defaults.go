package services

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Defaults the installer turns on once the panel is in place (akpanel --server-defaults):
// brute-force protection, automatic security updates and disk quotas. The same code runs
// from the panel's own buttons, so there is one version of each configuration.

// ServerDefaultsReport separates what failed from what this server cannot do.
type ServerDefaultsReport struct {
	Failures []string
	Notes    []string
}

// SetupServerDefaults is safe to run again: what the administrator turned off stays off.
func SetupServerDefaults() ServerDefaultsReport {
	var r ServerDefaultsReport
	if !turnedOffFail2ban() {
		if err := InstallFail2ban(); err != nil {
			r.Failures = append(r.Failures, "Brute-force protection (fail2ban): "+err.Error())
		} else {
			GetFTPService().EnsureBruteForceProtection()
			if !waitFail2ban(15 * time.Second) {
				r.Failures = append(r.Failures, "Brute-force protection (fail2ban) does not stay running (journalctl -u fail2ban)")
			}
		}
	}
	if !turnedOffAutoUpdates() {
		if err := SetAutoSecurityUpdates(true); err != nil {
			r.Failures = append(r.Failures, "Automatic security updates: "+err.Error())
		}
	}
	reason, err := EnableDiskQuota()
	switch {
	case err != nil:
		r.Failures = append(r.Failures, "Disk quotas: "+err.Error())
	case reason != "":
		r.Notes = append(r.Notes, "Disk quotas are off: "+reason+". Accounts over their plan are still suspended by the panel.")
	}
	return r
}

// turnedOffFail2ban: AKpanel configured it before and the service has been disabled since.
func turnedOffFail2ban() bool {
	if _, err := os.Stat(f2bLocal); err != nil {
		return false
	}
	out, _ := exec.Command("systemctl", "is-enabled", "fail2ban").Output()
	s := strings.TrimSpace(string(out))
	return s == "disabled" || s == "masked"
}

func turnedOffAutoUpdates() bool {
	b, err := os.ReadFile(autoUpgradesConf)
	return err == nil && strings.Contains(string(b), "Managed by AKpanel") &&
		strings.Contains(string(b), `Unattended-Upgrade "0"`)
}

// waitFail2ban waits for the server to answer: systemctl reports success before jails load.
func waitFail2ban(d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if exec.Command("fail2ban-client", "ping").Run() == nil {
			return true
		}
	}
	return false
}

// ── MariaDB sizing ───────────────────────────────────────────────────────────

// mariaDBConf sizes MariaDB for the server's memory, leaving most of it to PHP, mail and the
// page cache. Steps rather than a formula: the kernel's MemTotal moves by a few MB between
// boots and must not cause a restart. install.sh carries the same table (mariadb_conf).
func mariaDBConf(ramMB int) string {
	pool, conns, tables := 192, 80, 400
	switch {
	case ramMB >= 56000:
		pool, conns, tables = 16384, 500, 4000
	case ramMB >= 28000:
		pool, conns, tables = 8192, 400, 4000
	case ramMB >= 14000:
		pool, conns, tables = 4096, 300, 2000
	case ramMB >= 7000:
		pool, conns, tables = 2048, 200, 2000
	case ramMB >= 3500:
		pool, conns, tables = 768, 150, 1000
	case ramMB >= 1700:
		pool, conns, tables = 256, 100, 400
	}
	return fmt.Sprintf(`# Managed by AKpanel, sized for this server's memory. Edits are overwritten: put your own
# settings in 99-zzz-custom.cnf in this folder.
[mysqld]
bind-address = 127.0.0.1
skip-name-resolve
innodb_file_per_table = 1
innodb_buffer_pool_size = %dM
innodb_flush_log_at_trx_commit = 2
max_connections = %d
table_open_cache = %d
performance_schema = OFF
skip-log-bin
`, pool, conns, tables)
}

func totalRAMMB() int {
	b, _ := os.ReadFile("/proc/meminfo")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "MemTotal:" {
			kb, _ := strconv.Atoi(f[1])
			return kb / 1024
		}
	}
	return 0
}

// ── Disk quotas ──────────────────────────────────────────────────────────────

const quotaOptions = "usrjquota=aquota.user,jqfmt=vfsv1"

type mountInfo struct{ target, fstype, options string }

func homeMount() (mountInfo, error) {
	out, err := exec.Command("findmnt", "-nro", "TARGET,FSTYPE,OPTIONS", "-T", "/home").Output()
	f := strings.Fields(strings.SplitN(string(out), "\n", 2)[0])
	if err != nil || len(f) < 3 {
		return mountInfo{}, fmt.Errorf("the filesystem of /home could not be determined")
	}
	return mountInfo{f[0], f[1], f[2]}, nil
}

func quotaIsOn(target string) bool {
	// quotaon -p exits 1 when quotas are on, so only the text counts.
	cmd := exec.Command("quotaon", "-pu", target)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, _ := cmd.CombinedOutput()
	return strings.Contains(string(out), "is on")
}

// EnableDiskQuota turns on user quotas on the filesystem that holds /home, so a full account
// cannot write any more, and applies every plan. A non-empty reason means this server cannot
// have quotas, which is not a failure.
func EnableDiskQuota() (reason string, err error) {
	m, err := homeMount()
	if err != nil {
		return "", err
	}
	if exec.Command("systemd-detect-virt", "--container", "--quiet").Run() == nil {
		return "the server is a container and its disk belongs to the host", nil
	}
	switch m.fstype {
	case "ext4", "ext3":
	case "xfs":
		if !strings.Contains(","+m.options+",", ",usrquota,") {
			return fmt.Sprintf("%s is XFS, which needs the mount option uquota at boot (rootflags=uquota on the kernel command line when it is /)", m.target), nil
		}
	default:
		return fmt.Sprintf("%s is %s, which has no user quotas", m.target, m.fstype), nil
	}
	if _, lookErr := exec.LookPath("setquota"); lookErr != nil {
		if err := aptInstall(func(string) {}, "quota"); err != nil {
			return "", err
		}
	}
	if !quotaIsOn(m.target) {
		if !loadQuotaModule() {
			return "the kernel has no quota support (module quota_v2)", nil
		}
		// Live first: fstab changes only after the kernel has accepted the options.
		for _, c := range [][]string{
			{"mount", "-o", "remount," + quotaOptions, m.target},
			{"quotacheck", "-ucm", m.target},
			{"quotaon", "-u", m.target},
		} {
			if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
				return "", fmt.Errorf("%s: %s", c[0], lastLine(string(out)))
			}
		}
		if !quotaIsOn(m.target) {
			return "", fmt.Errorf("quotas did not turn on for %s", m.target)
		}
	}
	if m.fstype != "xfs" {
		if err := persistQuotaOptions(m.target); err != nil {
			return "", err
		}
	}
	applyAllFilesystemQuotas()
	return "", nil
}

// loadQuotaModule loads the quota format. Ubuntu's cloud kernels keep it in a separate
// package that belongs to one kernel version.
func loadQuotaModule() bool {
	if exec.Command("modprobe", "quota_v2").Run() == nil {
		return true
	}
	rel, err := exec.Command("uname", "-r").Output()
	if err != nil {
		return false
	}
	// Old package lists no longer name the running kernel after an update.
	_ = exec.Command("apt-get", "update").Run()
	if aptInstall(func(string) {}, "linux-modules-extra-"+strings.TrimSpace(string(rel))) != nil {
		return false
	}
	return exec.Command("modprobe", "quota_v2").Run() == nil
}

// addQuotaOptions returns fstab with the quota options on target's line, or false when there
// is no such line. Everything else stays byte for byte.
func addQuotaOptions(fstab, target string) (string, bool) {
	lines := strings.Split(fstab, "\n")
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) < 4 || strings.HasPrefix(f[0], "#") || f[1] != target {
			continue
		}
		for _, o := range strings.Split(f[3], ",") {
			if o == "usrquota" || o == "quota" || strings.HasPrefix(o, "usrjquota=") {
				return fstab, true
			}
		}
		f[3] += "," + quotaOptions
		lines[i] = strings.Join(f, "\t")
		return strings.Join(lines, "\n"), true
	}
	return fstab, false
}

func persistQuotaOptions(target string) error {
	const path = "/etc/fstab"
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	body, found := addQuotaOptions(string(old), target)
	if !found {
		return fmt.Errorf("on now, but %s has no line in /etc/fstab, so they turn off at the next restart", target)
	}
	if body == string(old) {
		return nil
	}
	if err := os.WriteFile("/etc/fstab.akpanel.bak", old, 0644); err != nil {
		return err
	}
	// Renamed into place: a half-written fstab would keep the server from starting.
	tmp := path + ".akpanel.new"
	if err := os.WriteFile(tmp, []byte(body), 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	return nil
}

func applyAllFilesystemQuotas() {
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		applyFilesystemQuota(u)
	}
}

// KeepDiskQuotaOn runs when the panel starts: a kernel update on Ubuntu leaves the quota
// module behind, and quotas would stay off without a word.
func KeepDiskQuotaOn() {
	b, err := os.ReadFile("/etc/fstab")
	if err != nil || !strings.Contains(string(b), quotaOptions) {
		return
	}
	m, err := homeMount()
	if err != nil || quotaIsOn(m.target) {
		return
	}
	if reason, err := EnableDiskQuota(); err != nil || reason != "" {
		fmt.Printf("disk quotas are off: %s %v\n", reason, err)
	}
}
