package services

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Multi-server cluster, phase 2: accounts spread across servers.
//
// Every account lives on exactly one server, which holds its files, databases and mail.
// The primary keeps an index of which server that is, places new accounts on the best
// server, and forwards every account action (from the Users page) to that server, where
// the panel's own API does the work. The forwarding runs over the cluster channel: the
// primary asks the node to call its own /api/users… endpoint locally, as root, and passes
// the answer back. Only those account endpoints can be reached that way.

const (
	clusterAccountsPath = "/etc/akpanel/cluster_accounts.json"
	// ClusterViaHeader marks a request the node received from its primary; its value is
	// the node's in-memory front token, so it cannot be forged from outside.
	ClusterViaHeader = "X-AKpanel-Via-Cluster"
	// ClusterLocalID is the primary itself in placement results and the account index.
	ClusterLocalID = "primary"
)

// clusterPanelPathAllowed lists what the primary may call on a node's panel API.
func clusterPanelPathAllowed(method, path string) bool {
	p := strings.SplitN(path, "?", 2)[0]
	switch {
	case p == "/api/users" || strings.HasPrefix(p, "/api/users/"):
		return method == http.MethodGet || method == http.MethodPost
	case p == "/api/packages":
		return method == http.MethodGet
	}
	return false
}

// ── Node side ────────────────────────────────────────────────────────────────

type panelCall struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

type panelResult struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// runLocalPanelCall performs an allowed panel API call on this server as root.
func runLocalPanelCall(c panelCall) (*panelResult, error) {
	if !strings.HasPrefix(c.Path, "/") || strings.Contains(c.Path, "..") || !clusterPanelPathAllowed(c.Method, c.Path) {
		return nil, fmt.Errorf("not allowed: %s %s", c.Method, c.Path)
	}
	auth := NewAuthService()
	tok, err := auth.IssueToken("root", "root_admin", TokenScopeAdmin, 10*time.Minute)
	if err != nil {
		return nil, err
	}
	defer auth.Revoke(tok)
	var body io.Reader
	if len(c.Body) > 0 {
		body = bytes.NewReader(c.Body)
	}
	req, err := http.NewRequest(c.Method, "http://127.0.0.1:2088"+c.Path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(FrontHeader, FrontToken())
	req.Header.Set(ClusterViaHeader, FrontToken())
	req.Header.Set("X-Real-IP", "127.0.0.1")
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if !json.Valid(raw) {
		b, _ := json.Marshal(map[string]any{"status": "error", "message": strings.TrimSpace(string(raw))})
		raw = b
	}
	return &panelResult{Status: resp.StatusCode, Body: raw}, nil
}

// ViaCluster reports whether a request was forwarded by this node's primary.
func ViaCluster(header string) bool { return TrustedFront(header) }

// upsertPackages stores the primary's packages on this node (the primary owns them).
func upsertPackages(list []HostingPackage) error {
	svc := NewPackagesService()
	for _, p := range list {
		if err := svc.SavePackage(p); err != nil {
			return fmt.Errorf("package %s: %w", p.ID, err)
		}
	}
	return nil
}

// ── Primary side ─────────────────────────────────────────────────────────────

// ClusterAccount is where one account lives.
type ClusterAccount struct {
	Node       string `json:"node"` // node id, or "primary"
	MainDomain string `json:"main_domain"`
	Group      string `json:"group,omitempty"` // HA group the account is served by
}

var (
	accIndexMu   sync.Mutex
	accIndex     map[string]ClusterAccount
	accIndexTime time.Time
)

func loadAccountIndex() map[string]ClusterAccount {
	if accIndex != nil {
		return accIndex
	}
	accIndex = map[string]ClusterAccount{}
	if b, err := os.ReadFile(clusterAccountsPath); err == nil {
		_ = json.Unmarshal(b, &accIndex)
	}
	return accIndex
}

func saveAccountIndex() {
	b, _ := json.MarshalIndent(accIndex, "", "  ")
	_ = os.WriteFile(clusterAccountsPath, b, 0600)
}

func clusterNodeByID(id string) *ClusterNode {
	for _, n := range readClusterNodes() {
		if n.ID == id {
			n := n
			return &n
		}
	}
	return nil
}

// NodePanelCall forwards a panel API call to a node and returns its status and body.
func NodePanelCall(nodeID, method, path string, body []byte) (int, []byte, error) {
	n := clusterNodeByID(nodeID)
	if n == nil {
		return 0, nil, fmt.Errorf("unknown server %s", nodeID)
	}
	var res panelResult
	if err := clusterCall("node:"+n.ID, n.Address, "POST", "/v1/panel", panelCall{Method: method, Path: path, Body: body}, &res, 6*time.Minute); err != nil {
		return 0, nil, fmt.Errorf("%s: %w", n.Name, err)
	}
	return res.Status, res.Body, nil
}

// SyncPackagesToNode copies the primary's packages to a node.
func SyncPackagesToNode(nodeID string) error {
	n := clusterNodeByID(nodeID)
	if n == nil {
		return fmt.Errorf("unknown server")
	}
	pkgs := NewPackagesService().ListPackages()
	return clusterCall("node:"+n.ID, n.Address, "POST", "/v1/packages", map[string]any{"packages": pkgs}, nil, 30*time.Second)
}

// FetchNodeUsers returns a node's /api/users rows.
func FetchNodeUsers(nodeID string) ([]map[string]any, error) {
	status, body, err := NodePanelCall(nodeID, http.MethodGet, "/api/users", nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, fmt.Errorf("answered %d", status)
	}
	var out struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// ClusterUsersResult is the merged account list for the primary's Users page.
type ClusterUsersResult struct {
	Rows     []map[string]any `json:"rows"`
	Warnings []string         `json:"warnings"`
}

// MergeClusterUsers adds the accounts of every node to the primary's own rows and
// refreshes the account index. Offline nodes are listed from the last index.
func MergeClusterUsers(local []map[string]any) ClusterUsersResult {
	out := ClusterUsersResult{Rows: []map[string]any{}, Warnings: []string{}}
	cfg := GetClusterConfig()
	index := map[string]ClusterAccount{}
	// Accounts of HA groups exist on every member: list them once, from the member
	// that holds their databases, mail and zone.
	groupHome := haAccountHome()
	keep := func(row map[string]any, server string) bool {
		u, _ := row["username"].(string)
		h, ok := groupHome[u]
		if !ok {
			return true
		}
		f := strings.SplitN(h, "|", 3)
		if f[0] != server {
			return false
		}
		row["group_id"], row["group_name"] = f[1], f[2]
		return true
	}
	for _, r := range local {
		if !keep(r, ClusterLocalID) {
			continue
		}
		r["node_id"], r["node_name"] = ClusterLocalID, cfg.Name
		u, _ := r["username"].(string)
		d, _ := r["main_domain"].(string)
		index[u] = ClusterAccount{Node: ClusterLocalID, MainDomain: d, Group: groupOf(groupHome, u)}
		out.Rows = append(out.Rows, r)
	}
	nodes := readClusterNodes()
	type res struct {
		n    ClusterNode
		rows []map[string]any
		err  error
	}
	ch := make(chan res, len(nodes))
	for _, n := range nodes {
		go func(n ClusterNode) {
			rows, err := FetchNodeUsers(n.ID)
			ch <- res{n, rows, err}
		}(n)
	}
	accIndexMu.Lock()
	prev := loadAccountIndex()
	accIndexMu.Unlock()
	for range nodes {
		r := <-ch
		if r.err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s is not answering: its accounts are shown from the last list and cannot be changed until it is back.", r.n.Name))
			for u, a := range prev {
				if a.Node == r.n.ID {
					index[u] = a
					out.Rows = append(out.Rows, map[string]any{"username": u, "main_domain": a.MainDomain, "node_id": r.n.ID, "node_name": r.n.Name, "node_offline": true, "status": "unknown"})
				}
			}
			continue
		}
		for _, row := range r.rows {
			if !keep(row, r.n.ID) {
				continue
			}
			row["node_id"], row["node_name"] = r.n.ID, r.n.Name
			u, _ := row["username"].(string)
			d, _ := row["main_domain"].(string)
			index[u] = ClusterAccount{Node: r.n.ID, MainDomain: d, Group: groupOf(groupHome, u)}
			out.Rows = append(out.Rows, row)
		}
	}
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, _ := out.Rows[i]["username"].(string)
		b, _ := out.Rows[j]["username"].(string)
		return a < b
	})
	accIndexMu.Lock()
	accIndex, accIndexTime = index, time.Now()
	saveAccountIndex()
	accIndexMu.Unlock()
	return out
}

// ClusterAccountNode returns the node id an account lives on ("" when unknown or local).
func ClusterAccountNode(username string) string {
	if GetClusterConfig().Role != "primary" || username == "" {
		return ""
	}
	if u, err := NewUserAccountService().GetUser(username); err == nil && u != nil {
		return ""
	}
	accIndexMu.Lock()
	a, ok := loadAccountIndex()[username]
	stale := time.Since(accIndexTime) > 30*time.Second
	accIndexMu.Unlock()
	if !ok && stale {
		// Not in the index (made on the node directly, or the index is old): refresh it.
		MergeClusterUsers(nil)
		accIndexMu.Lock()
		a, ok = loadAccountIndex()[username]
		accIndexMu.Unlock()
	}
	if !ok || a.Node == ClusterLocalID {
		return ""
	}
	return a.Node
}

// ClusterAccountFor returns an account's index entry (for redirects).
func ClusterAccountFor(username string) (ClusterAccount, *ClusterNode, bool) {
	id := ClusterAccountNode(username)
	if id == "" {
		return ClusterAccount{}, nil, false
	}
	accIndexMu.Lock()
	a := loadAccountIndex()[username]
	accIndexMu.Unlock()
	return a, clusterNodeByID(id), true
}

// ClusterNameTaken reports whether a username or main domain is used anywhere in the
// cluster (the index is refreshed first).
func ClusterNameTaken(username, mainDomain string) error {
	if GetClusterConfig().Role != "primary" {
		return nil
	}
	MergeClusterUsers(localUserRows())
	accIndexMu.Lock()
	defer accIndexMu.Unlock()
	mainDomain = strings.ToLower(strings.TrimSpace(mainDomain))
	for u, a := range loadAccountIndex() {
		if strings.EqualFold(u, username) {
			return fmt.Errorf("the username %s is already used on another server of the cluster", username)
		}
		if mainDomain != "" && strings.EqualFold(a.MainDomain, mainDomain) {
			return fmt.Errorf("%s is already hosted by %s on another server of the cluster", mainDomain, u)
		}
	}
	return nil
}

func localUserRows() []map[string]any {
	var rows []map[string]any
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		rows = append(rows, map[string]any{"username": u.Username, "main_domain": u.MainDomain})
	}
	return rows
}

// ── Placement ────────────────────────────────────────────────────────────────

// PlacementCandidate is one server considered for a new account.
type PlacementCandidate struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Region string  `json:"region"`
	Score  float64 `json:"score"`
	Reason string  `json:"reason,omitempty"` // why it cannot take the account
}

func placementScore(info *NodeInfo, weight int) float64 {
	if info == nil || info.DiskTotalMB == 0 || info.MemTotalMB == 0 {
		return 0
	}
	disk := float64(info.DiskFreeMB) / float64(info.DiskTotalMB)
	mem := float64(info.MemAvailMB) / float64(info.MemTotalMB)
	cpus := float64(info.CPUs)
	if cpus < 1 {
		cpus = 1
	}
	load := 1 + info.Load5/cpus
	return float64(weight) * disk * mem / load / (1 + float64(info.Accounts)/50)
}

// PlacementCandidates scores every server for a package (best first).
func PlacementCandidates(packageID string) []PlacementCandidate {
	cfg := GetClusterConfig()
	region := ""
	if p, err := NewPackagesService().GetPackage(packageID); err == nil && p != nil {
		region = strings.TrimSpace(p.ClusterRegion)
	}
	var out []PlacementCandidate
	self := PlacementCandidate{ID: ClusterLocalID, Name: cfg.Name, Region: cfg.Region}
	switch {
	case cfg.NoLocalAccounts:
		self.Reason = "the primary does not host accounts"
	case webRoleReason(cfg.Roles) != "":
		self.Reason = webRoleReason(cfg.Roles)
	case region != "" && !strings.EqualFold(region, cfg.Region):
		self.Reason = "outside the package's region " + region
	default:
		self.Score = placementScore(CollectNodeInfo(), cfg.LocalWeight())
	}
	out = append(out, self)
	now := time.Now()
	for _, n := range readClusterNodes() {
		c := PlacementCandidate{ID: n.ID, Name: n.Name, Region: n.Region}
		switch {
		case !n.Accepting:
			c.Reason = "not taking new accounts"
		case webRoleReason(n.Roles) != "":
			c.Reason = webRoleReason(n.Roles)
		case n.Weight == 0:
			c.Reason = "weight 0"
		case n.Status != "online" || now.Sub(time.Unix(n.LastSeen, 0)) > clusterOfflineAge:
			c.Reason = "offline"
		case region != "" && !strings.EqualFold(region, n.Region):
			c.Reason = "outside the package's region " + region
		default:
			c.Score = placementScore(n.Info, n.Weight)
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// webRoleReason is why a server cannot take websites ("" when it can).
func webRoleReason(roles []string) string {
	if !hasRole(roles, "web") {
		return "no web role"
	}
	return ""
}

// ChooseServer picks where a new account goes: the requested server when it can take it,
// otherwise the best one ("auto").
func ChooseServer(requested, packageID string) (string, error) {
	cands := PlacementCandidates(packageID)
	requested = strings.TrimSpace(requested)
	if requested != "" && requested != "auto" {
		for _, c := range cands {
			if c.ID == requested {
				if c.Score <= 0 {
					return "", fmt.Errorf("%s cannot take new accounts: %s", c.Name, c.Reason)
				}
				return c.ID, nil
			}
		}
		return "", fmt.Errorf("unknown server")
	}
	if len(cands) == 0 || cands[0].Score <= 0 {
		return "", fmt.Errorf("no server can take new accounts (check the Servers page)")
	}
	return cands[0].ID, nil
}

// ProvisionOnNode syncs packages and starts provisioning on a node; it returns the
// node's task id.
func ProvisionOnNode(nodeID string, body map[string]any) (string, error) {
	if err := SyncPackagesToNode(nodeID); err != nil {
		return "", fmt.Errorf("could not copy the packages to the server: %w", err)
	}
	delete(body, "node")
	body["server_ip"] = "" // the node uses its own address
	b, _ := json.Marshal(body)
	status, resp, err := NodePanelCall(nodeID, http.MethodPost, "/api/users/provision", b)
	if err != nil {
		return "", err
	}
	var r struct {
		TaskID  string `json:"task_id"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(resp, &r)
	if status != 200 || r.TaskID == "" {
		if r.Message == "" {
			r.Message = fmt.Sprintf("the server answered %d", status)
		}
		return "", fmt.Errorf("%s", r.Message)
	}
	accIndexMu.Lock()
	idx := loadAccountIndex()
	u, _ := body["username"].(string)
	d, _ := body["main_domain"].(string)
	idx[u] = ClusterAccount{Node: nodeID, MainDomain: d}
	saveAccountIndex()
	accIndexMu.Unlock()
	return "@" + nodeID + ":" + r.TaskID, nil
}

// SplitClusterTask parses "@<node>:<task>" ids of tasks running on a node.
func SplitClusterTask(id string) (string, string, bool) {
	if !strings.HasPrefix(id, "@") {
		return "", id, false
	}
	node, task, ok := strings.Cut(id[1:], ":")
	return node, task, ok && node != "" && task != ""
}

// NodePanelGet is a GET with a query string.
func NodePanelGet(nodeID, path string, query url.Values) (int, []byte, error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return NodePanelCall(nodeID, http.MethodGet, path, nil)
}

// ── Client sign-in on the primary for an account on another server ──────────

// checkAccountPassword verifies an account's panel password on this server.
func checkAccountPassword(username, password string) (*UserAccount, bool) {
	u, err := NewUserAccountService().GetUser(username)
	if err != nil || u == nil || u.PasswordHash == "" {
		return nil, false
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil {
		return u, true
	}
	sum := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(u.PasswordHash)) == 1 {
		return u, true
	}
	if VerifyCryptHash(u.PasswordHash, password) {
		return u, true
	}
	return nil, false
}

// ClientLoginElsewhere returns where an account that lives on another server signs in,
// once that server confirmed the password (so the primary never tells who exists).
func ClientLoginElsewhere(username, password string) (string, bool) {
	node := ClusterAccountNode(username)
	if node == "" {
		return "", false
	}
	n := clusterNodeByID(node)
	if n == nil {
		return "", false
	}
	var res struct {
		OK         bool   `json:"ok"`
		MainDomain string `json:"main_domain"`
	}
	if err := clusterCall("node:"+n.ID, n.Address, "POST", "/v1/client-check", map[string]string{"username": username, "password": password}, &res, 20*time.Second); err != nil || !res.OK {
		return "", false
	}
	if res.MainDomain != "" {
		return "https://cpanel." + res.MainDomain + "/", true
	}
	return "https://" + hostOnly(n.Address) + ":2083/", true
}

// ── Cluster-wide account UIDs ───────────────────────────────────────────────

const (
	clusterUIDPath  = "/etc/akpanel/cluster_uid_next"
	clusterUIDFloor = 20000
)

var uidMu sync.Mutex

// AllocateClusterUID returns a UID (and GID) free on every server of the cluster, so an
// account keeps the same numeric owner wherever its files are mounted (shared storage in
// high-availability groups needs that).
func AllocateClusterUID() int {
	uidMu.Lock()
	defer uidMu.Unlock()
	next := clusterUIDFloor
	if b, err := os.ReadFile(clusterUIDPath); err == nil {
		fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &next)
	}
	if m := maxAccountUID() + 1; m > next && m >= clusterUIDFloor {
		next = m
	}
	for _, n := range readClusterNodes() {
		if n.Info != nil && n.Info.MaxUID+1 > next && n.Info.MaxUID >= clusterUIDFloor {
			next = n.Info.MaxUID + 1
		}
	}
	for uidTaken(next) {
		next++
	}
	_ = os.WriteFile(clusterUIDPath, []byte(fmt.Sprintf("%d\n", next+1)), 0600)
	return next
}

// uidTaken reports whether this server already uses a UID or GID.
func uidTaken(id int) bool {
	b, _ := os.ReadFile("/etc/passwd")
	g, _ := os.ReadFile("/etc/group")
	needle := fmt.Sprintf(":%d:", id)
	for _, l := range strings.Split(string(b)+"\n"+string(g), "\n") {
		f := strings.Split(l, ":")
		if len(f) >= 3 && ":"+f[2]+":" == needle {
			return true
		}
	}
	return false
}

// UIDTaken is uidTaken for the provisioning step.
func UIDTaken(id int) bool { return uidTaken(id) }

func groupOf(home map[string]string, user string) string {
	if h, ok := home[user]; ok {
		return strings.SplitN(h, "|", 3)[1]
	}
	return ""
}
