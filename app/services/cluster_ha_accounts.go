package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goravel/app/models"
	"goravel/app/paths"
	"goravel/app/services/tasks"
)

// Accounts in a high-availability group. The account's home lives on the group's shared
// storage and is bind-mounted at /home/<user> on every web server (same UID everywhere).
// The account is provisioned in full on the group's first server (files, databases,
// mail, DNS zone, certificate), then on every other member with only what each server
// needs to serve it (Linux user, PHP pool, vhosts). Its domain joins the group's
// distribution: DNS answers with the members that pass the health check.

func haHomePath(group, user string) string { return filepath.Join(haMountPoint(group), "home", user) }

// mountHAHome binds the account's shared home to /home/<user> on this server.
func mountHAHome(st HAStep) (string, error) {
	user := st.Params["user"]
	if !IsValidAccountUsername(user) {
		return "", fmt.Errorf("bad account name")
	}
	uid := st.Params["uid"]
	if _, err := os.Stat(haMountPoint(st.Group)); err != nil || exec.Command("mountpoint", "-q", haMountPoint(st.Group)).Run() != nil {
		return "", fmt.Errorf("the group's shared files are not mounted here")
	}
	src := haHomePath(st.Group, user)
	if err := os.MkdirAll(src, 0710); err != nil {
		return "", err
	}
	if uid != "" {
		_ = exec.Command("chown", uid+":"+uid, src).Run()
	}
	dst := "/home/" + user
	_ = os.MkdirAll(dst, 0710)
	unit := "home-" + user + ".mount"
	body := fmt.Sprintf(`# Managed by AKpanel: home of %s on the shared files of HA group %s.
[Unit]
Description=AKpanel HA home of %s
Requires=%s
After=%s

[Mount]
What=%s
Where=%s
Type=none
Options=bind

[Install]
WantedBy=multi-user.target
`, user, st.Group, user, haUnit(st.Group), haUnit(st.Group), src, dst)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", unit), []byte(body), 0644); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	if _, err := runOut(30*time.Second, "systemctl", "enable", "--now", unit); err != nil {
		return "", err
	}
	// Shared sessions: phpredis for every installed PHP, else files in the shared home.
	sessDir := filepath.Join(src, "tmp", "sessions")
	if t, err := LookupTenant(user); err == nil {
		_ = chownTree(src, "tmp", t.UID, t.GID)
		_ = t.Do(func() error { return os.MkdirAll(sessDir, 0700) })
	}
	ensurePHPRedis()
	sess := st.Params["sess"]
	if sess != "" && !strings.HasPrefix(sess, "tcp://") {
		sess = ""
	}
	setHALocalAccount(user, &haLocalAccount{Group: st.Group, DBHost: st.Params["db_host"], Sess: sess})
	return dst + " → " + src, nil
}

// haLocalAccountsPath tells this server which of its accounts belong to an HA group and
// where their databases are (the same address on every member, since the sites' files
// are shared).
var haLocalAccountsPath = "/etc/akpanel/ha_accounts.json"

type haLocalAccount struct {
	Group  string `json:"group"`
	DBHost string `json:"db_host"`
	Sess   string `json:"sess,omitempty"` // phpredis save_path of the group's session store
}

var haLocalMu sync.Mutex

func readHALocalAccounts() map[string]haLocalAccount {
	m := map[string]haLocalAccount{}
	if b, err := os.ReadFile(haLocalAccountsPath); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func setHALocalAccount(user string, a *haLocalAccount) {
	haLocalMu.Lock()
	defer haLocalMu.Unlock()
	m := readHALocalAccounts()
	if a == nil {
		delete(m, user)
	} else {
		if net.ParseIP(a.DBHost) == nil && a.DBHost != HADataHost(a.Group) {
			a.DBHost = ""
		}
		m[user] = *a
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(haLocalAccountsPath, b, 0600)
}

// AccountDBHost is the database host an account's sites connect to: "localhost", or for
// an account of a high-availability group the group's database server.
func AccountDBHost(user string) string {
	haLocalMu.Lock()
	defer haLocalMu.Unlock()
	if a, ok := readHALocalAccounts()[user]; ok && a.DBHost != "" {
		return a.DBHost
	}
	return "localhost"
}

// waitProvision follows a provisioning task here or on a node until it ends.
func waitProvision(server, taskID string) error {
	for i := 0; i < 400; i++ {
		var status, errMsg string
		if server == ClusterLocalID {
			t, err := tasks.GetRegistry().Get(taskID)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(t)
			var v struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			}
			_ = json.Unmarshal(b, &v)
			status, errMsg = v.Status, v.Error
		} else {
			code, body, err := NodePanelGet(server, "/api/users/provision/status", url.Values{"task_id": {taskID}})
			if err != nil || code != http.StatusOK {
				time.Sleep(3 * time.Second)
				continue
			}
			var v struct {
				Data struct {
					Status string `json:"status"`
					Error  string `json:"error"`
				} `json:"data"`
			}
			_ = json.Unmarshal(body, &v)
			status, errMsg = v.Data.Status, v.Data.Error
		}
		switch status {
		case "completed":
			return nil
		case "failed":
			if errMsg == "" {
				errMsg = "provisioning failed"
			}
			return fmt.Errorf("%s", errMsg)
		}
		time.Sleep(3 * time.Second)
	}
	return fmt.Errorf("provisioning did not finish in time")
}

// panelCallOn sends a panel API request to a server of the cluster: through the
// cluster channel to a node, or over loopback here (marked as coming from the cluster,
// so it is handled here and not placed or forwarded again).
func panelCallOn(server, method, path string, body []byte) (int, []byte, error) {
	if server != ClusterLocalID {
		return NodePanelCall(server, method, path, body)
	}
	req, err := http.NewRequest(method, "http://127.0.0.1:2088"+path, strings.NewReader(string(body)))
	if err != nil {
		return 0, nil, err
	}
	auth := NewAuthService()
	tok, err := auth.IssueToken("root", "root_admin", TokenScopeAdmin, 10*time.Minute)
	if err != nil {
		return 0, nil, err
	}
	defer auth.Revoke(tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(FrontHeader, FrontToken())
	req.Header.Set(ClusterViaHeader, FrontToken())
	resp, err := (&http.Client{Timeout: 6 * time.Minute}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, out, nil
}

// provisionOn starts provisioning on a server of the cluster and returns its task id.
func provisionOn(server string, body map[string]any) (string, error) {
	if server != ClusterLocalID {
		if err := SyncPackagesToNode(server); err != nil {
			return "", err
		}
	}
	b, _ := json.Marshal(body)
	code, resp, err := panelCallOn(server, http.MethodPost, "/api/users/provision", b)
	if err != nil {
		return "", err
	}
	var r struct {
		TaskID  string `json:"task_id"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(resp, &r)
	if code != 200 || r.TaskID == "" {
		if r.Message == "" {
			r.Message = fmt.Sprintf("answered %d", code)
		}
		return "", fmt.Errorf("%s", r.Message)
	}
	return r.TaskID, nil
}

// ClusterGroupAccount says whether an account is served by an HA group (primary only).
func ClusterGroupAccount(user string) (HAGroup, string, bool) {
	if GetClusterConfig().Role != "primary" || user == "" {
		return HAGroup{}, "", false
	}
	for _, g := range readHAGroups() {
		if home, ok := g.Accounts[user]; ok {
			return g, home, true
		}
	}
	return HAGroup{}, "", false
}

// ForwardGroupAccount applies an account request to an HA group account: settings that
// every web server keeps (suspension, password, package, PHP, vhosts) go to every member,
// the home member first; the rest goes to the home member only. Deleting releases the
// shared home on the other members first, so their clean-up cannot touch the files.
func ForwardGroupAccount(g HAGroup, home, user, method, path string, body []byte) (int, []byte, error) {
	servers := clusterServers()
	base := path
	if i := strings.IndexByte(base, '?'); i >= 0 {
		base = base[:i]
	}
	others := []string{}
	for _, m := range g.Members {
		if m != home {
			others = append(others, m)
		}
	}
	switch base {
	case "/api/users/delete":
		for _, m := range others {
			if _, err := runStepOn(m, HAStep{Op: "acct-home-off", Group: g.ID, Params: map[string]string{"user": user}}); err != nil {
				return 0, nil, fmt.Errorf("%s: %w", servers[m].Name, err)
			}
			if !memberHasAccount(m, user) {
				continue // never made it there
			}
			if code, resp, err := panelCallOn(m, method, path, body); err != nil || code >= 300 {
				return code, resp, firstErr(err, servers[m].Name)
			}
		}
		code, resp, err := panelCallOn(home, method, path, body)
		if err == nil && code < 300 {
			_, _ = runStepOn(home, HAStep{Op: "acct-home-off", Group: g.ID, Params: map[string]string{"user": user}})
			sessACLOnAll(g, HAStep{Op: "sess-acl", Group: g.ID, Params: map[string]string{"user": user}})
			groupsMu.Lock()
			sec := readHASecrets(g.ID)
			delete(sec.SessAccounts, user)
			_ = writeHASecrets(g.ID, sec)
			list := readHAGroups()
			for i := range list {
				if list[i].ID == g.ID {
					delete(list[i].Accounts, user)
				}
			}
			_ = writeHAGroups(list)
			groupsMu.Unlock()
		}
		return code, resp, err
	case "/api/users/update", "/api/users/suspend", "/api/users/unsuspend", "/api/users/reset-password",
		"/api/users/change-package", "/api/users/repair":
		code, resp, err := panelCallOn(home, method, path, body)
		if err != nil || code >= 300 {
			return code, resp, err
		}
		var failed []string
		for _, m := range others {
			if c, _, err := panelCallOn(m, method, path, body); err != nil || c >= 300 {
				failed = append(failed, servers[m].Name)
			}
		}
		if len(failed) > 0 {
			var r map[string]any
			_ = json.Unmarshal(resp, &r)
			if r == nil {
				r = map[string]any{}
			}
			r["warning"] = "Not applied on " + strings.Join(failed, ", ") + ": use Repair once they answer."
			resp, _ = json.Marshal(r)
		}
		return code, resp, nil
	}
	return panelCallOn(home, method, path, body)
}

func firstErr(err error, name string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return fmt.Errorf("%s refused the change", name)
}

// ProvisionIntoGroup creates an account on every member of a built group, as a task.
func ProvisionIntoGroup(groupID string, body map[string]any) (string, error) {
	var g *HAGroup
	for _, x := range readHAGroups() {
		if x.ID == groupID {
			x := x
			g = &x
		}
	}
	if g == nil {
		return "", fmt.Errorf("unknown group")
	}
	if g.Status != "ready" {
		return "", fmt.Errorf("the group %s is not built yet", g.Name)
	}
	user, _ := body["username"].(string)
	domain, _ := body["main_domain"].(string)
	if !IsValidAccountUsername(user) {
		return "", fmt.Errorf("invalid username")
	}
	t, err := tasks.GetRegistry().Create("user_provision", "root:"+user, "Create "+user+" in group "+g.Name)
	if err != nil {
		return "", err
	}
	go func() {
		reg := tasks.GetRegistry()
		logf := func(pct int, line string) { _ = reg.UpdateProgress(t.ID, "Group", pct, line) }
		servers := clusterServers()
		first := g.Members[0]
		for _, m := range g.Members {
			if m == g.DataServer {
				first = m
			}
		}
		uid := fmt.Sprint(body["uid"])
		// One database address for every member (the sites' configuration is shared).
		dbServer := g.DataServer
		if g.Database.Mode == "galera" && len(g.Database.Members) > 0 {
			dbServer = g.Database.Members[0]
		}
		dbHost := clusterPrivateIP(dbServer, servers)
		if g.DataHost != "" && g.Database.Mode != "galera" {
			dbHost = g.DataHost // follows the data server after a failover
		}
		// Its own user on the group's session store, limited to its own sessions.
		groupsMu.Lock()
		sec := readHASecrets(g.ID)
		if sec.SessAccounts == nil {
			sec.SessAccounts = map[string]string{}
		}
		sp := sec.SessAccounts[user]
		if sp == "" {
			sp = randomToken(24)
			sec.SessAccounts[user] = sp
		}
		werr := writeHASecrets(g.ID, sec)
		groupsMu.Unlock()
		if werr != nil {
			_ = reg.Fail(t.ID, werr.Error(), "")
			return
		}
		sess := ""
		if err := sessACLOnAll(*g, HAStep{Op: "sess-acl", Group: g.ID, Password: sp, Params: map[string]string{"user": user}}); err != nil {
			logf(4, "sessions: "+err.Error()+" (PHP sessions stay in the shared home)")
		} else {
			sessHost := clusterPrivateIP(g.DataServer, servers)
			if g.DataHost != "" {
				sessHost = g.DataHost
			}
			sess = fmt.Sprintf("tcp://%s:%d?auth[]=acct_%s&auth[]=%s&prefix=PHPREDIS_SESSION:%s:", sessHost, haSessionPort, user, sp, user)
		}
		for i, m := range g.Members {
			logf(5+i*5, servers[m].Name+": shared home…")
			if _, err := runStepOn(m, HAStep{Op: "acct-home", Group: g.ID, Params: map[string]string{"user": user, "uid": uid, "db_host": dbHost, "sess": sess}}); err != nil {
				_ = reg.Fail(t.ID, servers[m].Name+": "+err.Error(), "")
				return
			}
		}
		delete(body, "node")
		body["server_ip"] = ""
		logf(20, servers[first].Name+": creating the account (files, databases, mail, DNS, certificate)…")
		id, err := provisionOn(first, body)
		if err == nil {
			err = waitProvision(first, id)
		}
		if err != nil {
			// Nothing of the account is left: release its shared home everywhere.
			for _, m := range g.Members {
				_, _ = runStepOn(m, HAStep{Op: "acct-home-off", Group: g.ID, Params: map[string]string{"user": user}})
			}
			sessACLOnAll(*g, HAStep{Op: "sess-acl", Group: g.ID, Params: map[string]string{"user": user}})
			_ = reg.Fail(t.ID, servers[first].Name+": "+err.Error(), "")
			return
		}
		// From here the account belongs to the group (so it can be deleted as one), but
		// its domain only joins the group's DNS once every member serves it.
		groupsMu.Lock()
		list := readHAGroups()
		for i := range list {
			if list[i].ID == g.ID {
				if list[i].Accounts == nil {
					list[i].Accounts = map[string]string{}
				}
				list[i].Accounts[user] = first
			}
		}
		_ = writeHAGroups(list)
		groupsMu.Unlock()
		accIndexMu.Lock()
		idx := loadAccountIndex()
		idx[user] = ClusterAccount{Node: first, MainDomain: domain, Group: g.ID}
		saveAccountIndex()
		accIndexMu.Unlock()
		pct := 60
		var failed []string
		for _, m := range g.Members {
			if m == first {
				continue
			}
			sb := map[string]any{}
			for k, v := range body {
				sb[k] = v
			}
			sb["ha_secondary"], sb["create_mysql"], sb["autossl"] = true, false, false
			logf(pct, servers[m].Name+": user, PHP pool and vhosts…")
			id, err := provisionOn(m, sb)
			if err == nil {
				err = waitProvision(m, id)
			}
			if err != nil {
				logf(pct, servers[m].Name+": "+err.Error())
				failed = append(failed, servers[m].Name+": "+err.Error())
			}
			pct += 10
		}
		if len(failed) > 0 {
			_ = reg.Fail(t.ID, "The account is on "+servers[first].Name+" but not on every member ("+strings.Join(failed, "; ")+"). Delete it and create it again once they are fixed.", "")
			return
		}
		if domain != "" {
			groupsMu.Lock()
			list := readHAGroups()
			for i := range list {
				if list[i].ID == g.ID {
					list[i].Domains = uniqueStrings(append(list[i].Domains, strings.ToLower(domain)))
				}
			}
			_ = writeHAGroups(list)
			groupsMu.Unlock()
		}
		go CheckHAGroups()
		go SyncHACerts(true)
		_ = reg.Complete(t.ID, user+" is served by every member of "+g.Name)
	}()
	return t.ID, nil
}

// unmountHAHome releases an account's shared home on this server (the files stay on
// the shared storage until the account is deleted on its home server).
func unmountHAHome(st HAStep) (string, error) {
	user := st.Params["user"]
	if !IsValidAccountUsername(user) {
		return "", fmt.Errorf("bad account name")
	}
	unit := "home-" + user + ".mount"
	_ = exec.Command("systemctl", "disable", "--now", unit).Run()
	_ = os.Remove(filepath.Join("/etc/systemd/system", unit))
	_ = exec.Command("systemctl", "daemon-reload").Run()
	setHALocalAccount(user, nil)
	// Empty directories only: a home with files stays (the account still exists).
	_ = os.Remove("/home/" + user)
	if exec.Command("mountpoint", "-q", haMountPoint(st.Group)).Run() == nil {
		_ = os.Remove(haHomePath(st.Group, user))
	}
	return "released", nil
}

// haAccountHome maps every group account to the server that holds it in full.
func haAccountHome() map[string]string {
	out := map[string]string{}
	for _, g := range readHAGroups() {
		for u, s := range g.Accounts {
			out[u] = s + "|" + g.ID + "|" + g.Name
		}
	}
	return out
}

// ensurePHPRedis installs the redis extension for every PHP version here (best effort).
func ensurePHPRedis() {
	dirs, _ := filepath.Glob("/etc/php/*/fpm")
	var pkgs []string
	for _, d := range dirs {
		v := filepath.Base(filepath.Dir(d))
		if _, err := os.Stat(filepath.Join("/etc/php", v, "mods-available", "redis.ini")); err != nil {
			pkgs = append(pkgs, "php"+v+"-redis")
		}
	}
	if len(pkgs) > 0 {
		_, _ = runOut(10*time.Minute, "apt-get", append([]string{"install", "-y"}, pkgs...)...)
	}
}

// haSessionFor is where an account's PHP sessions go when it belongs to an HA group
// (empty when it does not: PHP's default).
func haSessionFor(user, version, home string) (string, string) {
	haLocalMu.Lock()
	a, ok := readHALocalAccounts()[user]
	haLocalMu.Unlock()
	if !ok {
		return "", ""
	}
	if a.Sess != "" {
		if _, err := os.Stat(filepath.Join("/etc/php", version, "mods-available", "redis.ini")); err == nil {
			return "redis", a.Sess
		}
	}
	return "files", filepath.Join(home, "tmp", "sessions")
}

// memberHasAccount says whether a server has the account (true when it cannot tell).
func memberHasAccount(server, user string) bool {
	if server == ClusterLocalID {
		u, err := NewUserAccountService().GetUser(user)
		return err == nil && u != nil
	}
	rows, err := FetchNodeUsers(server)
	if err != nil {
		return true
	}
	for _, r := range rows {
		if r["username"] == user {
			return true
		}
	}
	return false
}

// ── Certificates ─────────────────────────────────────────────────────────────
// The home member issues and renews a group account's certificate (DNS-01 against its
// own zone); the primary copies it to the other members, over the cluster channel,
// whenever it changes.

var (
	certSyncMu   sync.Mutex
	certSyncLast time.Time
)

// certGetStep returns this server's certificate for a domain (step "cert-get").
func certGetStep(st HAStep) (string, error) {
	d := strings.ToLower(st.Params["domain"])
	if ValidateDomainName(d) != nil {
		return "", fmt.Errorf("bad domain")
	}
	if st.Params["fingerprint_only"] == "1" {
		b, err := os.ReadFile(filepath.Join(paths.SSLBase, d, "fullchain.pem"))
		if err != nil {
			return "", nil
		}
		return pemFingerprint(string(b)), nil
	}
	c, err := os.ReadFile(filepath.Join(paths.SSLBase, d, "fullchain.pem"))
	if err != nil {
		return "", nil // none yet
	}
	k, err := os.ReadFile(filepath.Join(paths.SSLBase, d, "privkey.pem"))
	if err != nil {
		return "", nil
	}
	b, _ := json.Marshal(map[string]string{"cert": string(c), "key": string(k)})
	return string(b), nil
}

// certPutStep installs a certificate and rebuilds the account's sites (step "cert-put").
func certPutStep(st HAStep) (string, error) {
	d := strings.ToLower(st.Params["domain"])
	user := st.Params["user"]
	if ValidateDomainName(d) != nil || !IsValidAccountUsername(user) {
		return "", fmt.Errorf("bad domain or account")
	}
	var pem map[string]string
	if err := json.Unmarshal([]byte(st.Params["pem"]), &pem); err != nil {
		return "", fmt.Errorf("bad certificate")
	}
	if err := NewACMEService().InstallCustomCertificate(d, pem["cert"], pem["key"], ""); err != nil {
		return "", err
	}
	n := 0
	if o := panelOrm(); o != nil {
		var rows []models.Website
		if o.Query().Where("owner_username = ?", user).Find(&rows) == nil {
			for i := range rows {
				if _, err := GetWebStack().ApplySite(WebsiteConfigFromRow(&rows[i])); err == nil {
					n++
				}
			}
		}
	}
	return fmt.Sprintf("certificate installed, %d site(s) rebuilt", n), nil
}

func pemFingerprint(pemText string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(pemText)))
	return hex.EncodeToString(sum[:8])
}

// SyncHACerts copies changed certificates of group accounts to the other members. It
// runs from the primary's poll loop at most every ten minutes (force: now).
func SyncHACerts(force bool) {
	if GetClusterConfig().Role != "primary" {
		return
	}
	certSyncMu.Lock()
	if !force && time.Since(certSyncLast) < 10*time.Minute {
		certSyncMu.Unlock()
		return
	}
	certSyncLast = time.Now()
	certSyncMu.Unlock()
	idx := func() map[string]ClusterAccount {
		accIndexMu.Lock()
		defer accIndexMu.Unlock()
		out := map[string]ClusterAccount{}
		for k, v := range loadAccountIndex() {
			out[k] = v
		}
		return out
	}()
	servers := clusterServers()
	for _, g := range readHAGroups() {
		if g.Status != "ready" {
			continue
		}
		for user, home := range g.Accounts {
			d := idx[user].MainDomain
			if d == "" {
				continue
			}
			src, err := runStepOn(home, HAStep{Op: "cert-get", Group: g.ID, Params: map[string]string{"domain": d}})
			if err != nil || src == "" {
				continue
			}
			var pem map[string]string
			if json.Unmarshal([]byte(src), &pem) != nil {
				continue
			}
			want := pemFingerprint(pem["cert"])
			for _, m := range g.Members {
				if m == home || servers[m].Status == "offline" {
					continue
				}
				have, _ := runStepOn(m, HAStep{Op: "cert-get", Group: g.ID, Params: map[string]string{"domain": d, "fingerprint_only": "1"}})
				if have == want {
					continue
				}
				if _, err := runStepOn(m, HAStep{Op: "cert-put", Group: g.ID, Params: map[string]string{"domain": d, "user": user, "pem": src}}); err != nil {
					log.Printf("[AKpanel] HA certificate of %s on %s: %v", d, servers[m].Name, err)
				}
			}
		}
	}
}

// sessACLOnAll changes an account's session-store user on the data server and on every
// live copy of the store (a replica that takes over must know the same users). The data
// server's answer decides.
func sessACLOnAll(g HAGroup, st HAStep) error {
	_, err := runStepOn(g.DataServer, st)
	if g.DataHost != "" && g.Database.Mode == "replica" {
		for _, r := range g.Database.Members {
			if r != g.DataServer {
				_, _ = runStepOn(r, st)
			}
		}
	}
	return err
}
