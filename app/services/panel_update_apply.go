package services

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The second half of a self-update (panel_update.go): `akpanel --apply-update plan.json`,
// run from the kept copy of the previous binary in its own systemd unit. It runs without
// the framework (no database): progress goes to a log file the panel copies into the task.

type updatePlan struct {
	TaskID     string   `json:"task_id"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Staged     string   `json:"staged"`  // the unpacked release
	Backup     string   `json:"backup"`  // previous binary (akpanel) and app/<item>
	Items      []string `json:"items"`   // paths under AppDir the release replaces
	Existed    []string `json:"existed"` // of those, the ones that were there before
	AppDir     string   `json:"app_dir"`
	BinPath    string   `json:"bin_path"`
	LogPath    string   `json:"log_path"`
	ResultPath string   `json:"result_path"`
	Port       int      `json:"port"` // panel port probed after the restart
}

type helperLogLine struct {
	Time int64  `json:"t"`
	Pct  int    `json:"p"`
	Step string `json:"s,omitempty"`
	Msg  string `json:"m"`
}

type updateHelper struct {
	plan updatePlan
	log  *os.File
}

func (h *updateHelper) say(pct int, step, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	b, _ := json.Marshal(helperLogLine{Time: time.Now().Unix(), Pct: pct, Step: step, Msg: msg})
	if h.log != nil {
		_, _ = h.log.Write(append(b, '\n'))
		_ = h.log.Sync()
	}
	fmt.Println(msg)
}

func (h *updateHelper) finish(status, errMsg string) {
	b, _ := json.Marshal(UpdateResult{Status: status, Error: errMsg, Finished: time.Now().Unix()})
	_ = writeFileAtomic(h.plan.ResultPath, b, 0600)
}

// ApplyPanelUpdate is the installer's entry point (main.go: --apply-update).
func ApplyPanelUpdate(planPath string) error {
	b, err := os.ReadFile(planPath)
	if err != nil {
		return err
	}
	var p updatePlan
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if p.AppDir == "" || p.BinPath == "" || p.Staged == "" || p.Backup == "" || p.ResultPath == "" {
		return fmt.Errorf("incomplete update plan")
	}
	lf, _ := os.OpenFile(p.LogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	h := &updateHelper{plan: p, log: lf}
	defer func() {
		if lf != nil {
			lf.Close()
		}
	}()
	// Let the panel answer the request that started this before it is restarted.
	time.Sleep(2 * time.Second)

	oldPID := servicePID()
	h.say(70, "install", "Installing %s files…", p.To)
	if err := h.install(); err != nil {
		h.say(72, "rollback", "Install failed: %v — restoring %s", err, p.From)
		return h.rollback("install: " + err.Error())
	}
	h.say(80, "restart", "Installed %s; restarting the akpanel service", p.To)
	if err := restartPanelService(); err != nil {
		h.say(82, "rollback", "Restart failed: %v — restoring %s", err, p.From)
		return h.rollback("restart: " + err.Error())
	}
	h.say(85, "health", "Waiting for the panel to answer on port %d…", p.Port)
	if err := waitPanelHealthy(p.Port, oldPID, 150*time.Second, func(m string) { h.say(-1, "", "%s", m) }); err != nil {
		h.say(88, "rollback", "Health check failed: %v — restoring %s", err, p.From)
		return h.rollback("health check: " + err.Error())
	}
	h.say(98, "done", "The panel answers and stays up on %s", p.To)
	h.finish("ok", "")
	return nil
}

// install swaps the release in: each item is copied next to its target, then renamed
// over it, so a half-copied file is never in place.
func (h *updateHelper) install() error {
	p := h.plan
	for _, it := range p.Items {
		src := filepath.Join(p.Staged, it)
		dst := filepath.Join(p.AppDir, it)
		if err := replacePath(src, dst); err != nil {
			return fmt.Errorf("%s: %v", it, err)
		}
	}
	if err := replacePath(filepath.Join(p.Staged, "akpanel"), p.BinPath); err != nil {
		return fmt.Errorf("%s: %v", p.BinPath, err)
	}
	_ = os.Chmod(p.BinPath, 0755)
	h.say(76, "install", "Replaced %s and %d item(s) in %s", p.BinPath, len(p.Items), p.AppDir)
	return nil
}

func replacePath(src, dst string) error {
	_ = os.MkdirAll(filepath.Dir(dst), 0755)
	tmp := dst + ".akp-new"
	if err := copyPath(src, tmp); err != nil {
		return err
	}
	if fi, err := os.Lstat(dst); err == nil && fi.IsDir() {
		old := dst + ".akp-old"
		_ = os.RemoveAll(old)
		if err := os.Rename(dst, old); err != nil {
			// Some filesystems (overlayfs in containers) cannot rename a directory that came
			// from a lower layer: remove it and move the new copy in instead.
			if err2 := os.RemoveAll(dst); err2 != nil {
				_ = os.RemoveAll(tmp)
				return fmt.Errorf("%v; %v", err, err2)
			}
			return os.Rename(tmp, dst)
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Rename(old, dst)
			return err
		}
		return os.RemoveAll(old)
	}
	return os.Rename(tmp, dst)
}

// rollback puts the kept binary and files back and restarts the previous panel.
func (h *updateHelper) rollback(reason string) error {
	p := h.plan
	existed := map[string]bool{}
	for _, it := range p.Existed {
		existed[it] = true
	}
	var errs []string
	for _, it := range p.Items {
		dst := filepath.Join(p.AppDir, it)
		if existed[it] {
			if err := replacePath(filepath.Join(p.Backup, "app", it), dst); err != nil {
				errs = append(errs, it+": "+err.Error())
			}
		} else {
			_ = os.RemoveAll(dst)
		}
	}
	if err := replacePath(filepath.Join(p.Backup, "akpanel"), p.BinPath); err != nil {
		errs = append(errs, p.BinPath+": "+err.Error())
	}
	_ = os.Chmod(p.BinPath, 0755)
	if len(errs) > 0 {
		h.say(90, "rollback", "Restore problems: %s", strings.Join(errs, "; "))
	} else {
		h.say(90, "rollback", "Restored the %s binary and frontend", p.From)
	}
	oldPID := servicePID()
	if err := restartPanelService(); err != nil {
		h.say(92, "rollback", "Restart failed: %v", err)
	}
	if err := waitPanelHealthy(p.Port, oldPID, 150*time.Second, func(m string) { h.say(-1, "", "%s", m) }); err != nil {
		h.say(95, "rollback", "The restored panel does not answer either: %v", err)
		h.finish("failed", reason+"; the rollback did not bring the panel back: "+err.Error())
		return fmt.Errorf("%s; rollback failed: %v", reason, err)
	}
	h.say(96, "rollback", "Rolled back: %s is running again", p.From)
	h.finish("rolled_back", reason)
	return fmt.Errorf("%s (rolled back)", reason)
}

func restartPanelService() error {
	out, err := exec.Command("systemctl", "restart", "akpanel").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, updFirstLine(string(out)))
	}
	return nil
}

func servicePID() int {
	out, err := exec.Command("systemctl", "show", "-p", "MainPID", "--value", "akpanel").Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// waitPanelHealthy waits for a new panel process that answers API requests through its
// front listener and keeps answering (a binary that crashes and is restarted by systemd
// fails here). A 5xx from the front listener means the backend behind it is not up.
func waitPanelHealthy(port, oldPID int, timeout time.Duration, say func(string)) error {
	if port == 0 {
		port = 2083
	}
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, // the panel's own certificate on loopback
		DisableKeepAlives: true,
	}}
	url := fmt.Sprintf("https://127.0.0.1:%d/api/auth/me", port)
	deadline := time.Now().Add(timeout)
	good, pid := 0, 0
	lastErr := "no answer yet"
	reported := time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		cur := servicePID()
		if cur == 0 || cur == oldPID {
			good, lastErr = 0, "the service is not running"
			continue
		}
		if pid != 0 && cur != pid {
			good, lastErr = 0, "the service restarted (crashed?)"
			say(fmt.Sprintf("The panel process changed (%d → %d): it is restarting", pid, cur))
		}
		pid = cur
		resp, err := c.Get(url)
		if err != nil {
			good, lastErr = 0, err.Error()
		} else {
			resp.Body.Close()
			if resp.StatusCode >= 500 {
				good, lastErr = 0, "answered "+resp.Status
			} else {
				good++
				if good >= 4 {
					say(fmt.Sprintf("Health check passed (pid %d, HTTP %d)", cur, resp.StatusCode))
					return nil
				}
				continue
			}
		}
		if time.Since(reported) > 15*time.Second {
			say("Still waiting: " + lastErr)
			reported = time.Now()
		}
	}
	return fmt.Errorf("%s after %s", lastErr, timeout)
}
