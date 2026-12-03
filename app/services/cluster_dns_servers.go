package services

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

// Dedicated DNS servers. By default every server of the cluster answers DNS for every
// domain (cluster_dns.go). The admin can instead pick the servers that answer, like a
// DNS provider does: only they serve the cluster's zones and carry ns1/ns2. Every other
// server keeps mastering its own zones as a hidden primary: it notifies the DNS servers
// and lets them transfer, but it is not a public nameserver.

const clusterDNSServersPath = "/etc/akpanel/cluster_dns_servers.json"

var dnsServersMu sync.Mutex

type clusterDNSServersFile struct {
	Servers []string `json:"servers"` // server IDs in order (ns1, ns2, …); empty = every server
}

// GetClusterDNSServers returns the chosen DNS servers' IDs (empty = every server).
func GetClusterDNSServers() []string {
	dnsServersMu.Lock()
	defer dnsServersMu.Unlock()
	var f clusterDNSServersFile
	if b, err := os.ReadFile(clusterDNSServersPath); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Servers == nil {
		return []string{}
	}
	return f.Servers
}

// SetClusterDNSServers chooses the servers that answer DNS (empty = every server).
// Each one needs the dns role. The change reaches every server with the next DNS sync,
// which runs right away, and the nameserver glue (ns1/ns2) follows.
func SetClusterDNSServers(ids []string) error {
	cfg := GetClusterConfig()
	if cfg.Role != "primary" {
		return fmt.Errorf("only the cluster's primary chooses the DNS servers")
	}
	known := map[string][]string{ClusterLocalID: cfg.Roles}
	names := map[string]string{ClusterLocalID: cfg.Name}
	for _, n := range readClusterNodes() {
		known[n.ID] = n.Roles
		names[n.ID] = n.Name
	}
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		roles, ok := known[id]
		if !ok {
			return fmt.Errorf("unknown server %q", id)
		}
		if !hasRole(roles, "dns") {
			return fmt.Errorf("%s has no dns role: give it the role on the Servers page first", names[id])
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) > 8 {
		return fmt.Errorf("choose at most 8 DNS servers")
	}
	b, _ := json.MarshalIndent(clusterDNSServersFile{Servers: out}, "", "  ")
	dnsServersMu.Lock()
	err := os.WriteFile(clusterDNSServersPath, b, 0o600)
	dnsServersMu.Unlock()
	if err != nil {
		return err
	}
	go func() {
		SyncClusterDNS(true)
		NewDNSService().RefreshNameserverGlue()
	}()
	return nil
}

// dedicatedDNSIPs returns the addresses of the chosen DNS servers, in order, from the
// current server list (nil when every server answers). Servers that left are skipped;
// if none is left, every server answers again.
func dedicatedDNSIPs(cfg ClusterConfig, nodes []ClusterNode) []string {
	ids := GetClusterDNSServers()
	if len(ids) == 0 {
		return nil
	}
	addr := map[string]string{ClusterLocalID: cfg.Address}
	for _, n := range nodes {
		addr[n.ID] = n.Address
	}
	var out []string
	for _, id := range ids {
		if a, ok := addr[id]; ok {
			if ip := resolveIPv4(a); ip != "" {
				out = append(out, ip)
			}
		}
	}
	return out
}

// clusterNameserverIPs returns the ns1/ns2 addresses when dedicated DNS servers are set
// on this primary (ok false otherwise: the nameservers point at this server as before).
func clusterNameserverIPs() (ns1, ns2 string, ok bool) {
	cfg := GetClusterConfig()
	if cfg.Role != "primary" {
		return "", "", false
	}
	ips := dedicatedDNSIPs(cfg, readClusterNodes())
	if len(ips) == 0 {
		return "", "", false
	}
	ns1, ns2 = ips[0], ips[0]
	if len(ips) > 1 {
		ns2 = ips[1]
	}
	return ns1, ns2, true
}

// dnsPlanFor is the plan one server gets: the full catalog when it answers DNS, else
// only the key and the DNS servers to notify (a hidden primary of its own zones).
func dnsPlanFor(ip, key string, all, dedicated []string, catalog map[string]string, geo *GeoDNSPlan) ClusterDNSPlan {
	others := func(list []string) []string {
		out := []string{}
		for _, x := range list {
			if x != ip {
				out = append(out, x)
			}
		}
		return out
	}
	if len(dedicated) == 0 {
		return ClusterDNSPlan{Key: key, Peers: others(all), Catalog: catalog, Geo: geo}
	}
	for _, d := range dedicated {
		if d == ip {
			return ClusterDNSPlan{Key: key, Peers: others(all), Catalog: catalog, Geo: geo}
		}
	}
	return ClusterDNSPlan{Key: key, Peers: others(dedicated), Catalog: map[string]string{}, Hidden: true}
}
