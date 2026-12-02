package services

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Multi-server cluster, phase 1: the foundation.
//
// Every server runs a full AKpanel. One is the primary: it keeps the list of servers,
// issues their certificates and (in the next phases) decides where accounts live and
// moves them. The others are nodes. Servers talk to each other only over mutual TLS on
// port 2090 (cluster_server.go), and only the primary may command a node.
//
// A server joins with a one-time join code made on the primary. The code carries the
// primary's address, a secret token and the fingerprint of the cluster CA, so the joining
// server knows it talks to the right primary before it sends anything.

const (
	clusterConfigPath = "/etc/akpanel/cluster.json"
	clusterNodesPath  = "/etc/akpanel/cluster_nodes.json"
	ClusterPort       = 2090
	clusterOfflineAge = 2 * time.Minute
)

// PanelVersion is set by main from the build.
var PanelVersion = "dev"

// ClusterConfig is this server's place in a cluster.
type ClusterConfig struct {
	Role        string `json:"role"` // standalone | primary | node
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	Region      string `json:"region,omitempty"`
	Address     string `json:"address,omitempty"`      // how the other servers reach this one
	PrimaryAddr string `json:"primary_addr,omitempty"` // node: the primary's host
	PrimaryName string `json:"primary_name,omitempty"`
	Since       int64  `json:"since,omitempty"`
	// Primary only: whether it hosts accounts itself, and its weight among the servers.
	NoLocalAccounts bool `json:"no_local_accounts,omitempty"`
	Weight          int  `json:"weight,omitempty"` // 0 = default (100)
	// Roles of the primary itself (see ClusterNode.Roles).
	Roles []string `json:"roles,omitempty"`
}

// ServerRoles are the jobs a cluster server can do (high-availability groups use them).
var ServerRoles = []string{"web", "database", "storage", "mail", "dns"}

func normalizeRoles(in []string) []string {
	if in == nil {
		return append([]string(nil), ServerRoles...) // every role until the administrator narrows it
	}
	want := map[string]bool{}
	for _, r := range in {
		want[strings.ToLower(strings.TrimSpace(r))] = true
	}
	out := []string{}
	for _, r := range ServerRoles {
		if want[r] {
			out = append(out, r)
		}
	}
	return out
}

func hasRole(roles []string, r string) bool {
	for _, x := range normalizeRoles(roles) {
		if x == r {
			return true
		}
	}
	return false
}

// LocalWeight is the primary's placement weight (100 unless set).
func (c ClusterConfig) LocalWeight() int {
	if c.Weight <= 0 {
		return 100
	}
	return c.Weight
}

// ClusterNode is one server in the primary's list.
type ClusterNode struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Address   string    `json:"address"`
	Region    string    `json:"region"`
	Weight    int       `json:"weight"`    // share of new accounts relative to the others
	Accepting bool      `json:"accepting"` // gets new accounts
	JoinedAt  int64     `json:"joined_at"`
	LastSeen  int64     `json:"last_seen"`
	Status    string    `json:"status"` // online | offline | pending
	Error     string    `json:"error,omitempty"`
	Info      *NodeInfo `json:"info,omitempty"`
	Roles     []string  `json:"roles"` // web | database | storage | mail | dns (nil = all)
}

type clusterJoin struct {
	Hash    string `json:"hash"`
	Name    string `json:"name"`
	IP      string `json:"ip"`
	Region  string `json:"region"`
	Expires int64  `json:"expires"`
}

var (
	clusterMu sync.Mutex
	nameRe    = regexp.MustCompile(`^[A-Za-z0-9 ._()-]{1,60}$`)
	regionRe  = regexp.MustCompile(`^[A-Za-z0-9 ._-]{0,40}$`)
)

// GetClusterConfig returns this server's cluster role.
func GetClusterConfig() ClusterConfig {
	c := ClusterConfig{Role: "standalone"}
	if b, err := os.ReadFile(clusterConfigPath); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Role == "" {
		c.Role = "standalone"
	}
	return c
}

func saveClusterConfig(c ClusterConfig) error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(clusterConfigPath, b, 0600)
}

func readClusterNodes() []ClusterNode {
	var list []ClusterNode
	if b, err := os.ReadFile(clusterNodesPath); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	return list
}

func writeClusterNodes(list []ClusterNode) error {
	sort.Slice(list, func(i, j int) bool { return list[i].JoinedAt < list[j].JoinedAt })
	b, _ := json.MarshalIndent(list, "", "  ")
	return os.WriteFile(clusterNodesPath, b, 0600)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

func validHost(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	return ValidateDomainName(strings.ToLower(h)) == nil
}

// InitCluster makes this server the primary of a new cluster.
func InitCluster(name, address, region string) error {
	clusterMu.Lock()
	defer clusterMu.Unlock()
	if c := GetClusterConfig(); c.Role != "standalone" {
		return fmt.Errorf("this server is already the %s of a cluster", c.Role)
	}
	name, address, region = strings.TrimSpace(name), strings.TrimSpace(address), strings.TrimSpace(region)
	if name == "" {
		name, _ = os.Hostname()
	}
	if address == "" {
		address = NewDNSService().GetSystemIPv4()
	}
	if !nameRe.MatchString(name) || !regionRe.MatchString(region) {
		return fmt.Errorf("use letters, digits, spaces and . _ - ( ) for the name and region")
	}
	if !validHost(address) {
		return fmt.Errorf("%q is not an IP address or host name the other servers can reach", address)
	}
	if err := createClusterCA(); err != nil {
		return fmt.Errorf("could not create the cluster certificates: %w", err)
	}
	cfg := ClusterConfig{Role: "primary", ID: "primary", Name: name, Region: region, Address: address, Since: time.Now().Unix()}
	if err := saveClusterConfig(cfg); err != nil {
		return err
	}
	_ = writeClusterNodes([]ClusterNode{})
	return StartClusterServer()
}

// ClusterJoinCode is what the administrator copies to the new server.
type ClusterJoinCode struct {
	Code    string `json:"code"`
	Expires int64  `json:"expires"`
}

type joinCodeBody struct {
	Addr string `json:"a"` // primary host:port
	Tok  string `json:"t"`
	FP   string `json:"f"` // sha256 of the CA certificate
}

// CreateJoinCode makes a one-time code (valid for an hour) for a server at ip, and lets
// that address reach the cluster port.
func CreateJoinCode(name, ip, region string) (*ClusterJoinCode, error) {
	cfg := GetClusterConfig()
	if cfg.Role != "primary" {
		return nil, fmt.Errorf("only the primary server can add servers")
	}
	name, ip, region = strings.TrimSpace(name), strings.TrimSpace(ip), strings.TrimSpace(region)
	if !nameRe.MatchString(name) || !regionRe.MatchString(region) {
		return nil, fmt.Errorf("use letters, digits, spaces and . _ - ( ) for the name and region")
	}
	if net.ParseIP(ip) == nil {
		return nil, fmt.Errorf("enter the new server's IP address")
	}
	ca, err := readCert(clusterCACert)
	if err != nil {
		return nil, err
	}
	tok := randomToken(24)
	exp := time.Now().Add(time.Hour).Unix()
	clusterMu.Lock()
	joins := readJoins()
	joins = append(joins, clusterJoin{Hash: hashToken(tok), Name: name, IP: ip, Region: region, Expires: exp})
	err = writeJoins(joins)
	clusterMu.Unlock()
	if err != nil {
		return nil, err
	}
	allowClusterPeer(ip)
	body, _ := json.Marshal(joinCodeBody{Addr: net.JoinHostPort(cfg.Address, strconv.Itoa(ClusterPort)), Tok: tok, FP: certFingerprint(ca)})
	return &ClusterJoinCode{Code: "akpj1." + base64.RawURLEncoding.EncodeToString(body), Expires: exp}, nil
}

func clusterJoinsPath() string { return clusterSecretsDir + "/joins.json" }

func readJoins() []clusterJoin {
	var list []clusterJoin
	if b, err := os.ReadFile(clusterJoinsPath()); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	now := time.Now().Unix()
	kept := list[:0]
	for _, j := range list {
		if j.Expires > now {
			kept = append(kept, j)
		}
	}
	return kept
}

func writeJoins(list []clusterJoin) error {
	_ = os.MkdirAll(clusterSecretsDir, 0700)
	b, _ := json.Marshal(list)
	return os.WriteFile(clusterJoinsPath(), b, 0600)
}

func parseJoinCode(code string) (*joinCodeBody, error) {
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, "akpj1.") {
		return nil, fmt.Errorf("this is not an AKpanel join code")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "akpj1."))
	if err != nil {
		return nil, fmt.Errorf("the join code is damaged: copy it again")
	}
	var b joinCodeBody
	if json.Unmarshal(raw, &b) != nil || b.Addr == "" || len(b.Tok) < 32 || len(b.FP) != 64 {
		return nil, fmt.Errorf("the join code is damaged: copy it again")
	}
	return &b, nil
}

// consumeJoin checks a token, used once, from the address it was made for.
func consumeJoin(tok, fromIP string) (*clusterJoin, error) {
	clusterMu.Lock()
	defer clusterMu.Unlock()
	h := hashToken(tok)
	joins := readJoins()
	for i, j := range joins {
		if j.Hash == h {
			if j.IP != fromIP {
				return nil, fmt.Errorf("this join code was made for %s, not %s", j.IP, fromIP)
			}
			joins = append(joins[:i], joins[i+1:]...)
			_ = writeJoins(joins)
			return &j, nil
		}
	}
	return nil, fmt.Errorf("the join code is unknown, used or expired: make a new one on the primary")
}

// registerNode adds a joined server to the primary's list.
func registerNode(j *clusterJoin, address string, info *NodeInfo) ClusterNode {
	n := ClusterNode{ID: "n" + randomToken(6), Name: j.Name, Address: address, Region: j.Region, Weight: 100, Accepting: true,
		JoinedAt: time.Now().Unix(), LastSeen: time.Now().Unix(), Status: "online", Info: info}
	clusterMu.Lock()
	list := readClusterNodes()
	list = append(list, n)
	_ = writeClusterNodes(list)
	clusterMu.Unlock()
	return n
}

// UpdateClusterNode changes a node's name, region, weight or whether it takes new accounts.
func UpdateClusterNode(id, name, region string, weight int, accepting bool, roles []string) error {
	if GetClusterConfig().Role != "primary" {
		return fmt.Errorf("only the primary server manages the servers")
	}
	if !nameRe.MatchString(strings.TrimSpace(name)) || !regionRe.MatchString(strings.TrimSpace(region)) {
		return fmt.Errorf("use letters, digits, spaces and . _ - ( ) for the name and region")
	}
	if weight < 0 || weight > 1000 {
		return fmt.Errorf("the weight must be between 0 and 1000")
	}
	clusterMu.Lock()
	defer clusterMu.Unlock()
	list := readClusterNodes()
	for i := range list {
		if list[i].ID == id {
			list[i].Name, list[i].Region, list[i].Weight, list[i].Accepting = strings.TrimSpace(name), strings.TrimSpace(region), weight, accepting
			if roles != nil {
				list[i].Roles = normalizeRoles(roles)
			}
			return writeClusterNodes(list)
		}
	}
	return fmt.Errorf("unknown server")
}

func dropClusterNode(id string) (*ClusterNode, bool) {
	clusterMu.Lock()
	defer clusterMu.Unlock()
	list := readClusterNodes()
	for i, n := range list {
		if n.ID == id {
			list = append(list[:i], list[i+1:]...)
			_ = writeClusterNodes(list)
			return &n, true
		}
	}
	return nil, false
}

// UpdateClusterSelf changes this server's name, region and address (and, on the
// primary, whether it hosts accounts and its weight).
func UpdateClusterSelf(name, address, region string, hostAccounts bool, weight int, roles []string) error {
	clusterMu.Lock()
	defer clusterMu.Unlock()
	c := GetClusterConfig()
	if c.Role == "standalone" {
		return fmt.Errorf("this server is not in a cluster")
	}
	name, address, region = strings.TrimSpace(name), strings.TrimSpace(address), strings.TrimSpace(region)
	if !nameRe.MatchString(name) || !regionRe.MatchString(region) || !validHost(address) {
		return fmt.Errorf("check the name, region and address")
	}
	if weight < 0 || weight > 1000 {
		return fmt.Errorf("the weight must be between 0 and 1000")
	}
	c.Name, c.Address, c.Region = name, address, region
	if c.Role == "primary" {
		c.NoLocalAccounts, c.Weight = !hostAccounts, weight
		if roles != nil {
			c.Roles = normalizeRoles(roles)
		}
	}
	return saveClusterConfig(c)
}

// ClusterOverview is the Servers page.
type ClusterOverview struct {
	Config ClusterConfig    `json:"config"`
	Self   *NodeInfo        `json:"self"`
	Nodes  []ClusterNode    `json:"nodes"`
	Joins  []clusterJoinV   `json:"pending_joins"`
	Port   int              `json:"port"`
	DNS    ClusterDNSStatus `json:"dns"`
}

type clusterJoinV struct {
	Name    string `json:"name"`
	IP      string `json:"ip"`
	Region  string `json:"region"`
	Expires int64  `json:"expires"`
}

// GetClusterOverview returns the page data for any role.
func GetClusterOverview() ClusterOverview {
	cfg := GetClusterConfig()
	cfg.Roles = normalizeRoles(cfg.Roles)
	out := ClusterOverview{Config: cfg, Self: CollectNodeInfo(), Nodes: []ClusterNode{}, Joins: []clusterJoinV{}, Port: ClusterPort, DNS: GetClusterDNSStatus()}
	if cfg.Role == "primary" {
		now := time.Now()
		for _, n := range readClusterNodes() {
			if n.Status == "online" && now.Sub(time.Unix(n.LastSeen, 0)) > clusterOfflineAge {
				n.Status = "offline"
			}
			n.Roles = normalizeRoles(n.Roles)
			out.Nodes = append(out.Nodes, n)
		}
		clusterMu.Lock()
		for _, j := range readJoins() {
			out.Joins = append(out.Joins, clusterJoinV{Name: j.Name, IP: j.IP, Region: j.Region, Expires: j.Expires})
		}
		clusterMu.Unlock()
	}
	return out
}

// DissolveCluster turns a primary without nodes back into a standalone server.
func DissolveCluster() error {
	c := GetClusterConfig()
	if c.Role != "primary" {
		return fmt.Errorf("this server is not a primary")
	}
	if len(readClusterNodes()) > 0 {
		return fmt.Errorf("remove the other servers first")
	}
	StopClusterServer()
	RemoveClusterDNS()
	_ = os.RemoveAll(clusterSecretsDir)
	_ = os.Remove(clusterNodesPath)
	_ = os.Remove(clusterCatalogPath)
	return os.Remove(clusterConfigPath)
}

// leaveClusterLocal clears this node's cluster identity.
func leaveClusterLocal() {
	c := GetClusterConfig()
	StopClusterServer()
	if c.PrimaryAddr != "" {
		host, _, _ := net.SplitHostPort(c.PrimaryAddr)
		disallowClusterPeer(host)
	}
	_ = os.RemoveAll(clusterSecretsDir)
	_ = os.Remove(clusterConfigPath)
}

// ── Firewall ─────────────────────────────────────────────────────────────────

func allowClusterPeer(ip string) {
	if net.ParseIP(ip) == nil || !ufwInstalled() {
		return
	}
	_ = runUFW("allow", "from", ip, "to", "any", "port", strconv.Itoa(ClusterPort), "proto", "tcp", "comment", "AKpanel cluster")
}

func disallowClusterPeer(ip string) {
	if net.ParseIP(ip) == nil || !ufwInstalled() {
		return
	}
	_ = runUFW("delete", "allow", "from", ip, "to", "any", "port", strconv.Itoa(ClusterPort), "proto", "tcp")
}
