package services

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"goravel/app/services/tasks"
)

// Self-update of the panel from its GitHub releases.
//
// The panel looks for a new release every few hours and on demand. Installing one runs in
// two halves:
//
//  1. Inside the panel (a background task the administrator watches): fetch the release,
//     download the bundle for this server's architecture, check it against the release's
//     checksums.txt, unpack it next to the install, check the new binary runs, and keep a
//     copy of everything it is about to replace.
//  2. A detached installer (the current binary run with --apply-update, outside the
//     akpanel service so restarting the service does not kill it) swaps in the binary and
//     the frontend, restarts the service and checks the panel answers again. If it does
//     not, it puts the previous binary and frontend back and restarts again.
//
// The installer writes its progress to a log file; the panel that comes up afterwards (the
// new one, or the previous one after a rollback) copies it into the task and closes it.
// Database migrations run when the new panel starts (main.go).

const (
	updateSettingsPath = "/etc/akpanel/update.json"
	updateStatePath    = "/etc/akpanel/update_state.json"
	updateWorkDir      = "/var/lib/akpanel/update"
	updateDefaultAPI   = "https://api.github.com/repos/prefnex/AKpanel"
	updateBinPath      = "/usr/local/bin/akpanel"
	updateAppDir       = "/opt/akpanel"
	updateCheckEvery   = 5 * time.Minute
	updateMaxBundle    = 400 << 20
	updateTaskKind     = "panel_update"
)

// UpdateSettings is how the panel handles new releases.
type UpdateSettings struct {
	Mode        string `json:"mode"`         // auto | notify | off
	WindowStart string `json:"window_start"` // "HH:MM" (server time); empty = any time
	WindowEnd   string `json:"window_end"`
	// Primary of a cluster: after updating itself automatically, update the other servers too.
	IncludeNodes bool `json:"include_nodes"`
}

// ReleaseInfo is a published release.
type ReleaseInfo struct {
	Tag         string         `json:"tag"`
	Name        string         `json:"name"`
	Notes       string         `json:"notes"`
	PublishedAt string         `json:"published_at"`
	URL         string         `json:"url"`
	Assets      []releaseAsset `json:"assets,omitempty"`
}

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

// UpdateResult is how the last install ended.
type UpdateResult struct {
	TaskID   string `json:"task_id"`
	From     string `json:"from"`
	Tag      string `json:"tag"`
	Status   string `json:"status"` // ok | rolled_back | failed
	Error    string `json:"error,omitempty"`
	Finished int64  `json:"finished"`
}

type pendingUpdate struct {
	TaskID     string `json:"task_id"`
	From       string `json:"from"`
	To         string `json:"to"`
	LogPath    string `json:"log_path"`
	ResultPath string `json:"result_path"`
	LogOffset  int64  `json:"log_offset"`
	Started    int64  `json:"started"`
	RollNodes  bool   `json:"roll_nodes"` // auto mode on a primary: update the nodes afterwards
}

type updateState struct {
	CheckedAt  int64          `json:"checked_at"`
	CheckError string         `json:"check_error,omitempty"`
	Latest     *ReleaseInfo   `json:"latest,omitempty"`
	Pending    *pendingUpdate `json:"pending,omitempty"`
	Last       *UpdateResult  `json:"last,omitempty"`
	Rollout    string         `json:"rollout_task,omitempty"` // last cluster rollout task
	ETag       string         `json:"etag,omitempty"`         // of the last "latest release" answer
	Notified   string         `json:"notified,omitempty"`     // release the administrator was told about
}

// UpdateStatus is what the updates page shows.
type UpdateStatus struct {
	Current    string               `json:"current"`
	DevBuild   bool                 `json:"dev_build"`
	Latest     *ReleaseInfo         `json:"latest,omitempty"`
	Available  bool                 `json:"available"`
	CheckedAt  int64                `json:"checked_at"`
	CheckError string               `json:"check_error,omitempty"`
	Settings   UpdateSettings       `json:"settings"`
	Busy       bool                 `json:"busy"`
	TaskID     string               `json:"task_id,omitempty"` // install in progress
	Last       *UpdateResult        `json:"last,omitempty"`
	Role       string               `json:"role"`
	Rollout    string               `json:"rollout_task,omitempty"`
	Nodes      []ClusterNodeVersion `json:"nodes,omitempty"`
}

// ClusterNodeVersion is a cluster server's running version (primary only).
type ClusterNodeVersion struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Version  string `json:"version"`
	Database bool   `json:"database"` // a database server of a high-availability group
}

var (
	updateMu      sync.Mutex
	updateBusy    string // task id of an install in its first half
	updateStateMu sync.Mutex
)

// ── Settings and state ───────────────────────────────────────────────────────

func GetUpdateSettings() UpdateSettings {
	s := UpdateSettings{Mode: "notify"}
	if b, err := os.ReadFile(updateSettingsPath); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Mode != "auto" && s.Mode != "off" {
		s.Mode = "notify"
	}
	return s
}

var hhmmRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func SaveUpdateSettings(s UpdateSettings) error {
	if s.Mode != "auto" && s.Mode != "notify" && s.Mode != "off" {
		return fmt.Errorf("mode must be auto, notify or off")
	}
	s.WindowStart, s.WindowEnd = strings.TrimSpace(s.WindowStart), strings.TrimSpace(s.WindowEnd)
	if (s.WindowStart == "") != (s.WindowEnd == "") {
		return fmt.Errorf("set both ends of the maintenance window, or neither")
	}
	if s.WindowStart != "" && (!hhmmRe.MatchString(s.WindowStart) || !hhmmRe.MatchString(s.WindowEnd) || s.WindowStart == s.WindowEnd) {
		return fmt.Errorf("the maintenance window is two different times as HH:MM")
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	_ = os.MkdirAll(filepath.Dir(updateSettingsPath), 0755)
	return writeFileAtomic(updateSettingsPath, b, 0600)
}

func readUpdateState() updateState {
	var st updateState
	if b, err := os.ReadFile(updateStatePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func changeUpdateState(fn func(*updateState)) {
	updateStateMu.Lock()
	defer updateStateMu.Unlock()
	st := readUpdateState()
	fn(&st)
	b, _ := json.MarshalIndent(st, "", "  ")
	_ = os.MkdirAll(filepath.Dir(updateStatePath), 0755)
	_ = writeFileAtomic(updateStatePath, b, 0600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// inUpdateWindow reports whether now is inside the HH:MM–HH:MM window (wrapping midnight).
func inUpdateWindow(s UpdateSettings, now time.Time) bool {
	if s.WindowStart == "" || s.WindowEnd == "" {
		return true
	}
	cur := now.Format("15:04")
	if s.WindowStart < s.WindowEnd {
		return cur >= s.WindowStart && cur < s.WindowEnd
	}
	return cur >= s.WindowStart || cur < s.WindowEnd
}

// ── Versions ─────────────────────────────────────────────────────────────────

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

// compareReleaseTags orders two release tags; ok is false when either is not a version.
func compareReleaseTags(a, b string) (cmp int, ok bool) {
	ma, mb := semverRe.FindStringSubmatch(strings.TrimSpace(a)), semverRe.FindStringSubmatch(strings.TrimSpace(b))
	if ma == nil || mb == nil {
		return 0, false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	// A pre-release sorts before its release.
	switch {
	case ma[4] == mb[4]:
		return 0, true
	case ma[4] == "":
		return 1, true
	case mb[4] == "":
		return -1, true
	case ma[4] < mb[4]:
		return -1, true
	default:
		return 1, true
	}
}

func isDevBuild(v string) bool { return semverRe.FindStringSubmatch(v) == nil }

// updateAvailable reports whether tag is newer than the running version.
func updateAvailable(current, tag string) bool {
	c, ok := compareReleaseTags(tag, current)
	return ok && c > 0
}

// ── Releases ─────────────────────────────────────────────────────────────────

// updateAPIBase is the releases API of the repository. AKPANEL_UPDATE_API points a test
// server at a local mirror.
func updateAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("AKPANEL_UPDATE_API")), "/"); v != "" {
		return v
	}
	return updateDefaultAPI
}

var updateHTTP = &http.Client{Timeout: 30 * time.Second}

func fetchRelease(tag string) (*ReleaseInfo, error) {
	url := updateAPIBase() + "/releases/latest"
	if tag != "" {
		if !semverRe.MatchString(tag) {
			return nil, fmt.Errorf("%q is not a release tag", tag)
		}
		url = updateAPIBase() + "/releases/tags/" + tag
	}
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AKpanel-updater")
	st := readUpdateState()
	// Checked every few minutes: ask "changed since?" (a 304 does not count against GitHub's
	// rate limit for unauthenticated clients).
	if tag == "" && st.ETag != "" && st.Latest != nil {
		req.Header.Set("If-None-Match", st.ETag)
	}
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("release server: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && tag == "" && st.Latest != nil {
		return st.Latest, nil
	}
	if tag == "" {
		if et := resp.Header.Get("ETag"); et != "" && resp.StatusCode == 200 {
			defer changeUpdateState(func(st *updateState) { st.ETag = et })
		}
	}
	if resp.StatusCode == 404 {
		return nil, fmt.Errorf("no published release %s", tag)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("release server answered %s", resp.Status)
	}
	var gh struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		HTMLURL     string `json:"html_url"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&gh); err != nil {
		return nil, fmt.Errorf("release server: %v", err)
	}
	if gh.Draft || !semverRe.MatchString(gh.TagName) {
		return nil, fmt.Errorf("release %q is not installable", gh.TagName)
	}
	r := &ReleaseInfo{Tag: gh.TagName, Name: gh.Name, Notes: gh.Body, PublishedAt: gh.PublishedAt, URL: gh.HTMLURL}
	for _, a := range gh.Assets {
		r.Assets = append(r.Assets, releaseAsset{Name: a.Name, URL: a.URL, Size: a.Size})
	}
	return r, nil
}

func (r *ReleaseInfo) asset(name string) *releaseAsset {
	for i := range r.Assets {
		if r.Assets[i].Name == name {
			return &r.Assets[i]
		}
	}
	return nil
}

// bundleName is the release asset for this server (same naming as install.sh).
func bundleName(tag string) string {
	return fmt.Sprintf("akpanel_%s_linux_%s.tar.gz", tag, runtime.GOARCH)
}

// CheckForPanelUpdate asks the release server for the latest release now.
func CheckForPanelUpdate() (*ReleaseInfo, error) {
	r, err := fetchRelease("")
	changeUpdateState(func(st *updateState) {
		st.CheckedAt = time.Now().Unix()
		if err != nil {
			st.CheckError = err.Error()
			return
		}
		st.CheckError = ""
		st.Latest = r
	})
	return r, err
}

// GetUpdateStatus is the updates page.
func GetUpdateStatus() UpdateStatus {
	st := readUpdateState()
	cfg := GetClusterConfig()
	out := UpdateStatus{Current: PanelVersion, DevBuild: isDevBuild(PanelVersion), Latest: st.Latest, CheckedAt: st.CheckedAt,
		CheckError: st.CheckError, Settings: GetUpdateSettings(), Last: st.Last, Role: cfg.Role, Rollout: st.Rollout}
	if st.Latest != nil {
		out.Available = updateAvailable(PanelVersion, st.Latest.Tag)
		out.Latest = &ReleaseInfo{Tag: st.Latest.Tag, Name: st.Latest.Name, Notes: st.Latest.Notes, PublishedAt: st.Latest.PublishedAt, URL: st.Latest.URL}
	}
	if id := currentUpdateTask(); id != "" {
		out.Busy, out.TaskID = true, id
	}
	if cfg.Role == "primary" {
		out.Nodes = clusterNodeVersions()
	}
	return out
}

// currentUpdateTask is the task of an install under way, if any.
func currentUpdateTask() string {
	updateMu.Lock()
	busy := updateBusy
	updateMu.Unlock()
	if busy != "" {
		return busy
	}
	if p := readUpdateState().Pending; p != nil && time.Since(time.Unix(p.Started, 0)) < 20*time.Minute {
		return p.TaskID
	}
	return ""
}

// ── Install, first half ──────────────────────────────────────────────────────

// StartPanelUpdate installs the release tag ("" = the latest) in the background, started
// by the administrator.
func StartPanelUpdate(tag string, rollNodes bool) (string, error) {
	return startPanelUpdate(tag, rollNodes, "manual")
}

// startPanelUpdate: trigger is manual | automatic | cluster.
func startPanelUpdate(tag string, rollNodes bool, trigger string) (string, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	if updateBusy != "" {
		return "", fmt.Errorf("an update is already running")
	}
	if p := readUpdateState().Pending; p != nil && time.Since(time.Unix(p.Started, 0)) < 20*time.Minute {
		return "", fmt.Errorf("an update is already running")
	}
	if id := runningRollout(); id != "" {
		return "", fmt.Errorf("the cluster servers are being updated; wait for that to finish")
	}
	if _, err := os.Stat(updateAppDir); err != nil {
		return "", fmt.Errorf("%s is missing: this server was not installed from a release", updateAppDir)
	}
	label := tag
	if label == "" {
		label = "latest release"
	}
	t, err := tasks.GetRegistry().Create(updateTaskKind, fmt.Sprintf("Update AKpanel %s → %s", PanelVersion, label), "Update AKpanel")
	if err != nil {
		return "", err
	}
	updateBusy = t.ID
	how := map[string]string{"manual": "started by an administrator", "automatic": "automatic update (Server → AKpanel updates)", "cluster": "started by the cluster's primary server"}[trigger]
	Notify("update_started", SevInfo, fmt.Sprintf("Updating AKpanel %s → %s", PanelVersion, label),
		fmt.Sprintf("AKpanel is installing %s (running %s): %s.\n\nThe panel restarts for about half a minute; sites, mail and databases keep running. If the new version does not come up, the current one is restored automatically. You will get another message when it is done.", label, PanelVersion, how))
	go func() {
		err := runPanelUpdate(t.ID, tag, rollNodes)
		updateMu.Lock()
		updateBusy = ""
		updateMu.Unlock()
		if err != nil {
			_ = tasks.GetRegistry().Fail(t.ID, err.Error(), "✗ "+err.Error())
			Notify("update_failed", SevWarning, fmt.Sprintf("AKpanel update to %s did not start", label),
				fmt.Sprintf("Nothing was changed: AKpanel %s is still running.\n\nReason: %s", PanelVersion, err.Error()))
			changeUpdateState(func(st *updateState) {
				st.Last = &UpdateResult{TaskID: t.ID, From: PanelVersion, Tag: tag, Status: "failed", Error: err.Error(), Finished: time.Now().Unix()}
			})
		}
	}()
	return t.ID, nil
}

func taskLog(id string, pct int, step, msg string) {
	_ = tasks.GetRegistry().UpdateProgress(id, step, pct, msg)
}

func runPanelUpdate(taskID, tag string, rollNodes bool) error {
	taskLog(taskID, 3, "release", "Looking up the release…")
	rel, err := fetchRelease(tag)
	if err != nil {
		return err
	}
	tag = rel.Tag
	if rel.Tag == PanelVersion {
		return fmt.Errorf("this server already runs %s", rel.Tag)
	}
	taskLog(taskID, 5, "release", fmt.Sprintf("Release %s (running %s, %s/%s)", rel.Tag, PanelVersion, runtime.GOOS, runtime.GOARCH))

	name := bundleName(rel.Tag)
	bundle := rel.asset(name)
	if bundle == nil {
		return fmt.Errorf("release %s has no %s", rel.Tag, name)
	}
	sums := rel.asset("checksums.txt")
	if sums == nil {
		return fmt.Errorf("release %s has no checksums.txt; refusing to install an unverified bundle", rel.Tag)
	}
	want, err := releaseChecksum(sums.URL, name)
	if err != nil {
		return err
	}

	stage := filepath.Join(updateWorkDir, "stage")
	_ = os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0700); err != nil {
		return err
	}
	tarPath := filepath.Join(stage, name)
	taskLog(taskID, 10, "download", fmt.Sprintf("Downloading %s…", name))
	got, size, err := downloadBundle(bundle.URL, tarPath, func(n int64) {
		if bundle.Size > 0 {
			taskLog(taskID, 10+int(30*n/bundle.Size), "", "")
		}
	})
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", name, want, got)
	}
	taskLog(taskID, 42, "verify", fmt.Sprintf("Downloaded %.1f MB, SHA-256 matches checksums.txt", float64(size)/(1<<20)))

	files := filepath.Join(stage, "files")
	if err := extractBundle(tarPath, files); err != nil {
		return fmt.Errorf("unpack: %v", err)
	}
	_ = os.Remove(tarPath)
	newBin := filepath.Join(files, "akpanel")
	if fi, err := os.Stat(newBin); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("the bundle has no akpanel binary")
	}
	_ = os.Chmod(newBin, 0755)
	if _, err := os.Stat(filepath.Join(files, "public", "build")); err != nil {
		return fmt.Errorf("the bundle has no frontend build (public/build)")
	}
	verCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ver := exec.CommandContext(verCtx, newBin, "--version")
	ver.Dir = updateAppDir // the framework reads .env from here before main runs
	out, err := ver.CombinedOutput()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if v := strings.TrimSpace(lines[len(lines)-1]); err != nil || v != rel.Tag {
		return fmt.Errorf("the new binary does not run here (%v): %s", err, updFirstLine(v))
	}
	taskLog(taskID, 50, "verify", "Unpacked; the new binary runs and reports "+rel.Tag)

	// Keep what is about to be replaced.
	prev := filepath.Join(updateWorkDir, "previous")
	_ = os.RemoveAll(prev)
	if err := os.MkdirAll(filepath.Join(prev, "app"), 0700); err != nil {
		return err
	}
	self, _ := os.Executable()
	if self == "" {
		self = updateBinPath
	}
	if err := copyPath(updateBinPath, filepath.Join(prev, "akpanel")); err != nil {
		if err2 := copyPath(self, filepath.Join(prev, "akpanel")); err2 != nil {
			return fmt.Errorf("keep the current binary: %v", err)
		}
	}
	items := updateItems(files)
	var existed []string
	for _, it := range items {
		src := filepath.Join(updateAppDir, it)
		if _, err := os.Lstat(src); err != nil {
			continue
		}
		dst := filepath.Join(prev, "app", it)
		_ = os.MkdirAll(filepath.Dir(dst), 0700)
		if err := copyPath(src, dst); err != nil {
			return fmt.Errorf("keep %s: %v", it, err)
		}
		existed = append(existed, it)
	}
	if db := "/opt/akpanel/database/akpanel.sqlite"; fileExists(db) {
		_ = copyPath(db, filepath.Join(prev, "akpanel.sqlite"))
	}
	_ = os.WriteFile(filepath.Join(prev, "VERSION"), []byte(PanelVersion+"\n"), 0600)
	taskLog(taskID, 60, "backup", fmt.Sprintf("Kept the current binary (%s) and %d frontend/asset item(s) in %s", PanelVersion, len(existed), prev))

	plan := updatePlan{TaskID: taskID, From: PanelVersion, To: rel.Tag, Staged: files, Backup: prev, Items: items, Existed: existed,
		AppDir: updateAppDir, BinPath: updateBinPath, LogPath: filepath.Join(updateWorkDir, "install.log"),
		ResultPath: filepath.Join(updateWorkDir, "result.json"), Port: 2083}
	_ = os.Remove(plan.LogPath)
	_ = os.Remove(plan.ResultPath)
	pb, _ := json.MarshalIndent(plan, "", "  ")
	planPath := filepath.Join(updateWorkDir, "plan.json")
	if err := os.WriteFile(planPath, pb, 0600); err != nil {
		return err
	}
	changeUpdateState(func(st *updateState) {
		st.Pending = &pendingUpdate{TaskID: taskID, From: PanelVersion, To: rel.Tag, LogPath: plan.LogPath, ResultPath: plan.ResultPath,
			Started: time.Now().Unix(), RollNodes: rollNodes}
	})
	taskLog(taskID, 65, "install", "Handing over to the installer; the panel restarts in a moment and this page reconnects")
	if err := launchUpdateHelper(filepath.Join(prev, "akpanel"), planPath); err != nil {
		changeUpdateState(func(st *updateState) { st.Pending = nil })
		return fmt.Errorf("start the installer: %v", err)
	}
	go followUpdateHelper()
	return nil
}

// updateItems are the paths under /opt/akpanel a release replaces: the binaries, every
// entry of public/ (the frontend build), the views and the shipped docs. Templates are
// compiled into the binary; config/ and database/ in the bundle are sources and stay as
// they are (database/ also holds the panel's SQLite file).
func updateItems(staged string) []string {
	var out []string
	for _, f := range []string{"akpanel", "akpanel-sendmail", "README.md", "CHANGELOG.md", "LICENSE", "install.sh", ".env.example"} {
		if fileExists(filepath.Join(staged, f)) {
			out = append(out, f)
		}
	}
	if ents, err := os.ReadDir(filepath.Join(staged, "public")); err == nil {
		for _, e := range ents {
			out = append(out, "public/"+e.Name())
		}
	}
	if fileExists(filepath.Join(staged, "resources", "views")) {
		out = append(out, "resources/views")
	}
	return out
}

func updFirstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// copyPath copies a file or directory tree, keeping modes (dst must not exist).
func copyPath(src, dst string) error {
	_ = os.RemoveAll(dst)
	out, err := exec.Command("cp", "-a", src, dst).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, updFirstLine(string(out)))
	}
	return nil
}

func releaseChecksum(url, name string) (string, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "AKpanel-updater")
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("checksums.txt: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("checksums.txt: %s", resp.Status)
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			if _, err := hex.DecodeString(f[0]); err == nil {
				return strings.ToLower(f[0]), nil
			}
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

func downloadBundle(url, dst string, progress func(int64)) (string, int64, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "AKpanel-updater")
	resp, err := (&http.Client{Timeout: 20 * time.Minute}).Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("download: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", 0, fmt.Errorf("download: %s", resp.Status)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	var n int64
	buf := make([]byte, 256<<10)
	last := time.Now()
	body := io.LimitReader(resp.Body, updateMaxBundle+1)
	for {
		k, rerr := body.Read(buf)
		if k > 0 {
			if _, err := f.Write(buf[:k]); err != nil {
				return "", n, err
			}
			h.Write(buf[:k])
			n += int64(k)
			if n > updateMaxBundle {
				return "", n, fmt.Errorf("the bundle is larger than %d MB", updateMaxBundle>>20)
			}
			if time.Since(last) > 2*time.Second {
				progress(n)
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", n, fmt.Errorf("download: %v", rerr)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), n, f.Sync()
}

// extractBundle unpacks a release tarball into dir (regular files and directories only;
// nothing may land outside dir).
func extractBundle(tarPath, dir string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	root, _ := filepath.Abs(dir)
	if err := os.MkdirAll(root, 0755); err != nil {
		return err
	}
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(filepath.Clean("/"+h.Name), "/")
		if name == "" || name == "." {
			continue
		}
		target := filepath.Join(root, name)
		if !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path %q in bundle", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > 2*updateMaxBundle {
				return fmt.Errorf("the bundle unpacks to more than %d MB", 2*updateMaxBundle>>20)
			}
			_ = os.MkdirAll(filepath.Dir(target), 0755)
			mode := os.FileMode(h.Mode).Perm() &^ 0022
			w, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(w, io.LimitReader(tr, h.Size)); err != nil {
				w.Close()
				return err
			}
			w.Close()
		default:
			// Links and special files are not part of a release bundle.
		}
	}
}

// launchUpdateHelper starts the installer outside the akpanel service: restarting the
// service kills everything in its cgroup, so a child process would die with it.
func launchUpdateHelper(bin, plan string) error {
	if p, err := exec.LookPath("systemd-run"); err == nil {
		unit := fmt.Sprintf("akpanel-update-%d", time.Now().Unix())
		// The framework reads .env from the working directory before main runs, like the service.
		out, err := exec.Command(p, "--unit="+unit, "--collect", "--quiet", "--description=AKpanel self-update",
			"--working-directory="+updateAppDir, "--property=EnvironmentFile=-/etc/akpanel/akpanel.env",
			bin, "--apply-update", plan).CombinedOutput()
		if err == nil {
			return nil
		}
		log.Printf("⚠️ [AKpanel] update: systemd-run: %v %s", err, updFirstLine(string(out)))
	}
	cmd := exec.Command(bin, "--apply-update", plan)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Dir = updateAppDir
	return cmd.Start()
}

// ── Install, closing ─────────────────────────────────────────────────────────

var followOnce sync.Mutex

// followUpdateHelper copies the installer's progress into the task and closes it once the
// installer is done. Every panel process that starts while an install is pending runs it.
func followUpdateHelper() {
	if !followOnce.TryLock() {
		return
	}
	defer followOnce.Unlock()
	reg := tasks.GetRegistry()
	for {
		p := readUpdateState().Pending
		if p == nil {
			return
		}
		// Copy new log lines.
		if f, err := os.Open(p.LogPath); err == nil {
			if _, err := f.Seek(p.LogOffset, io.SeekStart); err == nil {
				rd := bufio.NewReader(f)
				off := p.LogOffset
				for {
					line, err := rd.ReadString('\n')
					if err != nil {
						break // a partial line is read again next time
					}
					off += int64(len(line))
					var e helperLogLine
					if json.Unmarshal([]byte(line), &e) == nil {
						_ = reg.UpdateProgress(p.TaskID, e.Step, e.Pct, e.Msg)
					}
				}
				if off != p.LogOffset {
					changeUpdateState(func(st *updateState) {
						if st.Pending != nil && st.Pending.TaskID == p.TaskID {
							st.Pending.LogOffset = off
						}
					})
				}
			}
			f.Close()
		}
		// Done?
		if b, err := os.ReadFile(p.ResultPath); err == nil {
			var res UpdateResult
			if json.Unmarshal(b, &res) == nil && res.Status != "" {
				res.TaskID, res.From, res.Tag = p.TaskID, p.From, p.To
				switch res.Status {
				case "ok":
					_ = reg.Complete(p.TaskID, "✓ AKpanel "+p.To+" is running")
					Notify("update_done", SevInfo, "AKpanel updated to "+p.To,
						fmt.Sprintf("AKpanel %s → %s: installed, restarted and answering.\n\nThe previous version is kept in %s/previous until the next update.", p.From, p.To, updateWorkDir))
				case "rolled_back":
					_ = reg.Fail(p.TaskID, "Rolled back to "+p.From+": "+res.Error, "↩ Rolled back to "+p.From)
					Notify("update_failed", SevCritical, "AKpanel update to "+p.To+" failed — rolled back to "+p.From,
						fmt.Sprintf("The new version did not come up, so AKpanel %s was restored and is running again.\n\nReason: %s\n\nAutomatic updates will not retry %s. The installer log is in %s/install.log.", p.From, res.Error, p.To, updateWorkDir))
				default:
					_ = reg.Fail(p.TaskID, res.Error, "✗ "+res.Error)
					Notify("update_failed", SevCritical, "AKpanel update to "+p.To+" failed",
						fmt.Sprintf("The update and the rollback both had problems; check the server now.\n\n%s\n\nThe installer log is in %s/install.log.", res.Error, updateWorkDir))
				}
				changeUpdateState(func(st *updateState) {
					st.Pending, st.Last = nil, &res
					if res.Status == "ok" && st.Latest == nil {
						st.Latest = &ReleaseInfo{Tag: p.To}
					}
				})
				_ = os.RemoveAll(filepath.Join(updateWorkDir, "stage"))
				if res.Status == "ok" && p.RollNodes && PanelVersion == p.To && GetClusterConfig().Role == "primary" {
					if id, err := StartClusterRollout(p.To); err == nil {
						log.Printf("[AKpanel] update: rolling the cluster servers to %s (task %s)", p.To, id)
					}
				}
				return
			}
		}
		if time.Since(time.Unix(p.Started, 0)) > 20*time.Minute {
			_ = reg.Fail(p.TaskID, "the installer stopped without a result; see "+p.LogPath, "")
			changeUpdateState(func(st *updateState) {
				st.Pending = nil
				st.Last = &UpdateResult{TaskID: p.TaskID, From: p.From, Tag: p.To, Status: "failed", Error: "the installer stopped without a result", Finished: time.Now().Unix()}
			})
			return
		}
		time.Sleep(time.Second)
	}
}

// failInterruptedUpdates closes installs the panel stopped in the middle of, before the
// installer took over: nothing works on them any more and nothing was replaced.
func failInterruptedUpdates() {
	reg := tasks.GetRegistry()
	list, err := reg.ListActive(updateTaskKind)
	if err != nil {
		return
	}
	const msg = "the panel stopped before the installation began; nothing was changed. Start the update again"
	for _, t := range list {
		_ = reg.Fail(t.ID, msg, "✗ "+msg)
		changeUpdateState(func(st *updateState) {
			st.Last = &UpdateResult{TaskID: t.ID, From: PanelVersion, Status: "failed", Error: msg, Finished: time.Now().Unix()}
			if st.Latest != nil {
				st.Last.Tag = st.Latest.Tag // automatic installs do not try it again in a loop
			}
		})
		Notify("update_failed", SevWarning, "An AKpanel update was interrupted",
			fmt.Sprintf("AKpanel %s is still running: %s (Server → AKpanel updates).", PanelVersion, msg))
	}
}

// ── Background check ─────────────────────────────────────────────────────────

// StartPanelUpdater closes an install that was under way when the panel restarted, then
// checks for new releases every few hours (and installs them in auto mode).
func StartPanelUpdater() {
	if readUpdateState().Pending != nil {
		go followUpdateHelper()
	} else {
		failInterruptedUpdates()
	}
	resumeClusterRollout()
	go func() {
		time.Sleep(time.Minute)
		for {
			panelUpdateTick(time.Now())
			checkDiskSpace()
			time.Sleep(time.Minute)
		}
	}()
}

func panelUpdateTick(now time.Time) {
	s := GetUpdateSettings()
	if s.Mode == "off" {
		return
	}
	st := readUpdateState()
	if now.Sub(time.Unix(st.CheckedAt, 0)) >= updateCheckEvery {
		if r, err := CheckForPanelUpdate(); err != nil {
			log.Printf("⚠️ [AKpanel] update check: %v", err)
		} else if updateAvailable(PanelVersion, r.Tag) {
			log.Printf("[AKpanel] update available: %s (running %s)", r.Tag, PanelVersion)
		}
		st = readUpdateState()
		notifyUpdateAvailable(s, st)
	}
	if s.Mode != "auto" || st.Latest == nil || !updateAvailable(PanelVersion, st.Latest.Tag) || !inUpdateWindow(s, now) {
		return
	}
	// Nodes of a cluster are updated by the primary, one at a time.
	role := GetClusterConfig().Role
	if role == "node" {
		return
	}
	// Do not retry a release that already failed here.
	if st.Last != nil && st.Last.Tag == st.Latest.Tag && st.Last.Status != "ok" {
		return
	}
	if id, err := startPanelUpdate(st.Latest.Tag, role == "primary" && s.IncludeNodes, "automatic"); err == nil {
		log.Printf("[AKpanel] automatic update to %s started (task %s)", st.Latest.Tag, id)
	}
}

// notifyUpdateAvailable tells the administrator about a new release once (nodes stay quiet:
// their primary updates them).
func notifyUpdateAvailable(s UpdateSettings, st updateState) {
	if st.Latest == nil || !updateAvailable(PanelVersion, st.Latest.Tag) || st.Notified == st.Latest.Tag || GetClusterConfig().Role == "node" {
		return
	}
	tag := st.Latest.Tag
	changeUpdateState(func(st *updateState) { st.Notified = tag })
	what := "Install it from Server → AKpanel updates."
	if s.Mode == "auto" {
		what = "It will be installed automatically"
		if s.WindowStart != "" {
			what += fmt.Sprintf(" in the maintenance window (%s–%s server time)", s.WindowStart, s.WindowEnd)
		}
		what += "; you will get a message when it starts and when it is done."
	}
	notes := strings.TrimSpace(st.Latest.Notes)
	if len(notes) > 3000 {
		notes = notes[:3000] + "\n…"
	}
	Notify("update_available", SevInfo, "AKpanel "+tag+" is available",
		fmt.Sprintf("A new AKpanel release is out: %s (this server runs %s).\n%s\n\n%s\n\n%s", tag, PanelVersion, what, notes, st.Latest.URL))
}

var diskWarned = map[string]time.Time{}

// checkDiskSpace warns (at most once a day per mount) when a disk is 90% full.
func checkDiskSpace() {
	for _, mnt := range []string{"/", "/home", "/var"} {
		var st syscall.Statfs_t
		if syscall.Statfs(mnt, &st) != nil || st.Blocks == 0 {
			continue
		}
		used := 100 - int(st.Bavail*100/st.Blocks)
		if used < 90 || time.Since(diskWarned[fmt.Sprint(st.Fsid)]) < 24*time.Hour {
			continue
		}
		diskWarned[fmt.Sprint(st.Fsid)] = time.Now()
		free := float64(st.Bavail) * float64(st.Bsize) / (1 << 30)
		sev := SevWarning
		if used >= 97 {
			sev = SevCritical
		}
		Notify("disk_low", sev, fmt.Sprintf("Disk %s is %d%% full", mnt, used),
			fmt.Sprintf("%s has %.1f GB free (%d%% used). When it fills up, mail, databases and sites stop writing.\n\nClean up from Server → Updates & maintenance → Disk.", mnt, free, used))
	}
}
