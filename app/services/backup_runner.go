package services

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// One backup or restore runs at a time: archives are I/O heavy and the server keeps serving
// sites while they run. Everything else waits in the queue.

type backupTask struct {
	runID   string
	job     *BackupJob
	restore *BackupRestoreRequest
	account string
}

var (
	backupQueue     = make(chan backupTask, 200)
	backupSchedOnce sync.Once
	backupActive    sync.Map // jobID -> runID while queued or running
)

// StartBackupScheduler starts the worker and the schedule loop (once per process).
func StartBackupScheduler() {
	backupSchedOnce.Do(func() {
		markInterruptedRuns()
		go backupWorker()
		go func() {
			time.Sleep(20 * time.Second)
			for {
				runDueBackupJobs(time.Now())
				time.Sleep(30 * time.Second)
			}
		}()
	})
}

func markInterruptedRuns() {
	for _, r := range ListBackupRuns("", "", 0) {
		if r.Status == "running" || r.Status == "queued" {
			r.Status = "failed"
			r.Log = append(r.Log, "Interrupted: the panel restarted while this was running.")
			r.FinishedAt = time.Now().Format(time.RFC3339)
			rr := r
			saveRun(&rr)
		}
	}
}

func runDueBackupJobs(now time.Time) {
	for _, j := range ListBackupJobs("") {
		if !j.Enabled || j.Schedule.Frequency == "manual" || j.NextRunAt == "" {
			continue
		}
		next, err := time.Parse(time.RFC3339, j.NextRunAt)
		if err != nil || next.After(now) {
			continue
		}
		if _, err := StartBackupJob(j.ID, "schedule", ""); err != nil {
			log.Printf("[AKpanel] backup job %s: %v", j.Name, err)
		}
		updateJobAfterRun(j.ID, "queued") // moves NextRunAt forward right away
	}
}

// StartBackupJob queues a job. by is the account starting it ("" = root/scheduler); an
// account may only start its own jobs.
func StartBackupJob(jobID, trigger, by string) (string, error) {
	job := getBackupJob(jobID)
	if job == nil || (by != "" && job.Owner != by) {
		return "", fmt.Errorf("job not found")
	}
	if by != "" && !BackupPermissionsFor(by).SelfJobs {
		return "", fmt.Errorf("your hosting plan does not include your own backups")
	}
	if v, busy := backupActive.Load(job.ID); busy {
		return v.(string), fmt.Errorf("this job is already queued or running")
	}
	accounts := resolveJobAccounts(job)
	if job.Kind == "accounts" && len(accounts) == 0 {
		return "", fmt.Errorf("the job has no accounts to back up")
	}
	run := &BackupRun{
		ID: strings.ToLower(randomAlnum(12)), JobID: job.ID, JobName: job.Name, Owner: job.Owner,
		Trigger: trigger, Status: "queued", Accounts: accounts, StartedAt: time.Now().Format(time.RFC3339),
	}
	saveRun(run)
	backupActive.Store(job.ID, run.ID)
	select {
	case backupQueue <- backupTask{runID: run.ID, job: job}:
	default:
		backupActive.Delete(job.ID)
		return "", fmt.Errorf("the backup queue is full")
	}
	return run.ID, nil
}

func resolveJobAccounts(job *BackupJob) []string {
	if job.Kind == "panel" {
		return []string{"_panel"}
	}
	if !job.AllAccounts {
		var out []string
		for _, a := range job.Accounts {
			if acc, err := NewUserAccountService().GetUser(a); err == nil && acc != nil {
				out = append(out, a)
			}
		}
		return out
	}
	var out []string
	for _, u := range NewUserAccountService().ListUsers() {
		if IsValidAccountUsername(u.Username) {
			out = append(out, u.Username)
		}
	}
	sort.Strings(out)
	return out
}

func backupWorker() {
	for t := range backupQueue {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[AKpanel] backup worker panic: %v", r)
					if run := GetBackupRun(t.runID); run != nil {
						run.Status, run.FinishedAt = "failed", time.Now().Format(time.RFC3339)
						run.Log = append(run.Log, fmt.Sprintf("internal error: %v", r))
						saveRun(run)
					}
				}
				if t.job != nil {
					backupActive.Delete(t.job.ID)
				}
			}()
			if t.restore != nil {
				executeRestore(t.runID, t.account, *t.restore)
			} else {
				executeBackupRun(t.runID, t.job)
			}
		}()
	}
}

// runLogger appends to the run and persists it (throttled).
type runLogger struct {
	run  *BackupRun
	last time.Time
}

func (l *runLogger) log(msg string) {
	l.run.Log = append(l.run.Log, time.Now().Format("15:04:05")+"  "+msg)
	if len(l.run.Log) > 500 {
		l.run.Log = l.run.Log[len(l.run.Log)-500:]
	}
	if time.Since(l.last) > time.Second {
		l.last = time.Now()
		saveRun(l.run)
	}
}

func freeBytes(dir string) uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return st.Bavail * uint64(st.Bsize)
}

func executeBackupRun(runID string, job *BackupJob) {
	run := GetBackupRun(runID)
	if run == nil {
		return
	}
	lg := &runLogger{run: run}
	run.Status = "running"
	saveRun(run)
	lg.log(fmt.Sprintf("Backup \"%s\" started (%d account(s))", job.Name, len(run.Accounts)))

	_ = os.MkdirAll(backupStagingDir, 0700)
	dests := ListBackupDestinations()
	var targets []BackupDestination
	for _, id := range job.Destinations {
		if d := findDestination(dests, id); d != nil && d.Enabled {
			targets = append(targets, *d)
		}
	}
	finish := func(status string) {
		run.Status, run.FinishedAt, run.Current = status, time.Now().Format(time.RFC3339), ""
		run.Progress = 100
		lg.log("Finished: " + status)
		saveRun(run)
		updateJobAfterRun(job.ID, status)
		if (status == "failed" || status == "partial") && job.Owner == "root" {
			tail := run.Log
			if len(tail) > 15 {
				tail = tail[len(tail)-15:]
			}
			Notify("backup_failed", map[bool]string{true: SevCritical, false: SevWarning}[status == "failed"],
				fmt.Sprintf("Backup \"%s\" %s", job.Name, map[bool]string{true: "failed", false: "finished with errors"}[status == "failed"]),
				"Last lines of its log:\n\n"+strings.Join(tail, "\n"))
		}
	}
	if len(targets) == 0 {
		lg.log("No enabled destination for this job.")
		finish("failed")
		return
	}
	if free := freeBytes(backupStagingDir); free > 0 && free < 512<<20 {
		lg.log(fmt.Sprintf("Only %d MB free in %s — not enough to stage an archive.", free>>20, backupStagingDir))
		finish("failed")
		return
	}

	okCount, failCount := 0, 0
	for i, account := range run.Accounts {
		run.Current = account
		run.Progress = i * 100 / len(run.Accounts)
		saveRun(run)
		stamp := time.Now().Format("20060102-150405")
		name := fmt.Sprintf("%s-%s-%s.tar.zst", account, job.ID, stamp)
		staged := filepath.Join(backupStagingDir, name)
		started := time.Now()

		var m *BackupManifest
		var err error
		if job.Kind == "panel" {
			m, err = buildPanelArchive(*job, staged, lg.log)
		} else {
			m, err = buildAccountArchive(account, *job, staged, lg.log)
		}
		if err != nil {
			lg.log(fmt.Sprintf("%s: FAILED — %v", account, err))
			failCount++
			continue
		}
		info, _ := os.Stat(staged)
		size := int64(0)
		if info != nil {
			size = info.Size()
		}
		for _, w := range m.Warnings {
			lg.log(account + ": warning: " + w)
		}
		lg.log(fmt.Sprintf("%s: archive ready, %s in %s (%d files)", account, humanBytes(size), time.Since(started).Round(time.Second), m.Files))

		key := account + "/" + name
		stored := uploadToAll(targets, key, staged, lg)
		_ = os.Remove(staged)
		if len(stored) == 0 {
			failCount++
			continue
		}
		if len(stored) < len(targets) {
			failCount++ // partially stored counts against a clean run
		} else {
			okCount++
		}
		run.SizeBytes += size
		run.Archives = append(run.Archives, name)
		addArchive(BackupArchive{
			ID: strings.ToLower(randomAlnum(14)), Name: name, Account: account, JobID: job.ID, JobName: job.Name,
			Owner: job.Owner, CreatedAt: time.Now().Format(time.RFC3339), SizeBytes: size, Contents: job.Contents,
			Databases: m.Databases, Domains: m.Domains, Destinations: stored,
		})
		applyRetention(job, account, lg)
	}
	switch {
	case failCount == 0:
		finish("success")
	case okCount == 0 && len(run.Archives) == 0:
		finish("failed")
	default:
		finish("partial")
	}
}

// uploadToAll copies the staged archive to every destination in parallel.
func uploadToAll(targets []BackupDestination, key, staged string, lg *runLogger) []BackupStoreAt {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var stored []BackupStoreAt
	for _, d := range targets {
		wg.Add(1)
		go func(d BackupDestination) {
			defer wg.Done()
			start := time.Now()
			err := withDriver(d, func(drv backupDriver) error {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
				defer cancel()
				return drv.Put(ctx, key, staged)
			})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				lg.log(fmt.Sprintf("  → %s: FAILED — %v", d.Name, err))
				return
			}
			lg.log(fmt.Sprintf("  → %s: stored (%s)", d.Name, time.Since(start).Round(time.Second)))
			stored = append(stored, BackupStoreAt{DestinationID: d.ID, Key: key})
		}(d)
	}
	wg.Wait()
	return stored
}

func withDriver(d BackupDestination, fn func(backupDriver) error) error {
	drv, err := openBackupDriver(d)
	if err != nil {
		return err
	}
	defer drv.Close()
	return fn(drv)
}

// applyRetention keeps the newest job.Retention archives of (job, account) per destination.
func applyRetention(job *BackupJob, account string, lg *runLogger) {
	keep := job.Retention
	if keep <= 0 {
		return
	}
	var mine []BackupArchive
	for _, a := range ListBackupArchives(account) {
		if a.JobID == job.ID {
			mine = append(mine, a) // newest first
		}
	}
	dests := ListBackupDestinations()
	count := map[string]int{}
	for _, a := range mine {
		drop := map[string]bool{}
		for _, s := range a.Destinations {
			count[s.DestinationID]++
			if count[s.DestinationID] <= keep {
				continue
			}
			d := findDestination(dests, s.DestinationID)
			if d == nil {
				drop[s.DestinationID] = true
				continue
			}
			err := withDriver(*d, func(drv backupDriver) error {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				return drv.Delete(ctx, s.Key)
			})
			if err != nil {
				lg.log(fmt.Sprintf("  retention: could not delete %s on %s: %v", a.Name, d.Name, err))
				continue
			}
			drop[s.DestinationID] = true
			lg.log(fmt.Sprintf("  retention: removed %s from %s", a.Name, d.Name))
		}
		if len(drop) > 0 {
			removeArchiveCopies(a.ID, drop)
		}
	}
}

// DeleteBackupArchive removes every stored copy of an archive. by "" = root.
func DeleteBackupArchive(id, by string) error {
	a := GetBackupArchive(id)
	if a == nil {
		return fmt.Errorf("archive not found")
	}
	if by != "" && (a.Account != by || a.Owner != by) {
		return fmt.Errorf("only archives from your own backup jobs can be deleted")
	}
	dests := ListBackupDestinations()
	drop := map[string]bool{}
	var errs []string
	for _, s := range a.Destinations {
		d := findDestination(dests, s.DestinationID)
		if d == nil {
			drop[s.DestinationID] = true
			continue
		}
		err := withDriver(*d, func(drv backupDriver) error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			return drv.Delete(ctx, s.Key)
		})
		if err != nil {
			errs = append(errs, d.Name+": "+err.Error())
			continue
		}
		drop[s.DestinationID] = true
	}
	removeArchiveCopies(id, drop)
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// OpenBackupArchive opens the first reachable copy (local copies first).
func OpenBackupArchive(a *BackupArchive) (io.ReadCloser, error) {
	dests := ListBackupDestinations()
	copies := append([]BackupStoreAt{}, a.Destinations...)
	sort.SliceStable(copies, func(i, j int) bool {
		di, dj := findDestination(dests, copies[i].DestinationID), findDestination(dests, copies[j].DestinationID)
		return di != nil && di.Type == "local" && (dj == nil || dj.Type != "local")
	})
	var lastErr error = fmt.Errorf("no stored copy is reachable")
	for _, s := range copies {
		d := findDestination(dests, s.DestinationID)
		if d == nil {
			continue
		}
		drv, err := openBackupDriver(*d)
		if err != nil {
			lastErr = err
			continue
		}
		rc, err := drv.Open(context.Background(), s.Key)
		if err != nil {
			drv.Close()
			lastErr = err
			continue
		}
		if _, isSFTP := drv.(*sftpDriver); isSFTP {
			return rc, nil // closes the connection itself
		}
		return &closeBoth{rc: rc, drv: drv}, nil
	}
	return nil, lastErr
}

type closeBoth struct {
	rc  io.ReadCloser
	drv backupDriver
}

func (c *closeBoth) Read(p []byte) (int, error) { return c.rc.Read(p) }
func (c *closeBoth) Close() error {
	err := c.rc.Close()
	c.drv.Close()
	return err
}

// StartBackupRestore queues a restore. by "" = root; an account may restore only its own
// archives and only when its package allows backup access.
func StartBackupRestore(req BackupRestoreRequest, by string) (string, error) {
	a := GetBackupArchive(req.ArchiveID)
	if a == nil {
		return "", fmt.Errorf("archive not found")
	}
	if a.Account == "_panel" {
		return "", fmt.Errorf("panel configuration archives are restored by hand (download and extract)")
	}
	if by != "" {
		if a.Account != by {
			return "", fmt.Errorf("archive not found")
		}
		if !BackupPermissionsFor(by).Access {
			return "", fmt.Errorf("your hosting plan does not include backup restores")
		}
	}
	if !req.Files && !req.Email && len(req.Databases) == 0 {
		return "", fmt.Errorf("pick what to restore")
	}
	for _, db := range req.Databases {
		if !contains(a.Databases, db) {
			return "", fmt.Errorf("database %s is not in this archive", db)
		}
	}
	owner := "root"
	if by != "" {
		owner = by
	}
	run := &BackupRun{
		ID: strings.ToLower(randomAlnum(12)), JobID: "", JobName: "Restore " + a.Name, Owner: owner,
		Trigger: "restore", Status: "queued", Accounts: []string{a.Account}, StartedAt: time.Now().Format(time.RFC3339),
	}
	saveRun(run)
	r := req
	select {
	case backupQueue <- backupTask{runID: run.ID, restore: &r, account: a.Account}:
	default:
		return "", fmt.Errorf("the backup queue is full")
	}
	return run.ID, nil
}

func executeRestore(runID, account string, req BackupRestoreRequest) {
	run := GetBackupRun(runID)
	if run == nil {
		return
	}
	lg := &runLogger{run: run}
	run.Status = "running"
	saveRun(run)
	finish := func(status string) {
		run.Status, run.FinishedAt, run.Progress = status, time.Now().Format(time.RFC3339), 100
		lg.log("Finished: " + status)
		saveRun(run)
	}
	a := GetBackupArchive(req.ArchiveID)
	if a == nil {
		lg.log("archive not found")
		finish("failed")
		return
	}
	src, err := OpenBackupArchive(a)
	if err != nil {
		lg.log("cannot open the archive: " + err.Error())
		finish("failed")
		return
	}
	defer src.Close()
	lg.log("Restoring from " + a.Name)
	st, err := restoreArchive(src, account, req, lg.log)
	lg.log(fmt.Sprintf("Files restored: %d, kept existing: %d, databases: %d, mail files: %d", st.files, st.skipped, st.dbs, st.mails))
	if err != nil {
		lg.log("FAILED — " + err.Error())
		finish("failed")
		return
	}
	finish("success")
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// BackupOverview sums up the state for the admin dashboard.
type BackupOverview struct {
	Jobs          int    `json:"jobs"`
	EnabledJobs   int    `json:"enabled_jobs"`
	Archives      int    `json:"archives"`
	TotalBytes    int64  `json:"total_bytes"`
	LastSuccessAt string `json:"last_success_at"`
	FailedLast24h int    `json:"failed_last_24h"`
	NextRunAt     string `json:"next_run_at"`
	Running       string `json:"running,omitempty"`
}

func GetBackupOverview() BackupOverview {
	var o BackupOverview
	for _, j := range ListBackupJobs("") {
		o.Jobs++
		if j.Enabled {
			o.EnabledJobs++
			if j.NextRunAt != "" && (o.NextRunAt == "" || j.NextRunAt < o.NextRunAt) {
				o.NextRunAt = j.NextRunAt
			}
		}
	}
	for _, a := range ListBackupArchives("") {
		o.Archives++
		o.TotalBytes += a.SizeBytes
	}
	day := time.Now().Add(-24 * time.Hour).Format(time.RFC3339)
	for _, r := range ListBackupRuns("", "", 0) {
		if r.Status == "success" && r.FinishedAt > o.LastSuccessAt {
			o.LastSuccessAt = r.FinishedAt
		}
		if r.Status == "failed" && r.StartedAt > day {
			o.FailedLast24h++
		}
		if r.Status == "running" {
			o.Running = r.JobName
		}
	}
	return o
}
