package services

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"goravel/app/services/tasks"
)

// Client-side email tools: forwarders, auto-replies, filters, spam, routing and import.
// Everything is limited to the account's own domains and mailboxes.

// accountDomainSet is every domain the account hosts (site rows plus the main domain).
func (c *ClientService) accountDomainSet(username string) map[string]bool {
	set := map[string]bool{}
	for _, r := range accountSiteRows(username) {
		set[r.Domain] = true
	}
	if u := c.findUser(username); u != nil && u.MainDomain != "" {
		set[strings.ToLower(u.MainDomain)] = true
	}
	return set
}

func (c *ClientService) requireMailDomain(username, d string) error {
	if !c.accountDomainSet(username)[strings.ToLower(strings.TrimSpace(d))] {
		return fmt.Errorf("%s is not a domain of this account", d)
	}
	return nil
}

func (c *ClientService) requireMailbox(username, email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	owned, err := c.mailboxOwnedBy(username, email)
	if err != nil {
		return "", err
	}
	if !owned {
		return "", fmt.Errorf("%s is not a mailbox of this account", email)
	}
	return email, nil
}

// ── Forwarders ────────────────────────────────────────────────────────────────

// ListForwarders returns the forwarders of every domain of the account.
func (c *ClientService) ListForwarders(username string) []EmailAlias {
	out := []EmailAlias{}
	domains := c.accountDomainSet(username)
	for _, a := range NewEmailService().ListAliases("all") {
		if domains[strings.ToLower(a.Domain)] {
			out = append(out, a)
		}
	}
	return out
}

// AddForwarder forwards source (user@domain, or @domain for every address) to one or
// more destinations.
func (c *ClientService) AddForwarder(username, source string, destinations []string) error {
	source = strings.ToLower(strings.TrimSpace(source))
	at := strings.LastIndex(source, "@")
	if at < 0 {
		return fmt.Errorf("enter the address to forward, such as sales@example.com")
	}
	if err := c.requireMailDomain(username, source[at+1:]); err != nil {
		return err
	}
	if at > 0 && !emailAddrRe.MatchString(source) {
		return fmt.Errorf("%q is not an email address", source)
	}
	if len(destinations) == 0 {
		return fmt.Errorf("add at least one destination")
	}
	for _, d := range destinations {
		d = strings.ToLower(strings.TrimSpace(d))
		if !emailAddrRe.MatchString(d) {
			return fmt.Errorf("%q is not an email address", d)
		}
		if d == source {
			return fmt.Errorf("an address cannot forward to itself")
		}
		if err := NewEmailService().CreateAlias(source, d); err != nil && !strings.Contains(err.Error(), "already exists") {
			return err
		}
	}
	return nil
}

// DeleteForwarder removes one source → destination forwarder.
func (c *ClientService) DeleteForwarder(username, source, destination string) error {
	source = strings.ToLower(strings.TrimSpace(source))
	at := strings.LastIndex(source, "@")
	if at < 0 {
		return fmt.Errorf("invalid forwarder")
	}
	if err := c.requireMailDomain(username, source[at+1:]); err != nil {
		return err
	}
	return NewEmailService().DeleteAlias(source, strings.ToLower(strings.TrimSpace(destination)))
}

// ── Auto-replies ─────────────────────────────────────────────────────────────

// ListAutoresponders returns the auto-replies of the account's mailboxes.
func (c *ClientService) ListAutoresponders(username string) []Autoresponder {
	out := []Autoresponder{}
	domains := c.accountDomainSet(username)
	for _, a := range NewMailSieveService().List("all") {
		if domains[strings.ToLower(a.Domain)] {
			out = append(out, a)
		}
	}
	return out
}

func (c *ClientService) SaveAutoresponder(username string, a Autoresponder) error {
	email, err := c.requireMailbox(username, a.Email)
	if err != nil {
		return err
	}
	a.Email = email
	for _, d := range []string{a.StartsAt, a.EndsAt} {
		if d = strings.TrimSpace(d); d != "" {
			if _, err := time.Parse("2006-01-02", d); err != nil {
				return fmt.Errorf("dates must be YYYY-MM-DD")
			}
		}
	}
	return NewMailSieveService().Save(a)
}

func (c *ClientService) DeleteAutoresponder(username, email string) error {
	email, err := c.requireMailbox(username, email)
	if err != nil {
		return err
	}
	return NewMailSieveService().Delete(email)
}

// ── Filters and spam ─────────────────────────────────────────────────────────

func (c *ClientService) GetMailboxRules(username, email string) (MailboxRules, error) {
	email, err := c.requireMailbox(username, email)
	if err != nil {
		return MailboxRules{}, err
	}
	return GetMailboxRules(email), nil
}

func (c *ClientService) SaveMailboxRules(username, email string, rules MailboxRules) error {
	email, err := c.requireMailbox(username, email)
	if err != nil {
		return err
	}
	return SaveMailboxRules(email, rules)
}

// SpamFilteringActive reports whether SpamAssassin scores incoming mail on this server.
func SpamFilteringActive() bool {
	return NewMailPolicyService().GetAntiSpam().Enabled
}

// ── Routing ──────────────────────────────────────────────────────────────────

var mailHostRe = regexp.MustCompile(`^\[?[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?\]?(:[0-9]{1,5})?$`)

// ClientMailRoute is the routing of one domain of the account.
type ClientMailRoute struct {
	Domain      string `json:"domain"`
	Mode        string `json:"mode"` // local | remote | backup
	Destination string `json:"destination"`
}

func (c *ClientService) ListMailRoutes(username string) []ClientMailRoute {
	routes := map[string]MailRoute{}
	for _, r := range NewMailPolicyService().ListRoutes() {
		routes[r.Domain] = r
	}
	out := []ClientMailRoute{}
	for _, d := range c.ListClientDomains(username) {
		if d.Kind == "subdomain" {
			continue
		}
		r := ClientMailRoute{Domain: d.Domain, Mode: "local"}
		if x, ok := routes[d.Domain]; ok {
			r.Mode, r.Destination = x.Mode, x.Destination
		}
		out = append(out, r)
	}
	return out
}

func (c *ClientService) SaveMailRoute(username string, r ClientMailRoute) error {
	if err := c.requireMailDomain(username, r.Domain); err != nil {
		return err
	}
	r.Destination = strings.ToLower(strings.TrimSpace(r.Destination))
	if r.Mode == "local" {
		return NewMailPolicyService().DeleteRoute(r.Domain)
	}
	if !mailHostRe.MatchString(r.Destination) {
		return fmt.Errorf("enter the mail server as a host name, such as mx.example.com or mx.example.com:25")
	}
	return NewMailPolicyService().SaveRoute(MailRoute{Domain: r.Domain, Mode: r.Mode, Destination: r.Destination})
}

// ── Import from another server ───────────────────────────────────────────────

// MailImportRequest copies a remote IMAP mailbox into a local one.
type MailImportRequest struct {
	Email      string `json:"email"`       // local mailbox
	Host       string `json:"host"`        // remote IMAP server
	Port       int    `json:"port"`        // 993 / 143
	Security   string `json:"security"`    // ssl | starttls | none
	User       string `json:"user"`        // remote login
	Password   string `json:"password"`    // remote password (never stored)
	Folder     string `json:"folder"`      // "" = merge into the same folders
	SkipVerify bool   `json:"skip_verify"` // accept a self-signed certificate
}

// StartMailImport runs the import in the background and returns the task id. The remote
// password goes into a private config file for doveadm, never onto a command line.
func (c *ClientService) StartMailImport(username string, req MailImportRequest) (string, error) {
	email, err := c.requireMailbox(username, req.Email)
	if err != nil {
		return "", err
	}
	req.Host = strings.ToLower(strings.TrimSpace(req.Host))
	if !mailHostRe.MatchString(req.Host) || strings.Contains(req.Host, ":") {
		return "", fmt.Errorf("enter the IMAP server host name, such as imap.example.com")
	}
	if req.Port <= 0 || req.Port > 65535 {
		req.Port = 993
	}
	ssl := map[string]string{"ssl": "imaps", "starttls": "starttls", "none": "no"}[req.Security]
	if ssl == "" {
		ssl = "imaps"
	}
	if strings.TrimSpace(req.User) == "" || req.Password == "" {
		return "", fmt.Errorf("the remote login and password are required")
	}
	if strings.ContainsAny(req.User+req.Password, "\n\r") {
		return "", fmt.Errorf("the login and password cannot contain line breaks")
	}
	req.Folder = strings.TrimSpace(req.Folder)
	if req.Folder != "" && (!folderNameRe.MatchString(req.Folder) || strings.Contains(req.Folder, "..")) {
		return "", fmt.Errorf("%q is not a folder name", req.Folder)
	}
	if req.Folder != "" {
		req.Folder = mailFolderPath(req.Folder)
	}

	task, err := tasks.GetRegistry().Create("mail_import", username+":"+email, "Import mail into "+email)
	if err != nil {
		return "", err
	}
	go runMailImport(task.ID, email, ssl, req)
	return task.ID, nil
}

// doveConfValue quotes a value for a Dovecot config file.
func doveConfValue(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func runMailImport(taskID, email, ssl string, req MailImportRequest) {
	reg := tasks.GetRegistry()
	_ = reg.UpdateProgress(taskID, "Connect", 5, fmt.Sprintf("Connecting to %s:%d as %s", req.Host, req.Port, req.User))

	version := "2.4.0"
	if b, err := os.ReadFile("/etc/dovecot/dovecot.conf"); err == nil {
		if m := regexp.MustCompile(`(?m)^dovecot_config_version\s*=\s*(\S+)`).FindSubmatch(b); m != nil {
			version = string(m[1])
		}
	}
	_ = os.MkdirAll("/run/akpanel", 0700)
	conf := filepath.Join("/run/akpanel", "mail-import-"+taskID+".conf")
	var b strings.Builder
	fmt.Fprintf(&b, "dovecot_config_version = %s\n!include /etc/dovecot/dovecot.conf\n", version)
	fmt.Fprintf(&b, "imapc_host = %s\nimapc_port = %d\nimapc_user = %s\nimapc_password = %s\nimapc_ssl = %s\n",
		req.Host, req.Port, doveConfValue(req.User), doveConfValue(req.Password), ssl)
	if req.SkipVerify {
		b.WriteString("ssl_client_require_valid_cert = no\n")
	}
	if err := os.WriteFile(conf, []byte(b.String()), 0600); err != nil {
		_ = reg.Fail(taskID, err.Error(), "")
		return
	}
	defer os.Remove(conf)

	args := []string{"-c", conf, "-v", "import", "-u", email, "imapc:", req.Folder, "all"}
	cmd := exec.Command("doveadm", args...)
	stderr, _ := cmd.StderrPipe()
	cmd.Stdout = cmd.Stderr
	if err := cmd.Start(); err != nil {
		_ = reg.Fail(taskID, err.Error(), "")
		return
	}
	_ = reg.UpdateProgress(taskID, "Copy", 20, "Copying folders and messages (large mailboxes take a while)")
	sc := bufio.NewScanner(stderr)
	lines, progress := 0, 20
	var last string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		// Keep the log short: folder changes and problems, not every message.
		if strings.Contains(line, "Error") || strings.Contains(line, "Warning") || strings.Contains(line, "mailbox") {
			last = line
			if lines < 200 {
				_ = reg.UpdateProgress(taskID, "Copy", progress, line)
				lines++
			}
			if progress < 90 {
				progress++
			}
		}
	}
	err := cmd.Wait()
	if err != nil {
		msg := "import failed"
		if last != "" {
			msg = last
		}
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 77 {
			msg = "the remote server refused the login: check the user name and password"
		}
		_ = reg.Fail(taskID, msg, "exit "+strconv.Itoa(cmd.ProcessState.ExitCode()))
		return
	}
	_ = reg.Complete(taskID, "Mail imported into "+email)
}

// ClientTask returns a task of the account (subject prefix "<username>:").
func (c *ClientService) ClientTask(username, id string) (*tasks.TaskView, error) {
	t, err := tasks.GetRegistry().Get(id)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(t.Subject, username+":") {
		return nil, fmt.Errorf("task not found")
	}
	return t, nil
}
