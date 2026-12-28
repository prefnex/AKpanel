package cwpimport

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goravel/app/services"
)

// One batch runs at a time: copies are limited by the disk and the network anyway, and the
// web server is reloaded for every site.
var mgr struct {
	sync.Mutex
	batch   []*State
	running bool
	cancel  context.CancelFunc
}

const maxBatch = 500

// Extra is another domain of an account whose backup does not list its domains.
type Extra struct {
	Domain string `json:"domain"`
	Path   string `json:"path"` // folder inside the old home, e.g. "public_html/shop"
}

// FileRequest imports one account from a backup on this server.
type FileRequest struct {
	Path       string  `json:"path"`
	DumpsPath  string  `json:"dumps_path"`
	Username   string  `json:"username"`
	MainDomain string  `json:"main_domain"`
	Email      string  `json:"email"`
	PackageID  string  `json:"package_id"`
	Extra      []Extra `json:"extra"`
}

// prepare builds the state of one account, carrying over what an earlier import finished.
func prepare(username, mainDomain, source string) (*State, error) {
	exists, sync, problem, current := accountState(username)
	if problem != "" {
		return nil, fmt.Errorf("%s: %s", username, problem)
	}
	st := &State{
		Username: username, MainDomain: mainDomain, Source: source, Status: "waiting", Step: "Waiting",
		StartedAt: time.Now(), Done: map[string]bool{}, Counts: map[string]int{}, Warnings: []string{}, Log: []string{},
	}
	if exists && sync {
		st.MainDomain = current
		if old := loadState(username); old != nil && old.Done != nil {
			st.Done = old.Done
		}
	}
	if !IsDomain(st.MainDomain) {
		return nil, fmt.Errorf("%s: enter the account's main domain, e.g. example.com", username)
	}
	return st, nil
}

// begin claims the single import slot for a batch.
func begin(batch []*State) (context.Context, error) {
	mgr.Lock()
	defer mgr.Unlock()
	if mgr.running {
		return nil, fmt.Errorf("another import is running: wait for it to finish")
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr.batch, mgr.running, mgr.cancel = batch, true, cancel
	return ctx, nil
}

func end() {
	mgr.Lock()
	defer mgr.Unlock()
	mgr.cancel()
	mgr.running = false
}

func newJob(st *State, packageID, email string) *job {
	return &job{
		st: st, packageID: packageID, email: email,
		pub: func(fn func(*State)) {
			mgr.Lock()
			defer mgr.Unlock()
			fn(st)
		},
		boxes: map[string]bool{}, delivered: map[string]map[string]bool{},
	}
}

// execute runs one job and records how it ended.
func execute(ctx context.Context, j *job) {
	j.pub(func(s *State) { s.Status, s.StartedAt = "running", time.Now(); _ = saveState(s) })
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("internal error: %v", p)
			}
		}()
		return j.run(ctx)
	}()
	now := time.Now()
	switch {
	case ctx.Err() != nil:
		j.log("Stopped")
	case err != nil:
		j.log("Failed: %v", err)
	default:
		j.log("Finished")
	}
	j.pub(func(s *State) {
		s.FinishedAt = &now
		switch {
		case ctx.Err() != nil:
			s.Status = "cancelled"
		case err != nil:
			s.Status, s.Error = "failed", err.Error()
		default:
			s.Status, s.Step, s.Progress = "completed", "Finished", 100
		}
		if s.Done["account"] {
			_ = saveState(s)
		} else {
			removeState(s.Username) // nothing was created: the name is free again
		}
	})
}

// StartLive imports accounts from a running CWP server, one after the other.
func StartLive(c Conn, usernames []string, packageID string) error {
	if c.HostKey == "" {
		return fmt.Errorf("connect to the CWP server first")
	}
	if len(usernames) == 0 || len(usernames) > maxBatch {
		return fmt.Errorf("choose at least one account")
	}
	dctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := dial(dctx, c)
	if err != nil {
		return err
	}
	inv, err := r.inventory(dctx)
	if err != nil {
		r.Close()
		return err
	}
	var batch []*State
	var jobs []*job
	seen := map[string]bool{}
	for _, u := range usernames {
		if seen[u] {
			continue
		}
		seen[u] = true
		info := inv.user(u)
		if info == nil {
			r.Close()
			return fmt.Errorf("%s is not on the CWP server", u)
		}
		st, err := prepare(u, strings.ToLower(info.get("domain")), r.host)
		if err == nil {
			err = checkPackage(st, packageID)
		}
		if err != nil {
			r.Close()
			return err
		}
		j := newJob(st, packageID, info.get("email"))
		j.inv = inv
		for _, s := range inv.sites(u) {
			if s.Domain != st.MainDomain {
				j.sites = append(j.sites, s)
			}
		}
		batch, jobs = append(batch, st), append(jobs, j)
	}
	ctx, err := begin(batch)
	if err != nil {
		r.Close()
		return err
	}
	go func() {
		defer end()
		defer func() { r.Close() }()
		for i, j := range jobs {
			if i > 0 && ctx.Err() == nil {
				// A link that dropped during one account must not fail the ones after it.
				if _, err := r.run(ctx, "true"); err != nil && ctx.Err() == nil {
					r.Close()
					if nr, err := dial(ctx, c); err == nil {
						r = nr
					}
				}
			}
			j.r = r
			execute(ctx, j)
		}
	}()
	return nil
}

// StartFile imports one account from a backup that is on this server.
func StartFile(req FileRequest) error {
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.MainDomain = strings.ToLower(strings.TrimSpace(req.MainDomain))
	st, err := prepare(req.Username, req.MainDomain, filepath.Clean(req.Path))
	if err == nil {
		err = checkPackage(st, req.PackageID)
	}
	if err != nil {
		return err
	}
	b, err := Inspect(context.Background(), req.Path, 20*time.Second)
	if err != nil {
		return err
	}
	b.Username = req.Username
	if !b.HasFiles && b.Complete && len(b.Databases) == 0 && len(b.Domains) == 0 {
		return fmt.Errorf("nothing in this backup looks like a hosting account (no public_html folder, database dumps or mail)")
	}
	j := newJob(st, req.PackageID, strings.TrimSpace(req.Email))
	j.file = b
	if p := strings.TrimSpace(req.DumpsPath); p != "" {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("enter the full path of the databases folder")
		}
		j.dumpsPath = filepath.Clean(p)
	}
	for _, e := range req.Extra {
		d := strings.ToLower(strings.TrimSpace(e.Domain))
		if !IsDomain(d) {
			return fmt.Errorf("%q is not a domain name", e.Domain)
		}
		s := site{Domain: d}
		if p := strings.Trim(strings.TrimSpace(e.Path), "/"); p != "" {
			s.Path = "/home/" + req.Username + "/" + strings.TrimPrefix(p, "home/"+req.Username+"/")
		}
		if d == st.MainDomain {
			continue
		}
		for _, parent := range append([]Extra{{Domain: st.MainDomain}}, req.Extra...) {
			p := strings.ToLower(strings.TrimSpace(parent.Domain))
			if label, ok := strings.CutSuffix(d, "."+p); ok && (s.Label == "" || len(label) < len(s.Label)) {
				s.Label, s.Parent = label, p
			}
		}
		j.sites = append(j.sites, s)
	}
	ctx, err := begin([]*State{st})
	if err != nil {
		return err
	}
	go func() {
		defer end()
		if !b.HasFiles && !b.Complete { // the quick look stopped before it saw public_html
			full, err := Inspect(ctx, b.Path, 0)
			if err == nil {
				full.Username = req.Username
				j.file = full
			}
		}
		execute(ctx, j)
	}()
	return nil
}

// checkPackage asks for a package only when the account still has to be created.
func checkPackage(st *State, id string) error {
	if st.Done["account"] {
		return nil
	}
	if _, err := services.NewPackagesService().GetPackage(id); err != nil {
		return fmt.Errorf("choose a package for the imported accounts")
	}
	return nil
}

// Cancel stops the running batch. What was copied so far stays; a new run continues it.
func Cancel() {
	mgr.Lock()
	defer mgr.Unlock()
	if mgr.running {
		mgr.cancel()
	}
}

// Overview is what the page shows: the current (or last) batch and earlier imports.
type Overview struct {
	Running bool    `json:"running"`
	Batch   []State `json:"batch"`
	History []State `json:"history"`
}

func (s *State) clone() State {
	c := *s
	c.Warnings = append([]string{}, s.Warnings...)
	c.Log = append([]string{}, s.Log...)
	c.Counts = map[string]int{}
	for k, v := range s.Counts {
		c.Counts[k] = v
	}
	c.Done = nil
	return c
}

// GetOverview returns copies, so it can be read while an import is running.
func GetOverview() Overview {
	mgr.Lock()
	defer mgr.Unlock()
	o := Overview{Running: mgr.running, Batch: []State{}, History: []State{}}
	in := map[string]bool{}
	for _, s := range mgr.batch {
		in[s.Username] = true
		o.Batch = append(o.Batch, s.clone())
	}
	for _, s := range listStates() {
		if in[s.Username] {
			continue
		}
		if s.Status == "running" || s.Status == "waiting" {
			s.Status, s.Error = "failed", "The panel restarted during the import: run it again to continue."
		}
		s.Done = nil
		o.History = append(o.History, s)
	}
	return o
}
