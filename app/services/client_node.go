package services

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"goravel/app/models"
	"goravel/app/services/tasks"
)

// Node.js applications of hosting accounts. Each app is a systemd service running as the
// account inside its resource slice (so the account's RAM/CPU limits apply), listening on
// 127.0.0.1:<port>; its domain is switched to a reverse proxy to that port. Environment
// variables live in a root-only file systemd reads.

const (
	nodeAppsPath = "/etc/akpanel/node_apps.json"
	nodeEnvDir   = "/etc/akpanel/node"
	nodePortMin  = 30000
	nodePortMax  = 39999
)

// NodeApp is one application.
type NodeApp struct {
	ID        string            `json:"id"`
	Owner     string            `json:"owner"`
	Name      string            `json:"name"`
	Domain    string            `json:"domain"`
	Root      string            `json:"root"`
	Startup   string            `json:"startup"` // file (server.js) or "npm:<script>"
	Node      string            `json:"node"`    // major version
	Port      int               `json:"port"`
	Mode      string            `json:"mode"` // production | development
	Env       map[string]string `json:"env"`
	Enabled   bool              `json:"enabled"`
	CreatedAt string            `json:"created_at"`
}

var nodeMu sync.Mutex

func readNodeApps() []NodeApp {
	var out []NodeApp
	if b, err := os.ReadFile(nodeAppsPath); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func writeNodeApps(list []NodeApp) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(nodeAppsPath, b, 0600)
}

func nodeUnit(a NodeApp) string { return fmt.Sprintf("akpanel-node-%s-%s.service", a.Owner, a.ID) }

func (c *ClientService) accountNodeApp(username, id string) (*NodeApp, error) {
	for _, a := range readNodeApps() {
		if a.ID == id && a.Owner == username {
			a := a
			return &a, nil
		}
	}
	return nil, fmt.Errorf("application not found")
}

var (
	nodeStartupRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	nodeScriptRe  = regexp.MustCompile(`^[A-Za-z0-9:._-]{1,60}$`)
	nodeEnvKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,100}$`)
	nodeAppNameRe = regexp.MustCompile(`^[A-Za-z0-9 ._-]{1,60}$`)
	nodeMajorRe   = regexp.MustCompile(`^[0-9]{1,3}$`)
)

func freeNodePort(apps []NodeApp) (int, error) {
	used := map[int]bool{}
	for _, a := range apps {
		used[a.Port] = true
	}
	for p := nodePortMin; p <= nodePortMax; p++ {
		if used[p] {
			continue
		}
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			continue
		}
		l.Close()
		return p, nil
	}
	return 0, fmt.Errorf("no free port for the application")
}

// NodeAppRequest creates or updates an app.
type NodeAppRequest struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Domain  string            `json:"domain"`
	Root    string            `json:"root"`
	Startup string            `json:"startup"`
	Node    string            `json:"node"`
	Mode    string            `json:"mode"`
	Env     map[string]string `json:"env"`
}

func (c *ClientService) validateNodeRequest(username string, req *NodeAppRequest) error {
	req.Name = strings.TrimSpace(req.Name)
	if !nodeAppNameRe.MatchString(req.Name) {
		return fmt.Errorf("give the application a short name")
	}
	// The version and folder go into a systemd unit: a newline there would add directives
	// (User=root), so both are checked strictly.
	if !nodeMajorRe.MatchString(req.Node) || NodeBin(req.Node) == "" {
		return fmt.Errorf("Node.js %s is not installed on this server", req.Node)
	}
	root, err := c.resolveJailPath(username, req.Root)
	if err != nil {
		return err
	}
	if root == filepath.Clean(LookupHome(username)) {
		return fmt.Errorf("choose the application folder inside your home, such as apps/api")
	}
	if strings.ContainsAny(root, " \t\"'$%\\") || strings.IndexFunc(root, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return fmt.Errorf("the application folder name cannot contain spaces, quotes or control characters")
	}
	req.Root = root
	req.Startup = strings.TrimSpace(req.Startup)
	if strings.HasPrefix(req.Startup, "npm:") {
		if !nodeScriptRe.MatchString(strings.TrimPrefix(req.Startup, "npm:")) {
			return fmt.Errorf("invalid npm script name")
		}
	} else if !nodeStartupRe.MatchString(req.Startup) || strings.Contains(req.Startup, "..") || strings.HasPrefix(req.Startup, "/") {
		return fmt.Errorf("the startup file must be a path inside the application folder, such as server.js")
	}
	if req.Mode != "development" {
		req.Mode = "production"
	}
	if len(req.Env) > 100 {
		return fmt.Errorf("at most 100 environment variables")
	}
	for k, v := range req.Env {
		if !nodeEnvKeyRe.MatchString(k) || k == "PORT" || k == "HOST" {
			return fmt.Errorf("%q cannot be used as a variable name", k)
		}
		if strings.ContainsAny(v, "\n\r") || len(v) > 4096 {
			return fmt.Errorf("the value of %s must be a single line", k)
		}
	}
	return nil
}

// LookupHome returns an account's home folder.
func LookupHome(username string) string {
	if t, err := LookupTenant(username); err == nil {
		return t.Home
	}
	return filepath.Join("/home", username)
}

// ListNodeApps returns the account's apps with their live state.
func (c *ClientService) ListNodeApps(username string) []map[string]any {
	out := []map[string]any{}
	apps := readNodeApps()
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	for _, a := range apps {
		if a.Owner != username {
			continue
		}
		b, _ := json.Marshal(a)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		for k, v := range nodeUnitState(a) {
			m[k] = v
		}
		out = append(out, m)
	}
	return out
}

func nodeUnitState(a NodeApp) map[string]any {
	out, _ := exec.Command("systemctl", "show", nodeUnit(a), "-p", "ActiveState,SubState,MainPID,MemoryCurrent,ExecMainStartTimestamp,NRestarts").Output()
	st := map[string]any{"state": "stopped"}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "ActiveState":
			st["state"] = v
		case "SubState":
			st["sub_state"] = v
		case "MainPID":
			st["pid"], _ = strconv.Atoi(v)
		case "MemoryCurrent":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				st["memory_mb"] = n / 1048576
			}
		case "ExecMainStartTimestamp":
			st["started_at"] = v
		case "NRestarts":
			st["restarts"], _ = strconv.Atoi(v)
		}
	}
	return st
}

func systemdQuote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`).Replace(v) + `"`
}

func writeNodeUnit(a NodeApp) error {
	bin := NodeBin(a.Node)
	if bin == "" {
		return fmt.Errorf("Node.js %s is not installed", a.Node)
	}
	exec_ := fmt.Sprintf("%s/node %s", bin, systemdQuote(filepath.Join(a.Root, a.Startup)))
	if strings.HasPrefix(a.Startup, "npm:") {
		exec_ = fmt.Sprintf("%s/npm run %s", bin, strings.TrimPrefix(a.Startup, "npm:"))
	}
	slice := ""
	if _, err := os.Stat(fmt.Sprintf("/etc/systemd/system/akpuser-%s.slice", a.Owner)); err == nil {
		slice = fmt.Sprintf("Slice=akpuser-%s.slice\n", a.Owner)
	}
	unit := fmt.Sprintf(`# Managed by AKpanel (Node.js app %s)
[Unit]
Description=AKpanel Node.js app %s (%s)
After=network.target

[Service]
Type=simple
User=%s
Group=%s
WorkingDirectory=%s
Environment=NODE_ENV=%s
Environment=PORT=%d
Environment=HOST=127.0.0.1
Environment=PATH=%s:/usr/local/bin:/usr/bin:/bin
Environment=HOME=%s
EnvironmentFile=-%s
ExecStart=%s
Restart=on-failure
RestartSec=3
%sNoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full
UMask=0027

[Install]
WantedBy=multi-user.target
`, a.ID, a.Name, a.Owner, a.Owner, a.Owner, a.Root, a.Mode, a.Port, bin, LookupHome(a.Owner),
		filepath.Join(nodeEnvDir, a.ID+".env"), exec_, slice)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", nodeUnit(a)), []byte(unit), 0644); err != nil {
		return err
	}
	_ = os.MkdirAll(nodeEnvDir, 0700)
	var env strings.Builder
	keys := make([]string, 0, len(a.Env))
	for k := range a.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env.WriteString(k + "=" + systemdQuote(a.Env[k]) + "\n")
	}
	if err := os.WriteFile(filepath.Join(nodeEnvDir, a.ID+".env"), []byte(env.String()), 0600); err != nil {
		return err
	}
	return exec.Command("systemctl", "daemon-reload").Run()
}

// pointDomainAtApp switches a domain to proxy to the app's port (port 0 puts it back on PHP).
func pointDomainAtApp(domainName string, port int) error {
	if panelOrm() == nil {
		return nil
	}
	fields := map[string]any{"site_type": "proxy", "proxy_port": port, "proxy_host": "127.0.0.1"}
	if port == 0 {
		fields = map[string]any{"site_type": "php", "proxy_port": 0, "proxy_host": ""}
	}
	if _, err := panelOrm().Query().Model(&models.Website{}).Where("domain = ?", domainName).Update(fields); err != nil {
		return err
	}
	row := lookupWebsiteRow(domainName)
	if row == nil {
		return fmt.Errorf("%s not found", domainName)
	}
	_, err := GetWebStack().ApplySite(websiteConfigFromRow(row))
	return err
}

// SaveNodeApp creates an app (no ID) or updates one, then (re)starts it.
func (c *ClientService) SaveNodeApp(username string, req NodeAppRequest) (*NodeApp, error) {
	if err := c.validateNodeRequest(username, &req); err != nil {
		return nil, err
	}
	nodeMu.Lock()
	defer nodeMu.Unlock()
	apps := readNodeApps()
	var app *NodeApp
	for i := range apps {
		if apps[i].ID == req.ID && req.ID != "" {
			if apps[i].Owner != username {
				return nil, fmt.Errorf("application not found")
			}
			app = &apps[i]
		}
	}
	domainChanged := false
	if app == nil {
		port, err := freeNodePort(apps)
		if err != nil {
			return nil, err
		}
		apps = append(apps, NodeApp{ID: fmt.Sprintf("n%d", time.Now().UnixNano()%1e10), Owner: username, Port: port, Enabled: true, CreatedAt: time.Now().Format("2006-01-02 15:04")})
		app = &apps[len(apps)-1]
		domainChanged = req.Domain != ""
	} else if app.Domain != req.Domain {
		domainChanged = true
	}
	oldDomain := app.Domain
	if req.Domain != "" {
		row, err := ownedSite(username, req.Domain)
		if err != nil {
			return nil, err
		}
		for _, other := range apps {
			if other.Domain == row.Domain && other.ID != app.ID {
				return nil, fmt.Errorf("%s already serves %s", row.Domain, other.Name)
			}
		}
		if GetSiteExtras(row.Domain).AliasOf != "" {
			return nil, fmt.Errorf("%s is a parked domain; pick its main domain or a subdomain", row.Domain)
		}
	}
	app.Name, app.Domain, app.Root, app.Startup, app.Node, app.Mode, app.Env = req.Name, req.Domain, req.Root, req.Startup, req.Node, req.Mode, req.Env
	if app.Env == nil {
		app.Env = map[string]string{}
	}
	t, err := LookupTenant(username)
	if err != nil {
		return nil, err
	}
	_ = t.Do(func() error { return os.MkdirAll(app.Root, 0755) })
	if !strings.HasPrefix(app.Startup, "npm:") {
		entry := filepath.Join(app.Root, app.Startup)
		if _, err := os.Stat(entry); os.IsNotExist(err) {
			// A starter app so the domain answers right away.
			_ = t.Do(func() error {
				_ = os.MkdirAll(filepath.Dir(entry), 0755)
				return os.WriteFile(entry, []byte(nodeStarter), 0644)
			})
		}
	}
	if err := writeNodeApps(apps); err != nil {
		return nil, err
	}
	if err := writeNodeUnit(*app); err != nil {
		return nil, err
	}
	unit := nodeUnit(*app)
	if app.Enabled {
		_ = exec.Command("systemctl", "enable", unit).Run()
		_ = exec.Command("systemctl", "restart", unit).Run()
	}
	if domainChanged {
		if oldDomain != "" {
			_ = pointDomainAtApp(oldDomain, 0)
		}
		if app.Domain != "" {
			if err := pointDomainAtApp(app.Domain, app.Port); err != nil {
				return app, fmt.Errorf("the app runs, but %s could not be pointed at it: %w", app.Domain, err)
			}
		}
	}
	return app, nil
}

const nodeStarter = `// Starter app created by AKpanel — replace it with your own.
const http = require('http');
const port = process.env.PORT || 3000;
http.createServer((req, res) => {
  res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' });
  res.end('Node.js ' + process.version + ' is running.\n');
}).listen(port, process.env.HOST || '127.0.0.1');
`

// NodeAppAction runs start | stop | restart on an app.
func (c *ClientService) NodeAppAction(username, id, action string) error {
	a, err := c.accountNodeApp(username, id)
	if err != nil {
		return err
	}
	unit := nodeUnit(*a)
	switch action {
	case "start", "restart":
		_ = exec.Command("systemctl", "enable", unit).Run()
		c.setNodeEnabled(a.ID, true)
		if out, err := exec.Command("systemctl", action, unit).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %s", action, lastLine(string(out)))
		}
	case "stop":
		_ = exec.Command("systemctl", "disable", unit).Run()
		c.setNodeEnabled(a.ID, false)
		if out, err := exec.Command("systemctl", "stop", unit).CombinedOutput(); err != nil {
			return fmt.Errorf("stop: %s", lastLine(string(out)))
		}
	default:
		return fmt.Errorf("unknown action")
	}
	return nil
}

func (c *ClientService) setNodeEnabled(id string, on bool) {
	nodeMu.Lock()
	defer nodeMu.Unlock()
	apps := readNodeApps()
	for i := range apps {
		if apps[i].ID == id {
			apps[i].Enabled = on
		}
	}
	_ = writeNodeApps(apps)
}

// NodeAppLogs returns the last lines the app printed.
func (c *ClientService) NodeAppLogs(username, id string) (string, error) {
	a, err := c.accountNodeApp(username, id)
	if err != nil {
		return "", err
	}
	out, _ := exec.Command("journalctl", "-u", nodeUnit(*a), "-n", "300", "--no-pager", "-o", "short-iso").CombinedOutput()
	return string(out), nil
}

// StartNodeCommand runs npm install or an npm script as the account (background task).
func (c *ClientService) StartNodeCommand(username, id, command, script string) (string, error) {
	a, err := c.accountNodeApp(username, id)
	if err != nil {
		return "", err
	}
	bin := NodeBin(a.Node)
	if bin == "" {
		return "", fmt.Errorf("Node.js %s is not installed", a.Node)
	}
	var args []string
	switch command {
	case "install":
		args = []string{"install", "--no-audit", "--no-fund"}
		if a.Mode == "production" {
			args = append(args, "--omit=dev")
		}
	case "ci":
		args = []string{"ci", "--no-audit", "--no-fund"}
	case "run":
		if !nodeScriptRe.MatchString(script) {
			return "", fmt.Errorf("invalid script name")
		}
		args = []string{"run", script}
	default:
		return "", fmt.Errorf("unknown command")
	}
	t, err := LookupTenant(username)
	if err != nil {
		return "", err
	}
	task, err := tasks.GetRegistry().Create("node_cmd", username+":"+a.ID, "npm "+strings.Join(args[:min(2, len(args))], " ")+" · "+a.Name)
	if err != nil {
		return "", err
	}
	go func() {
		reg := tasks.GetRegistry()
		_ = reg.UpdateProgress(task.ID, "npm", 20, "$ npm "+strings.Join(args, " "))
		cmd := t.Command(filepath.Join(bin, "npm"), args...)
		cmd.Dir = a.Root
		cmd.Env = append(cmd.Env, "PATH="+bin+":/usr/local/bin:/usr/bin:/bin", "NODE_ENV="+a.Mode, "npm_config_cache="+filepath.Join(t.Home, ".npm"))
		out, err := runWithTimeout(cmd, 20*time.Minute)
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) > 60 {
			lines = lines[len(lines)-60:]
		}
		for _, l := range lines {
			_ = reg.UpdateProgress(task.ID, "", -1, l)
		}
		if err != nil {
			_ = reg.Fail(task.ID, "npm failed: "+lastLine(string(out)), "")
			return
		}
		_ = reg.Complete(task.ID, "Finished")
	}()
	return task.ID, nil
}

// NodePackageScripts reads the scripts of the app's package.json.
func (c *ClientService) NodePackageScripts(username, id string) ([]string, error) {
	a, err := c.accountNodeApp(username, id)
	if err != nil {
		return nil, err
	}
	t, err := LookupTenant(username)
	if err != nil {
		return nil, err
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	_ = t.Do(func() error {
		b, err := os.ReadFile(filepath.Join(a.Root, "package.json"))
		if err == nil {
			_ = json.Unmarshal(b, &pkg)
		}
		return nil
	})
	out := []string{}
	for k := range pkg.Scripts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// DeleteNodeApp stops and removes an app; its domain goes back to PHP. Files stay.
func (c *ClientService) DeleteNodeApp(username, id string) error {
	a, err := c.accountNodeApp(username, id)
	if err != nil {
		return err
	}
	unit := nodeUnit(*a)
	_ = exec.Command("systemctl", "disable", "--now", unit).Run()
	_ = os.Remove(filepath.Join("/etc/systemd/system", unit))
	_ = os.Remove(filepath.Join(nodeEnvDir, a.ID+".env"))
	_ = exec.Command("systemctl", "daemon-reload").Run()
	nodeMu.Lock()
	apps := readNodeApps()
	kept := apps[:0]
	for _, x := range apps {
		if x.ID != a.ID {
			kept = append(kept, x)
		}
	}
	err = writeNodeApps(kept)
	nodeMu.Unlock()
	if a.Domain != "" {
		_ = pointDomainAtApp(a.Domain, 0)
	}
	return err
}

// ForgetAccountRecords drops the panel's records of an account's git repositories and
// installed applications (their files went with the home folder).
func ForgetAccountRecords(username string) {
	gitMu.Lock()
	repos := readGitRepos()
	keptRepos := repos[:0]
	for _, r := range repos {
		if r.Owner != username {
			keptRepos = append(keptRepos, r)
		}
	}
	_ = writeGitRepos(keptRepos)
	gitMu.Unlock()
	appMu.Lock()
	apps := readAppInstalls()
	keptApps := apps[:0]
	for _, a := range apps {
		if a.Owner != username {
			keptApps = append(keptApps, a)
		}
	}
	_ = writeAppInstalls(keptApps)
	appMu.Unlock()
	_ = os.Remove(cloudflareSecretPath(username))
}

// RemoveAccountNodeApps deletes every app of an account (account deletion).
func RemoveAccountNodeApps(username string) {
	c := GetClientService()
	for _, a := range readNodeApps() {
		if a.Owner == username {
			_ = c.DeleteNodeApp(username, a.ID)
		}
	}
}
