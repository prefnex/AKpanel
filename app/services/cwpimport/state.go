package cwpimport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"goravel/app/paths"
	"goravel/app/services"
)

// State is what is remembered about an imported account. It has no secrets.
type State struct {
	Username   string          `json:"username"`
	MainDomain string          `json:"main_domain"`
	Source     string          `json:"source"` // host name or backup path
	Status     string          `json:"status"` // waiting | running | completed | failed | cancelled
	Step       string          `json:"step"`
	Progress   int             `json:"progress"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Done       map[string]bool `json:"done"` // one-time steps that are finished
	Counts     map[string]int  `json:"counts"`
	Warnings   []string        `json:"warnings"`
	Log        []string        `json:"log"`
}

func stateDir() string { return filepath.Join(paths.EtcAKpanel, "cwp-imports") }

func loadState(username string) *State {
	if !services.IsValidAccountUsername(username) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(stateDir(), username+".json"))
	if err != nil {
		return nil
	}
	var s State
	if json.Unmarshal(raw, &s) != nil || s.Username != username {
		return nil
	}
	return &s
}

func saveState(s *State) error {
	if err := os.MkdirAll(stateDir(), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	p := filepath.Join(stateDir(), s.Username+".json")
	if err := os.WriteFile(p+".tmp", raw, 0600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// listStates returns the remembered imports, newest first.
func listStates() []State {
	files, _ := filepath.Glob(filepath.Join(stateDir(), "*.json"))
	out := []State{}
	for _, f := range files {
		if s := loadState(strings.TrimSuffix(filepath.Base(f), ".json")); s != nil {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

func removeState(username string) {
	if services.IsValidAccountUsername(username) {
		_ = os.Remove(filepath.Join(stateDir(), username+".json"))
	}
}
