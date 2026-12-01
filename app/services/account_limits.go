package services

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"goravel/app/paths"
)

// Account resource limits.
//
// The hosting package sets every limit. An account can override any single one of them:
//
//	 0 = follow the package (the default)
//	-1 = unlimited for this account
//	>0 = this account's own value
//
// Package values use 0 for unlimited. The resolved values are stored on the account record
// (DiskQuotaMB, MemoryMB, ...; 0 = unlimited there too) so every reader sees the same number,
// and ApplyAccountLimits pushes them to the system: the cgroup slice (RAM, CPU, processes,
// I/O), the PHP-FPM pool, ulimits and, where the filesystem has quotas on, a hard disk quota.

// LimitOverrides are an account's own values; see the package comment for 0 and -1.
type LimitOverrides struct {
	DiskQuotaMB    int `json:"disk_quota_mb"`
	BandwidthMB    int `json:"bandwidth_mb"`
	Inodes         int `json:"inodes"`
	MemoryMB       int `json:"memory_mb"`   // RAM for all the account's processes
	CPUPercent     int `json:"cpu_percent"` // 100 = one full CPU core
	IOMBps         int `json:"io_mbps"`     // disk read and write, each
	MaxProcesses   int `json:"max_processes"`
	OpenFiles      int `json:"open_files"`
	PHPMemoryMB    int `json:"php_memory_mb"` // PHP memory_limit per request
	MaxPHPChildren int `json:"max_php_children"`
	MaxDomains     int `json:"max_domains"`
	MaxDatabases   int `json:"max_databases"`
	MaxEmails      int `json:"max_emails"`
	MaxFTP         int `json:"max_ftp"`
	// Outgoing mail recipients an hour (mail guard): 0 = package / server default.
	MailPerHour int `json:"mail_per_hour"`
}

// EffectiveLimits are the values in force for an account (0 = unlimited).
type EffectiveLimits LimitOverrides

// Validate rejects override values that cannot mean anything.
func (o LimitOverrides) Validate() error {
	check := func(name string, v int) error {
		if v < -1 {
			return fmt.Errorf("%s: use 0 for the package value, -1 for unlimited or a positive number", name)
		}
		return nil
	}
	for name, v := range map[string]int{
		"disk quota": o.DiskQuotaMB, "bandwidth": o.BandwidthMB, "inodes": o.Inodes, "memory": o.MemoryMB,
		"CPU": o.CPUPercent, "disk I/O": o.IOMBps, "processes": o.MaxProcesses, "open files": o.OpenFiles,
		"PHP memory": o.PHPMemoryMB, "domains": o.MaxDomains, "databases": o.MaxDatabases,
		"mailboxes": o.MaxEmails, "FTP accounts": o.MaxFTP, "outgoing mail per hour": o.MailPerHour,
	} {
		if err := check(name, v); err != nil {
			return err
		}
	}
	if o.MaxPHPChildren < 0 {
		return fmt.Errorf("PHP workers cannot be unlimited; use 0 for the package value or a number")
	}
	if o.MemoryMB > 0 && o.MemoryMB < 64 {
		return fmt.Errorf("account memory must be at least 64 MB")
	}
	if o.CPUPercent > 0 && o.CPUPercent < 5 {
		return fmt.Errorf("CPU must be at least 5%%")
	}
	return nil
}

// resolveLimit applies an override to a package value (both as documented above).
func resolveLimit(override, pkg int) int {
	switch {
	case override > 0:
		return override
	case override < 0:
		return 0
	case pkg < 0:
		return 0
	default:
		return pkg
	}
}

// PackageLimits are the limits a package gives an account with no overrides.
func PackageLimits(p *HostingPackage) EffectiveLimits {
	if p == nil {
		return EffectiveLimits{PHPMemoryMB: 256, MaxPHPChildren: 5, MaxProcesses: 40, OpenFiles: 1024, MailPerHour: packageMailPerHour(nil)}
	}
	return EffectiveLimits{
		DiskQuotaMB: p.DiskQuotaMB, BandwidthMB: p.BandwidthMB, Inodes: p.MaxInodes,
		MemoryMB: p.MemoryMB, CPUPercent: p.CPUPercent, IOMBps: p.IOMBps,
		MaxProcesses: p.Nproc, OpenFiles: p.Nofile,
		PHPMemoryMB: p.EffectiveRAMLimitMB(), MaxPHPChildren: p.EffectiveMaxPHPChildren(),
		MaxDomains: p.MaxDomains, MaxDatabases: p.MySQLDatabases, MaxEmails: p.EmailAccounts, MaxFTP: p.FTPAccounts,
		MailPerHour: packageMailPerHour(p),
	}
}

// packageMailPerHour is a package's outgoing mail limit with the server default filled in
// (packages store 0 for "server default" and -1 for "no limit").
func packageMailPerHour(p *HostingPackage) int {
	switch {
	case p != nil && p.HourlyEmails > 0:
		return p.HourlyEmails
	case p != nil && p.HourlyEmails < 0:
		return 0
	}
	return readMailGuardSettings().AccountPerHour
}

// ResolveAccountLimits returns the limits in force for an account.
func ResolveAccountLimits(u *UserAccount) EffectiveLimits {
	var pkg *HostingPackage
	if u != nil && u.PackageID != "" {
		pkg, _ = NewPackagesService().GetPackage(u.PackageID)
	}
	base := PackageLimits(pkg)
	if u == nil {
		return base
	}
	o := u.Overrides
	l := EffectiveLimits{
		DiskQuotaMB:    resolveLimit(o.DiskQuotaMB, base.DiskQuotaMB),
		BandwidthMB:    resolveLimit(o.BandwidthMB, base.BandwidthMB),
		Inodes:         resolveLimit(o.Inodes, base.Inodes),
		MemoryMB:       resolveLimit(o.MemoryMB, base.MemoryMB),
		CPUPercent:     resolveLimit(o.CPUPercent, base.CPUPercent),
		IOMBps:         resolveLimit(o.IOMBps, base.IOMBps),
		MaxProcesses:   resolveLimit(o.MaxProcesses, base.MaxProcesses),
		OpenFiles:      resolveLimit(o.OpenFiles, base.OpenFiles),
		PHPMemoryMB:    resolveLimit(o.PHPMemoryMB, base.PHPMemoryMB),
		MaxPHPChildren: resolveLimit(o.MaxPHPChildren, base.MaxPHPChildren),
		MaxDomains:     resolveLimit(o.MaxDomains, base.MaxDomains),
		MaxDatabases:   resolveLimit(o.MaxDatabases, base.MaxDatabases),
		MaxEmails:      resolveLimit(o.MaxEmails, base.MaxEmails),
		MaxFTP:         resolveLimit(o.MaxFTP, base.MaxFTP),
		MailPerHour:    resolveLimit(o.MailPerHour, base.MailPerHour),
	}
	if l.MaxPHPChildren <= 0 {
		l.MaxPHPChildren = 5
	}
	// One request can never use more memory than the whole account has.
	if l.MemoryMB > 0 && (l.PHPMemoryMB == 0 || l.PHPMemoryMB > l.MemoryMB) {
		l.PHPMemoryMB = l.MemoryMB
	}
	return l
}

// storeEffectiveLimits copies resolved limits onto the account record.
func storeEffectiveLimits(u *UserAccount, l EffectiveLimits) {
	u.DiskQuotaMB = l.DiskQuotaMB
	u.BandwidthLimitMB = l.BandwidthMB
	u.InodesLimit = l.Inodes
	u.MemoryMB = l.MemoryMB
	u.CPUPercent = l.CPUPercent
	u.IOMBps = l.IOMBps
	u.MaxProcesses = l.MaxProcesses
	u.OpenFilesLimit = l.OpenFiles
	u.RAMLimitMB = l.PHPMemoryMB
	u.MaxPHPChildren = l.MaxPHPChildren
	u.MaxDomains = l.MaxDomains
	u.MaxDatabases = l.MaxDatabases
	u.MaxEmails = l.MaxEmails
	u.MaxFTP = l.MaxFTP
}

// ApplyAccountLimits resolves an account's limits, stores them on its record and applies
// them to the system. Safe to call any time (package edit, override change, boot).
func ApplyAccountLimits(username string) error {
	if !IsValidAccountUsername(username) {
		return fmt.Errorf("invalid account")
	}
	users := NewUserAccountService()
	var acc UserAccount
	err := users.UpdateRecord(username, func(u *UserAccount) {
		storeEffectiveLimits(u, ResolveAccountLimits(u))
		acc = *u
	})
	if err != nil {
		return err
	}
	var errs []string
	writeUlimits(acc)
	if err := ApplyAccountResources(acc); err != nil {
		errs = append(errs, err.Error())
	}
	applyFilesystemQuota(acc)
	if _, err := os.Stat(paths.UserHome(acc.Username)); err == nil {
		home, children, mem := accountPoolCaps(&acc)
		if err := NewPHPManagerService().WriteUserFPMPool(acc.Username, acc.PHPVersion, home, children, mem); err != nil {
			errs = append(errs, err.Error())
		}
	}
	EnforceAccount(acc.Username)
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// ApplyPackageLimits re-applies limits to every account on a package (after it was edited).
func ApplyPackageLimits(packageID string) {
	for _, u := range NewUserAccountService().ListUsers() {
		if u.PackageID == packageID {
			_ = ApplyAccountLimits(u.Username)
		}
	}
}

// writeUlimits writes the account's process and open-file limits for login sessions.
func writeUlimits(u UserAccount) {
	path := fmt.Sprintf("/etc/security/limits.d/akpanel-%s.conf", u.Username)
	legacy := fmt.Sprintf("/etc/security/limits.d/%s.conf", u.Username)
	_ = os.Remove(legacy)
	var b strings.Builder
	b.WriteString("# Managed by AKpanel — account limits\n")
	if u.MaxProcesses > 0 {
		fmt.Fprintf(&b, "%[1]s soft nproc %[2]d\n%[1]s hard nproc %[2]d\n", u.Username, u.MaxProcesses)
	}
	if u.OpenFilesLimit > 0 {
		fmt.Fprintf(&b, "%[1]s soft nofile %[2]d\n%[1]s hard nofile %[2]d\n", u.Username, u.OpenFilesLimit)
	}
	_ = os.MkdirAll("/etc/security/limits.d", 0755)
	_ = os.WriteFile(path, []byte(b.String()), 0644)
}

// applyFilesystemQuota sets a hard block/inode quota where the filesystem has user quotas
// switched on (setquota -a covers every such filesystem). Without quotas the panel still
// enforces the limit by suspending the account (see EnforceAccount).
func applyFilesystemQuota(u UserAccount) {
	if _, err := exec.LookPath("setquota"); err != nil {
		return
	}
	blocks := u.DiskQuotaMB * 1024
	_ = exec.Command("setquota", "-u", u.Username,
		fmt.Sprint(blocks), fmt.Sprint(blocks), fmt.Sprint(u.InodesLimit), fmt.Sprint(u.InodesLimit), "-a").Run()
}

// CountLimitError is returned when creating something would go over the plan.
type CountLimitError struct {
	What  string
	Limit int
}

func (e *CountLimitError) Error() string {
	return fmt.Sprintf("your plan allows %d %s — delete one or ask your host for a bigger plan", e.Limit, e.What)
}

// CheckCountLimit fails when the account already has `current` items and its plan allows no
// more. kind: domains | databases | emails | ftp.
func CheckCountLimit(username, kind string, current int) error {
	u, err := NewUserAccountService().GetUser(username)
	if err != nil || u == nil {
		return nil
	}
	l := ResolveAccountLimits(u)
	limit, what := 0, kind
	switch kind {
	case "domains":
		limit, what = l.MaxDomains, "domains"
	case "databases":
		limit, what = l.MaxDatabases, "databases"
	case "emails":
		limit, what = l.MaxEmails, "mailboxes"
	case "ftp":
		limit, what = l.MaxFTP, "FTP accounts"
	}
	if limit > 0 && current >= limit {
		return &CountLimitError{What: what, Limit: limit}
	}
	return nil
}

// AccountFreeMB returns how many MB the account may still add under its disk quota (from
// the last measurement) and whether it has a quota at all.
func AccountFreeMB(username string) (int, bool) {
	u, err := NewUserAccountService().GetUser(username)
	if err != nil || u == nil {
		return 0, false
	}
	quota := ResolveAccountLimits(u).DiskQuotaMB
	if quota <= 0 {
		return 0, false
	}
	free := quota - u.DiskUsedMB
	if free < 0 {
		free = 0
	}
	return free, true
}
