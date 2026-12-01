package services

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Outgoing mail protection ("mail guard"). On a shared server one hacked WordPress can send
// tens of thousands of spam messages, get the server's IP on every blacklist and send every
// customer's mail to the spam folder. The guard keeps that from happening:
//
//   - Every authenticated SMTP message goes through a milter (mail_guard_milter.go) that
//     counts it against per-mailbox and per-account hourly limits, refuses suspended
//     accounts and, optionally, scans it with SpamAssassin before it leaves.
//   - PHP's mail() goes through the panel too (akpanel-sendmail, mail_guard_sendmail.go)
//     with the same limits and scan; hosting accounts may no longer run Postfix's sendmail
//     directly (authorized_submit_users), so a script cannot go around it.
//   - A logged-in mailbox may only send from addresses its account owns
//     (reject_authenticated_sender_login_mismatch), and local processes may no longer relay
//     through port 25 without logging in.
//
// The root administrator sets the defaults here; packages and per-account overrides set
// each account's hourly limit (LimitOverrides.MailPerHour / HostingPackage.MailPerHour).

const (
	mailGuardSettingsPath = "/etc/akpanel/mail_guard.json"
	mailGuardAccountsPath = "/etc/akpanel/mail_guard_accounts.json"
	mailGuardStatePath    = "/var/lib/akpanel/mail_guard_state.json"
	senderLoginsMap       = "/etc/postfix/akpanel_sender_logins"
	submitDenyFile        = "/etc/postfix/akpanel_submit_deny"
	phpMailIniName        = "99-akpanel-mail.ini"
	sendmailWrapperPath   = "/usr/local/bin/akpanel-sendmail"
)

// MailGuardSettings are the server-wide rules (root only).
type MailGuardSettings struct {
	SenderCheck     string  `json:"sender_check"`      // off | account | strict
	BlockLocalRelay bool    `json:"block_local_relay"` // local processes must log in to send out
	PHPMailGuard    bool    `json:"php_mail_guard"`    // PHP mail() through the panel; no direct sendmail for accounts
	AccountPerHour  int     `json:"account_per_hour"`  // default when the package sets none (0 = no limit)
	MailboxPerHour  int     `json:"mailbox_per_hour"`  // per logged-in mailbox (0 = no limit)
	MaxRecipients   int     `json:"max_recipients"`    // per message (0 = no limit)
	ScanOutgoing    bool    `json:"scan_outgoing"`     // SpamAssassin on outgoing mail
	SpamScore       float64 `json:"spam_score"`        // refuse at or above
	AutoSuspendSpam int     `json:"auto_suspend_spam"` // spam messages in an hour that stop an account's sending (0 = off)
}

func defaultMailGuardSettings() MailGuardSettings {
	return MailGuardSettings{SenderCheck: "account", BlockLocalRelay: true, PHPMailGuard: true,
		AccountPerHour: 300, MailboxPerHour: 150, MaxRecipients: 100, ScanOutgoing: true, SpamScore: 6, AutoSuspendSpam: 5}
}

// MailAccountState is an account's sending status.
type MailAccountState struct {
	Suspended bool   `json:"suspended"`
	Reason    string `json:"reason,omitempty"`
	Since     int64  `json:"since,omitempty"`
	By        string `json:"by,omitempty"` // admin | auto
}

// MailGuardEvent is one thing the guard did.
type MailGuardEvent struct {
	Time    int64  `json:"time"`
	Account string `json:"account"`
	Sender  string `json:"sender"`
	Kind    string `json:"kind"` // limit | spam | suspended | recipients | auto_suspend
	Detail  string `json:"detail"`
	Script  string `json:"script,omitempty"` // PHP script that called mail()
	Rcpts   int    `json:"rcpts,omitempty"`
}

type hourWindow struct {
	Min   [60]int64 `json:"m"` // minute number of each slot
	Count [60]int   `json:"c"`
}

func (w *hourWindow) add(now time.Time, n int) {
	m := now.Unix() / 60
	i := int(m % 60)
	if w.Min[i] != m {
		w.Min[i], w.Count[i] = m, 0
	}
	w.Count[i] += n
}

func (w *hourWindow) total(now time.Time) int {
	m := now.Unix() / 60
	t := 0
	for i := range w.Min {
		if m-w.Min[i] < 60 {
			t += w.Count[i]
		}
	}
	return t
}

type dayCount struct {
	Day      string `json:"day"`
	Sent     int    `json:"sent"`
	Refused  int    `json:"refused"`
	Spam     int    `json:"spam"`
	PHPSent  int    `json:"php_sent"`
	LastSend int64  `json:"last_send"`
}

type mailGuardState struct {
	Hour   map[string]*hourWindow `json:"hour"`   // "a:<account>" / "m:<mailbox>" → recipients sent
	Spam   map[string]*hourWindow `json:"spam"`   // "a:<account>" → spam messages refused
	Days   map[string]*dayCount   `json:"days"`   // account → today's totals
	Events []MailGuardEvent       `json:"events"` // newest last, at most 500
}

type mailGuard struct {
	mu       sync.Mutex
	settings MailGuardSettings
	setMod   time.Time
	accounts map[string]MailAccountState
	state    mailGuardState
	dirty    bool
	owner    map[string]string // domain → account ("" for the administrator's own domains)
	ownerAt  time.Time
}

var guard = &mailGuard{}

func (g *mailGuard) loadLocked() {
	if g.state.Hour != nil {
		return
	}
	g.settings = readMailGuardSettings()
	g.accounts = map[string]MailAccountState{}
	if b, err := os.ReadFile(mailGuardAccountsPath); err == nil {
		_ = json.Unmarshal(b, &g.accounts)
	}
	if b, err := os.ReadFile(mailGuardStatePath); err == nil {
		_ = json.Unmarshal(b, &g.state)
	}
	if g.state.Hour == nil {
		g.state.Hour = map[string]*hourWindow{}
	}
	if g.state.Spam == nil {
		g.state.Spam = map[string]*hourWindow{}
	}
	if g.state.Days == nil {
		g.state.Days = map[string]*dayCount{}
	}
}

func readMailGuardSettings() MailGuardSettings {
	s := defaultMailGuardSettings()
	if b, err := os.ReadFile(mailGuardSettingsPath); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	switch s.SenderCheck {
	case "off", "account", "strict":
	default:
		s.SenderCheck = "account"
	}
	if s.SpamScore <= 0 {
		s.SpamScore = 6
	}
	return s
}

// GetMailGuardSettings returns the server-wide rules.
func GetMailGuardSettings() MailGuardSettings {
	guard.mu.Lock()
	defer guard.mu.Unlock()
	guard.loadLocked()
	return guard.settings
}

// SaveMailGuardSettings validates, stores and applies the rules.
func SaveMailGuardSettings(s MailGuardSettings) error {
	switch s.SenderCheck {
	case "off", "account", "strict":
	default:
		return fmt.Errorf("sender check must be off, account or strict")
	}
	for name, v := range map[string]int{"account limit": s.AccountPerHour, "mailbox limit": s.MailboxPerHour, "recipients per message": s.MaxRecipients, "auto-suspend": s.AutoSuspendSpam} {
		if v < 0 || v > 1000000 {
			return fmt.Errorf("%s must be 0 (no limit) or a positive number", name)
		}
	}
	if s.SpamScore < 2 || s.SpamScore > 30 {
		return fmt.Errorf("the spam score must be between 2 and 30")
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	if err := os.WriteFile(mailGuardSettingsPath, b, 0600); err != nil {
		return err
	}
	guard.mu.Lock()
	guard.loadLocked()
	guard.settings = s
	guard.mu.Unlock()
	return ApplyMailGuard()
}

// AccountMailLimit is the account's recipients-per-hour limit (0 = no limit): the
// account's own value, else its package's, else the server default (def).
func AccountMailLimit(u *UserAccount, def int) int {
	if u == nil {
		return def
	}
	return ResolveAccountLimits(u).MailPerHour
}

// ── Ownership: which account a mail domain belongs to ───────────────────────

func mailDomainsFile() []string {
	var out []string
	if b, err := os.ReadFile("/etc/postfix/vmailbox_domains"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
				out = append(out, strings.ToLower(f[0]))
			}
		}
	}
	return out
}

// mailboxesFile lists the mailboxes (vmailbox keys).
func mailboxesFile() []string {
	var out []string
	if b, err := os.ReadFile("/etc/postfix/vmailbox"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 0 && strings.Contains(f[0], "@") && !strings.HasPrefix(f[0], "#") {
				out = append(out, strings.ToLower(f[0]))
			}
		}
	}
	return out
}

// aliasesFile maps forwarders to their destinations.
func aliasesFile() map[string][]string {
	out := map[string][]string{}
	if b, err := os.ReadFile("/etc/postfix/virtual"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) < 2 || strings.HasPrefix(f[0], "#") {
				continue
			}
			for _, d := range strings.Split(strings.Join(f[1:], ""), ",") {
				if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
					out[strings.ToLower(f[0])] = append(out[strings.ToLower(f[0])], d)
				}
			}
		}
	}
	return out
}

// domainOwners maps every account domain to its account (cached for a minute).
func (g *mailGuard) domainOwners() map[string]string {
	g.mu.Lock()
	if g.owner != nil && time.Since(g.ownerAt) < time.Minute {
		m := g.owner
		g.mu.Unlock()
		return m
	}
	g.mu.Unlock()
	m := map[string]string{}
	cs := GetClientService()
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		for d := range cs.accountDomainSet(u.Username) {
			m[d] = u.Username
		}
	}
	g.mu.Lock()
	g.owner, g.ownerAt = m, time.Now()
	g.mu.Unlock()
	return m
}

// accountOfAddress is the account that owns an address's domain ("" = the administrator).
func accountOfAddress(addr string) string {
	_, d, ok := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if !ok {
		return ""
	}
	return guard.domainOwners()[d]
}

// ── Limits ───────────────────────────────────────────────────────────────────

// mailVerdict is the guard's answer for one message.
type mailVerdict struct {
	OK        bool
	Temporary bool // try again later (451) rather than refused (550)
	Message   string
}

// checkOutgoing decides whether account (via mailbox, "" for PHP) may send to rcpts more
// recipients now, and counts them when it may.
func checkOutgoing(account, mailbox string, rcpts int, script string) mailVerdict {
	now := time.Now()
	s := GetMailGuardSettings()
	limit := 0
	if account != "" {
		// Looked up before taking the guard's lock: account lookups may read settings too.
		u, _ := NewUserAccountService().GetUser(account)
		limit = AccountMailLimit(u, s.AccountPerHour)
	}
	g := guard
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	sender := mailbox
	if sender == "" {
		sender = "PHP mail() of " + account
	}
	if account != "" {
		if st := g.accounts[account]; st.Suspended {
			g.eventLocked(MailGuardEvent{Account: account, Sender: sender, Kind: "suspended", Detail: "sending is suspended: " + st.Reason, Script: script, Rcpts: rcpts})
			g.dayLocked(account).Refused++
			return mailVerdict{Message: "Sending from this account is suspended. Contact the server administrator."}
		}
	}
	if s.MaxRecipients > 0 && rcpts > s.MaxRecipients {
		g.eventLocked(MailGuardEvent{Account: account, Sender: sender, Kind: "recipients", Detail: fmt.Sprintf("%d recipients in one message (limit %d)", rcpts, s.MaxRecipients), Script: script, Rcpts: rcpts})
		if account != "" {
			g.dayLocked(account).Refused++
		}
		return mailVerdict{Message: fmt.Sprintf("Too many recipients in one message (at most %d).", s.MaxRecipients)}
	}
	if mailbox != "" && s.MailboxPerHour > 0 {
		w := g.windowLocked(g.state.Hour, "m:"+mailbox)
		if w.total(now)+rcpts > s.MailboxPerHour {
			g.eventLocked(MailGuardEvent{Account: account, Sender: sender, Kind: "limit", Detail: fmt.Sprintf("mailbox limit of %d recipients an hour reached", s.MailboxPerHour), Script: script, Rcpts: rcpts})
			if account != "" {
				g.dayLocked(account).Refused++
			}
			return mailVerdict{Temporary: true, Message: fmt.Sprintf("Hourly sending limit reached for %s (%d recipients an hour). Try again later.", mailbox, s.MailboxPerHour)}
		}
	}
	if account != "" {
		if limit > 0 {
			w := g.windowLocked(g.state.Hour, "a:"+account)
			if w.total(now)+rcpts > limit {
				g.eventLocked(MailGuardEvent{Account: account, Sender: sender, Kind: "limit", Detail: fmt.Sprintf("account limit of %d recipients an hour reached", limit), Script: script, Rcpts: rcpts})
				g.dayLocked(account).Refused++
				return mailVerdict{Temporary: true, Message: fmt.Sprintf("Hourly sending limit of the account reached (%d recipients an hour). Try again later.", limit)}
			}
		}
	}
	if mailbox != "" {
		g.windowLocked(g.state.Hour, "m:"+mailbox).add(now, rcpts)
	}
	if account != "" {
		g.windowLocked(g.state.Hour, "a:"+account).add(now, rcpts)
		d := g.dayLocked(account)
		d.Sent += rcpts
		d.LastSend = now.Unix()
		if mailbox == "" {
			d.PHPSent += rcpts
		}
	}
	g.dirty = true
	return mailVerdict{OK: true}
}

// refundOutgoing gives back recipients counted for a message that was refused afterwards
// (spam), so only mail that left counts.
func refundOutgoing(account, mailbox string, rcpts int) {
	now := time.Now()
	g := guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if mailbox != "" {
		g.windowLocked(g.state.Hour, "m:"+mailbox).add(now, -rcpts)
	}
	if account != "" {
		g.windowLocked(g.state.Hour, "a:"+account).add(now, -rcpts)
		d := g.dayLocked(account)
		d.Sent -= rcpts
		if mailbox == "" {
			d.PHPSent -= rcpts
		}
	}
	g.dirty = true
}

// recordSpam logs a refused spam message and suspends the account's sending when it keeps
// happening.
func recordSpam(account, sender, detail, script string, rcpts int) {
	now := time.Now()
	g := guard
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	g.eventLocked(MailGuardEvent{Account: account, Sender: sender, Kind: "spam", Detail: detail, Script: script, Rcpts: rcpts})
	if account == "" {
		return
	}
	d := g.dayLocked(account)
	d.Spam++
	d.Refused++
	w := g.windowLocked(g.state.Spam, "a:"+account)
	w.add(now, 1)
	if n := g.settings.AutoSuspendSpam; n > 0 && w.total(now) >= n && !g.accounts[account].Suspended {
		g.accounts[account] = MailAccountState{Suspended: true, By: "auto", Since: now.Unix(),
			Reason: fmt.Sprintf("%d spam messages refused within an hour", w.total(now))}
		g.saveAccountsLocked()
		g.eventLocked(MailGuardEvent{Account: account, Sender: sender, Kind: "auto_suspend", Detail: g.accounts[account].Reason})
		log.Printf("[AKpanel] mail guard: outgoing mail of %s suspended (%s)", account, g.accounts[account].Reason)
	}
}

func (g *mailGuard) windowLocked(m map[string]*hourWindow, key string) *hourWindow {
	w := m[key]
	if w == nil {
		w = &hourWindow{}
		m[key] = w
	}
	return w
}

func (g *mailGuard) dayLocked(account string) *dayCount {
	today := time.Now().Format("2006-01-02")
	d := g.state.Days[account]
	if d == nil || d.Day != today {
		d = &dayCount{Day: today}
		g.state.Days[account] = d
	}
	return d
}

func (g *mailGuard) eventLocked(e MailGuardEvent) {
	e.Time = time.Now().Unix()
	if len(e.Detail) > 300 {
		e.Detail = e.Detail[:300]
	}
	g.state.Events = append(g.state.Events, e)
	if len(g.state.Events) > 500 {
		g.state.Events = g.state.Events[len(g.state.Events)-500:]
	}
	g.dirty = true
}

func (g *mailGuard) saveAccountsLocked() {
	b, _ := json.MarshalIndent(g.accounts, "", "  ")
	_ = os.WriteFile(mailGuardAccountsPath, b, 0600)
}

func (g *mailGuard) flushState() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.dirty {
		return
	}
	now := time.Now()
	for k, w := range g.state.Hour {
		if w.total(now) == 0 {
			delete(g.state.Hour, k)
		}
	}
	for k, w := range g.state.Spam {
		if w.total(now) == 0 {
			delete(g.state.Spam, k)
		}
	}
	b, _ := json.Marshal(g.state)
	_ = os.MkdirAll(filepath.Dir(mailGuardStatePath), 0711)
	if os.WriteFile(mailGuardStatePath+".tmp", b, 0600) == nil {
		_ = os.Rename(mailGuardStatePath+".tmp", mailGuardStatePath)
	}
	g.dirty = false
}

// SetAccountMailSuspended stops or resumes an account's outgoing mail.
func SetAccountMailSuspended(account string, on bool, reason string) error {
	if u, err := NewUserAccountService().GetUser(account); err != nil || u == nil {
		return fmt.Errorf("unknown account")
	}
	g := guard
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	if on {
		if strings.TrimSpace(reason) == "" {
			reason = "suspended by the administrator"
		}
		g.accounts[account] = MailAccountState{Suspended: true, Reason: reason, Since: time.Now().Unix(), By: "admin"}
	} else {
		delete(g.accounts, account)
		delete(g.state.Spam, "a:"+account)
	}
	g.saveAccountsLocked()
	return nil
}

// MailAccountUsage is one account's sending picture.
type MailAccountUsage struct {
	Account     string           `json:"account"`
	MainDomain  string           `json:"main_domain"`
	LastHour    int              `json:"last_hour"`
	Limit       int              `json:"limit"`      // 0 = no limit
	LimitFrom   string           `json:"limit_from"` // account | package | server
	Today       dayCount         `json:"today"`
	SpamLastHr  int              `json:"spam_last_hour"`
	State       MailAccountState `json:"state"`
	LastSendStr string           `json:"last_send,omitempty"`
}

func mailUsageFor(u UserAccount, s MailGuardSettings) MailAccountUsage {
	now := time.Now()
	g := guard
	out := MailAccountUsage{Account: u.Username, MainDomain: u.MainDomain, Limit: AccountMailLimit(&u, s.AccountPerHour), LimitFrom: "server"}
	if u.Overrides.MailPerHour != 0 {
		out.LimitFrom = "account"
	} else if p, err := NewPackagesService().GetPackage(u.PackageID); err == nil && p != nil && p.HourlyEmails != 0 {
		out.LimitFrom = "package"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	if w := g.state.Hour["a:"+u.Username]; w != nil {
		out.LastHour = w.total(now)
	}
	if w := g.state.Spam["a:"+u.Username]; w != nil {
		out.SpamLastHr = w.total(now)
	}
	if d := g.state.Days[u.Username]; d != nil && d.Day == now.Format("2006-01-02") {
		out.Today = *d
	}
	if d := g.state.Days[u.Username]; d != nil && d.LastSend > 0 {
		out.LastSendStr = time.Unix(d.LastSend, 0).Format("2006-01-02 15:04")
	}
	out.State = g.accounts[u.Username]
	return out
}

// MailGuardOverview is the administrator's page.
type MailGuardOverview struct {
	Settings  MailGuardSettings  `json:"settings"`
	Accounts  []MailAccountUsage `json:"accounts"`
	Events    []MailGuardEvent   `json:"events"`
	Status    MailGuardStatus    `json:"status"`
	Blacklist *RBLReport         `json:"blacklist"`
}

// MailGuardStatus says which parts are live.
type MailGuardStatus struct {
	Milter      bool `json:"milter"`       // registered in Postfix and listening
	Sendmail    bool `json:"sendmail"`     // the PHP mail() socket is listening
	SpamAssasin bool `json:"spamassassin"` // spamd answers
	SenderCheck bool `json:"sender_check"` // the Postfix rule is in place
	LocalRelay  bool `json:"local_relay"`  // local processes can still relay without logging in
}

// GetMailGuardOverview returns everything the root page shows.
func GetMailGuardOverview() MailGuardOverview {
	s := GetMailGuardSettings()
	out := MailGuardOverview{Settings: s, Accounts: []MailAccountUsage{}, Events: []MailGuardEvent{}}
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		out.Accounts = append(out.Accounts, mailUsageFor(u, s))
	}
	sort.Slice(out.Accounts, func(i, j int) bool {
		if out.Accounts[i].LastHour != out.Accounts[j].LastHour {
			return out.Accounts[i].LastHour > out.Accounts[j].LastHour
		}
		return out.Accounts[i].Account < out.Accounts[j].Account
	})
	out.Events = MailGuardEvents("", 200)
	out.Status = mailGuardStatus()
	out.Blacklist = ReadRBLReport()
	return out
}

// MailGuardEvents returns recent events (of one account when account is set), newest first.
func MailGuardEvents(account string, limit int) []MailGuardEvent {
	g := guard
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loadLocked()
	out := []MailGuardEvent{}
	for i := len(g.state.Events) - 1; i >= 0 && len(out) < limit; i-- {
		if account == "" || g.state.Events[i].Account == account {
			out = append(out, g.state.Events[i])
		}
	}
	return out
}

// ClientMailSending is what an account sees about its own outgoing mail.
type ClientMailSending struct {
	Usage          MailAccountUsage `json:"usage"`
	MailboxPerHour int              `json:"mailbox_per_hour"`
	MaxRecipients  int              `json:"max_recipients"`
	SenderCheck    string           `json:"sender_check"`
	ScanOutgoing   bool             `json:"scan_outgoing"`
	Events         []MailGuardEvent `json:"events"`
}

// GetClientMailSending returns the account's limits, usage and recent refusals.
func GetClientMailSending(account string) (*ClientMailSending, error) {
	u, err := NewUserAccountService().GetUser(account)
	if err != nil || u == nil {
		return nil, fmt.Errorf("unknown account")
	}
	s := GetMailGuardSettings()
	return &ClientMailSending{Usage: mailUsageFor(*u, s), MailboxPerHour: s.MailboxPerHour, MaxRecipients: s.MaxRecipients,
		SenderCheck: s.SenderCheck, ScanOutgoing: s.ScanOutgoing, Events: MailGuardEvents(account, 50)}, nil
}

// ── Postfix and PHP configuration ───────────────────────────────────────────

func postconfGet(name string) string {
	out, _ := exec.Command("postconf", "-h", name).Output()
	return strings.TrimSpace(string(out))
}

// postconfSet changes a parameter when it differs; reports a change.
func postconfSet(name, value string) bool {
	if postconfGet(name) == value {
		return false
	}
	_ = exec.Command("postconf", "-e", name+" = "+value).Run()
	return true
}

// mailRelayRestrictions is the relay rule for port 25 under the current settings.
func mailRelayRestrictions() string {
	if readMailGuardSettings().BlockLocalRelay {
		return "permit_sasl_authenticated, reject_unauth_destination"
	}
	return "permit_mynetworks, permit_sasl_authenticated, reject_unauth_destination"
}

// renderSenderLogins builds smtpd_sender_login_maps: who may use which From address.
func renderSenderLogins(mode string) string {
	owners := guard.domainOwners()
	boxes := mailboxesFile()
	var b strings.Builder
	b.WriteString("# Managed by AKpanel (mail guard): the logins allowed to send as each address.\n")
	switch mode {
	case "strict":
		// A mailbox sends as itself and as forwarders that deliver to it.
		owner := map[string][]string{}
		for _, m := range boxes {
			owner[m] = append(owner[m], m)
		}
		isBox := map[string]bool{}
		for _, m := range boxes {
			isBox[m] = true
		}
		for alias, dests := range aliasesFile() {
			if strings.HasPrefix(alias, "@") {
				continue
			}
			for _, d := range dests {
				if isBox[d] && accountOfAddress(d) == accountOfAddress(alias) {
					owner[alias] = append(owner[alias], d)
				}
			}
		}
		keys := make([]string, 0, len(owner))
		for k := range owner {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s %s\n", k, strings.Join(uniqueStrings(owner[k]), ","))
		}
	default: // account: any address on the account's own domains
		byAccount := map[string][]string{}
		for _, m := range boxes {
			_, d, _ := strings.Cut(m, "@")
			byAccount[owners[d]] = append(byAccount[owners[d]], m)
		}
		domains := mailDomainsFile()
		sort.Strings(domains)
		for _, d := range domains {
			if logins := byAccount[owners[d]]; len(logins) > 0 {
				fmt.Fprintf(&b, "@%s %s\n", d, strings.Join(uniqueStrings(logins), ","))
			}
		}
	}
	return b.String()
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// ApplyMailGuard writes the Postfix maps and settings and the PHP mail() configuration for
// the current rules. Safe to run often: nothing is reloaded unless something changed.
func ApplyMailGuard() error {
	if _, err := exec.LookPath("postconf"); err != nil {
		return nil // no mail server on this machine
	}
	s := GetMailGuardSettings()
	reload := false

	// Sender ownership.
	if s.SenderCheck == "off" {
		reload = postconfSet("smtpd_sender_restrictions", "") || reload
	} else {
		if writeIfChanged(senderLoginsMap, renderSenderLogins(s.SenderCheck), 0644) {
			_ = exec.Command("postmap", senderLoginsMap).Run()
		} else if _, err := os.Stat(senderLoginsMap + ".db"); err != nil {
			_ = exec.Command("postmap", senderLoginsMap).Run()
		}
		reload = postconfSet("smtpd_sender_login_maps", "hash:"+senderLoginsMap) || reload
		reload = postconfSet("smtpd_sender_restrictions", "reject_authenticated_sender_login_mismatch") || reload
	}

	// Local relay through port 25.
	rr := mailRelayRestrictions()
	reload = postconfSet("smtpd_relay_restrictions", rr) || reload
	reload = postconfSet("smtpd_recipient_restrictions", rr) || reload

	// Who may run Postfix's sendmail: not hosting accounts when PHP mail goes through us.
	submit := "static:anyone"
	if s.PHPMailGuard && sendmailWrapperReady() {
		var lines []string
		for _, u := range NewUserAccountService().ListUsersNoRefresh() {
			lines = append(lines, "!"+u.Username)
		}
		sort.Strings(lines)
		writeIfChanged(submitDenyFile, strings.Join(lines, "\n")+"\n", 0644)
		if len(lines) > 0 {
			submit = submitDenyFile + ", static:anyone"
		}
	}
	reload = postconfSet("authorized_submit_users", submit) || reload

	// The milter sees authenticated mail only (smtpd); local submissions are already
	// checked by the sendmail wrapper.
	NewMailPolicyService().ApplyMilters()
	if reload {
		runTimeout(10*time.Second, "systemctl", "reload", "postfix")
	}
	applyPHPMailConfig(s.PHPMailGuard && sendmailWrapperReady())
	return nil
}

// applyPHPMailConfig points PHP's mail() at the panel wrapper (or back at sendmail) for
// every installed PHP, and reloads FPM when that changed.
func applyPHPMailConfig(on bool) {
	body := "; Managed by AKpanel (mail guard): PHP mail() goes through the panel's sending limits.\n" +
		"sendmail_path = \"" + sendmailWrapperPath + " -t -i\"\n" +
		"mail.add_x_header = On\n"
	dirs, _ := filepath.Glob("/etc/php/*/*/conf.d")
	changed := map[string]bool{}
	for _, d := range dirs {
		sapi := filepath.Base(filepath.Dir(d))
		if sapi != "fpm" && sapi != "cli" && sapi != "cgi" {
			continue
		}
		p := filepath.Join(d, phpMailIniName)
		if on {
			if writeIfChanged(p, body, 0644) && sapi == "fpm" {
				changed[filepath.Base(filepath.Dir(filepath.Dir(d)))] = true
			}
		} else if _, err := os.Stat(p); err == nil {
			_ = os.Remove(p)
			if sapi == "fpm" {
				changed[filepath.Base(filepath.Dir(filepath.Dir(d)))] = true
			}
		}
	}
	if len(changed) == 0 {
		return
	}
	// FPM masters re-read php.ini and conf.d on a graceful reload.
	out, _ := exec.Command("systemctl", "list-units", "--type=service", "--state=running", "--no-legend", "--plain", "php*-fpm.service", "akpanel-php*.service").Output()
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		for v := range changed {
			if strings.HasPrefix(f[0], "php"+v+"-fpm") || strings.HasPrefix(f[0], "akpanel-php"+v+"-") {
				runTimeout(20*time.Second, "systemctl", "reload", f[0])
			}
		}
	}
}

func mailGuardStatus() MailGuardStatus {
	st := MailGuardStatus{}
	st.Milter = guardMilterListening() && strings.Contains(postconfGet("smtpd_milters"), guardMilterAddr)
	st.Sendmail = sendmailWrapperReady()
	st.SpamAssasin = spamdAvailable()
	st.SenderCheck = strings.Contains(postconfGet("smtpd_sender_restrictions"), "sender_login_mismatch")
	st.LocalRelay = strings.Contains(postconfGet("smtpd_relay_restrictions"), "permit_mynetworks")
	return st
}

// ── Lifecycle ────────────────────────────────────────────────────────────────

var mailGuardOnce sync.Once

// StartMailGuard starts the milter and the PHP mail() socket, applies the configuration and
// keeps the maps current (mailboxes, forwarders and accounts change all the time).
func StartMailGuard() {
	if _, err := exec.LookPath("postconf"); err != nil {
		return
	}
	mailGuardOnce.Do(func() {
		if err := startGuardMilter(); err != nil {
			log.Printf("⚠️ [AKpanel] mail guard milter: %v", err)
		}
		if err := startSendmailSocket(); err != nil {
			log.Printf("⚠️ [AKpanel] mail guard sendmail socket: %v", err)
		}
		installSendmailWrapper()
		if err := ApplyMailGuard(); err != nil {
			log.Printf("⚠️ [AKpanel] mail guard: %v", err)
		}
		go func() {
			tick := time.NewTicker(time.Minute)
			defer tick.Stop()
			n := 0
			for range tick.C {
				guard.flushState()
				n++
				if n%2 == 0 {
					guard.mu.Lock()
					guard.owner = nil
					guard.mu.Unlock()
					_ = ApplyMailGuard()
				}
			}
		}()
		StartRBLMonitor()
	})
}

// installSendmailWrapper puts the akpanel-sendmail client (shipped next to the panel
// binary) at /usr/local/bin/akpanel-sendmail. Without it PHP keeps using Postfix's sendmail.
func installSendmailWrapper() {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "akpanel-sendmail"))
	}
	candidates = append(candidates, "/opt/akpanel/akpanel-sendmail")
	for _, src := range candidates {
		if src == sendmailWrapperPath {
			continue
		}
		b, err := os.ReadFile(src)
		if err != nil || len(b) < 4 || string(b[1:4]) != "ELF" {
			continue
		}
		if cur, err := os.ReadFile(sendmailWrapperPath); err == nil && string(cur) == string(b) {
			return
		}
		tmp := sendmailWrapperPath + ".new"
		if os.WriteFile(tmp, b, 0755) == nil {
			_ = os.Chmod(tmp, 0755)
			_ = os.Rename(tmp, sendmailWrapperPath)
		}
		return
	}
}

// uidAccount maps a process uid to a hosting account ("" when it is not one).
func uidAccount(uid int) string {
	if uid < 1000 {
		return ""
	}
	u, err := user.LookupId(strconv.Itoa(uid))
	if err != nil || !IsValidAccountUsername(u.Username) {
		return ""
	}
	if acc, err := NewUserAccountService().GetUser(u.Username); err != nil || acc == nil {
		return ""
	}
	return u.Username
}
