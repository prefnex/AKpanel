package services

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The cluster's private network: a WireGuard mesh between every server (interface akp0,
// 10.88.0.0/24, UDP 51888). Storage, database and session traffic of high-availability
// groups goes over it, encrypted and authenticated by keys, instead of over the public
// network. Each server makes its own key pair (the private key never leaves it); the
// primary hands out addresses and tells every server its peers.

const (
	wgIface     = "akp0"
	wgPort      = 51888
	wgSubnet    = "10.88.0."
	wgKeyDir    = "/etc/akpanel/secrets/wg"
	wgConfPath  = "/etc/wireguard/" + wgIface + ".conf"
	wgStatePath = "/etc/akpanel/cluster_wg.json"
)

// WGPeer is one server in the mesh.
type WGPeer struct {
	Server    string `json:"server"` // server id
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Endpoint  string `json:"endpoint"` // public IP
	Address   string `json:"address"`  // 10.88.0.x
}

// WGPlan is what one server needs to join the mesh.
type WGPlan struct {
	Address string   `json:"address"`
	Peers   []WGPeer `json:"peers"`
}

// WGState is the primary's view of the mesh.
type WGState struct {
	Enabled bool              `json:"enabled"`
	Members map[string]WGPeer `json:"members"` // server id → peer
}

var wgMu sync.Mutex

func readWGState() WGState {
	st := WGState{Members: map[string]WGPeer{}}
	if b, err := os.ReadFile(wgStatePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Members == nil {
		st.Members = map[string]WGPeer{}
	}
	return st
}

func writeWGState(st WGState) error {
	b, _ := json.MarshalIndent(st, "", "  ")
	return os.WriteFile(wgStatePath, b, 0600)
}

func ensureWGTools() error {
	if _, err := exec.LookPath("wg"); err == nil {
		return nil
	}
	_, err := runOut(10*time.Minute, "apt-get", "install", "-y", "wireguard-tools")
	return err
}

// WGPublicKey makes this server's key pair once and returns the public key.
func WGPublicKey() (string, error) {
	if err := ensureWGTools(); err != nil {
		return "", err
	}
	priv := filepath.Join(wgKeyDir, "private.key")
	if _, err := os.Stat(priv); err != nil {
		out, err := exec.Command("wg", "genkey").Output()
		if err != nil {
			return "", err
		}
		_ = os.MkdirAll(wgKeyDir, 0700)
		if err := os.WriteFile(priv, out, 0600); err != nil {
			return "", err
		}
	}
	b, _ := os.ReadFile(priv)
	cmd := exec.Command("wg", "pubkey")
	cmd.Stdin = strings.NewReader(string(b))
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func validWGKey(k string) bool { return len(k) == 44 && strings.HasSuffix(k, "=") }

// ApplyWG writes this server's mesh configuration and brings the interface up (or in
// step with the plan).
func ApplyWG(p WGPlan) error {
	if !strings.HasPrefix(p.Address, wgSubnet) || net.ParseIP(p.Address) == nil {
		return fmt.Errorf("bad mesh address")
	}
	if _, err := WGPublicKey(); err != nil {
		return err
	}
	priv, _ := os.ReadFile(filepath.Join(wgKeyDir, "private.key"))
	var b strings.Builder
	b.WriteString("# Managed by AKpanel: the cluster's private network. Edits are overwritten.\n")
	fmt.Fprintf(&b, "[Interface]\nAddress = %s/24\nListenPort = %d\nPrivateKey = %s\n", p.Address, wgPort, strings.TrimSpace(string(priv)))
	var endpoints []string
	for _, peer := range p.Peers {
		if !validWGKey(peer.PublicKey) || net.ParseIP(peer.Endpoint) == nil || !strings.HasPrefix(peer.Address, wgSubnet) {
			continue
		}
		fmt.Fprintf(&b, "\n# %s\n[Peer]\nPublicKey = %s\nEndpoint = %s:%d\nAllowedIPs = %s/32\nPersistentKeepalive = 25\n",
			strings.ReplaceAll(peer.Name, "\n", " "), peer.PublicKey, peer.Endpoint, wgPort, peer.Address)
		endpoints = append(endpoints, peer.Endpoint)
	}
	_ = os.MkdirAll(filepath.Dir(wgConfPath), 0700)
	changed := writeIfChanged(wgConfPath, b.String(), 0600)
	_ = os.Chmod(wgConfPath, 0600)
	allowUDPFrom(endpoints, strconv.Itoa(wgPort), "AKpanel private network")
	// Only peers holding a cluster key can send on the mesh interface: the group services
	// (storage, databases, sessions) are reachable from the other servers over it.
	if ufwInstalled() {
		_ = runUFW("delete", "allow", "in", "on", wgIface)
		if runUFW("prepend", "allow", "in", "on", wgIface, "comment", "AKpanel private network") != nil {
			_ = runUFW("allow", "in", "on", wgIface, "comment", "AKpanel private network")
		}
	}
	_ = exec.Command("systemctl", "enable", "wg-quick@"+wgIface).Run()
	if exec.Command("ip", "link", "show", wgIface).Run() != nil {
		if _, err := runOut(60*time.Second, "systemctl", "restart", "wg-quick@"+wgIface); err != nil {
			return err
		}
		return nil
	}
	if changed {
		// Change the peers without dropping the interface.
		strip := exec.Command("wg-quick", "strip", wgIface)
		out, err := strip.Output()
		if err != nil {
			return err
		}
		tmp := wgConfPath + ".stripped"
		_ = os.WriteFile(tmp, out, 0600)
		defer os.Remove(tmp)
		if _, err := runOut(30*time.Second, "wg", "syncconf", wgIface, tmp); err != nil {
			return err
		}
	}
	return nil
}

// RemoveWG takes this server out of the mesh.
func RemoveWG() {
	if ufwInstalled() {
		_ = runUFW("delete", "allow", "in", "on", wgIface)
	}
	_ = exec.Command("systemctl", "disable", "--now", "wg-quick@"+wgIface).Run()
	_ = os.Remove(wgConfPath)
}

func allowUDPFrom(ips []string, port, comment string) {
	if !ufwInstalled() {
		return
	}
	for _, ip := range ips {
		_ = runUFW("allow", "from", ip, "to", "any", "port", port, "proto", "udp", "comment", comment)
	}
}

// ── Primary ──────────────────────────────────────────────────────────────────

func wgServerCall(serverID, path string, body, out any) error {
	if serverID == ClusterLocalID {
		switch path {
		case "/v1/wg/key":
			k, err := WGPublicKey()
			if err != nil {
				return err
			}
			b, _ := json.Marshal(map[string]string{"public_key": k})
			return json.Unmarshal(b, out)
		case "/v1/wg/apply":
			return ApplyWG(body.(WGPlan))
		case "/v1/wg/off":
			RemoveWG()
			return nil
		}
	}
	n := clusterNodeByID(serverID)
	if n == nil {
		return fmt.Errorf("unknown server %s", serverID)
	}
	return clusterCall("node:"+n.ID, n.Address, "POST", path, body, out, 10*time.Minute)
}

// SyncClusterWG builds or updates the mesh over every server of the cluster.
func SyncClusterWG() error {
	if GetClusterConfig().Role != "primary" {
		return fmt.Errorf("only the primary server manages the private network")
	}
	wgMu.Lock()
	defer wgMu.Unlock()
	st := readWGState()
	st.Enabled = true
	servers := clusterServers()
	ids := make([]string, 0, len(servers))
	for id := range servers {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { // the primary first, then by join order
		if ids[i] == ClusterLocalID || ids[j] == ClusterLocalID {
			return ids[i] == ClusterLocalID
		}
		return servers[ids[i]].JoinedAt < servers[ids[j]].JoinedAt
	})
	used := map[string]bool{}
	for id, m := range st.Members {
		if _, ok := servers[id]; ok {
			used[m.Address] = true
		} else {
			delete(st.Members, id) // a server that left
		}
	}
	var errs []string
	for _, id := range ids {
		s := servers[id]
		if id != ClusterLocalID && s.Status != "online" {
			continue
		}
		var res struct {
			PublicKey string `json:"public_key"`
		}
		if err := wgServerCall(id, "/v1/wg/key", map[string]any{}, &res); err != nil || !validWGKey(res.PublicKey) {
			errs = append(errs, fmt.Sprintf("%s: %v", s.Name, err))
			continue
		}
		m := st.Members[id]
		if m.Address == "" {
			for i := 1; i < 255; i++ {
				a := wgSubnet + strconv.Itoa(i)
				if !used[a] {
					m.Address, used[a] = a, true
					break
				}
			}
		}
		m.Server, m.Name, m.PublicKey, m.Endpoint = id, s.Name, res.PublicKey, resolveIPv4(s.Address)
		st.Members[id] = m
	}
	for id, me := range st.Members {
		var peers []WGPeer
		for pid, p := range st.Members {
			if pid != id {
				peers = append(peers, p)
			}
		}
		sort.Slice(peers, func(i, j int) bool { return peers[i].Address < peers[j].Address })
		if err := wgServerCall(id, "/v1/wg/apply", WGPlan{Address: me.Address, Peers: peers}, nil); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", me.Name, err))
		}
	}
	if err := writeWGState(st); err != nil {
		return err
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// DisableClusterWG takes every server out of the mesh.
func DisableClusterWG() error {
	wgMu.Lock()
	defer wgMu.Unlock()
	st := readWGState()
	var errs []string
	for id, m := range st.Members {
		if err := wgServerCall(id, "/v1/wg/off", map[string]any{}, nil); err != nil {
			errs = append(errs, m.Name+": "+err.Error())
		}
	}
	st.Enabled, st.Members = false, map[string]WGPeer{}
	_ = writeWGState(st)
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// clusterPrivateIP is the address group traffic should use for a server: its mesh
// address when the private network is on, its public address otherwise.
func clusterPrivateIP(serverID string, servers map[string]ClusterNode) string {
	st := readWGState()
	if st.Enabled {
		if m, ok := st.Members[serverID]; ok && m.Address != "" {
			return m.Address
		}
	}
	return resolveIPv4(servers[serverID].Address)
}

// WGStatus is the private network as the page shows it.
type WGStatus struct {
	Enabled bool          `json:"enabled"`
	Members []WGPeerState `json:"members"`
}

// WGPeerState adds this server's last handshake with each peer.
type WGPeerState struct {
	WGPeer
	LastHandshake int64 `json:"last_handshake"` // unix time, 0 = never (seen from this server)
	Self          bool  `json:"self"`
}

// GetWGStatus reports the mesh and, from this server, when each peer last answered.
func GetWGStatus() WGStatus {
	st := readWGState()
	out := WGStatus{Enabled: st.Enabled, Members: []WGPeerState{}}
	hs := map[string]int64{}
	if dump, err := exec.Command("wg", "show", wgIface, "latest-handshakes").Output(); err == nil {
		for _, l := range strings.Split(string(dump), "\n") {
			if f := strings.Fields(l); len(f) == 2 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				hs[f[0]] = n
			}
		}
	}
	for id, m := range st.Members {
		out.Members = append(out.Members, WGPeerState{WGPeer: m, LastHandshake: hs[m.PublicKey], Self: id == ClusterLocalID})
	}
	sort.Slice(out.Members, func(i, j int) bool { return out.Members[i].Address < out.Members[j].Address })
	return out
}
