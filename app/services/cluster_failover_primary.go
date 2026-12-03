package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// The primary panel's side of data failover (cluster_failover.go): it builds each
// group's failover configuration, sends it to the group's servers, and follows a
// takeover the agents decided without it.

var (
	haPushMu   sync.Mutex
	haPushHash = map[string]string{} // group → hash of the last configuration sent
	haPushAt   = map[string]time.Time{}
)

// HAFailoverInfo is the failover state shown with a group.
type HAFailoverInfo struct {
	Enabled bool      `json:"enabled"` // the group uses a data address that can move
	Auto    bool      `json:"auto"`    // automatic failover (a majority is possible)
	Reason  string    `json:"reason,omitempty"`
	Voters  []string  `json:"voters"`
	Epoch   int64     `json:"epoch"`
	Data    string    `json:"data"`
	Events  []HAEvent `json:"events"`
}

// haVoters are the servers of a group that vote: web servers, database servers, witness.
func haVoters(g HAGroup) []string {
	list := append(append([]string{}, g.Members...), g.Database.Members...)
	list = append(list, g.DataServer)
	if g.Witness != "" {
		list = append(list, g.Witness)
	}
	return uniqueStrings(list)
}

// haFailoverReason says why automatic failover is off for a group ("" when it is on).
func haFailoverReason(g HAGroup) string {
	switch {
	case g.Database.Mode != "replica":
		return "the databases are not in primary-with-replicas mode"
	case len(uniqueStrings(append(append([]string{}, g.Database.Members...), g.DataServer))) < 2:
		return "there is no replica to take over"
	case len(haVoters(g)) < 3:
		return "a group of two servers cannot tell a dead server from a cut network: add a witness (a third server)"
	}
	return ""
}

// buildHAFailoverConfig is what a group's servers need (ok false when the group does not
// use a movable data address).
func buildHAFailoverConfig(g HAGroup) (HAFailoverConfig, error) {
	if g.DataHost == "" || g.Status != "ready" {
		return HAFailoverConfig{}, fmt.Errorf("not built with a movable data address")
	}
	wg := readWGState()
	if !wg.Enabled {
		return HAFailoverConfig{}, fmt.Errorf("the private network is off")
	}
	servers := clusterServers()
	sec := readHASecrets(g.ID)
	db := []string{g.DataServer}
	for _, m := range g.Database.Members {
		if m != g.DataServer {
			db = append(db, m)
		}
	}
	if g.Database.Mode != "replica" {
		db = []string{g.DataServer}
	}
	c := HAFailoverConfig{
		Group: g.ID, Name: g.Name, Epoch: g.Epoch, Data: g.DataServer, DBServers: db, Members: g.Members,
		Voters: haVoters(g), Servers: map[string]HAServerRef{}, Host: HADataHost(g.ID),
		ReplPassword: sec.ReplPassword, SessPassword: sec.SessPassword,
	}
	if g.Storage.Type == "juicefs" {
		c.MetaPassword, c.MetaPort = sec.MetaPassword, g.MetaPort
	}
	c.Auto = haFailoverReason(g) == ""
	for _, id := range append(append([]string{}, c.Voters...), ClusterLocalID) {
		m, ok := wg.Members[id]
		if !ok || m.Address == "" {
			return HAFailoverConfig{}, fmt.Errorf("%s is not on the private network", servers[id].Name)
		}
		cn := "node:" + id
		if id == ClusterLocalID {
			cn = clusterPrimaryCN
		}
		c.Servers[id] = HAServerRef{Name: servers[id].Name, CN: cn, IP: m.Address}
	}
	return c, validHAConfig(c)
}

// pushHAConfig sends a group's configuration to every server of it (errors of servers
// that are offline are skipped unless strict).
func pushHAConfig(c HAFailoverConfig, strict bool) error {
	servers := clusterServers()
	var errs []string
	for id := range c.Servers {
		var err error
		if id == ClusterLocalID {
			err = ApplyHAConfig(c)
		} else {
			n := servers[id]
			if n.Status != "online" && !strict {
				continue
			}
			err = clusterCall("node:"+id, n.Address, "POST", "/v1/ha/config", map[string]any{"config": c}, nil, 30*time.Second)
		}
		if err != nil {
			errs = append(errs, servers[id].Name+": "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// forgetHAOnAll removes a group's failover configuration from its servers.
func forgetHAOnAll(g HAGroup) {
	servers := clusterServers()
	ids := append(haVoters(g), ClusterLocalID)
	for _, id := range uniqueStrings(ids) {
		if id == ClusterLocalID {
			RemoveHAConfig(g.ID)
			continue
		}
		if n, ok := servers[id]; ok && n.Status == "online" {
			_ = clusterCall("node:"+id, n.Address, "POST", "/v1/ha/forget", map[string]any{"group": g.ID}, nil, 20*time.Second)
		}
	}
	haPushMu.Lock()
	delete(haPushHash, g.ID)
	haPushMu.Unlock()
}

// SyncHAFailover runs on the primary every round: it follows takeovers the agents made
// (the group's data server changes) and keeps every server's configuration current.
func SyncHAFailover() {
	if GetClusterConfig().Role != "primary" {
		return
	}
	for _, g := range readHAGroups() {
		if g.DataHost == "" || g.Status != "ready" {
			continue
		}
		// A takeover: this panel is a server of every group, so its agent heard of it.
		if l, ok := readHALocal(g.ID); ok && l.Config.Epoch > g.Epoch {
			epoch, data := l.Config.Epoch, l.Config.Data
			setGroupStatus(g.ID, g.Status, g.Error, func(x *HAGroup) { x.Epoch, x.DataServer = epoch, data })
			g.Epoch, g.DataServer = epoch, data
		}
		c, err := buildHAFailoverConfig(g)
		if err != nil {
			continue
		}
		b, _ := json.Marshal(c)
		sum := sha256.Sum256(b)
		h := hex.EncodeToString(sum[:])
		haPushMu.Lock()
		due := haPushHash[g.ID] != h || time.Since(haPushAt[g.ID]) > 10*time.Minute
		haPushMu.Unlock()
		if !due {
			continue
		}
		if pushHAConfig(c, false) == nil {
			haPushMu.Lock()
			haPushHash[g.ID], haPushAt[g.ID] = h, time.Now()
			haPushMu.Unlock()
		}
	}
}

// GetHAFailoverInfo is the failover state of a group for the page.
func GetHAFailoverInfo(g HAGroup) *HAFailoverInfo {
	if g.Database.Mode != "replica" && g.DataHost == "" {
		return nil
	}
	info := &HAFailoverInfo{Enabled: g.DataHost != "", Voters: haVoters(g), Epoch: g.Epoch, Data: g.DataServer, Events: []HAEvent{}}
	info.Reason = haFailoverReason(g)
	if !info.Enabled && g.Status == "ready" {
		info.Reason = "built before data failover existed: take the group down and build it again"
	} else if !readWGState().Enabled {
		info.Reason = "turn on the private network"
	}
	if info.Enabled && info.Reason == "" && g.Status == "ready" {
		if _, err := buildHAFailoverConfig(g); err != nil {
			info.Reason = err.Error()
		}
	}
	info.Auto = info.Enabled && info.Reason == ""
	if l, ok := readHALocal(g.ID); ok {
		info.Events = l.Events
		if l.Config.Epoch > info.Epoch {
			info.Epoch, info.Data = l.Config.Epoch, l.Config.Data
		}
	}
	return info
}

// PromoteHAReplica promotes a replica of a group by hand (from the primary panel).
func PromoteHAReplica(groupID, server string) error {
	var g *HAGroup
	for _, x := range readHAGroups() {
		if x.ID == groupID {
			x := x
			g = &x
		}
	}
	if g == nil {
		return fmt.Errorf("unknown group")
	}
	c, err := buildHAFailoverConfig(*g)
	if err != nil {
		return err
	}
	if !contains(haCandidates(c), server) {
		return fmt.Errorf("that server is not a replica of the group")
	}
	if server == ClusterLocalID {
		return PromoteHAHere(groupID)
	}
	n := clusterServers()[server]
	if err := clusterCall("node:"+server, n.Address, "POST", "/v1/ha/promote", map[string]any{"group": groupID, "force": true}, nil, 3*time.Minute); err != nil {
		return err
	}
	go SyncHAFailover()
	return nil
}
