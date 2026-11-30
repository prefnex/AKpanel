package services

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Per-mailbox mail rules: filters (conditions → actions) and the spam policy. Dovecot runs
// one Sieve script per mailbox (.dovecot.sieve), so the script is composed from three
// parts in a fixed order — spam, filters, auto-reply — and compiled with sievec before it
// replaces the live one: a broken script would otherwise stop all filtering silently.

const mailRulesStorePath = "/etc/akpanel/email_rules.json"

// MailCondition is one test of a filter.
type MailCondition struct {
	Field  string `json:"field"`  // from | to | subject | cc | reply-to | list-id | header | size | any
	Header string `json:"header"` // field = header
	Op     string `json:"op"`     // contains | not_contains | is | not_is | starts | ends | matches | over | under
	Value  string `json:"value"`
}

// MailAction is one thing a filter does.
type MailAction struct {
	Type  string `json:"type"` // fileinto | redirect | copy | discard | reject | mark_read | flag | stop
	Value string `json:"value"`
}

// MailFilter is a named rule.
type MailFilter struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Enabled    bool            `json:"enabled"`
	Match      string          `json:"match"` // all | any
	Conditions []MailCondition `json:"conditions"`
	Actions    []MailAction    `json:"actions"`
}

// SpamPolicy is what happens to mail SpamAssassin scored.
type SpamPolicy struct {
	Enabled     bool `json:"enabled"`
	JunkScore   int  `json:"junk_score"`   // move to Junk from this score (1–20)
	DeleteScore int  `json:"delete_score"` // discard from this score (0 = never)
}

// MailboxRules are the rules of one mailbox.
type MailboxRules struct {
	Filters []MailFilter `json:"filters"`
	Spam    SpamPolicy   `json:"spam"`
}

var mailRulesMu sync.Mutex

func readMailRules() map[string]MailboxRules {
	out := map[string]MailboxRules{}
	if b, err := os.ReadFile(mailRulesStorePath); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// GetMailboxRules returns the stored rules of a mailbox.
func GetMailboxRules(email string) MailboxRules {
	mailRulesMu.Lock()
	defer mailRulesMu.Unlock()
	r := readMailRules()[strings.ToLower(email)]
	if r.Filters == nil {
		r.Filters = []MailFilter{}
	}
	if r.Spam.JunkScore == 0 {
		r.Spam.JunkScore = 5
	}
	return r
}

var (
	headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	folderNameRe = regexp.MustCompile(`^[\p{L}\p{N} ._/-]{1,100}$`)
	emailAddrRe  = regexp.MustCompile(`^[^@\s"<>]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)
)

func validateMailFilter(f *MailFilter) error {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" {
		f.Name = "Filter"
	}
	if f.Match != "any" {
		f.Match = "all"
	}
	if len(f.Conditions) == 0 || len(f.Conditions) > 20 || len(f.Actions) == 0 || len(f.Actions) > 10 {
		return fmt.Errorf("filter %q needs 1–20 conditions and 1–10 actions", f.Name)
	}
	for i := range f.Conditions {
		c := &f.Conditions[i]
		switch c.Field {
		case "from", "to", "subject", "cc", "reply-to", "list-id", "any":
		case "header":
			if !headerNameRe.MatchString(c.Header) {
				return fmt.Errorf("%q is not a header name", c.Header)
			}
		case "size":
			if c.Op != "over" && c.Op != "under" {
				return fmt.Errorf("size can only be over or under")
			}
			if !regexp.MustCompile(`^[0-9]{1,6}[KMG]?$`).MatchString(strings.ToUpper(strings.TrimSpace(c.Value))) {
				return fmt.Errorf("size must look like 500K or 10M")
			}
			c.Value = strings.ToUpper(strings.TrimSpace(c.Value))
			continue
		default:
			return fmt.Errorf("unknown field %q", c.Field)
		}
		switch c.Op {
		case "contains", "not_contains", "is", "not_is", "starts", "ends", "matches":
		default:
			return fmt.Errorf("unknown comparison %q", c.Op)
		}
		if c.Field == "any" {
			c.Op = "true"
		} else if strings.TrimSpace(c.Value) == "" {
			return fmt.Errorf("a condition of %q has no value", f.Name)
		}
	}
	for i := range f.Actions {
		a := &f.Actions[i]
		a.Value = strings.TrimSpace(a.Value)
		switch a.Type {
		case "fileinto":
			if !folderNameRe.MatchString(a.Value) || strings.Contains(a.Value, "..") {
				return fmt.Errorf("%q is not a folder name", a.Value)
			}
			a.Value = mailFolderPath(a.Value)
		case "redirect", "copy":
			if !emailAddrRe.MatchString(a.Value) {
				return fmt.Errorf("%q is not an email address", a.Value)
			}
		case "reject":
			if a.Value == "" {
				a.Value = "This address does not accept your message."
			}
		case "discard", "mark_read", "flag", "stop":
		default:
			return fmt.Errorf("unknown action %q", a.Type)
		}
	}
	return nil
}

// mailFolderPath turns "Work/Clients" into the server's hierarchy (Maildir uses ".").
func mailFolderPath(f string) string {
	parts := strings.FieldsFunc(f, func(r rune) bool { return r == '/' || r == '.' })
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, ".")
}

// SaveMailboxRules validates, stores and activates the rules of a mailbox.
func SaveMailboxRules(email string, rules MailboxRules) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if !NewEmailService().AccountExists(email) {
		return fmt.Errorf("mailbox %s does not exist", email)
	}
	if len(rules.Filters) > 100 {
		return fmt.Errorf("at most 100 filters per mailbox")
	}
	for i := range rules.Filters {
		if err := validateMailFilter(&rules.Filters[i]); err != nil {
			return err
		}
		if rules.Filters[i].ID == "" {
			rules.Filters[i].ID = fmt.Sprintf("f%d%d", time.Now().UnixNano()%1e6, i)
		}
	}
	if rules.Spam.JunkScore < 1 || rules.Spam.JunkScore > 20 {
		rules.Spam.JunkScore = 5
	}
	if rules.Spam.DeleteScore != 0 && (rules.Spam.DeleteScore <= rules.Spam.JunkScore || rules.Spam.DeleteScore > 30) {
		return fmt.Errorf("the delete score must be above the junk score (and at most 30)")
	}

	mailRulesMu.Lock()
	all := readMailRules()
	prev, had := all[email]
	all[email] = rules
	if err := writeMailRules(all); err != nil {
		mailRulesMu.Unlock()
		return err
	}
	mailRulesMu.Unlock()

	if err := NewMailSieveService().RenderMailbox(email); err != nil {
		mailRulesMu.Lock()
		all = readMailRules()
		if had {
			all[email] = prev
		} else {
			delete(all, email)
		}
		_ = writeMailRules(all)
		mailRulesMu.Unlock()
		_ = NewMailSieveService().RenderMailbox(email)
		return err
	}
	return nil
}

// DeleteMailboxRules drops the rules of a removed mailbox.
func DeleteMailboxRules(email string) {
	mailRulesMu.Lock()
	defer mailRulesMu.Unlock()
	all := readMailRules()
	if _, ok := all[strings.ToLower(email)]; ok {
		delete(all, strings.ToLower(email))
		_ = writeMailRules(all)
	}
}

func writeMailRules(all map[string]MailboxRules) error {
	for k, v := range all {
		if len(v.Filters) == 0 && !v.Spam.Enabled {
			delete(all, k)
		}
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(mailRulesStorePath, b, 0600)
}

// ── Sieve composition ────────────────────────────────────────────────────────

type sieveBuilder struct {
	req  map[string]bool
	body strings.Builder
}

func (s *sieveBuilder) need(ext ...string) {
	for _, e := range ext {
		s.req[e] = true
	}
}

func sieveHeaderOf(c MailCondition) string {
	switch c.Field {
	case "header":
		return sieveQuote(c.Header)
	case "to":
		return `["to","cc"]`
	}
	return sieveQuote(strings.Title(c.Field)) //nolint:staticcheck // ASCII header names
}

func (s *sieveBuilder) condition(c MailCondition) string {
	if c.Field == "any" {
		return "true"
	}
	if c.Field == "size" {
		if c.Op == "under" {
			return "size :under " + c.Value
		}
		return "size :over " + c.Value
	}
	test := "header"
	if c.Field == "from" || c.Field == "to" || c.Field == "cc" || c.Field == "reply-to" {
		test = "address"
	}
	neg := ""
	match := ":contains"
	value := c.Value
	switch c.Op {
	case "not_contains":
		neg = "not "
	case "is":
		match = ":is"
	case "not_is":
		neg, match = "not ", ":is"
	case "starts":
		match, value = ":matches", sieveWildcardEscape(value)+"*"
	case "ends":
		match, value = ":matches", "*"+sieveWildcardEscape(value)
	case "matches":
		match = ":matches"
	}
	return fmt.Sprintf("%s%s %s %s %s", neg, test, match, sieveHeaderOf(c), sieveQuote(value))
}

func sieveWildcardEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "*", `\*`)
	return strings.ReplaceAll(s, "?", `\?`)
}

func (s *sieveBuilder) action(a MailAction) string {
	switch a.Type {
	case "fileinto":
		s.need("fileinto", "mailbox")
		return "fileinto :create " + sieveQuote(a.Value) + ";"
	case "redirect":
		return "redirect " + sieveQuote(a.Value) + ";"
	case "copy":
		s.need("copy")
		return "redirect :copy " + sieveQuote(a.Value) + ";"
	case "discard":
		return "discard;"
	case "reject":
		s.need("reject")
		return "reject " + sieveQuote(a.Value) + ";"
	case "mark_read":
		s.need("imap4flags")
		return `addflag "\\Seen";`
	case "flag":
		s.need("imap4flags")
		return `addflag "\\Flagged";`
	case "stop":
		return "stop;"
	}
	return ""
}

// composeSieve builds the whole script of a mailbox; "" when there is nothing to run.
func composeSieve(email string, rules MailboxRules, auto *Autoresponder) string {
	s := &sieveBuilder{req: map[string]bool{}}
	b := &s.body
	if rules.Spam.Enabled {
		s.need("fileinto", "mailbox")
		b.WriteString("# Spam (SpamAssassin score from X-Spam-Level)\n")
		if rules.Spam.DeleteScore > 0 {
			fmt.Fprintf(b, "if header :contains \"X-Spam-Level\" %s {\n  discard;\n  stop;\n}\n", sieveQuote(strings.Repeat("*", rules.Spam.DeleteScore)))
		}
		fmt.Fprintf(b, "if anyof (header :contains \"X-Spam-Level\" %s, header :is \"X-Spam-Flag\" \"YES\") {\n  fileinto :create \"Junk\";\n  stop;\n}\n\n", sieveQuote(strings.Repeat("*", rules.Spam.JunkScore)))
	}
	for _, f := range rules.Filters {
		if !f.Enabled {
			continue
		}
		conds := make([]string, 0, len(f.Conditions))
		for _, c := range f.Conditions {
			conds = append(conds, s.condition(c))
		}
		op := "allof"
		if f.Match == "any" {
			op = "anyof"
		}
		fmt.Fprintf(b, "# %s\nif %s (%s) {\n", strings.ReplaceAll(f.Name, "\n", " "), op, strings.Join(conds, ", "))
		for _, a := range f.Actions {
			fmt.Fprintf(b, "  %s\n", s.action(a))
		}
		b.WriteString("}\n\n")
	}
	if auto != nil && auto.Enabled {
		s.need("vacation")
		var dates []string
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(auto.StartsAt)); err == nil {
			s.need("date", "relational")
			dates = append(dates, fmt.Sprintf(`currentdate :value "ge" "date" %s`, sieveQuote(t.Format("2006-01-02"))))
		}
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(auto.EndsAt)); err == nil {
			s.need("date", "relational")
			dates = append(dates, fmt.Sprintf(`currentdate :value "le" "date" %s`, sieveQuote(t.Format("2006-01-02"))))
		}
		vac := fmt.Sprintf("vacation\n  :days %d\n  :subject %s\n  :addresses [%s]\n  %s;\n",
			auto.IntervalDS, sieveQuote(auto.Subject), sieveQuote(email), sieveQuote(auto.Body))
		b.WriteString("# Auto-reply\n")
		if len(dates) > 0 {
			fmt.Fprintf(b, "if allof (%s) {\n%s}\n", strings.Join(dates, ", "), vac)
		} else {
			b.WriteString(vac)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	exts := make([]string, 0, len(s.req))
	for _, e := range []string{"fileinto", "mailbox", "copy", "reject", "imap4flags", "vacation", "date", "relational"} {
		if s.req[e] {
			exts = append(exts, `"`+e+`"`)
		}
	}
	head := "# Managed by AKpanel — edits are overwritten.\n"
	if len(exts) > 0 {
		head += "require [" + strings.Join(exts, ", ") + "];\n\n"
	}
	return head + b.String()
}

// RenderMailbox rewrites the live script of a mailbox from its rules and auto-reply.
func (m *MailSieveService) RenderMailbox(email string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.renderMailboxLocked(email)
}

func (m *MailSieveService) renderMailboxLocked(email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return fmt.Errorf("invalid mailbox address")
	}
	home := filepath.Join("/var/vmail", parts[1], parts[0])
	script := filepath.Join(home, ".dovecot.sieve")

	var auto *Autoresponder
	for _, a := range m.readLocked() {
		if a.Email == email {
			a := a
			auto = &a
		}
	}
	body := composeSieve(email, GetMailboxRules(email), auto)
	// Clearing must also work for a mailbox that was just deleted.
	if body == "" {
		_ = os.Remove(script)
		_ = os.Remove(script + "c")
		return nil
	}
	if _, err := os.Stat(home); err != nil {
		return fmt.Errorf("mailbox directory %s is missing", home)
	}
	tmp := script + ".akpanel-new"
	if err := os.WriteFile(tmp, []byte(body), 0600); err != nil {
		return err
	}
	if _, err := exec.LookPath("sievec"); err == nil {
		out, err := exec.Command("sievec", tmp, tmp+"c").CombinedOutput()
		_ = os.Remove(tmp + "c")
		if err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("the mail rules do not compile: %s", strings.TrimSpace(string(out)))
		}
	}
	if err := os.Rename(tmp, script); err != nil {
		return err
	}
	_ = os.Remove(script + "c")
	_ = exec.Command("chown", "vmail:vmail", script).Run()
	_ = os.MkdirAll(filepath.Join(home, "sieve"), 0700)
	_ = exec.Command("chown", "-R", "vmail:vmail", filepath.Join(home, "sieve")).Run()
	return nil
}
