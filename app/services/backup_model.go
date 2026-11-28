package services

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"goravel/app/paths"
)

// ── Backups ──────────────────────────────────────────────────────────────────
//
// Root manages destinations (local disk, S3-compatible, SFTP) and server-wide jobs. A hosting
// package decides what an account may do: see/download/restore its backups (BackupAccess)
// and create its own scheduled jobs (BackupSelf) on destinations root opened to users.
//
// Every backup is ONE archive per account (<account>-<job>-<time>.tar.zst) holding the
// files, the SQL dumps, the mailboxes and the account's configuration, plus manifest.json.
// Speed comes from multi-threaded zstd, mysqldump --single-transaction --quick, low CPU/IO
// priority for the dump tools, and uploading to all destinations in parallel.

const (
	backupConfigDir  = "/etc/akpanel/backups"
	backupStateDir   = "/var/lib/akpanel/backups"
	backupStagingDir = "/var/lib/akpanel/backups/staging"
	backupDefaultDir = "/var/backups/akpanel"
	backupSecretPfx  = "backup_dest_"
)

// BackupDestination is where archives are stored. Secrets (S3 secret key, SFTP password or
// private key) live in /etc/akpanel/secrets/backup_dest_<id>, never in the JSON.
type BackupDestination struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"` // local | s3 | sftp
	Enabled    bool   `json:"enabled"`
	AllowUsers bool   `json:"allow_users"` // accounts allowed to back up may store here
	// local
	Path string `json:"path,omitempty"`
	// s3
	Endpoint  string `json:"endpoint,omitempty"` // host[:port], e.g. s3.eu-central-1.amazonaws.com
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	Insecure  bool   `json:"insecure,omitempty"` // plain http (MinIO on a LAN)
	// sftp
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	Username   string `json:"username,omitempty"`
	AuthType   string `json:"auth_type,omitempty"` // password | key
	RemotePath string `json:"remote_path,omitempty"`
	HostKey    string `json:"host_key,omitempty"` // pinned on first successful connection

	HasSecret bool   `json:"has_secret"`
	CreatedAt string `json:"created_at"`
}

// BackupContents selects what goes into an account archive.
type BackupContents struct {
	Files     bool `json:"files"`
	Databases bool `json:"databases"`
	Email     bool `json:"email"`
	Config    bool `json:"config"` // account record, sites, DNS zones, cron, FTP users, SSL
	// IncludePaths limits the files to these paths inside the home ("" / empty = whole home).
	IncludePaths []string `json:"include_paths"`
	// ExcludePatterns are glob patterns matched against home-relative paths and base names.
	ExcludePatterns []string `json:"exclude_patterns"`
	// DatabaseNames limits the dumps (empty = every database of the account).
	DatabaseNames []string `json:"database_names"`
	// SkipCaches leaves out cache/tmp/log folders and the account's own backup folder.
	SkipCaches bool `json:"skip_caches"`
}

// BackupSchedule says when a job runs (server local time).
type BackupSchedule struct {
	Frequency  string `json:"frequency"` // manual | hourly | daily | weekly | monthly
	EveryHours int    `json:"every_hours,omitempty"`
	Hour       int    `json:"hour"`
	Minute     int    `json:"minute"`
	Weekday    int    `json:"weekday"`   // 0 = Sunday
	MonthDay   int    `json:"month_day"` // 1..28
}

// BackupJob is a scheduled (or manual) backup definition.
type BackupJob struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Owner        string         `json:"owner"` // "root" or the account that created it
	Kind         string         `json:"kind"`  // accounts | panel
	AllAccounts  bool           `json:"all_accounts"`
	Accounts     []string       `json:"accounts"`
	Contents     BackupContents `json:"contents"`
	Destinations []string       `json:"destinations"`
	Schedule     BackupSchedule `json:"schedule"`
	Retention    int            `json:"retention"`   // archives kept per account and destination
	Compression  string         `json:"compression"` // fast | balanced | small
	Enabled      bool           `json:"enabled"`
	CreatedAt    string         `json:"created_at"`
	LastRunAt    string         `json:"last_run_at,omitempty"`
	LastStatus   string         `json:"last_status,omitempty"`
	NextRunAt    string         `json:"next_run_at,omitempty"`
}

// BackupRunDest is the outcome on one destination.
type BackupRunDest struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // ok | failed
	Error  string `json:"error,omitempty"`
}

// BackupRun is one execution of a job (one archive per account).
type BackupRun struct {
	ID         string   `json:"id"`
	JobID      string   `json:"job_id"`
	JobName    string   `json:"job_name"`
	Owner      string   `json:"owner"`
	Trigger    string   `json:"trigger"` // schedule | manual | restore
	Status     string   `json:"status"`  // queued | running | success | partial | failed
	Accounts   []string `json:"accounts"`
	Current    string   `json:"current,omitempty"`
	Progress   int      `json:"progress"`
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at,omitempty"`
	SizeBytes  int64    `json:"size_bytes"`
	Archives   []string `json:"archives"`
	Log        []string `json:"log"`
}

// BackupArchive is one stored archive (index entry).
type BackupArchive struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Account      string          `json:"account"` // "_panel" for panel config archives
	JobID        string          `json:"job_id"`
	JobName      string          `json:"job_name"`
	Owner        string          `json:"owner"`
	CreatedAt    string          `json:"created_at"`
	SizeBytes    int64           `json:"size_bytes"`
	Contents     BackupContents  `json:"contents"`
	Databases    []string        `json:"databases"`
	Domains      []string        `json:"domains"`
	Destinations []BackupStoreAt `json:"destinations"`
}

// BackupStoreAt is a copy of an archive on one destination.
type BackupStoreAt struct {
	DestinationID string `json:"destination_id"`
	Key           string `json:"key"`
}

// backupStore keeps the JSON state. One mutex: the files are small.
type backupStore struct {
	mu sync.Mutex
}

var backups = &backupStore{}

func (s *backupStore) read(name string, v any) {
	b, err := os.ReadFile(name)
	if err == nil {
		_ = json.Unmarshal(b, v)
	}
}

func (s *backupStore) write(name string, v any, mode os.FileMode) error {
	_ = os.MkdirAll(filepath.Dir(name), 0700)
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

func destinationsFile() string { return filepath.Join(backupConfigDir, "destinations.json") }
func jobsFile() string         { return filepath.Join(backupConfigDir, "jobs.json") }
func runsFile() string         { return filepath.Join(backupStateDir, "runs.json") }
func archivesFile() string     { return filepath.Join(backupStateDir, "archives.json") }

// ListBackupDestinations returns every destination; the built-in local one always exists.
func ListBackupDestinations() []BackupDestination {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	return loadDestinationsLocked()
}

func loadDestinationsLocked() []BackupDestination {
	var list []BackupDestination
	backups.read(destinationsFile(), &list)
	hasLocal := false
	for i := range list {
		if list[i].ID == "local" {
			hasLocal = true
		}
		list[i].HasSecret = list[i].Type != "local" && backupSecretExists(list[i].ID)
	}
	if !hasLocal {
		list = append([]BackupDestination{{
			ID: "local", Name: "This server", Type: "local", Enabled: true, AllowUsers: true,
			Path: backupDefaultDir, CreatedAt: time.Now().Format(time.RFC3339),
		}}, list...)
	}
	return list
}

func findDestination(list []BackupDestination, id string) *BackupDestination {
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

var backupIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// SaveBackupDestination creates or updates a destination; secret "" keeps the stored one.
func SaveBackupDestination(d BackupDestination, secret string) (BackupDestination, error) {
	d.Name = strings.TrimSpace(d.Name)
	d.Type = strings.TrimSpace(d.Type)
	if d.Name == "" {
		return d, fmt.Errorf("name is required")
	}
	switch d.Type {
	case "local":
		d.Path = filepath.Clean(strings.TrimSpace(d.Path))
		if d.Path == "" || d.Path == "." || !filepath.IsAbs(d.Path) {
			return d, fmt.Errorf("local destinations need an absolute path")
		}
		for _, bad := range []string{"/", "/etc", "/home", "/root", "/usr", "/var", "/proc", "/sys", "/dev", "/boot", "/bin", "/sbin", "/lib"} {
			if d.Path == bad {
				return d, fmt.Errorf("pick a dedicated folder, not %s", bad)
			}
		}
		if strings.HasPrefix(d.Path, "/home/") {
			return d, fmt.Errorf("local backups cannot live inside account homes")
		}
	case "s3":
		d.Endpoint = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(d.Endpoint), "https://"), "http://"), "/")
		if d.Endpoint == "" || d.Bucket == "" || d.AccessKey == "" {
			return d, fmt.Errorf("S3 needs an endpoint, a bucket and an access key")
		}
		d.Prefix = strings.Trim(strings.TrimSpace(d.Prefix), "/")
	case "sftp":
		if d.Host == "" || d.Username == "" {
			return d, fmt.Errorf("SFTP needs a host and a username")
		}
		if d.Port == 0 {
			d.Port = 22
		}
		if d.AuthType != "key" {
			d.AuthType = "password"
		}
		if d.RemotePath == "" {
			d.RemotePath = "akpanel-backups"
		}
	default:
		return d, fmt.Errorf("unknown destination type %q", d.Type)
	}

	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadDestinationsLocked()
	if d.ID == "" {
		d.ID = strings.ToLower(randomAlnum(10))
		d.CreatedAt = time.Now().Format(time.RFC3339)
	} else if !backupIDRe.MatchString(d.ID) {
		return d, fmt.Errorf("invalid destination id")
	}
	if d.ID == "local" && d.Type != "local" {
		return d, fmt.Errorf("the built-in destination stays local")
	}
	if secret != "" {
		if err := writeBackupSecret(d.ID, secret); err != nil {
			return d, err
		}
	}
	if d.Type != "local" && !backupSecretExists(d.ID) {
		return d, fmt.Errorf("a secret (secret key, password or private key) is required")
	}
	if old := findDestination(list, d.ID); old != nil {
		if d.HostKey == "" && old.Host == d.Host && old.Port == d.Port {
			d.HostKey = old.HostKey
		}
		if d.CreatedAt == "" {
			d.CreatedAt = old.CreatedAt
		}
		*old = d
	} else {
		list = append(list, d)
	}
	d.HasSecret = d.Type != "local" && backupSecretExists(d.ID)
	return d, backups.write(destinationsFile(), list, 0600)
}

// DeleteBackupDestination removes a destination (archives on it stay where they are).
func DeleteBackupDestination(id string) error {
	if id == "local" {
		return fmt.Errorf("the built-in local destination cannot be removed; disable it instead")
	}
	backups.mu.Lock()
	defer backups.mu.Unlock()
	for _, j := range loadJobsLocked() {
		for _, d := range j.Destinations {
			if d == id {
				return fmt.Errorf("job %q still uses this destination", j.Name)
			}
		}
	}
	list := loadDestinationsLocked()
	out := list[:0]
	for _, d := range list {
		if d.ID != id {
			out = append(out, d)
		}
	}
	_ = os.Remove(backupSecretPath(id))
	return backups.write(destinationsFile(), out, 0600)
}

func backupSecretPath(id string) string {
	return filepath.Join(paths.EtcAKpanelSecrets, backupSecretPfx+id)
}

func backupSecretExists(id string) bool {
	info, err := os.Stat(backupSecretPath(id))
	return err == nil && info.Size() > 0
}

func writeBackupSecret(id, secret string) error {
	_ = os.MkdirAll(paths.EtcAKpanelSecrets, 0700)
	return os.WriteFile(backupSecretPath(id), []byte(secret), 0600)
}

func readBackupSecret(id string) string {
	b, _ := os.ReadFile(backupSecretPath(id))
	return string(b)
}

// ── jobs ─────────────────────────────────────────────────────────────────────

// ListBackupJobs returns all jobs, or only those owned by owner when owner != "".
func ListBackupJobs(owner string) []BackupJob {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	var out []BackupJob
	for _, j := range loadJobsLocked() {
		if owner == "" || j.Owner == owner {
			out = append(out, j)
		}
	}
	return out
}

func loadJobsLocked() []BackupJob {
	var list []BackupJob
	backups.read(jobsFile(), &list)
	return list
}

func getBackupJob(id string) *BackupJob {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	for _, j := range loadJobsLocked() {
		if j.ID == id {
			jj := j
			return &jj
		}
	}
	return nil
}

// SaveBackupJob validates and stores a job. owner is "root" or the account saving it; the
// package limits of an account are enforced here, not in the UI.
func SaveBackupJob(j BackupJob, owner string) (BackupJob, error) {
	j.Name = strings.TrimSpace(j.Name)
	if j.Name == "" {
		return j, fmt.Errorf("name is required")
	}
	if j.Kind != "panel" {
		j.Kind = "accounts"
	}
	switch j.Compression {
	case "fast", "balanced", "small":
	default:
		j.Compression = "fast"
	}
	if err := normalizeSchedule(&j.Schedule); err != nil {
		return j, err
	}
	if j.Retention <= 0 {
		j.Retention = 7
	}
	if j.Retention > 365 {
		j.Retention = 365
	}
	if j.Kind == "accounts" && !j.Contents.Files && !j.Contents.Databases && !j.Contents.Email && !j.Contents.Config {
		return j, fmt.Errorf("pick at least one thing to back up")
	}
	j.Contents.IncludePaths = cleanRelPaths(j.Contents.IncludePaths)
	j.Contents.ExcludePatterns = cleanList(j.Contents.ExcludePatterns)
	j.Contents.DatabaseNames = cleanList(j.Contents.DatabaseNames)
	if len(j.Destinations) == 0 {
		return j, fmt.Errorf("pick at least one destination")
	}

	dests := ListBackupDestinations()
	for _, id := range j.Destinations {
		d := findDestination(dests, id)
		if d == nil {
			return j, fmt.Errorf("unknown destination %q", id)
		}
		if owner != "root" && !d.AllowUsers {
			return j, fmt.Errorf("destination %q is not available to accounts", d.Name)
		}
	}

	if owner == "root" {
		if j.Kind == "accounts" && !j.AllAccounts && len(j.Accounts) == 0 {
			return j, fmt.Errorf("pick the accounts to back up")
		}
		for _, a := range j.Accounts {
			if !IsValidAccountUsername(a) {
				return j, fmt.Errorf("invalid account %q", a)
			}
		}
	} else {
		// An account backs up itself only, within its package.
		perm := BackupPermissionsFor(owner)
		if !perm.SelfJobs {
			return j, fmt.Errorf("your hosting plan does not include your own backup jobs")
		}
		j.Kind, j.AllAccounts, j.Accounts = "accounts", false, []string{owner}
		if j.Schedule.Frequency == "hourly" && !perm.Hourly {
			return j, fmt.Errorf("hourly backups are not included in your plan")
		}
		if j.Retention > perm.MaxKeep {
			j.Retention = perm.MaxKeep
		}
		for _, db := range j.Contents.DatabaseNames {
			if !strings.HasPrefix(db, owner+"_") {
				return j, fmt.Errorf("database %s does not belong to your account", db)
			}
		}
	}

	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadJobsLocked()
	if j.ID == "" {
		if owner != "root" {
			n := 0
			for _, x := range list {
				if x.Owner == owner {
					n++
				}
			}
			if n >= BackupPermissionsFor(owner).MaxJobs {
				return j, fmt.Errorf("your plan allows %d backup jobs", BackupPermissionsFor(owner).MaxJobs)
			}
		}
		j.ID = strings.ToLower(randomAlnum(10))
		j.Owner = owner
		j.CreatedAt = time.Now().Format(time.RFC3339)
		list = append(list, j)
	} else {
		found := false
		for i := range list {
			if list[i].ID == j.ID {
				if owner != "root" && list[i].Owner != owner {
					return j, fmt.Errorf("job not found")
				}
				j.Owner, j.CreatedAt = list[i].Owner, list[i].CreatedAt
				j.LastRunAt, j.LastStatus = list[i].LastRunAt, list[i].LastStatus
				list[i] = j
				found = true
			}
		}
		if !found {
			return j, fmt.Errorf("job not found")
		}
	}
	if next := nextBackupRun(j.Schedule, time.Now()); !next.IsZero() && j.Enabled {
		j.NextRunAt = next.Format(time.RFC3339)
	} else {
		j.NextRunAt = ""
	}
	for i := range list {
		if list[i].ID == j.ID {
			list[i].NextRunAt = j.NextRunAt
		}
	}
	return j, backups.write(jobsFile(), list, 0600)
}

// DeleteBackupJob removes a job; owner "root" may delete any.
func DeleteBackupJob(id, owner string) error {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadJobsLocked()
	out := list[:0]
	found := false
	for _, j := range list {
		if j.ID == id && (owner == "root" || j.Owner == owner) {
			found = true
			continue
		}
		out = append(out, j)
	}
	if !found {
		return fmt.Errorf("job not found")
	}
	return backups.write(jobsFile(), out, 0600)
}

func updateJobAfterRun(id, status string) {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadJobsLocked()
	for i := range list {
		if list[i].ID == id {
			list[i].LastRunAt = time.Now().Format(time.RFC3339)
			list[i].LastStatus = status
			if next := nextBackupRun(list[i].Schedule, time.Now()); !next.IsZero() && list[i].Enabled {
				list[i].NextRunAt = next.Format(time.RFC3339)
			} else {
				list[i].NextRunAt = ""
			}
		}
	}
	_ = backups.write(jobsFile(), list, 0600)
}

func normalizeSchedule(s *BackupSchedule) error {
	switch s.Frequency {
	case "manual", "daily", "weekly", "monthly":
	case "hourly":
		if s.EveryHours <= 0 {
			s.EveryHours = 1
		}
		if s.EveryHours > 12 {
			s.EveryHours = 12
		}
	case "":
		s.Frequency = "daily"
	default:
		return fmt.Errorf("unknown frequency %q", s.Frequency)
	}
	if s.Hour < 0 || s.Hour > 23 || s.Minute < 0 || s.Minute > 59 {
		return fmt.Errorf("invalid time")
	}
	if s.Weekday < 0 || s.Weekday > 6 {
		s.Weekday = 0
	}
	if s.MonthDay < 1 || s.MonthDay > 28 {
		s.MonthDay = 1
	}
	return nil
}

// nextBackupRun returns the first run time strictly after now (zero for manual jobs).
func nextBackupRun(s BackupSchedule, now time.Time) time.Time {
	at := func(d time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), s.Hour, s.Minute, 0, 0, now.Location())
	}
	switch s.Frequency {
	case "hourly":
		every := s.EveryHours
		if every <= 0 {
			every = 1
		}
		t := time.Date(now.Year(), now.Month(), now.Day(), 0, s.Minute, 0, 0, now.Location())
		for !t.After(now) {
			t = t.Add(time.Duration(every) * time.Hour)
		}
		return t
	case "daily":
		t := at(now)
		if !t.After(now) {
			t = at(now.AddDate(0, 0, 1))
		}
		return t
	case "weekly":
		for i := 0; i < 8; i++ {
			d := now.AddDate(0, 0, i)
			if int(d.Weekday()) == s.Weekday && at(d).After(now) {
				return at(d)
			}
		}
	case "monthly":
		for i := 0; i < 3; i++ {
			m := time.Date(now.Year(), now.Month()+time.Month(i), s.MonthDay, s.Hour, s.Minute, 0, 0, now.Location())
			if m.After(now) {
				return m
			}
		}
	}
	return time.Time{}
}

func cleanList(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// cleanRelPaths keeps home-relative paths without "..".
func cleanRelPaths(in []string) []string {
	var out []string
	for _, p := range cleanList(in) {
		p = strings.Trim(filepath.Clean("/"+p), "/")
		if p == "" || p == "." {
			return nil // whole home
		}
		if !strings.Contains(p, "..") {
			out = append(out, p)
		}
	}
	return out
}

// ── runs & archive index ─────────────────────────────────────────────────────

const maxStoredRuns = 300

func loadRuns() []BackupRun {
	var list []BackupRun
	backups.read(runsFile(), &list)
	return list
}

// ListBackupRuns returns the newest runs first; owner/account filter when set.
func ListBackupRuns(owner, account string, limit int) []BackupRun {
	backups.mu.Lock()
	list := loadRuns()
	backups.mu.Unlock()
	var out []BackupRun
	for i := len(list) - 1; i >= 0; i-- {
		r := list[i]
		if owner != "" && r.Owner != owner && !contains(r.Accounts, account) {
			continue
		}
		if account != "" && !contains(r.Accounts, account) {
			continue
		}
		out = append(out, r)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// GetBackupRun returns one run.
func GetBackupRun(id string) *BackupRun {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	for _, r := range loadRuns() {
		if r.ID == id {
			rr := r
			return &rr
		}
	}
	return nil
}

func saveRun(r *BackupRun) {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadRuns()
	replaced := false
	for i := range list {
		if list[i].ID == r.ID {
			list[i] = *r
			replaced = true
		}
	}
	if !replaced {
		list = append(list, *r)
	}
	if len(list) > maxStoredRuns {
		list = list[len(list)-maxStoredRuns:]
	}
	_ = backups.write(runsFile(), list, 0600)
}

func loadArchivesLocked() []BackupArchive {
	var list []BackupArchive
	backups.read(archivesFile(), &list)
	return list
}

// ListBackupArchives returns archives newest first, optionally for one account.
func ListBackupArchives(account string) []BackupArchive {
	backups.mu.Lock()
	list := loadArchivesLocked()
	backups.mu.Unlock()
	var out []BackupArchive
	for _, a := range list {
		if account == "" || a.Account == account {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// GetBackupArchive returns one archive from the index.
func GetBackupArchive(id string) *BackupArchive {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	for _, a := range loadArchivesLocked() {
		if a.ID == id {
			aa := a
			return &aa
		}
	}
	return nil
}

func addArchive(a BackupArchive) {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadArchivesLocked()
	list = append(list, a)
	_ = backups.write(archivesFile(), list, 0600)
}

func removeArchiveCopies(id string, destIDs map[string]bool) {
	backups.mu.Lock()
	defer backups.mu.Unlock()
	list := loadArchivesLocked()
	out := list[:0]
	for _, a := range list {
		if a.ID == id {
			var keep []BackupStoreAt
			for _, s := range a.Destinations {
				if !destIDs[s.DestinationID] {
					keep = append(keep, s)
				}
			}
			if len(keep) == 0 {
				continue
			}
			a.Destinations = keep
		}
		out = append(out, a)
	}
	_ = backups.write(archivesFile(), out, 0600)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ── package permissions ──────────────────────────────────────────────────────

// BackupPermissions is what an account's hosting package allows.
type BackupPermissions struct {
	Access   bool `json:"access"`    // see, download and restore its backups
	SelfJobs bool `json:"self_jobs"` // create and run its own backup jobs
	Hourly   bool `json:"hourly"`
	MaxJobs  int  `json:"max_jobs"`
	MaxKeep  int  `json:"max_keep"`
}

// BackupPermissionsFor resolves the account's package (no package = access only).
func BackupPermissionsFor(username string) BackupPermissions {
	p := BackupPermissions{Access: true, MaxJobs: 0, MaxKeep: 7}
	acc, err := NewUserAccountService().GetUser(username)
	if err != nil || acc == nil {
		return BackupPermissions{}
	}
	if acc.PackageID == "" {
		return p
	}
	pkg, err := NewPackagesService().GetPackage(acc.PackageID)
	if err != nil || pkg == nil {
		return p
	}
	p.Access = pkg.BackupAccess
	p.SelfJobs = pkg.BackupAccess && pkg.BackupSelf
	p.Hourly = pkg.BackupHourly
	p.MaxJobs = pkg.BackupMaxJobs
	if p.MaxJobs <= 0 {
		p.MaxJobs = 3
	}
	p.MaxKeep = pkg.BackupMaxKeep
	if p.MaxKeep <= 0 {
		p.MaxKeep = 7
	}
	if !p.SelfJobs {
		p.MaxJobs = 0
	}
	return p
}
