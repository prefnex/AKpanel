package cwpimport

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"

	"goravel/app/services"
)

// Account is one hosting account found on the CWP server.
type Account struct {
	Username   string   `json:"username"`
	Domain     string   `json:"domain"`
	Email      string   `json:"email"`
	Package    string   `json:"package"`
	Addons     []string `json:"addons"`
	Subdomains []string `json:"subdomains"`
	Databases  []string `json:"databases"`
	Mailboxes  int      `json:"mailboxes"`
	Exists     bool     `json:"exists"`
	CanSync    bool     `json:"can_sync"`
	Problem    string   `json:"problem,omitempty"`
}

// Scan is the first step: who is this server and what is on it.
type Scan struct {
	HostKey     string    `json:"host_key"`
	Fingerprint string    `json:"fingerprint"`
	Version     string    `json:"version"`
	Accounts    []Account `json:"accounts"`
	Notes       []string  `json:"notes"`
}

// inventory is everything the CWP databases say, read once per connection.
type inventory struct {
	users, domains, subs, mailboxes, aliases []row
	dbs                                      []string
	ips                                      map[string]bool
	notes                                    []string
}

func (r *remote) inventory(ctx context.Context) (*inventory, error) {
	inv := &inventory{ips: map[string]bool{}}
	var err error
	if inv.users, err = r.query(ctx, "SELECT * FROM root_cwp.user"); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, e := r.run(ctx, "test -d /usr/local/cwpsrv"); e != nil {
			return nil, fmt.Errorf("this does not look like a CWP server (no /usr/local/cwpsrv folder)")
		}
		return nil, fmt.Errorf("CWP is there but its database could not be read: %w", err)
	}
	optional := func(what, sql string) []row {
		rows, err := r.query(ctx, sql)
		if err != nil {
			inv.notes = append(inv.notes, fmt.Sprintf("%s could not be read on the CWP server: %v", what, err))
		}
		return rows
	}
	inv.domains = optional("Addon domains", "SELECT * FROM root_cwp.domains")
	inv.subs = optional("Subdomains", "SELECT * FROM root_cwp.subdomains")
	inv.mailboxes = optional("Mailboxes", "SELECT * FROM postfix.mailbox")
	inv.aliases = optional("Forwarders", "SELECT * FROM postfix.alias")
	for _, d := range optional("Databases", "SHOW DATABASES") {
		inv.dbs = append(inv.dbs, d.get("database"))
	}
	if out, err := r.run(ctx, "hostname -I"); err == nil {
		for _, f := range strings.Fields(out) {
			inv.addIP(f)
		}
	}
	inv.addIP(r.host)
	if a, ok := r.c.RemoteAddr().(*net.TCPAddr); ok {
		inv.addIP(a.IP.String())
	}
	return inv, ctx.Err()
}

func (inv *inventory) addIP(s string) {
	if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil && !ip.IsLoopback() {
		inv.ips[ip.String()] = true
	}
}

func userName(r row) string { return strings.ToLower(r.get("username", "user")) }

// site is a domain of an account and where its files were on the old server.
type site struct {
	Domain string
	Label  string // set for a subdomain: the part in front of Parent
	Parent string
	Path   string // absolute on the old server, "" = unknown
}

func (inv *inventory) sites(username string) (sites []site) {
	seen := map[string]bool{}
	for _, d := range inv.domains {
		n := strings.ToLower(d.get("domain", "domainname"))
		if strings.EqualFold(d.get("user", "username"), username) && IsDomain(n) && !seen[n] {
			seen[n] = true
			sites = append(sites, site{Domain: n, Path: d.get("path", "docroot", "documentroot")})
		}
	}
	for _, d := range inv.subs {
		label, parent := strings.ToLower(d.get("subdomain")), strings.ToLower(d.get("domain"))
		label = strings.TrimSuffix(label, "."+parent)
		n := label + "." + parent
		if strings.EqualFold(d.get("user", "username"), username) && IsDomain(n) && !seen[n] {
			seen[n] = true
			sites = append(sites, site{Domain: n, Label: label, Parent: parent, Path: d.get("path", "docroot", "documentroot")})
		}
	}
	return sites
}

func (inv *inventory) databases(username string) []string {
	out := []string{}
	for _, d := range inv.dbs {
		if strings.HasPrefix(d, username+"_") && services.IsValidMySQLIdent(d) {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

func (inv *inventory) user(username string) row {
	for _, u := range inv.users {
		if userName(u) == username {
			return u
		}
	}
	return nil
}

// ScanServer connects and lists the accounts. Nothing is changed on either server.
func ScanServer(ctx context.Context, c Conn) (*Scan, error) {
	r, err := dial(ctx, c)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	inv, err := r.inventory(ctx)
	if err != nil {
		return nil, err
	}
	s := &Scan{HostKey: r.hostKey, Fingerprint: services.HostKeyFingerprint(r.hostKey), Accounts: []Account{}, Notes: inv.notes}
	if out, err := r.run(ctx, `cat /usr/local/cwpsrv/htdocs/resources/admin/include/version.php 2>/dev/null | grep -oE '[0-9]+(\.[0-9]+){2,}' | head -1`); err == nil {
		s.Version = strings.TrimSpace(out)
	}
	for _, u := range inv.users {
		a := Account{
			Username: userName(u), Domain: strings.ToLower(u.get("domain")), Email: u.get("email"), Package: u.get("package"),
			Addons: []string{}, Subdomains: []string{},
		}
		if a.Username == "" {
			continue
		}
		doms := map[string]bool{a.Domain: true}
		for _, x := range inv.sites(a.Username) {
			if x.Label != "" {
				a.Subdomains = append(a.Subdomains, x.Domain)
			} else if x.Domain != a.Domain {
				a.Addons = append(a.Addons, x.Domain)
			}
			doms[x.Domain] = true
		}
		a.Databases = inv.databases(a.Username)
		for _, m := range inv.mailboxes {
			if _, d, ok := strings.Cut(strings.ToLower(m.get("username", "email")), "@"); ok && doms[d] {
				a.Mailboxes++
			}
		}
		a.Exists, a.CanSync, a.Problem, _ = accountState(a.Username)
		if a.Problem == "" && !IsDomain(a.Domain) {
			a.Problem = "it has no main domain"
		}
		s.Accounts = append(s.Accounts, a)
	}
	sort.Slice(s.Accounts, func(i, j int) bool { return s.Accounts[i].Username < s.Accounts[j].Username })
	return s, nil
}
