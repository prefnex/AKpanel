package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// Blacklist (DNSBL) monitor: looks the server's sending address up on the lists the big
// mailbox providers use, every 6 hours and on demand, so a listing is noticed (and fixed)
// before customers complain that their mail lands in spam.

const rblReportPath = "/var/lib/akpanel/rbl.json"

type rblZone struct {
	Zone, Name, Delist string
}

var rblZones = []rblZone{
	{"zen.spamhaus.org", "Spamhaus ZEN", "https://check.spamhaus.org/"},
	{"b.barracudacentral.org", "Barracuda", "https://www.barracudacentral.org/rbl/removal-request"},
	{"bl.spamcop.net", "SpamCop", "https://www.spamcop.net/bl.shtml"},
	{"bl.mailspike.net", "Mailspike", "https://mailspike.org/iplookup.html"},
	{"psbl.surriel.com", "PSBL", "https://psbl.org/"},
	{"dnsbl-1.uceprotect.net", "UCEPROTECT 1", "https://www.uceprotect.net/en/rblcheck.php"},
	{"ix.dnsbl.manitu.net", "NiX Spam", "https://www.nixspam.net/"},
	{"dnsbl.dronebl.org", "DroneBL", "https://dronebl.org/lookup"},
	{"all.s5h.net", "s5h", "https://www.s5h.net/rbl"},
	{"bl.0spam.org", "0spam", "https://0spam.org/"},
}

// RBLResult is one list's answer for one address.
type RBLResult struct {
	IP     string `json:"ip"`
	Zone   string `json:"zone"`
	Name   string `json:"name"`
	Listed bool   `json:"listed"`
	Answer string `json:"answer,omitempty"`
	Error  string `json:"error,omitempty"` // the list could not be asked
	Delist string `json:"delist"`
}

// RBLReport is the last check.
type RBLReport struct {
	Checked int64       `json:"checked"`
	IPs     []string    `json:"ips"`
	Listed  int         `json:"listed"`
	Results []RBLResult `json:"results"`
}

var rblMu sync.Mutex

// ReadRBLReport returns the last check (nil when there has been none).
func ReadRBLReport() *RBLReport {
	b, err := os.ReadFile(rblReportPath)
	if err != nil {
		return nil
	}
	var r RBLReport
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

func reverseIPv4(ip string) string {
	p := net.ParseIP(ip).To4()
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", p[3], p[2], p[1], p[0])
}

// mailSendingIPs are the public IPv4 addresses mail leaves from.
func mailSendingIPs() []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		ip := net.ParseIP(strings.TrimSpace(s)).To4()
		if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || seen[ip.String()] {
			return
		}
		seen[ip.String()] = true
		out = append(out, ip.String())
	}
	add(NewDNSService().GetSystemIPv4())
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				add(n.IP.String())
			}
		}
	}
	return out
}

func lookupRBL(ip string, z rblZone) RBLResult {
	r := RBLResult{IP: ip, Zone: z.Zone, Name: z.Name, Delist: z.Delist}
	rev := reverseIPv4(ip)
	if rev == "" {
		r.Error = "not an IPv4 address"
		return r
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(ctx, rev+"."+z.Zone)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return r // not listed
		}
		r.Error = "no answer from the list"
		return r
	}
	for _, a := range addrs {
		// Spamhaus answers 127.255.255.x when it refuses the query (public or busy resolvers).
		if strings.HasPrefix(a, "127.255.255.") {
			r.Error = "the list refused the query (it does not answer public DNS resolvers)"
			return r
		}
	}
	if len(addrs) > 0 {
		r.Listed = true
		r.Answer = strings.Join(addrs, ", ")
		if txt, err := net.DefaultResolver.LookupTXT(ctx, rev+"."+z.Zone); err == nil && len(txt) > 0 {
			r.Answer += " · " + strings.Join(txt, " ")
			if len(r.Answer) > 300 {
				r.Answer = r.Answer[:300]
			}
		}
	}
	return r
}

// CheckBlacklists looks every sending address up on every list now.
func CheckBlacklists() *RBLReport {
	rblMu.Lock()
	defer rblMu.Unlock()
	prev := ReadRBLReport()
	rep := &RBLReport{Checked: time.Now().Unix(), IPs: mailSendingIPs(), Results: []RBLResult{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ip := range rep.IPs {
		for _, z := range rblZones {
			wg.Add(1)
			go func(ip string, z rblZone) {
				defer wg.Done()
				res := lookupRBL(ip, z)
				mu.Lock()
				rep.Results = append(rep.Results, res)
				mu.Unlock()
			}(ip, z)
		}
	}
	wg.Wait()
	for _, r := range rep.Results {
		if r.Listed {
			rep.Listed++
			if prev == nil || !prevListed(prev, r) {
				log.Printf("⚠️ [AKpanel] mail: %s is listed on %s (%s)", r.IP, r.Name, r.Answer)
				guard.mu.Lock()
				guard.loadLocked()
				guard.eventLocked(MailGuardEvent{Kind: "blacklist", Sender: r.IP, Detail: fmt.Sprintf("listed on %s: %s", r.Name, r.Answer)})
				guard.mu.Unlock()
			}
		}
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.WriteFile(rblReportPath, b, 0600)
	return rep
}

func prevListed(prev *RBLReport, r RBLResult) bool {
	for _, p := range prev.Results {
		if p.IP == r.IP && p.Zone == r.Zone {
			return p.Listed
		}
	}
	return false
}

var rblOnce sync.Once

// StartRBLMonitor checks shortly after start and then every 6 hours.
func StartRBLMonitor() {
	rblOnce.Do(func() {
		go func() {
			time.Sleep(2 * time.Minute)
			for {
				CheckBlacklists()
				time.Sleep(6 * time.Hour)
			}
		}()
	})
}
