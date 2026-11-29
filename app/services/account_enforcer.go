package services

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"goravel/app/models"
	"goravel/app/paths"
)

// Limit enforcement. Every few minutes the panel measures each account — disk (home, mail
// and databases), inodes and this month's web traffic — stores the numbers on the account
// and suspends accounts that are over a limit. A limit suspension lifts itself once usage is
// back under (files deleted, plan upgraded, new month); an admin suspension never does.
//
// While suspended by a limit the owner can still sign in to the client portal to read,
// download and delete things, but nothing that adds data (see ClientWriteAllowed).

const enforceInterval = 3 * time.Minute

// limitKinds are the suspension kinds the enforcer owns.
var limitKinds = map[string]bool{"quota": true, "inodes": true, "bandwidth": true}

var (
	enforceMu      sync.Mutex
	enforcerOnce   sync.Once
	bandwidthMu    sync.Mutex
	bandwidthState = "/var/lib/akpanel/bandwidth.json"
)

// StartAccountEnforcer runs the measuring loop in the background (once per process).
func StartAccountEnforcer() {
	enforcerOnce.Do(func() {
		go func() {
			time.Sleep(45 * time.Second)
			for {
				EnforceAllAccounts()
				time.Sleep(enforceInterval)
			}
		}()
	})
}

// AccountUsage is what one measurement found.
type AccountUsage struct {
	DiskMB    int
	Inodes    int
	TrafficMB int
}

// EnforceAllAccounts measures every account and applies limit suspensions. Overlapping
// calls are skipped.
func EnforceAllAccounts() {
	if !enforceMu.TryLock() {
		return
	}
	defer enforceMu.Unlock()
	traffic := collectBandwidth()
	dbSizes := databaseSizesMB()
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		if !IsValidAccountUsername(u.Username) {
			continue
		}
		usage := measureAccount(u, dbSizes)
		usage.TrafficMB = int(traffic[u.Username] / (1024 * 1024))
		recordUsageAndEnforce(u.Username, usage)
	}
}

// EnforceAccount re-evaluates one account against its stored usage (no new measurement);
// used right after its limits change.
func EnforceAccount(username string) {
	u, err := NewUserAccountService().GetUser(username)
	if err != nil || u == nil {
		return
	}
	recordUsageAndEnforce(username, AccountUsage{DiskMB: u.DiskUsedMB, Inodes: u.InodesUsed, TrafficMB: u.BandwidthUsedMB})
}

// RemeasureAccount measures one account now and enforces (after deletes in the portal).
func RemeasureAccount(username string) {
	u, err := NewUserAccountService().GetUser(username)
	if err != nil || u == nil {
		return
	}
	usage := measureAccount(*u, databaseSizesMB())
	usage.TrafficMB = u.BandwidthUsedMB
	recordUsageAndEnforce(username, usage)
}

// LimitExceeded returns which limit the usage is over ("" when none) and a reason line.
func LimitExceeded(u UserAccount, usage AccountUsage) (kind, reason string) {
	switch {
	case u.DiskQuotaMB > 0 && usage.DiskMB >= u.DiskQuotaMB:
		return "quota", fmt.Sprintf("Disk quota reached (%d of %d MB used)", usage.DiskMB, u.DiskQuotaMB)
	case u.InodesLimit > 0 && usage.Inodes >= u.InodesLimit:
		return "inodes", fmt.Sprintf("File count limit reached (%d of %d files)", usage.Inodes, u.InodesLimit)
	case u.BandwidthLimitMB > 0 && usage.TrafficMB >= u.BandwidthLimitMB:
		return "bandwidth", fmt.Sprintf("Monthly bandwidth used up (%d of %d MB)", usage.TrafficMB, u.BandwidthLimitMB)
	}
	return "", ""
}

func recordUsageAndEnforce(username string, usage AccountUsage) {
	svc := NewUserAccountService()
	var before, after UserAccount
	_ = svc.UpdateRecord(username, func(u *UserAccount) {
		before = *u
		u.DiskUsedMB, u.InodesUsed, u.BandwidthUsedMB = usage.DiskMB, usage.Inodes, usage.TrafficMB
		u.UsageCheckedAt = time.Now().Format(time.RFC3339)
		after = *u
	})
	if after.Username == "" {
		return
	}
	kind, reason := LimitExceeded(after, usage)
	suspended := strings.EqualFold(before.Status, "suspended")
	byLimit := suspended && limitKinds[before.SuspendKind]
	switch {
	case kind != "" && !suspended:
		_ = svc.suspend(username, kind, reason)
	case kind != "" && byLimit && (kind != before.SuspendKind || reason != before.SuspendedReason):
		_ = svc.UpdateRecord(username, func(u *UserAccount) { u.SuspendKind, u.SuspendedReason = kind, reason })
		if a, err := svc.GetUser(username); err == nil {
			RefreshAccountHold(*a)
		}
	case kind == "" && byLimit:
		_ = svc.UnsuspendUser(username)
	}
}

// measureAccount totals the account's home directory, its mailboxes and its databases.
func measureAccount(u UserAccount, dbSizes map[string]float64) AccountUsage {
	home := strings.TrimSpace(u.HomeDir)
	if home == "" {
		home = paths.UserHome(u.Username)
	}
	bytes, inodes := treeUsage(home)
	for _, d := range accountDomains(u.Username) {
		b, n := treeUsage(filepath.Join("/var/vmail", d))
		bytes += b
		inodes += n
	}
	mb := float64(bytes) / (1024 * 1024)
	prefix := u.Username + "_"
	for db, size := range dbSizes {
		if strings.HasPrefix(db, prefix) {
			mb += size
		}
	}
	return AccountUsage{DiskMB: int(mb + 0.5), Inodes: inodes}
}

// treeUsage returns allocated bytes and inode count under root (hard links counted once).
func treeUsage(root string) (int64, int) {
	if root == "" || root == "/" {
		return 0, 0
	}
	var total int64
	count := 0
	seen := map[uint64]bool{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if st.Nlink > 1 && !d.IsDir() {
			if seen[st.Ino] {
				return nil
			}
			seen[st.Ino] = true
		}
		count++
		total += st.Blocks * 512
		return nil
	})
	return total, count
}

// databaseSizesMB returns the size of every MySQL schema in MB.
func databaseSizesMB() map[string]float64 {
	out := map[string]float64{}
	rows, err := mysqlRootQuery("SELECT table_schema, COALESCE(SUM(data_length+index_length),0) FROM information_schema.tables GROUP BY table_schema")
	if err != nil {
		return out
	}
	for _, r := range rows {
		parts := strings.SplitN(r, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		n, _ := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		out[parts[0]] = n / (1024 * 1024)
	}
	return out
}

// ── Bandwidth ────────────────────────────────────────────────────────────────────────────
//
// Traffic is the response bytes in each site's nginx access log (combined format), read
// incrementally: the state file remembers how far every log was read (by inode, so a
// rotated log starts over) and the running total per account for the current month.

type bandwidthFile struct {
	Month   string                  `json:"month"`
	Users   map[string]int64        `json:"users"`
	Offsets map[string]logReadState `json:"offsets"`
}

type logReadState struct {
	Inode  uint64 `json:"inode"`
	Offset int64  `json:"offset"`
}

// combinedBytes picks $body_bytes_sent out of a combined-format line: `"REQ" STATUS BYTES`.
var combinedBytes = regexp.MustCompile(`" \d{3} (\d+) `)

func collectBandwidth() map[string]int64 {
	bandwidthMu.Lock()
	defer bandwidthMu.Unlock()
	month := time.Now().Format("2006-01")
	st := bandwidthFile{Users: map[string]int64{}, Offsets: map[string]logReadState{}}
	if b, err := os.ReadFile(bandwidthState); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Users == nil || st.Month != month {
		st.Users = map[string]int64{}
	}
	if st.Offsets == nil {
		st.Offsets = map[string]logReadState{}
	}
	st.Month = month

	owners := map[string]string{} // domain → account
	if o := panelOrm(); o != nil {
		var rows []models.Website
		if o.Query().Find(&rows) == nil {
			for _, r := range rows {
				if IsValidAccountUsername(r.OwnerUsername) {
					owners[r.Domain] = r.OwnerUsername
				}
			}
		}
	}
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		if u.MainDomain != "" {
			owners[u.MainDomain] = u.Username
		}
	}
	for domain, owner := range owners {
		logPath := filepath.Join("/var/log/nginx", domain+".access.log")
		n, next := readLogBytes(logPath, st.Offsets[logPath])
		st.Offsets[logPath] = next
		st.Users[owner] += n
	}
	_ = os.MkdirAll(filepath.Dir(bandwidthState), 0755)
	if b, err := json.Marshal(st); err == nil {
		_ = os.WriteFile(bandwidthState, b, 0600)
	}
	return st.Users
}

// readLogBytes sums response bytes logged since the last read.
func readLogBytes(path string, prev logReadState) (int64, logReadState) {
	f, err := os.Open(path)
	if err != nil {
		return 0, prev
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, prev
	}
	var ino uint64
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		ino = st.Ino
	}
	offset := prev.Offset
	if prev.Inode != ino || offset > info.Size() {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0, logReadState{Inode: ino}
	}
	var total int64
	r := bufio.NewReaderSize(f, 256*1024)
	read := offset
	for {
		line, err := r.ReadString('\n')
		if err != nil { // partial last line: read it next time
			break
		}
		read += int64(len(line))
		if m := combinedBytes.FindStringSubmatch(line); m != nil {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				total += n
			}
		}
	}
	return total, logReadState{Inode: ino, Offset: read}
}

// ── Client portal while suspended by a limit ────────────────────────────────────────────

// clientCleanupPaths are the portal actions that free space or only read; everything else
// that writes is refused while the account is over a limit.
var clientCleanupPaths = map[string]bool{
	"/api/client/auth/logout":             true,
	"/api/client/files/delete":            true,
	"/api/client/files/rename":            true,
	"/api/client/files/move":              true,
	"/api/client/files/grep":              true,
	"/api/client/files/permissions":       true,
	"/api/client/files/chmod":             true,
	"/api/client/databases/delete":        true,
	"/api/client/databases/users/delete":  true,
	"/api/client/emails/delete":           true,
	"/api/client/ftp/delete":              true,
	"/api/client/cron/delete":             true,
	"/api/client/backups/archives/delete": true,
	"/api/client/backups/jobs/delete":     true,
	"/api/client/websites/delete":         true,
	"/api/client/dns/delete":              true,
	"/api/client/account/recheck":         true,
}

// ClientWriteAllowed reports whether a client portal request may run for this account.
// Admin-suspended accounts cannot sign in at all, so this only matters for limit holds.
func ClientWriteAllowed(u *UserAccount, method, path string) (bool, string) {
	if u == nil || !strings.EqualFold(u.Status, "suspended") || !limitKinds[u.SuspendKind] {
		return true, ""
	}
	if method == "GET" || method == "HEAD" || clientCleanupPaths[path] {
		return true, ""
	}
	return false, u.SuspendedReason + ". Your sites are paused and nothing new can be added until usage is back under the limit — delete files, mail or databases, or ask your host for a bigger plan."
}
