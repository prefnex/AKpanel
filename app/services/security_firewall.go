package services

import (
	_ "embed"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Firewall (UFW) and fail2ban, as they really are: rules are parsed from ufw, banned
// addresses come from every fail2ban jail, and listening ports are matched against the
// rules. Enabling the firewall always opens SSH and the panel ports first.

// FWRule is one ufw rule.
type FWRule struct {
	Num     int    `json:"num"`
	To      string `json:"to"`
	Action  string `json:"action"` // ALLOW IN | DENY IN | LIMIT IN | REJECT IN
	From    string `json:"from"`
	V6      bool   `json:"v6"`
	Comment string `json:"comment"`
}

// F2BJail is one fail2ban jail.
type F2BJail struct {
	Name        string   `json:"name"`
	Failed      int      `json:"failed"`
	TotalFailed int      `json:"total_failed"`
	Banned      []string `json:"banned"`
	TotalBanned int      `json:"total_banned"`
}

// ListeningPort is a TCP/UDP port something listens on.
type ListeningPort struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`
	Process string `json:"process"`
	Public  bool   `json:"public"`  // not bound to loopback only
	Allowed bool   `json:"allowed"` // reachable through the firewall
}

// FirewallState is the firewall page.
type FirewallState struct {
	Installed       bool            `json:"installed"`
	Active          bool            `json:"active"`
	DefaultIncoming string          `json:"default_incoming"`
	Rules           []FWRule        `json:"rules"`
	Blocked         []FWRule        `json:"blocked"`
	Fail2ban        bool            `json:"fail2ban_installed"`
	Fail2banActive  bool            `json:"fail2ban_active"`
	Jails           []F2BJail       `json:"jails"`
	F2BSettings     F2BSettings     `json:"fail2ban_settings"`
	Listening       []ListeningPort `json:"listening"`
	SSHPort         int             `json:"ssh_port"`
}

var ufwLineRe = regexp.MustCompile(`^\[\s*(\d+)\]\s+(.+?)\s{2,}(ALLOW|DENY|LIMIT|REJECT)(?: (IN|OUT|FWD))?\s{2,}(.+?)(?:\s+#\s*(.*))?$`)

func parseUFWRules(out string) []FWRule {
	var rules []FWRule
	for _, line := range strings.Split(out, "\n") {
		m := ufwLineRe.FindStringSubmatch(strings.TrimRight(line, " "))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		to := strings.TrimSpace(m[2])
		from := strings.TrimSpace(m[5])
		r := FWRule{Num: n, To: strings.TrimSuffix(to, " (v6)"), Action: strings.TrimSpace(m[3] + " " + m[4]), From: strings.TrimSuffix(from, " (v6)"), Comment: strings.TrimSpace(m[6])}
		r.V6 = strings.Contains(to, "(v6)") || strings.Contains(from, "(v6)")
		rules = append(rules, r)
	}
	return rules
}

// GetFirewallState reads ufw, fail2ban and the listening sockets.
func GetFirewallState() FirewallState {
	st := FirewallState{Installed: ufwInstalled(), Rules: []FWRule{}, Blocked: []FWRule{}, Jails: []F2BJail{}, SSHPort: CurrentSSHPort()}
	if st.Installed {
		out, _ := exec.Command("ufw", "status", "numbered").CombinedOutput()
		st.Active = strings.Contains(string(out), "Status: active")
		for _, r := range parseUFWRules(string(out)) {
			if strings.HasPrefix(r.Action, "DENY") && r.To == "Anywhere" && r.From != "Anywhere" {
				st.Blocked = append(st.Blocked, r)
			} else {
				st.Rules = append(st.Rules, r)
			}
		}
		v, _ := exec.Command("ufw", "status", "verbose").CombinedOutput()
		if m := regexp.MustCompile(`Default: (\w+) \(incoming\)`).FindStringSubmatch(string(v)); m != nil {
			st.DefaultIncoming = m[1]
		}
	}
	_, err := exec.LookPath("fail2ban-client")
	st.Fail2ban = err == nil
	if st.Fail2ban {
		st.Fail2banActive = unitActive("fail2ban")
		st.Jails = fail2banJails()
		st.F2BSettings = readF2BSettings()
	}
	st.Listening = listeningPorts(st)
	return st
}

func fail2banJails() []F2BJail {
	out, err := exec.Command("fail2ban-client", "status").CombinedOutput()
	if err != nil {
		return []F2BJail{}
	}
	var names []string
	if m := regexp.MustCompile(`Jail list:\s*(.*)`).FindStringSubmatch(string(out)); m != nil {
		for _, n := range strings.Split(m[1], ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	jails := []F2BJail{}
	num := func(s, key string) int {
		if m := regexp.MustCompile(key + `:\s*(\d+)`).FindStringSubmatch(s); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
		return 0
	}
	for _, n := range names {
		o, err := exec.Command("fail2ban-client", "status", n).CombinedOutput()
		if err != nil {
			continue
		}
		s := string(o)
		j := F2BJail{Name: n, Failed: num(s, "Currently failed"), TotalFailed: num(s, "Total failed"), TotalBanned: num(s, "Total banned"), Banned: []string{}}
		if m := regexp.MustCompile(`Banned IP list:\s*(.*)`).FindStringSubmatch(s); m != nil {
			j.Banned = strings.Fields(m[1])
		}
		jails = append(jails, j)
	}
	return jails
}

// listeningPorts lists sockets reachable from outside and whether the firewall lets them in.
func listeningPorts(st FirewallState) []ListeningPort {
	out, _ := exec.Command("ss", "-Hltunp").Output()
	seen := map[string]bool{}
	var ports []ListeningPort
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		proto := f[0]
		local := f[4]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port, _ := strconv.Atoi(local[i+1:])
		host := strings.Trim(local[:i], "[]")
		if h, _, ok := strings.Cut(host, "%"); ok {
			host = h
		}
		ip := net.ParseIP(host)
		public := host == "*" || host == "0.0.0.0" || host == "::" || (ip != nil && !ip.IsLoopback())
		if !public || port == 0 {
			continue
		}
		key := proto + strconv.Itoa(port)
		if seen[key] {
			continue
		}
		seen[key] = true
		proc := ""
		if m := regexp.MustCompile(`\(\("([^"]+)"`).FindStringSubmatch(line); m != nil {
			proc = m[1]
		}
		lp := ListeningPort{Port: port, Proto: proto, Process: proc, Public: true}
		lp.Allowed = !st.Active || portAllowed(st.Rules, port, proto)
		ports = append(ports, lp)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Port < ports[j].Port })
	return ports
}

func portAllowed(rules []FWRule, port int, proto string) bool {
	p := strconv.Itoa(port)
	for _, r := range rules {
		if !strings.HasPrefix(r.Action, "ALLOW") && !strings.HasPrefix(r.Action, "LIMIT") {
			continue
		}
		if r.From != "Anywhere" {
			continue
		}
		to := strings.Fields(r.To)[0]
		portPart, protoPart, hasProto := strings.Cut(to, "/")
		if hasProto && protoPart != proto {
			continue
		}
		if portPart == p {
			return true
		}
		if a, b, ok := strings.Cut(portPart, ":"); ok {
			lo, _ := strconv.Atoi(a)
			hi, _ := strconv.Atoi(b)
			if port >= lo && port <= hi {
				return true
			}
		}
		for _, x := range strings.Split(portPart, ",") {
			if x == p {
				return true
			}
		}
	}
	return false
}

var fwMu sync.Mutex

// essentialPorts must stay open whenever the firewall is on.
func essentialPorts() []string {
	return []string{strconv.Itoa(CurrentSSHPort()) + "/tcp", "80/tcp", "443/tcp", "2083/tcp", "2087/tcp"}
}

// firewallGuard finds other firewalls (iptables, nftables, firewalld) whose general
// DROP/REJECT is evaluated before ufw, and removes only those rules. install.sh carries the
// same block; TestFirewallGuardMatchesInstaller keeps the two equal.
//
//go:embed firewall_guard.sh
var firewallGuard string

// runFirewallGuard loads the guard in bash and calls one of its functions.
func runFirewallGuard(call string, args ...string) (string, error) {
	cmd := exec.Command("bash", append([]string{"-s", "--"}, args...)...)
	cmd.Stdin = strings.NewReader(firewallGuard + "\n" + call + " \"$@\"\n")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// firewallProblems turns fw_verify's "PORT|REASON|FIX" lines into one message.
func firewallProblems(out string) string {
	var msgs []string
	for _, line := range strings.Split(out, "\n") {
		if p := strings.SplitN(line, "|", 3); len(p) == 3 {
			msgs = append(msgs, fmt.Sprintf("port %s is closed: %s (fix: %s)", p[0], p[1], p[2]))
		}
	}
	return strings.Join(msgs, "; ")
}

func orElse(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}

// EnableFirewall opens SSH, web and panel ports, clears general blocks that other firewalls
// put before ufw, turns ufw on with deny-incoming and checks that the panel ports are open.
func EnableFirewall() error {
	fwMu.Lock()
	defer fwMu.Unlock()
	if !ufwInstalled() {
		if err := aptInstall(func(string) {}, "ufw"); err != nil {
			return err
		}
	}
	for _, p := range essentialPorts() {
		if err := runUFW("allow", p); err != nil {
			return fmt.Errorf("could not open %s: %w", p, err)
		}
	}
	out, err := runFirewallGuard("fw_prepare")
	if out != "" {
		log.Printf("[AKpanel] firewall: %s", strings.ReplaceAll(out, "\n", "; "))
	}
	if err != nil {
		return fmt.Errorf("the firewall could not be prepared: %s", orElse(out, err.Error()))
	}
	if out, err := runFirewallGuard("fw_enable"); err != nil {
		return fmt.Errorf("%s", orElse(out, err.Error()))
	}
	if out, err := runFirewallGuard("fw_verify", "2083", "2087"); err != nil {
		return fmt.Errorf("the firewall is on, but %s", orElse(firewallProblems(out), err.Error()))
	}
	return nil
}

// DisableFirewall turns ufw off.
func DisableFirewall() error {
	fwMu.Lock()
	defer fwMu.Unlock()
	return runUFW("disable")
}

var (
	fwPortRe    = regexp.MustCompile(`^\d{1,5}(:\d{1,5})?$`)
	fwCommentRe = regexp.MustCompile(`^[A-Za-z0-9 ._,:()/-]{0,60}$`)
)

// FWRuleRequest adds a rule.
type FWRuleRequest struct {
	Port    string `json:"port"`   // "80" or "30000:31000"
	Proto   string `json:"proto"`  // tcp | udp | any
	Action  string `json:"action"` // allow | deny | limit
	From    string `json:"from"`   // IP/CIDR or "" = anywhere
	Comment string `json:"comment"`
}

// AddFirewallRule validates and adds a rule.
func AddFirewallRule(r FWRuleRequest) error {
	fwMu.Lock()
	defer fwMu.Unlock()
	if !fwPortRe.MatchString(r.Port) {
		return fmt.Errorf("enter a port such as 8080 or a range such as 30000:31000")
	}
	for _, p := range strings.Split(r.Port, ":") {
		if n, _ := strconv.Atoi(p); n < 1 || n > 65535 {
			return fmt.Errorf("ports are between 1 and 65535")
		}
	}
	switch r.Action {
	case "allow", "deny", "limit":
	default:
		return fmt.Errorf("action must be allow, deny or limit")
	}
	if strings.Contains(r.Port, ":") && (r.Proto == "any" || r.Proto == "") {
		return fmt.Errorf("a port range needs tcp or udp")
	}
	if !fwCommentRe.MatchString(r.Comment) {
		return fmt.Errorf("the comment may use letters, digits and . _ , : ( ) / - only")
	}
	args := []string{r.Action}
	if r.From != "" {
		list, err := normalizeIPList([]string{r.From})
		if err != nil {
			return err
		}
		args = append(args, "from", list[0], "to", "any", "port", r.Port)
		if r.Proto == "tcp" || r.Proto == "udp" {
			args = append(args, "proto", r.Proto)
		}
	} else {
		spec := r.Port
		if r.Proto == "tcp" || r.Proto == "udp" {
			spec += "/" + r.Proto
		}
		args = append(args, spec)
	}
	if r.Comment != "" {
		args = append(args, "comment", r.Comment)
	}
	return runUFW(args...)
}

// DeleteFirewallRules removes rules by number (highest first, as numbers shift). Rules
// that keep SSH or the panel reachable are refused while the firewall is on.
func DeleteFirewallRules(nums []int) error {
	fwMu.Lock()
	defer fwMu.Unlock()
	out, _ := exec.Command("ufw", "status", "numbered").CombinedOutput()
	rules := parseUFWRules(string(out))
	byNum := map[int]FWRule{}
	for _, r := range rules {
		byNum[r.Num] = r
	}
	sort.Sort(sort.Reverse(sort.IntSlice(nums)))
	ssh := strconv.Itoa(CurrentSSHPort())
	for _, n := range nums {
		r, ok := byNum[n]
		if !ok {
			continue
		}
		port := strings.Split(strings.Fields(r.To)[0], "/")[0]
		if strings.HasPrefix(r.Action, "ALLOW") && r.From == "Anywhere" && (port == ssh || port == "2087") {
			return fmt.Errorf("rule %d keeps SSH or the server panel reachable; change the SSH port or turn the firewall off instead", n)
		}
		if err := runUFW("--force", "delete", strconv.Itoa(n)); err != nil {
			return err
		}
	}
	return nil
}

// BlockAddress denies an IP or range on every port (placed before the allow rules).
func BlockAddress(addr, comment string) error {
	fwMu.Lock()
	defer fwMu.Unlock()
	list, err := normalizeIPList([]string{addr})
	if err != nil {
		return err
	}
	if !fwCommentRe.MatchString(comment) {
		comment = "blocked"
	}
	if comment == "" {
		comment = "blocked"
	}
	return runUFW("prepend", "deny", "from", list[0], "comment", comment)
}

// UnblockAddress removes deny rules for an address and lifts fail2ban bans.
func UnblockAddress(addr string) error {
	list, err := normalizeIPList([]string{addr})
	if err != nil {
		return err
	}
	fwMu.Lock()
	_ = runUFW("delete", "deny", "from", list[0])
	fwMu.Unlock()
	if _, err := exec.LookPath("fail2ban-client"); err == nil {
		_ = exec.Command("fail2ban-client", "unban", list[0]).Run()
	}
	return nil
}

// ── fail2ban ─────────────────────────────────────────────────────────────────

const f2bLocal = "/etc/fail2ban/jail.d/akpanel.local"

// F2BSettings are the ban rules.
type F2BSettings struct {
	BanMinutes  int  `json:"ban_minutes"`
	FindMinutes int  `json:"find_minutes"`
	MaxRetry    int  `json:"max_retry"`
	Recidive    bool `json:"recidive"` // ban repeat offenders for a week
}

func readF2BSettings() F2BSettings {
	s := F2BSettings{BanMinutes: 60, FindMinutes: 10, MaxRetry: 5, Recidive: true}
	b, err := os.ReadFile(f2bLocal)
	if err != nil {
		return s
	}
	get := func(key string) int {
		if m := regexp.MustCompile(`(?m)^` + key + `\s*=\s*(\d+)m?`).FindStringSubmatch(string(b)); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
		return 0
	}
	if v := get("bantime"); v > 0 {
		s.BanMinutes = v
	}
	if v := get("findtime"); v > 0 {
		s.FindMinutes = v
	}
	if v := get("maxretry"); v > 0 {
		s.MaxRetry = v
	}
	s.Recidive = strings.Contains(string(b), "[recidive]")
	return s
}

// panelAuthLog receives one line per failed panel sign-in; the akpanel jail reads it.
const panelAuthLog = "/var/log/akpanel/auth.log"

// LogPanelAuthFailure records a failed sign-in for fail2ban.
func LogPanelAuthFailure(scope, user, ip string) {
	if net.ParseIP(ip) == nil {
		return
	}
	_ = os.MkdirAll("/var/log/akpanel", 0700)
	f, err := os.OpenFile(panelAuthLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	safeUser := regexp.MustCompile(`[^A-Za-z0-9._@-]`).ReplaceAllString(user, "?")
	fmt.Fprintf(f, "%s AKpanel %s sign-in failed for %s from %s\n", time.Now().Format("2006-01-02T15:04:05"), scope, safeUser, ip)
}

// f2bDovecotFilter adds the message of Dovecot 2.4 (Debian 13, Ubuntu 26.04), which
// fail2ban's own filter does not know.
const f2bDovecotFilter = `# Managed by AKpanel
[INCLUDES]
before = dovecot.conf
[Definition]
failregex = %(known/failregex)s
            ^Login aborted: [^\(]+ \(auth failed, \d+ attempts(?: in \d+ secs)?\) \(auth_failed\): user=<[^>]*>,(?: method=\S+,)? rip=<HOST>,
`

// ApplyFail2ban writes the jails (SSH, panel sign-ins, mail, FTP and repeat offenders) and
// restarts fail2ban.
func ApplyFail2ban(s F2BSettings) error {
	if s.BanMinutes < 1 || s.BanMinutes > 60*24*30 {
		return fmt.Errorf("ban time must be 1 minute to 30 days")
	}
	if s.FindMinutes < 1 || s.FindMinutes > 60*24 {
		return fmt.Errorf("the window must be 1 minute to 1 day")
	}
	if s.MaxRetry < 2 || s.MaxRetry > 50 {
		return fmt.Errorf("allowed failures must be 2 to 50")
	}
	_ = os.MkdirAll("/etc/fail2ban/filter.d", 0755)
	_ = os.WriteFile("/etc/fail2ban/filter.d/akpanel.conf", []byte("# Managed by AKpanel\n[Definition]\nfailregex = ^\\s*AKpanel \\w+ sign-in failed for \\S+ from <HOST>\\s*$\nignoreregex =\n"), 0644)
	_ = os.WriteFile("/etc/fail2ban/filter.d/akpanel-dovecot.conf", []byte(f2bDovecotFilter), 0644)
	_ = os.MkdirAll("/var/log/akpanel", 0700)
	if f, err := os.OpenFile(panelAuthLog, os.O_CREATE|os.O_WRONLY, 0600); err == nil {
		f.Close()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Managed by AKpanel (Security → Firewall)\n[DEFAULT]\nbantime = %dm\nfindtime = %dm\nmaxretry = %d\nbanaction = ufw\nignoreip = 127.0.0.1/8 ::1\n\n", s.BanMinutes, s.FindMinutes, s.MaxRetry)
	// The unit is ssh on Debian and Ubuntu; matching by unit also covers sshd-session, the
	// process that logs since OpenSSH 9.8.
	fmt.Fprintf(&b, "[sshd]\nenabled = true\nport = %d\nbackend = systemd\nfilter = sshd[journalmatch=\"_SYSTEMD_UNIT=ssh.service + _SYSTEMD_UNIT=sshd.service\"]\n\n", CurrentSSHPort())
	fmt.Fprintf(&b, "[akpanel]\nenabled = true\nport = 80,443,2083,2087\nfilter = akpanel\nlogpath = %s\nbackend = auto\n\n", panelAuthLog)
	// From the journal, which every supported release has; /var/log/mail.log needs rsyslog.
	b.WriteString("[postfix-sasl]\nenabled = true\nbackend = systemd\nfilter = postfix[mode=auth, journalmatch=\"_SYSTEMD_UNIT=postfix.service + _SYSTEMD_UNIT=postfix@-.service\"]\n\n")
	b.WriteString("[dovecot]\nenabled = true\nbackend = systemd\nfilter = akpanel-dovecot[journalmatch=\"_SYSTEMD_UNIT=dovecot.service\"]\n\n")
	if s.Recidive {
		b.WriteString("[recidive]\nenabled = true\nbackend = auto\nlogpath = /var/log/fail2ban.log\nbantime = 7d\nfindtime = 1d\nmaxretry = 3\n")
	}
	_ = os.MkdirAll("/etc/fail2ban/jail.d", 0755)
	_ = os.Remove("/etc/fail2ban/jail.d/akpanel-sshd.conf") // replaced by this file
	if err := os.WriteFile(f2bLocal, []byte(b.String()), 0644); err != nil {
		return err
	}
	if out, err := exec.Command("fail2ban-client", "-t").CombinedOutput(); err != nil {
		return fmt.Errorf("fail2ban rejected the settings: %s", lastLine(string(out)))
	}
	_ = exec.Command("systemctl", "enable", "fail2ban").Run()
	if out, err := exec.Command("systemctl", "restart", "fail2ban").CombinedOutput(); err != nil {
		return fmt.Errorf("fail2ban did not restart: %s", lastLine(string(out)))
	}
	return nil
}

// InstallFail2ban installs fail2ban and applies the default jails.
func InstallFail2ban() error {
	if _, err := exec.LookPath("fail2ban-client"); err != nil {
		_ = exec.Command("apt-get", "update").Run()
		if err := aptInstall(func(string) {}, "fail2ban", "python3-systemd"); err != nil {
			return err
		}
	}
	return ApplyFail2ban(readF2BSettings())
}
