package services

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DNS replication across the cluster. Every server stays the primary (master) of the
// zones it hosts; every other server of the cluster serves them too, as a secondary that
// pulls changes with zone transfers signed by a cluster-wide TSIG key. Masters notify
// the others on every change. So any server of the cluster can be named as a nameserver
// for any domain, and a zone keeps answering while the server that owns it is down.
//
// The primary collects which server masters which zone, and pushes that catalog, the key
// and the list of peers to every server (cluster_server.go: /v1/dns/zones, /v1/dns/apply).

const (
	clusterDNSConf     = "/etc/bind/named.conf.akpanel-cluster"
	clusterDNSKeyName  = "akpanel-cluster"
	clusterDNSPeerList = "akpanel-cluster-peers"
	clusterSecondaries = "/var/lib/bind/secondary"
	clusterDNSKeyPath  = "/etc/akpanel/secrets/cluster_dns.key"
)

// ClusterDNSPlan is what one server needs to serve the cluster's zones.
type ClusterDNSPlan struct {
	Key     string            `json:"key"`           // TSIG secret (base64)
	Peers   []string          `json:"peers"`         // IPs of the other servers
	Catalog map[string]string `json:"catalog"`       // zone → IP of the server that masters it
	Geo     *GeoDNSPlan       `json:"geo,omitempty"` // location views for GeoDNS groups (cluster_geodns.go)
	// Hidden: dedicated DNS servers are set and this server is not one of them; it only
	// masters its own zones for them (cluster_dns_servers.go). Peers are then the DNS servers.
	Hidden bool `json:"hidden,omitempty"`
}

// ClusterDNSStatus is shown on the Servers page.
type ClusterDNSStatus struct {
	Active     bool         `json:"active"`
	Zones      int          `json:"zones"`       // zones in the cluster catalog
	Local      int          `json:"local"`       // zones this server masters
	Secondary  int          `json:"secondary"`   // zones served here as a secondary
	Conflicts  []string     `json:"conflicts"`   // zones mastered by two servers
	LastApply  int64        `json:"last_apply"`  // unix time
	LastError  string       `json:"last_error"`  // last failure applying the plan
	PerServer  []DNSPeer    `json:"per_server"`  // primary only
	NotSyncing []string     `json:"not_syncing"` // secondaries here whose serial lags (sample)
	Geo        GeoDNSStatus `json:"geo"`
	Hidden     bool         `json:"hidden"`  // this server is a hidden primary (not a public nameserver)
	Servers    []string     `json:"servers"` // primary: the chosen DNS servers' IDs (empty = every server)
	NSIPs      []string     `json:"ns_ips"`  // primary: where ns1/ns2 point when DNS servers are chosen
}

// DNSPeer is one server's part of the catalog.
type DNSPeer struct {
	Name  string `json:"name"`
	IP    string `json:"ip"`
	Zones int    `json:"zones"`
}

var (
	clusterDNSMu    sync.Mutex
	clusterDNSState = ClusterDNSStatus{Conflicts: []string{}, PerServer: []DNSPeer{}, NotSyncing: []string{}}
	lastPlanHash    = map[string]string{} // node id → hash of the last plan it took
)

func namedInstalled() bool {
	_, err := os.Stat(namedLocalConf)
	return err == nil
}

// localMasterZones lists the zones this server's panel masters.
func localMasterZones() []string {
	list, err := NewDNSService().readZones()
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, z := range list {
		if z.Domain != "" {
			out = append(out, strings.ToLower(z.Domain))
		}
	}
	sort.Strings(out)
	return out
}

// clusterDNSKey returns the cluster's TSIG secret, made once on the primary.
func clusterDNSKey() string {
	if b, err := os.ReadFile(clusterDNSKeyPath); err == nil && len(strings.TrimSpace(string(b))) >= 40 {
		return strings.TrimSpace(string(b))
	}
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	s := base64.StdEncoding.EncodeToString(k)
	_ = os.MkdirAll(filepath.Dir(clusterDNSKeyPath), 0700)
	_ = os.WriteFile(clusterDNSKeyPath, []byte(s+"\n"), 0600)
	return s
}

// resolveIPv4 turns a cluster address (IP or host name) into an IP BIND can use.
func resolveIPv4(addr string) string {
	h := hostOnly(addr)
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	if ips, err := net.LookupIP(h); err == nil {
		for _, ip := range ips {
			if ip.To4() != nil {
				return ip.String()
			}
		}
	}
	return ""
}

// clusterDNSActive reports whether this server serves the cluster's zones (and its own
// master zones must allow signed transfers).
func clusterDNSActive() bool {
	_, err := os.Stat(clusterDNSConf)
	return err == nil
}

// clusterDNSPeersConfigured reports whether the peer list exists in the cluster file.
func clusterDNSPeersConfigured() bool {
	b, err := os.ReadFile(clusterDNSKeysConf)
	return err == nil && strings.Contains(string(b), "primaries "+clusterDNSPeerList)
}

func validZoneName(z string) bool {
	return z != "" && len(z) <= 253 && ValidateDomainName(z) == nil
}

// renderClusterDNSKeys is /etc/bind/named.conf.akpanel-cluster-keys: the TSIG key and
// the peer list, included at the top level of named.conf (a view may not hold them).
func renderClusterDNSKeys(p ClusterDNSPlan) string {
	var b strings.Builder
	b.WriteString("# Managed by AKpanel (server cluster): replication key and peers. Edits are overwritten.\n")
	fmt.Fprintf(&b, "key \"%s\" {\n    algorithm hmac-sha256;\n    secret \"%s\";\n};\n", clusterDNSKeyName, p.Key)
	if len(p.Peers) > 0 {
		fmt.Fprintf(&b, "primaries %s {\n", clusterDNSPeerList)
		for _, ip := range p.Peers {
			fmt.Fprintf(&b, "    %s;\n", ip)
		}
		b.WriteString("};\n")
	}
	return b.String()
}

// renderClusterDNSConf is /etc/bind/named.conf.akpanel-cluster for a plan: the zones
// this server serves as a secondary.
func renderClusterDNSConf(p ClusterDNSPlan, local map[string]bool) (string, int) {
	var b strings.Builder
	b.WriteString("# Managed by AKpanel (server cluster): zone replication. Edits are overwritten.\n")
	zones := make([]string, 0, len(p.Catalog))
	for z := range p.Catalog {
		zones = append(zones, z)
	}
	sort.Strings(zones)
	n := 0
	for _, z := range zones {
		master := p.Catalog[z]
		if local[z] || !validZoneName(z) || net.ParseIP(master) == nil {
			continue
		}
		fmt.Fprintf(&b, "zone \"%s\" {\n    type secondary;\n    primaries { %s key \"%s\"; };\n    file \"%s\";\n    allow-query { any; };\n    allow-transfer { none; };\n};\n",
			z, master, clusterDNSKeyName, filepath.Join(clusterSecondaries, "db."+z))
		n++
	}
	return b.String(), n
}

const clusterDNSInclude = `include "` + clusterDNSConf + `";`

// ensureClusterInclude adds or removes the include line in named.conf.local (it must come
// before the zone stanzas that use the key).
func ensureClusterInclude(on bool) (bool, error) {
	b, err := os.ReadFile(namedLocalConf)
	if err != nil {
		return false, err
	}
	conf := string(b)
	has := strings.Contains(conf, clusterDNSInclude)
	switch {
	case on && !has:
		conf = clusterDNSInclude + "\n" + conf
	case !on && has:
		conf = strings.Replace(conf, clusterDNSInclude+"\n", "", 1)
		conf = strings.Replace(conf, clusterDNSInclude, "", 1)
	default:
		return false, nil
	}
	return true, os.WriteFile(namedLocalConf, []byte(conf), 0o644)
}

// ApplyClusterDNS makes this server serve the plan. A named-checkconf failure puts the
// previous configuration back.
func ApplyClusterDNS(p ClusterDNSPlan) error {
	if !namedInstalled() {
		return nil
	}
	if len(p.Key) < 40 {
		return fmt.Errorf("no replication key")
	}
	// The key and the peers are written into named.conf: accept only what they can be.
	if strings.ContainsAny(p.Key, "\"\\;{}\n\r \t") {
		return fmt.Errorf("bad replication key")
	}
	for _, ip := range p.Peers {
		if net.ParseIP(ip) == nil {
			return fmt.Errorf("bad peer address %q", ip)
		}
	}
	clusterDNSMu.Lock()
	defer clusterDNSMu.Unlock()
	local := map[string]bool{}
	for _, z := range localMasterZones() {
		local[z] = true
	}
	body, secondaries := renderClusterDNSConf(p, local)
	prevConf, prevErr := os.ReadFile(clusterDNSConf)
	prevKeys, prevKeysErr := os.ReadFile(clusterDNSKeysConf)
	prevLocal, _ := os.ReadFile(namedLocalConf)
	prevNamed, _ := os.ReadFile(namedConfPath)
	// named writes the transferred zones here (MkdirAll's mode is cut by the umask).
	_ = os.MkdirAll(clusterSecondaries, 0o2775)
	if g, err := userGroupID("bind"); err == nil {
		_ = os.Chown(clusterSecondaries, 0, g)
	}
	_ = os.Chmod(clusterSecondaries, 0o2775)
	changedKeys := writeIfChanged(clusterDNSKeysConf, renderClusterDNSKeys(p), 0o640)
	changedFile := writeIfChanged(clusterDNSConf, body, 0o640)
	if g, err := userGroupID("bind"); err == nil {
		_ = os.Chown(clusterDNSConf, 0, g)
		_ = os.Chown(clusterDNSKeysConf, 0, g)
	}
	restore := func() {
		if prevErr == nil {
			_ = os.WriteFile(clusterDNSConf, prevConf, 0o640)
		} else {
			_ = os.Remove(clusterDNSConf)
		}
		if prevKeysErr == nil {
			_ = os.WriteFile(clusterDNSKeysConf, prevKeys, 0o640)
		} else {
			_ = os.Remove(clusterDNSKeysConf)
		}
		_ = os.WriteFile(namedLocalConf, prevLocal, 0o644)
		_ = os.WriteFile(namedConfPath, prevNamed, 0o644)
	}
	changedKeysInclude, err := setClusterKeysInclude(true)
	if err != nil {
		restore()
		return err
	}
	changedInclude, err := ensureClusterInclude(true)
	if err != nil {
		restore()
		return err
	}
	// GeoDNS views (or their removal). A failure leaves GeoDNS off, not the cluster's DNS.
	geoReload, geoErr := prepareGeoDNS(p.Geo, p.Peers)
	// Master stanzas follow (allow signed transfers, notify the peers).
	fixed, err := NewDNSService().RepairBindStanzas()
	if err != nil {
		restore()
		_, _ = NewDNSService().RepairBindStanzas()
		return err
	}
	refreshGeoViews() // RepairBindStanzas may have added zones
	out, err := exec.Command("named-checkconf").CombinedOutput()
	if err != nil && geoViewsActive() {
		// Try again without the views before giving up on the whole plan.
		geoErr = fmt.Errorf("named-checkconf with GeoDNS views: %s", strings.TrimSpace(string(out)))
		geoMu.Lock()
		_ = disableGeoViewsLocked()
		geoLastErr = geoErr.Error()
		geoMu.Unlock()
		geoReload = true
		out, err = exec.Command("named-checkconf").CombinedOutput()
	}
	if err != nil {
		restore()
		_, _ = NewDNSService().RepairBindStanzas()
		return fmt.Errorf("named-checkconf: %s", strings.TrimSpace(string(out)))
	}
	if geoErr != nil {
		log.Printf("⚠️ [AKpanel] GeoDNS: %v", geoErr)
	}
	if (changedFile || changedKeys || changedInclude || changedKeysInclude || geoReload) && fixed == 0 {
		// RepairBindStanzas restarts named itself when it changed stanzas.
		if err := rndc("reconfig"); err != nil {
			_ = restartNamed()
		}
	}
	removeOrphanSecondaries(p.Catalog, local)
	clusterDNSState.Active = true
	clusterDNSState.Zones = len(p.Catalog)
	clusterDNSState.Local = len(local)
	clusterDNSState.Secondary = secondaries
	clusterDNSState.LastApply = time.Now().Unix()
	clusterDNSState.LastError = ""
	clusterDNSState.Hidden = p.Hidden
	return nil
}

func userGroupID(name string) (int, error) {
	out, err := exec.Command("getent", "group", name).Output()
	if err != nil {
		return 0, err
	}
	f := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(f) < 3 {
		return 0, fmt.Errorf("no group %s", name)
	}
	var gid int
	_, err = fmt.Sscanf(f[2], "%d", &gid)
	return gid, err
}

// removeOrphanSecondaries deletes secondary zone files no longer in the catalog.
func removeOrphanSecondaries(catalog map[string]string, local map[string]bool) {
	entries, _ := os.ReadDir(clusterSecondaries)
	for _, e := range entries {
		name := e.Name()
		z := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSuffix(name, ".jnl"), ".jbk"), "db.")
		if _, ok := catalog[z]; !ok || local[z] {
			_ = os.Remove(filepath.Join(clusterSecondaries, name))
		}
	}
}

// RemoveClusterDNS stops serving the cluster's zones (leaving the cluster).
func RemoveClusterDNS() {
	if !namedInstalled() {
		return
	}
	clusterDNSMu.Lock()
	defer clusterDNSMu.Unlock()
	geoMu.Lock()
	_ = disableGeoViewsLocked()
	geoMu.Unlock()
	_ = os.Remove(clusterDNSConf)
	_ = os.Remove(clusterDNSKeysConf)
	_, _ = setClusterKeysInclude(false)
	_, _ = ensureClusterInclude(false)
	_, _ = NewDNSService().RepairBindStanzas()
	_ = rndc("reconfig")
	_ = os.RemoveAll(clusterSecondaries)
	_ = os.Remove(clusterDNSKeyPath)
	clusterDNSState = ClusterDNSStatus{Conflicts: []string{}, PerServer: []DNSPeer{}, NotSyncing: []string{}}
}

// ── Primary: build and push the plan ────────────────────────────────────────

func planHash(p ClusterDNSPlan) string {
	b, _ := json.Marshal(p)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

var syncDNSMu sync.Mutex

// SyncClusterDNS collects every server's zones, builds the catalog and pushes it.
func SyncClusterDNS(force bool) {
	syncDNSMu.Lock()
	defer syncDNSMu.Unlock()
	cfg := GetClusterConfig()
	if cfg.Role != "primary" || !namedInstalled() {
		return
	}
	nodes := readClusterNodes()
	selfIP := resolveIPv4(cfg.Address)
	type owner struct {
		ip    string
		zones []string
		name  string
		id    string
	}
	owners := []owner{{ip: selfIP, zones: localMasterZones(), name: cfg.Name, id: ClusterLocalID}}
	for _, n := range nodes {
		if n.Status != "online" {
			// Keep serving its zones from the last catalog: an offline master's zones stay
			// up on the secondaries until their expiry.
			owners = append(owners, owner{ip: resolveIPv4(n.Address), zones: previousZonesOf(resolveIPv4(n.Address)), name: n.Name, id: n.ID})
			continue
		}
		var res struct {
			Zones []string `json:"zones"`
		}
		if err := clusterCall("node:"+n.ID, n.Address, "GET", "/v1/dns/zones", nil, &res, 20*time.Second); err != nil {
			owners = append(owners, owner{ip: resolveIPv4(n.Address), zones: previousZonesOf(resolveIPv4(n.Address)), name: n.Name, id: n.ID})
			continue
		}
		owners = append(owners, owner{ip: resolveIPv4(n.Address), zones: res.Zones, name: n.Name, id: n.ID})
	}
	catalog := map[string]string{}
	conflicts := []string{}
	per := []DNSPeer{}
	for _, o := range owners {
		count := 0
		for _, z := range o.zones {
			z = strings.ToLower(strings.TrimSpace(z))
			if !validZoneName(z) || o.ip == "" {
				continue
			}
			if prev, ok := catalog[z]; ok && prev != o.ip {
				conflicts = append(conflicts, fmt.Sprintf("%s (on %s and %s)", z, prev, o.ip))
				continue // the primary, then the oldest server, keeps it
			}
			catalog[z] = o.ip
			count++
		}
		per = append(per, DNSPeer{Name: o.name, IP: o.ip, Zones: count})
	}
	key := clusterDNSKey()
	allIPs := []string{}
	for _, o := range owners {
		if o.ip != "" {
			allIPs = append(allIPs, o.ip)
		}
	}
	saveCatalog(catalog)
	geo := buildGeoDNSPlan()
	dedicated := dedicatedDNSIPs(cfg, nodes)

	// This server.
	selfPlan := dnsPlanFor(selfIP, key, allIPs, dedicated, catalog, geo)
	var errs []string
	if h := planHash(selfPlan); force || lastPlanHash[ClusterLocalID] != h || !clusterDNSActive() {
		if err := ApplyClusterDNS(selfPlan); err != nil {
			errs = append(errs, cfg.Name+": "+err.Error())
		} else {
			lastPlanHash[ClusterLocalID] = h
		}
	}
	// Every node.
	for _, n := range nodes {
		if n.Status != "online" {
			continue
		}
		ip := resolveIPv4(n.Address)
		plan := dnsPlanFor(ip, key, allIPs, dedicated, catalog, geo)
		h := planHash(plan)
		if !force && lastPlanHash[n.ID] == h {
			continue
		}
		if err := clusterCall("node:"+n.ID, n.Address, "POST", "/v1/dns/apply", plan, nil, 60*time.Second); err != nil {
			errs = append(errs, n.Name+": "+err.Error())
			continue
		}
		lastPlanHash[n.ID] = h
	}
	clusterDNSMu.Lock()
	clusterDNSState.Conflicts, clusterDNSState.PerServer, clusterDNSState.Zones = conflicts, per, len(catalog)
	if len(errs) > 0 {
		clusterDNSState.LastError = strings.Join(errs, "; ")
		log.Printf("⚠️ [AKpanel] cluster DNS: %s", clusterDNSState.LastError)
	}
	clusterDNSMu.Unlock()
}

const clusterCatalogPath = "/etc/akpanel/cluster_dns_catalog.json"

func saveCatalog(c map[string]string) {
	b, _ := json.Marshal(c)
	_ = os.WriteFile(clusterCatalogPath, b, 0600)
}

// previousZonesOf returns the zones a server mastered in the last catalog.
func previousZonesOf(ip string) []string {
	var c map[string]string
	if b, err := os.ReadFile(clusterCatalogPath); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	var out []string
	for z, m := range c {
		if m == ip {
			out = append(out, z)
		}
	}
	return out
}

// GetClusterDNSStatus returns the replication picture.
func GetClusterDNSStatus() ClusterDNSStatus {
	clusterDNSMu.Lock()
	defer clusterDNSMu.Unlock()
	st := clusterDNSState
	st.Active = clusterDNSActive()
	st.Geo = GetGeoDNSStatus()
	if GetClusterConfig().Role == "primary" {
		st.Servers = GetClusterDNSServers()
		if a, b, ok := clusterNameserverIPs(); ok {
			st.NSIPs = []string{a, b}
		}
	}
	if st.Local == 0 {
		st.Local = len(localMasterZones())
	}
	return st
}

// forgetPlan makes the next sync push again to a node (after it rejoined or left).
func forgetPlan(nodeID string) {
	syncDNSMu.Lock()
	delete(lastPlanHash, nodeID)
	syncDNSMu.Unlock()
}
