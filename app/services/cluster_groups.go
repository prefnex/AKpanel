package services

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// High-availability groups. A group is a set of servers that serve the same websites
// with exactly the same data: the files on shared storage (JuiceFS on S3-compatible
// object storage, or GlusterFS replicated over the members), the databases in a cluster
// (Galera, every member writes; or a primary with replicas, writes on the group's data
// server), sessions in a shared Redis. Visitors may be served by any member; a member
// that fails is taken out of DNS.
//
// This file holds the group definitions and the readiness checks that must pass before
// a group is built. Building the storage, the database cluster and the shared Redis comes
// in the next steps; until then a group stays a "draft".

const (
	clusterGroupsPath  = "/etc/akpanel/cluster_groups.json"
	clusterGroupSecret = "/etc/akpanel/secrets/cluster_groups"
)

// HAStorage is where a group's files live.
type HAStorage struct {
	Type string `json:"type"` // juicefs | glusterfs
	// JuiceFS: an S3-compatible bucket (AWS S3, Cloudflare R2, Wasabi, MinIO, …) holds the
	// file data; the metadata lives on the group's data server.
	Endpoint string `json:"endpoint,omitempty"` // https://s3.eu-central-1.amazonaws.com/bucket
	Region   string `json:"region,omitempty"`
	HasKeys  bool   `json:"has_keys"` // access keys are stored (never shown again)
	CacheGB  int    `json:"cache_gb,omitempty"`
}

// HADatabase is how a group's databases are kept in step.
type HADatabase struct {
	Mode    string   `json:"mode"`    // galera | replica
	Members []string `json:"members"` // servers running the database (galera: 3 or more)
}

// HAGroup is one high-availability group.
type HAGroup struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Region     string     `json:"region"`
	Members    []string   `json:"members"`     // web servers that serve the group's sites
	DataServer string     `json:"data_server"` // database primary (replica mode), storage metadata
	Storage    HAStorage  `json:"storage"`
	Database   HADatabase `json:"database"`
	Status     string     `json:"status"` // draft | building | ready | error
	Error      string     `json:"error,omitempty"`
	CreatedAt  int64      `json:"created_at"`
}

type haSecrets struct {
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

var groupsMu sync.Mutex

func readHAGroups() []HAGroup {
	var list []HAGroup
	if b, err := os.ReadFile(clusterGroupsPath); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	return list
}

func writeHAGroups(list []HAGroup) error {
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt < list[j].CreatedAt })
	b, _ := json.MarshalIndent(list, "", "  ")
	return os.WriteFile(clusterGroupsPath, b, 0600)
}

// HAGroupRequest is what the page sends to create or change a group.
type HAGroupRequest struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Region     string     `json:"region"`
	Members    []string   `json:"members"`
	DataServer string     `json:"data_server"`
	Storage    HAStorage  `json:"storage"`
	Database   HADatabase `json:"database"`
	AccessKey  string     `json:"access_key"`
	SecretKey  string     `json:"secret_key"`
}

// clusterServers returns every server of the cluster by id (the primary as "primary").
func clusterServers() map[string]ClusterNode {
	cfg := GetClusterConfig()
	out := map[string]ClusterNode{ClusterLocalID: {ID: ClusterLocalID, Name: cfg.Name, Address: cfg.Address, Region: cfg.Region,
		Status: "online", LastSeen: time.Now().Unix(), Info: CollectNodeInfo(), Roles: normalizeRoles(cfg.Roles)}}
	for _, n := range readClusterNodes() {
		n.Roles = normalizeRoles(n.Roles)
		out[n.ID] = n
	}
	return out
}

func validateHAGroup(r *HAGroupRequest, servers map[string]ClusterNode) error {
	r.Name, r.Region = strings.TrimSpace(r.Name), strings.TrimSpace(r.Region)
	if !nameRe.MatchString(r.Name) || !regionRe.MatchString(r.Region) {
		return fmt.Errorf("use letters, digits, spaces and . _ - ( ) for the name and region")
	}
	r.Members = uniqueStrings(r.Members)
	if len(r.Members) < 2 {
		return fmt.Errorf("a group needs at least two web servers")
	}
	for _, m := range r.Members {
		s, ok := servers[m]
		if !ok {
			return fmt.Errorf("unknown server %s", m)
		}
		if !hasRole(s.Roles, "web") {
			return fmt.Errorf("%s does not have the web role", s.Name)
		}
		for _, g := range readHAGroups() {
			if g.ID == r.ID {
				continue
			}
			for _, x := range g.Members {
				if x == m {
					return fmt.Errorf("%s is already in the group %s", s.Name, g.Name)
				}
			}
		}
	}
	ds, ok := servers[r.DataServer]
	if !ok {
		return fmt.Errorf("choose the group's data server")
	}
	switch r.Storage.Type {
	case "juicefs":
		u, err := url.Parse(strings.TrimSpace(r.Storage.Endpoint))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.Trim(u.Path, "/") == "" {
			return fmt.Errorf("enter the bucket as a URL with the bucket name, such as https://s3.eu-central-1.amazonaws.com/my-bucket")
		}
		r.Storage.Endpoint = strings.TrimRight(u.String(), "/")
		if r.Storage.CacheGB < 0 || r.Storage.CacheGB > 2000 {
			return fmt.Errorf("the local cache must be between 0 and 2000 GB")
		}
		if r.Storage.CacheGB == 0 {
			r.Storage.CacheGB = 10
		}
	case "glusterfs":
		r.Storage.Endpoint, r.Storage.Region, r.Storage.CacheGB = "", "", 0
		storage := 0
		for _, m := range r.Members {
			if hasRole(servers[m].Roles, "storage") {
				storage++
			}
		}
		if storage < 2 {
			return fmt.Errorf("GlusterFS keeps a full copy on each member with the storage role: give it to at least two members (three avoid split-brain)")
		}
	default:
		return fmt.Errorf("storage must be juicefs or glusterfs")
	}
	r.Database.Members = uniqueStrings(r.Database.Members)
	for _, m := range r.Database.Members {
		s, ok := servers[m]
		if !ok {
			return fmt.Errorf("unknown server %s", m)
		}
		if !hasRole(s.Roles, "database") {
			return fmt.Errorf("%s does not have the database role", s.Name)
		}
	}
	switch r.Database.Mode {
	case "galera":
		if len(r.Database.Members) < 3 {
			return fmt.Errorf("Galera needs at least three database servers (a majority must agree on every write)")
		}
	case "replica":
		if !hasRole(ds.Roles, "database") {
			return fmt.Errorf("the data server %s takes the writes: give it the database role", ds.Name)
		}
		found := false
		for _, m := range r.Database.Members {
			found = found || m == r.DataServer
		}
		if !found {
			r.Database.Members = append([]string{r.DataServer}, r.Database.Members...)
		}
		if len(r.Database.Members) < 2 {
			return fmt.Errorf("add at least one replica besides the data server")
		}
	default:
		return fmt.Errorf("the database mode must be galera or replica")
	}
	return nil
}

// SaveHAGroup creates or changes a draft group (a built group cannot change members yet).
func SaveHAGroup(r HAGroupRequest) (*HAGroup, error) {
	if GetClusterConfig().Role != "primary" {
		return nil, fmt.Errorf("only the primary server manages groups")
	}
	servers := clusterServers()
	if err := validateHAGroup(&r, servers); err != nil {
		return nil, err
	}
	groupsMu.Lock()
	defer groupsMu.Unlock()
	list := readHAGroups()
	var g *HAGroup
	for i := range list {
		if list[i].ID == r.ID && r.ID != "" {
			g = &list[i]
		}
	}
	if g == nil {
		list = append(list, HAGroup{ID: "g" + randomToken(5), Status: "draft", CreatedAt: time.Now().Unix()})
		g = &list[len(list)-1]
	} else if g.Status != "draft" && g.Status != "error" {
		return nil, fmt.Errorf("the group is %s: its members cannot change", g.Status)
	}
	keys := readHASecrets(g.ID)
	if r.AccessKey != "" || r.SecretKey != "" {
		if r.AccessKey == "" || r.SecretKey == "" {
			return nil, fmt.Errorf("enter both the access key and the secret key")
		}
		keys = haSecrets{AccessKey: strings.TrimSpace(r.AccessKey), SecretKey: strings.TrimSpace(r.SecretKey)}
	}
	if r.Storage.Type == "juicefs" && (keys.AccessKey == "" || keys.SecretKey == "") {
		return nil, fmt.Errorf("enter the bucket's access key and secret key")
	}
	g.Name, g.Region, g.Members, g.DataServer, g.Storage, g.Database = r.Name, r.Region, r.Members, r.DataServer, r.Storage, r.Database
	g.Storage.HasKeys = keys.AccessKey != ""
	if err := writeHASecrets(g.ID, keys); err != nil {
		return nil, err
	}
	out := *g
	return &out, writeHAGroups(list)
}

// DeleteHAGroup removes a draft group.
func DeleteHAGroup(id string) error {
	groupsMu.Lock()
	defer groupsMu.Unlock()
	list := readHAGroups()
	for i, g := range list {
		if g.ID == id {
			if g.Status != "draft" && g.Status != "error" {
				return fmt.Errorf("the group is %s: move its accounts out and take it down first", g.Status)
			}
			list = append(list[:i], list[i+1:]...)
			_ = os.Remove(filepath.Join(clusterGroupSecret, id+".json"))
			return writeHAGroups(list)
		}
	}
	return fmt.Errorf("unknown group")
}

func readHASecrets(id string) haSecrets {
	var s haSecrets
	if b, err := os.ReadFile(filepath.Join(clusterGroupSecret, id+".json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func writeHASecrets(id string, s haSecrets) error {
	if s.AccessKey == "" {
		return nil
	}
	_ = os.MkdirAll(clusterGroupSecret, 0700)
	b, _ := json.Marshal(s)
	return os.WriteFile(filepath.Join(clusterGroupSecret, id+".json"), b, 0600)
}

// ── Readiness ────────────────────────────────────────────────────────────────

// HACheck is one readiness check.
type HACheck struct {
	Server string `json:"server"`
	Title  string `json:"title"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// HAGroupView is a group with its readiness, for the page.
type HAGroupView struct {
	HAGroup
	Checks []HACheck         `json:"checks"`
	Ready  bool              `json:"ready"`
	Names  map[string]string `json:"names"` // server id → name
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// checkHAGroup lists what must hold before the group can be built.
func checkHAGroup(g HAGroup, servers map[string]ClusterNode) []HACheck {
	var out []HACheck
	all := uniqueStrings(append(append(append([]string{}, g.Members...), g.Database.Members...), g.DataServer))
	var ref *NodeInfo
	refName := ""
	now := time.Now()
	for _, id := range all {
		s, ok := servers[id]
		if !ok {
			out = append(out, HACheck{Server: id, Title: "Server exists", Detail: "no longer in the cluster"})
			continue
		}
		online := s.Status == "online" && (id == ClusterLocalID || now.Sub(time.Unix(s.LastSeen, 0)) < clusterOfflineAge)
		out = append(out, HACheck{Server: s.Name, Title: "Online", OK: online})
		if s.Info == nil {
			continue
		}
		if ref == nil {
			ref, refName = s.Info, s.Name
		} else {
			out = append(out, HACheck{Server: s.Name, Title: "Same PHP versions as " + refName, OK: sameStrings(ref.PHP, s.Info.PHP),
				Detail: fmt.Sprintf("%v / %v", ref.PHP, s.Info.PHP)})
			out = append(out, HACheck{Server: s.Name, Title: "Same web server profile as " + refName, OK: ref.Profile == s.Info.Profile})
			out = append(out, HACheck{Server: s.Name, Title: "Same AKpanel version as " + refName, OK: ref.Version == s.Info.Version,
				Detail: ref.Version + " / " + s.Info.Version})
		}
		isMember := false
		for _, m := range g.Members {
			isMember = isMember || m == id
		}
		if isMember {
			out = append(out, HACheck{Server: s.Name, Title: "FUSE available (shared filesystem mount)", OK: s.Info.HasFUSE,
				Detail: "needs /dev/fuse; on a container host, allow the fuse device"})
			out = append(out, HACheck{Server: s.Name, Title: "Free disk for the local file cache", OK: g.Storage.Type != "juicefs" || s.Info.DiskFreeMB > int64(g.Storage.CacheGB)*1024+2048,
				Detail: fmt.Sprintf("%d MB free", s.Info.DiskFreeMB)})
		}
	}
	if g.Storage.Type == "juicefs" {
		out = append(out, HACheck{Server: "bucket", Title: "Bucket access keys stored", OK: g.Storage.HasKeys})
	}
	if g.Database.Mode == "galera" {
		out = append(out, HACheck{Server: "database", Title: "Odd number of Galera servers (no tie on a split)", OK: len(g.Database.Members)%2 == 1,
			Detail: fmt.Sprintf("%d servers", len(g.Database.Members))})
	}
	regions := map[string]bool{}
	for _, m := range g.Members {
		if s, ok := servers[m]; ok {
			regions[strings.ToLower(s.Region)] = true
		}
	}
	out = append(out, HACheck{Server: "group", Title: "All members in one region (shared storage and database clusters need short round trips)", OK: len(regions) <= 1})
	return out
}

// ListHAGroups returns every group with its readiness.
func ListHAGroups() []HAGroupView {
	servers := clusterServers()
	names := map[string]string{}
	for id, s := range servers {
		names[id] = s.Name
	}
	out := []HAGroupView{}
	for _, g := range readHAGroups() {
		v := HAGroupView{HAGroup: g, Checks: checkHAGroup(g, servers), Names: names}
		v.Ready = true
		for _, c := range v.Checks {
			v.Ready = v.Ready && c.OK
		}
		out = append(out, v)
	}
	return out
}
