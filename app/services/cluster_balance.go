package services

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Visitor distribution for high-availability groups. Every 30 seconds the primary asks
// each web server of a built group for the health-check path (as the group's first
// domain); the group's domains then answer with the public addresses of the members
// that are up (round-robin DNS, TTL 60), so a failed server stops getting visitors
// within about a minute and comes back once it answers again. If every member fails,
// the records are left as they are (better a slow site than none).

const haHealthPath = "/var/lib/akpanel/ha_health.json"

// HAMemberHealth is one web server's last check.
type HAMemberHealth struct {
	Server    string `json:"server"`
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Healthy   bool   `json:"healthy"`
	Status    int    `json:"status"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
	Checked   int64  `json:"checked"`
}

// HAGroupHealth is a group's last round.
type HAGroupHealth struct {
	Members  []HAMemberHealth    `json:"members"`
	Serving  []string            `json:"serving"`           // addresses the domains answer with now
	Regions  map[string][]string `json:"regions,omitempty"` // GeoDNS: healthy addresses per member region (lower case)
	DNSError string              `json:"dns_error,omitempty"`
}

var (
	healthMu sync.Mutex
	health   = map[string]HAGroupHealth{}
)

// GetHAHealth returns the last checks of every group.
func GetHAHealth() map[string]HAGroupHealth {
	healthMu.Lock()
	defer healthMu.Unlock()
	if len(health) == 0 {
		if b, err := os.ReadFile(haHealthPath); err == nil {
			_ = json.Unmarshal(b, &health)
		}
	}
	out := map[string]HAGroupHealth{}
	for k, v := range health {
		out[k] = v
	}
	return out
}

func checkMember(ip, host, path string) HAMemberHealth {
	h := HAMemberHealth{IP: ip, Checked: time.Now().Unix()}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("GET", "http://"+ip+path, nil)
	if err != nil {
		h.Error = err.Error()
		return h
	}
	if host != "" {
		req.Host = host
	}
	req.Header.Set("User-Agent", "AKpanel-HealthCheck")
	start := time.Now()
	resp, err := client.Do(req)
	h.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		h.Error = err.Error()
		return h
	}
	resp.Body.Close()
	h.Status = resp.StatusCode
	h.Healthy = resp.StatusCode < 500
	if !h.Healthy {
		h.Error = resp.Status
	}
	return h
}

// CheckHAGroups runs one round over every built group and updates their DNS.
func CheckHAGroups() {
	if GetClusterConfig().Role != "primary" {
		return
	}
	servers := clusterServers()
	for _, g := range readHAGroups() {
		if g.Status != "ready" {
			continue
		}
		host := ""
		if len(g.Domains) > 0 {
			host = g.Domains[0]
		}
		path := g.Entry.Path
		if path == "" {
			path = "/"
		}
		var res []HAMemberHealth
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, m := range g.Members {
			wg.Add(1)
			go func(m string) {
				defer wg.Done()
				ip := resolveIPv4(servers[m].Address)
				h := HAMemberHealth{IP: ip, Healthy: true, Checked: time.Now().Unix()}
				if g.Entry.HealthCheck {
					h = checkMember(ip, host, path)
				}
				h.Server, h.Name = m, servers[m].Name
				mu.Lock()
				res = append(res, h)
				mu.Unlock()
			}(m)
		}
		wg.Wait()
		sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })
		var up []string
		for _, h := range res {
			if h.Healthy {
				up = append(up, h.IP)
			}
		}
		if len(up) == 0 { // never take every server out
			for _, h := range res {
				up = append(up, h.IP)
			}
		}
		gh := HAGroupHealth{Members: res, Serving: up}
		if g.Entry.Mode == "geodns" {
			gh.Regions = map[string][]string{}
			for _, h := range res {
				if reg := strings.ToLower(strings.TrimSpace(servers[h.Server].Region)); h.Healthy && reg != "" {
					gh.Regions[reg] = append(gh.Regions[reg], h.IP)
				}
			}
		}
		if err := applyGroupDNS(g, up); err != nil {
			gh.DNSError = err.Error()
		}
		healthMu.Lock()
		prev := health[g.ID]
		health[g.ID] = gh
		b, _ := json.Marshal(health)
		healthMu.Unlock()
		_ = os.WriteFile(haHealthPath, b, 0600)
		if strings.Join(prev.Serving, ",") != strings.Join(up, ",") && len(prev.Serving) > 0 {
			log.Printf("[AKpanel] HA group %s now served by %s", g.Name, strings.Join(up, ", "))
		}
	}
}

// applyGroupDNS points the group's domains (@ and www) at the given addresses.
func applyGroupDNS(g HAGroup, ips []string) error {
	if len(g.Domains) == 0 || len(ips) == 0 {
		return nil
	}
	sort.Strings(ips)
	dns := NewDNSService()
	var errs []string
	for _, d := range g.Domains {
		z, err := dns.GetZone(d)
		if err != nil || z == nil {
			errs = append(errs, d+": its DNS zone is not on the primary")
			continue
		}
		for _, label := range []string{"@", "www"} {
			// A name that is a CNAME (www → the domain) already follows the domain.
			cname := false
			for _, r := range z.Records {
				cname = cname || (r.Type == "CNAME" && sameLabel(r.Name, label, d))
			}
			if cname {
				continue
			}
			var have []string
			for _, r := range z.Records {
				if r.Type == "A" && sameLabel(r.Name, label, d) {
					have = append(have, r.Value)
				}
			}
			sort.Strings(have)
			if strings.Join(have, ",") == strings.Join(ips, ",") {
				continue
			}
			if err := setARecords(d, label, ips); err != nil {
				errs = append(errs, d+": "+err.Error())
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func sameLabel(name, label, d string) bool {
	n := strings.TrimSuffix(strings.ToLower(name), ".")
	if label == "@" {
		return n == "@" || n == "" || n == d
	}
	return n == label || n == label+"."+d
}

// setARecords replaces the A records of one name with the given addresses (TTL 60).
func setARecords(d, label string, ips []string) error {
	dns := NewDNSService()
	for {
		z, err := dns.GetZone(d)
		if err != nil {
			return err
		}
		idx := -1
		for i, r := range z.Records {
			if r.Type == "A" && sameLabel(r.Name, label, d) {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		if err := dns.DeleteRecord(d, idx); err != nil {
			return err
		}
	}
	for _, ip := range ips {
		if err := dns.AddRecord(d, DNSRecord{Name: label, Type: "A", Value: ip, TTL: 60, Comment: "AKpanel HA group"}); err != nil {
			return err
		}
	}
	return nil
}
