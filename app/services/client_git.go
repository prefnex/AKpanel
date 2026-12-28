package services

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"goravel/app/paths"
	"goravel/app/services/tasks"
)

// Git version control for hosting accounts: repositories live in the home and every git
// command runs as the account. Private repositories use the account's deploy key
// (~/.ssh/akpanel_deploy); a webhook URL with a secret token pulls and deploys on push.

const gitReposPath = "/etc/akpanel/git_repos.json"

// GitRepo is one repository the account manages.
type GitRepo struct {
	ID           string `json:"id"`
	Owner        string `json:"owner"`
	Name         string `json:"name"`
	Path         string `json:"path"`
	Remote       string `json:"remote"`
	Branch       string `json:"branch"`
	DeployCmd    string `json:"deploy_command"`
	AutoDeploy   bool   `json:"auto_deploy"`
	HookToken    string `json:"hook_token,omitempty"`
	LastDeploy   string `json:"last_deploy,omitempty"`
	LastDeployOK bool   `json:"last_deploy_ok"`
	CreatedAt    string `json:"created_at"`
}

var gitMu sync.Mutex

func readGitRepos() []GitRepo {
	var out []GitRepo
	if b, err := os.ReadFile(gitReposPath); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func writeGitRepos(list []GitRepo) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(gitReposPath, b, 0600)
}

func (c *ClientService) accountRepo(username, id string) (*GitRepo, error) {
	for _, r := range readGitRepos() {
		if r.ID == id && r.Owner == username {
			r := r
			return &r, nil
		}
	}
	return nil, fmt.Errorf("repository not found")
}

func updateGitRepo(id string, fn func(r *GitRepo)) {
	gitMu.Lock()
	defer gitMu.Unlock()
	list := readGitRepos()
	for i := range list {
		if list[i].ID == id {
			fn(&list[i])
		}
	}
	_ = writeGitRepos(list)
}

// gitCmd builds a git command that runs as the account in dir, with the deploy key and
// no prompts; file:// and ext:: transports are refused.
func gitCmd(t *TenantIdentity, dir string, args ...string) *exec.Cmd {
	cmd := t.Command("git", append([]string{"-c", "safe.directory=*", "-c", "protocol.file.allow=never", "-c", "protocol.ext.allow=never"}, args...)...)
	key := filepath.Join(t.Home, ".ssh", "akpanel_deploy")
	known := filepath.Join(t.Home, ".ssh", "known_hosts")
	cmd.Env = append(cmd.Env, fmt.Sprintf("GIT_SSH_COMMAND=ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=%s -o BatchMode=yes", key, known))
	if dir != "" {
		cmd.Dir = dir
	}
	return cmd
}

// runWithTimeout runs cmd, killing its process group when timeout passes.
func runWithTimeout(cmd *exec.Cmd, timeout time.Duration) ([]byte, error) {
	var buf strings.Builder
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	timer := time.AfterFunc(timeout, func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // Setsid: pid is the group
		}
	})
	err := cmd.Wait()
	timer.Stop()
	return []byte(buf.String()), err
}

func runGit(t *TenantIdentity, dir string, timeout time.Duration, args ...string) (string, error) {
	out, err := runWithTimeout(gitCmd(t, dir, args...), timeout)
	s := strings.TrimSpace(string(out))
	if err != nil {
		if len(s) > 600 {
			s = s[len(s)-600:]
		}
		if s == "" {
			s = err.Error()
		}
		return s, fmt.Errorf("%s", s)
	}
	return s, nil
}

var (
	gitRemoteRe = regexp.MustCompile(`^(https://[^\s'"\\]+|git@[A-Za-z0-9.-]+:[A-Za-z0-9._/~-]+|ssh://[^\s'"\\]+)$`)
	gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,100}$`)
)

func validGitRemote(remote string) error {
	if !gitRemoteRe.MatchString(remote) || strings.HasPrefix(remote, "-") {
		return fmt.Errorf("use an https://, ssh:// or git@host:path repository address")
	}
	if strings.HasPrefix(remote, "https://") {
		if _, err := ValidateRemoteURL(remote); err != nil {
			return err
		}
	}
	return nil
}

func validGitBranch(b string) error {
	if b == "" {
		return nil
	}
	if !gitBranchRe.MatchString(b) || strings.HasPrefix(b, "-") || strings.Contains(b, "..") {
		return fmt.Errorf("%q is not a branch name", b)
	}
	return nil
}

// EnsureDeployKey creates the account's SSH deploy key once and returns the public key.
func (c *ClientService) EnsureDeployKey(username string) (string, error) {
	t, err := LookupTenant(username)
	if err != nil {
		return "", err
	}
	key := filepath.Join(t.Home, ".ssh", "akpanel_deploy")
	if _, err := os.Stat(key + ".pub"); err != nil {
		if err := t.Do(func() error { return os.MkdirAll(filepath.Join(t.Home, ".ssh"), 0700) }); err != nil {
			return "", err
		}
		host, _ := os.Hostname()
		if out, err := t.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-C", username+"@"+host+" (AKpanel deploy key)", "-f", key).CombinedOutput(); err != nil {
			return "", fmt.Errorf("ssh-keygen: %s", strings.TrimSpace(string(out)))
		}
	}
	// As the account: root would follow a link to any file and show it to the client.
	var b []byte
	err = t.Do(func() (err error) { b, err = os.ReadFile(key + ".pub"); return err })
	if err != nil {
		return "", err
	}
	pub := strings.TrimSpace(string(b))
	if !strings.HasPrefix(pub, "ssh-") || strings.Contains(pub, "\n") {
		return "", fmt.Errorf("%s.pub is not a public key: delete it and try again", key)
	}
	return pub, nil
}

// ListGitRepos returns the account's repositories.
func (c *ClientService) ListGitRepos(username string) []GitRepo {
	out := []GitRepo{}
	for _, r := range readGitRepos() {
		if r.Owner == username {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// GitCreateRequest clones a remote repository, or starts an empty one when Remote is "".
type GitCreateRequest struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Remote    string `json:"remote"`
	Branch    string `json:"branch"`
	DeployCmd string `json:"deploy_command"`
}

// CreateGitRepo clones (in the background) or initialises a repository.
func (c *ClientService) CreateGitRepo(username string, req GitCreateRequest) (*GitRepo, string, error) {
	t, err := LookupTenant(username)
	if err != nil {
		return nil, "", err
	}
	req.Remote = strings.TrimSpace(req.Remote)
	req.Branch = strings.TrimSpace(req.Branch)
	if req.Remote != "" {
		if err := validGitRemote(req.Remote); err != nil {
			return nil, "", err
		}
	}
	if err := validGitBranch(req.Branch); err != nil {
		return nil, "", err
	}
	dir, err := c.resolveJailPath(username, req.Path)
	if err != nil {
		return nil, "", err
	}
	if dir == filepath.Clean(paths.UserHome(username)) {
		return nil, "", fmt.Errorf("choose a folder inside your home, such as repositories/site")
	}
	for _, r := range readGitRepos() {
		if r.Path == dir {
			return nil, "", fmt.Errorf("%s is already a managed repository", dir)
		}
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil || req.Remote != "" {
			return nil, "", fmt.Errorf("%s is not empty: choose an empty or new folder", dir)
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(dir)
	}
	token := make([]byte, 20)
	_, _ = rand.Read(token)
	repo := GitRepo{
		ID: fmt.Sprintf("g%d", time.Now().UnixNano()), Owner: username, Name: name, Path: dir,
		Remote: req.Remote, Branch: req.Branch, DeployCmd: strings.TrimSpace(req.DeployCmd),
		HookToken: hex.EncodeToString(token), CreatedAt: time.Now().Format("2006-01-02 15:04"),
	}
	if err := t.Do(func() error { return os.MkdirAll(filepath.Dir(dir), 0755) }); err != nil {
		return nil, "", err
	}

	gitMu.Lock()
	list := append(readGitRepos(), repo)
	err = writeGitRepos(list)
	gitMu.Unlock()
	if err != nil {
		return nil, "", err
	}

	if req.Remote == "" {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			if err := t.Do(func() error { return os.MkdirAll(dir, 0755) }); err != nil {
				return nil, "", err
			}
			branch := req.Branch
			if branch == "" {
				branch = "main"
			}
			if out, err := runGit(t, dir, time.Minute, "init", "-b", branch); err != nil {
				c.forgetRepo(repo.ID)
				return nil, "", fmt.Errorf("git init: %s", out)
			}
		}
		return &repo, "", nil
	}

	task, err := tasks.GetRegistry().Create("git_clone", username+":"+repo.ID, "Clone "+req.Remote)
	if err != nil {
		return nil, "", err
	}
	go func() {
		reg := tasks.GetRegistry()
		_ = reg.UpdateProgress(task.ID, "Clone", 15, "Cloning "+req.Remote)
		args := []string{"clone", "--progress", "--no-recurse-submodules"}
		if req.Branch != "" {
			args = append(args, "--branch", req.Branch)
		}
		args = append(args, "--", req.Remote, dir)
		out, err := runGit(t, "", 20*time.Minute, args...)
		if err != nil {
			c.forgetRepo(repo.ID)
			hint := ""
			if strings.Contains(out, "Permission denied (publickey)") || strings.Contains(out, "could not read Username") || strings.Contains(out, "Authentication failed") {
				hint = " — for a private repository, add the deploy key shown on this page to the repository first"
			}
			_ = reg.Fail(task.ID, lastLine(out)+hint, out)
			return
		}
		if req.Branch == "" {
			if b, err := runGit(t, dir, 30*time.Second, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
				updateGitRepo(repo.ID, func(r *GitRepo) { r.Branch = b })
			}
		}
		_ = reg.Complete(task.ID, "Cloned into "+dir)
	}()
	return &repo, task.ID, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (c *ClientService) forgetRepo(id string) {
	gitMu.Lock()
	defer gitMu.Unlock()
	list := readGitRepos()
	kept := list[:0]
	for _, r := range list {
		if r.ID != id {
			kept = append(kept, r)
		}
	}
	_ = writeGitRepos(kept)
}

// GitRepoState is what the repository page shows.
type GitRepoState struct {
	Branch   string      `json:"branch"`
	Branches []string    `json:"branches"`
	Head     string      `json:"head"`
	Dirty    []string    `json:"dirty"`
	Ahead    int         `json:"ahead"`
	Behind   int         `json:"behind"`
	Log      []GitCommit `json:"log"`
	Error    string      `json:"error,omitempty"`
}

// GitCommit is one line of the history.
type GitCommit struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
}

// GitRepoInfo reads the live state of a repository.
func (c *ClientService) GitRepoInfo(username, id string) (*GitRepoState, error) {
	r, err := c.accountRepo(username, id)
	if err != nil {
		return nil, err
	}
	t, err := LookupTenant(username)
	if err != nil {
		return nil, err
	}
	st := &GitRepoState{Branches: []string{}, Dirty: []string{}, Log: []GitCommit{}}
	if _, err := os.Stat(filepath.Join(r.Path, ".git")); err != nil {
		st.Error = "the repository folder is missing or not cloned yet"
		return st, nil
	}
	// runGit returns git's error text with the error, so only keep output on success. A new
	// repository has no commit yet: symbolic-ref still names its branch.
	if out, err := runGit(t, r.Path, 20*time.Second, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		st.Branch = out
	} else if out, err := runGit(t, r.Path, 20*time.Second, "rev-parse", "--short", "HEAD"); err == nil {
		st.Branch = "detached at " + out
	}
	if out, err := runGit(t, r.Path, 20*time.Second, "rev-parse", "--short", "HEAD"); err == nil {
		st.Head = out
	}
	if out, err := runGit(t, r.Path, 20*time.Second, "branch", "-a", "--format=%(refname:short)"); err == nil {
		seen := map[string]bool{}
		for _, b := range strings.Split(out, "\n") {
			b = strings.TrimPrefix(strings.TrimSpace(b), "origin/")
			if b != "" && b != "HEAD" && b != "origin" && !seen[b] {
				seen[b] = true
				st.Branches = append(st.Branches, b)
			}
		}
	}
	if out, err := runGit(t, r.Path, 20*time.Second, "status", "--porcelain"); err == nil && out != "" {
		lines := strings.Split(out, "\n")
		if len(lines) > 50 {
			lines = lines[:50]
		}
		st.Dirty = lines
	}
	if out, err := runGit(t, r.Path, 20*time.Second, "rev-list", "--left-right", "--count", "HEAD...@{upstream}"); err == nil {
		if f := strings.Fields(out); len(f) == 2 {
			st.Ahead, _ = strconv.Atoi(f[0])
			st.Behind, _ = strconv.Atoi(f[1])
		}
	}
	if out, err := runGit(t, r.Path, 20*time.Second, "log", "-20", "--format=%h%x1f%an%x1f%ad%x1f%s", "--date=format:%Y-%m-%d %H:%M"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Split(line, "\x1f"); len(f) == 4 {
				st.Log = append(st.Log, GitCommit{Hash: f[0], Author: f[1], Date: f[2], Subject: f[3]})
			}
		}
	}
	return st, nil
}

// GitAction runs pull | fetch | checkout | deploy on a repository and returns its output.
func (c *ClientService) GitAction(username, id, action, branch string) (string, error) {
	r, err := c.accountRepo(username, id)
	if err != nil {
		return "", err
	}
	t, err := LookupTenant(username)
	if err != nil {
		return "", err
	}
	switch action {
	case "fetch":
		return runGit(t, r.Path, 5*time.Minute, "fetch", "--prune", "origin")
	case "pull":
		return runGit(t, r.Path, 10*time.Minute, "pull", "--ff-only")
	case "checkout":
		if err := validGitBranch(branch); err != nil || branch == "" {
			return "", fmt.Errorf("choose a branch")
		}
		out, err := runGit(t, r.Path, 2*time.Minute, "checkout", branch)
		if err == nil {
			updateGitRepo(r.ID, func(x *GitRepo) { x.Branch = branch })
		}
		return out, err
	case "deploy":
		return c.deployRepo(r, t)
	}
	return "", fmt.Errorf("unknown action")
}

var gitDeploying sync.Map

// deployRepo pulls, then runs the deploy command as the account.
func (c *ClientService) deployRepo(r *GitRepo, t *TenantIdentity) (string, error) {
	// One deploy per repository at a time: webhooks are retried and pushes come in bursts.
	if _, busy := gitDeploying.LoadOrStore(r.ID, true); busy {
		return "", fmt.Errorf("a deploy of this repository is already running")
	}
	defer gitDeploying.Delete(r.ID)
	var log strings.Builder
	if r.Remote != "" {
		out, err := runGit(t, r.Path, 10*time.Minute, "pull", "--ff-only")
		log.WriteString("$ git pull --ff-only\n" + out + "\n")
		if err != nil {
			c.markDeploy(r.ID, false)
			return log.String(), err
		}
	}
	if r.DeployCmd != "" {
		cmd := t.Command("bash", "-lc", r.DeployCmd)
		cmd.Dir = r.Path
		cmd.Env = append(cmd.Env, "PATH="+accountToolPath(t.Username))
		out, err := runWithTimeout(cmd, 15*time.Minute)
		s := string(out)
		if len(s) > 8000 {
			s = "…" + s[len(s)-8000:]
		}
		log.WriteString("$ " + r.DeployCmd + "\n" + s)
		if err != nil {
			c.markDeploy(r.ID, false)
			return log.String(), fmt.Errorf("the deploy command failed: %v", err)
		}
	}
	c.markDeploy(r.ID, true)
	return log.String(), nil
}

// accountToolPath is the PATH deploy commands run with: the account's PHP version first,
// then Node.js and Composer.
func accountToolPath(username string) string {
	p := "/usr/local/bin:/usr/bin:/bin"
	if dirs, err := filepath.Glob("/opt/akpanel/node/*/bin"); err == nil && len(dirs) > 0 {
		sort.Strings(dirs)
		p = dirs[len(dirs)-1] + ":" + p
	}
	return filepath.Join(paths.UserHome(username), ".local", "bin") + ":" + p
}

func (c *ClientService) markDeploy(id string, ok bool) {
	updateGitRepo(id, func(r *GitRepo) {
		r.LastDeploy = time.Now().Format("2006-01-02 15:04:05")
		r.LastDeployOK = ok
	})
}

// UpdateGitRepo changes the deploy settings of a repository.
func (c *ClientService) UpdateGitRepo(username, id, deployCmd string, autoDeploy bool) error {
	if _, err := c.accountRepo(username, id); err != nil {
		return err
	}
	if len(deployCmd) > 2000 {
		return fmt.Errorf("the deploy command is too long")
	}
	updateGitRepo(id, func(r *GitRepo) {
		r.DeployCmd = strings.TrimSpace(deployCmd)
		r.AutoDeploy = autoDeploy
	})
	return nil
}

// RemoveGitRepo stops managing a repository, optionally deleting its folder.
func (c *ClientService) RemoveGitRepo(username, id string, deleteFiles bool) error {
	r, err := c.accountRepo(username, id)
	if err != nil {
		return err
	}
	c.forgetRepo(id)
	if deleteFiles {
		if t, err := LookupTenant(username); err == nil && strings.HasPrefix(r.Path, t.Home+"/") {
			_ = t.Command("rm", "-rf", "--one-file-system", "--", r.Path).Run()
		}
	}
	return nil
}

// GitWebhook pulls and deploys the repository whose token matches (GitHub, GitLab,
// Bitbucket… all just POST to the URL). It answers at once; the deploy runs in the background.
func GitWebhook(token string) error {
	if len(token) != 40 {
		return fmt.Errorf("unknown hook")
	}
	for _, r := range readGitRepos() {
		if subtle.ConstantTimeCompare([]byte(r.HookToken), []byte(token)) == 1 {
			if !r.AutoDeploy {
				return fmt.Errorf("automatic deploy is off for this repository")
			}
			t, err := LookupTenant(r.Owner)
			if err != nil {
				return err
			}
			r := r
			go func() { _, _ = GetClientService().deployRepo(&r, t) }()
			return nil
		}
	}
	return fmt.Errorf("unknown hook")
}
