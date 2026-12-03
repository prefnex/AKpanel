package services

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Administrator notifications: e-mail to the server's contact address (and any extra
// addresses) and, optionally, a Telegram bot.
//
// Mail is marked high priority and sent through the local Postfix or, when one is set, an
// SMTP relay (a provider's relay reaches inboxes more reliably than a fresh server's IP,
// and some providers block port 25). Every message is logged with its delivery result:
// for local Postfix the panel follows it in the mail log until the receiving server
// accepts it (or bounces it), for a relay until the relay accepts it. When mail cannot be
// delivered and Telegram is on, Telegram says so.

const (
	notifySettingsPath = "/etc/akpanel/notifications.json"
	notifyLogPath      = "/var/lib/akpanel/notifications_log.json"
	notifySecretsDir   = "/etc/akpanel/secrets"
	notifySMTPPassFile = "notify_smtp_password"
	notifyTGTokenFile  = "notify_telegram_token"
	notifyLogKeep      = 300
)

// Severity of an event.
const (
	SevInfo     = "info"
	SevWarning  = "warning"
	SevCritical = "critical"
)

// NotifyEvent is a kind of notification the administrator can switch on or off.
type NotifyEvent struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Group   string `json:"group"`
	Default bool   `json:"default"`
}

// NotifyEvents is every event the panel reports.
var NotifyEvents = []NotifyEvent{
	{"update_available", "A new AKpanel release is available", "Updates", true},
	{"update_started", "An update is being installed", "Updates", true},
	{"update_done", "An update finished", "Updates", true},
	{"update_failed", "An update failed or rolled back", "Updates", true},
	{"cluster_update", "Cluster servers updated (or the rollout stopped)", "Updates", true},
	{"root_login", "Someone signed in to the server panel as root", "Security", true},
	{"login_blocked", "Sign-ins blocked after repeated wrong passwords", "Security", true},
	{"backup_failed", "A backup failed or finished with errors", "Server", true},
	{"disk_low", "A disk is almost full (90%)", "Server", true},
	{"node_offline", "A cluster server stopped answering", "Server", true},
}

// SMTPRelay is an outgoing mail server for notifications.
type SMTPRelay struct {
	On          bool   `json:"on"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Security    string `json:"security"` // starttls | tls | none
	Username    string `json:"username"`
	From        string `json:"from"`
	HasPassword bool   `json:"has_password"`
	Password    string `json:"password,omitempty"` // in requests only; stored in secrets
}

// NotifySettings is where notifications go.
type NotifySettings struct {
	ContactEmail     string          `json:"contact_email"` // server settings → admin e-mail
	ExtraEmails      []string        `json:"extra_emails"`
	EmailOn          bool            `json:"email_on"`
	SMTP             SMTPRelay       `json:"smtp"`
	TelegramOn       bool            `json:"telegram_on"`
	TelegramChat     string          `json:"telegram_chat"`
	HasTelegramToken bool            `json:"has_telegram_token"`
	TelegramToken    string          `json:"telegram_token,omitempty"` // in requests only
	Events           map[string]bool `json:"events"`
}

// NotifyLogEntry is one message sent (or not).
type NotifyLogEntry struct {
	ID      string `json:"id"`
	Time    int64  `json:"time"`
	Event   string `json:"event"`
	Subject string `json:"subject"`
	Channel string `json:"channel"` // email | telegram
	To      string `json:"to"`
	Status  string `json:"status"` // queued | delivered | deferred | bounced | failed | sent
	Detail  string `json:"detail,omitempty"`
	Updated int64  `json:"updated"`
}

var (
	notifyMu    sync.Mutex
	notifyLogMu sync.Mutex
	notifyOnce  = map[string]int64{} // dedup keys → last sent
)

// ── Settings ─────────────────────────────────────────────────────────────────

func readSecret(name string) string {
	b, _ := os.ReadFile(filepath.Join(notifySecretsDir, name))
	return strings.TrimSpace(string(b))
}

func writeSecret(name, val string) error {
	_ = os.MkdirAll(notifySecretsDir, 0700)
	p := filepath.Join(notifySecretsDir, name)
	if val == "" {
		_ = os.Remove(p)
		return nil
	}
	return writeFileAtomic(p, []byte(val+"\n"), 0600)
}

func contactEmail() string {
	if s, err := readServerSettingsFile(); err == nil {
		return strings.TrimSpace(s.AdminEmail)
	}
	return ""
}

// GetNotifySettings returns the settings (secrets are only reported as present).
func GetNotifySettings() NotifySettings {
	s := NotifySettings{EmailOn: true, SMTP: SMTPRelay{Port: 587, Security: "starttls"}}
	if b, err := os.ReadFile(notifySettingsPath); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Events == nil {
		s.Events = map[string]bool{}
	}
	for _, e := range NotifyEvents {
		if _, ok := s.Events[e.Key]; !ok {
			s.Events[e.Key] = e.Default
		}
	}
	s.ContactEmail = contactEmail()
	s.SMTP.Password, s.TelegramToken = "", ""
	s.SMTP.HasPassword = readSecret(notifySMTPPassFile) != ""
	s.HasTelegramToken = readSecret(notifyTGTokenFile) != ""
	return s
}

var tgChatRe = regexp.MustCompile(`^(-?\d{1,20}|@[A-Za-z0-9_]{5,32})$`)
var tgTokenRe = regexp.MustCompile(`^\d{5,15}:[A-Za-z0-9_-]{30,64}$`)

func validEmail(a string) bool {
	p, err := mail.ParseAddress(a)
	return err == nil && p.Address == a && strings.Contains(a, "@")
}

// SaveNotifySettings stores the settings. An empty password or token keeps the stored one;
// "-" removes it.
func SaveNotifySettings(in NotifySettings) error {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	in.ContactEmail = strings.TrimSpace(in.ContactEmail)
	if in.ContactEmail != "" && !validEmail(in.ContactEmail) {
		return fmt.Errorf("%q is not an e-mail address", in.ContactEmail)
	}
	var extra []string
	for _, e := range in.ExtraEmails {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !validEmail(e) {
			return fmt.Errorf("%q is not an e-mail address", e)
		}
		extra = append(extra, e)
	}
	if len(extra) > 10 {
		return fmt.Errorf("at most 10 extra addresses")
	}
	in.ExtraEmails = extra
	r := &in.SMTP
	r.Host, r.Username, r.From = strings.TrimSpace(r.Host), strings.TrimSpace(r.Username), strings.TrimSpace(r.From)
	if r.Security != "tls" && r.Security != "none" {
		r.Security = "starttls"
	}
	if r.On {
		if r.Host == "" || strings.ContainsAny(r.Host, " /:@") {
			return fmt.Errorf("the SMTP server is a host name")
		}
		if r.Port <= 0 || r.Port > 65535 {
			return fmt.Errorf("the SMTP port is 1–65535")
		}
		if r.From != "" && !validEmail(r.From) {
			return fmt.Errorf("the sender %q is not an e-mail address", r.From)
		}
	}
	in.TelegramChat = strings.TrimSpace(in.TelegramChat)
	if in.TelegramChat != "" && !tgChatRe.MatchString(in.TelegramChat) {
		return fmt.Errorf("the Telegram chat is a numeric id or @channel")
	}
	switch tok := strings.TrimSpace(in.TelegramToken); {
	case tok == "-":
		_ = writeSecret(notifyTGTokenFile, "")
	case tok != "":
		if !tgTokenRe.MatchString(tok) {
			return fmt.Errorf("that is not a Telegram bot token (123456:ABC…)")
		}
		if err := writeSecret(notifyTGTokenFile, tok); err != nil {
			return err
		}
	}
	switch pw := r.Password; {
	case pw == "-":
		_ = writeSecret(notifySMTPPassFile, "")
	case pw != "":
		if err := writeSecret(notifySMTPPassFile, pw); err != nil {
			return err
		}
	}
	if in.TelegramOn && (readSecret(notifyTGTokenFile) == "" || in.TelegramChat == "") {
		return fmt.Errorf("Telegram needs a bot token and a chat")
	}
	if in.ContactEmail != "" && in.ContactEmail != contactEmail() {
		if err := NewServerSettingsService().SetContactEmail(in.ContactEmail); err != nil {
			return err
		}
	}
	known := map[string]bool{}
	for _, e := range NotifyEvents {
		known[e.Key] = true
	}
	for k := range in.Events {
		if !known[k] {
			delete(in.Events, k)
		}
	}
	store := in
	store.ContactEmail, store.TelegramToken, store.HasTelegramToken = "", "", false
	store.SMTP.Password, store.SMTP.HasPassword = "", false
	b, _ := json.MarshalIndent(store, "", "  ")
	return writeFileAtomic(notifySettingsPath, b, 0600)
}

// ── Sending ──────────────────────────────────────────────────────────────────

// Notify sends an event to every channel that is on (in the background). key, when set,
// sends it at most once per `every` (0 = once ever, kept until the panel restarts).
func Notify(event, severity, subject, body string) {
	NotifyOnce(event, "", 0, severity, subject, body)
}

// NotifyOnce is Notify with de-duplication by key.
func NotifyOnce(event, key string, every time.Duration, severity, subject, body string) {
	s := GetNotifySettings()
	if !s.Events[event] {
		return
	}
	if key != "" {
		notifyMu.Lock()
		last, seen := notifyOnce[key]
		if seen && (every == 0 || time.Since(time.Unix(last, 0)) < every) {
			notifyMu.Unlock()
			return
		}
		notifyOnce[key] = time.Now().Unix()
		notifyMu.Unlock()
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("⚠️ [AKpanel] notify: %v", r)
			}
		}()
		sendNotification(s, event, severity, subject, body)
	}()
}

func sendNotification(s NotifySettings, event, severity, subject, body string) []NotifyLogEntry {
	host := notifyHostname()
	full := fmt.Sprintf("[AKpanel %s] %s", host, subject)
	var out []NotifyLogEntry
	var emailIDs []string
	if s.EmailOn {
		for _, to := range notifyRecipients(s) {
			e := sendNotifyEmail(s, event, severity, to, full, body)
			out = append(out, e)
			emailIDs = append(emailIDs, e.ID)
		}
	}
	if s.TelegramOn {
		out = append(out, sendNotifyTelegram(s, event, severity, subject, body))
	}
	if s.EmailOn && len(emailIDs) > 0 && s.TelegramOn {
		go warnUndelivered(s, emailIDs, full)
	}
	return out
}

func notifyRecipients(s NotifySettings) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range append([]string{s.ContactEmail}, s.ExtraEmails...) {
		a = strings.TrimSpace(a)
		if a != "" && !seen[strings.ToLower(a)] && !strings.HasSuffix(a, "@localhost") {
			seen[strings.ToLower(a)] = true
			out = append(out, a)
		}
	}
	return out
}

func notifyHostname() string {
	if s, err := readServerSettingsFile(); err == nil && s.Hostname != "" {
		return s.Hostname
	}
	h, _ := os.Hostname()
	return h
}

func newNotifyID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var sevColor = map[string]string{SevInfo: "#2563eb", SevWarning: "#d97706", SevCritical: "#dc2626"}

// buildNotifyMail is a high-priority multipart (text + HTML) message.
func buildNotifyMail(from, to, subject, body, severity, msgID string) []byte {
	boundary := "akp-" + newNotifyID()
	var b bytes.Buffer
	hdr := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	hdr("From", (&mail.Address{Name: "AKpanel", Address: from}).String())
	hdr("To", to)
	hdr("Subject", mimeHeader(subject))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+msgID+">")
	hdr("MIME-Version", "1.0")
	// High importance in every client: Outlook, Gmail, Thunderbird, Apple Mail.
	hdr("X-Priority", "1 (Highest)")
	hdr("X-MSMail-Priority", "High")
	hdr("Importance", "High")
	hdr("Priority", "urgent")
	hdr("Auto-Submitted", "auto-generated")
	hdr("X-AKpanel-Severity", severity)
	hdr("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n")
	part := func(ctype, content string) {
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", boundary, ctype)
		w := quotedprintable.NewWriter(&b)
		_, _ = w.Write([]byte(content))
		_ = w.Close()
		b.WriteString("\r\n")
	}
	text := body + "\r\n\r\n-- \r\nAKpanel on " + notifyHostname() + "\r\nChange what you receive: Server → Notifications.\r\n"
	part("text/plain", text)
	color := sevColor[severity]
	if color == "" {
		color = sevColor[SevInfo]
	}
	htmlBody := fmt.Sprintf(`<div style="font-family:system-ui,Segoe UI,Arial,sans-serif;max-width:600px">
<div style="border-left:4px solid %s;padding:12px 16px;background:#f8fafc">
<p style="margin:0 0 8px;font-weight:600;font-size:16px">%s</p>
<pre style="margin:0;white-space:pre-wrap;font-family:inherit;font-size:14px;line-height:1.5">%s</pre></div>
<p style="color:#64748b;font-size:12px">AKpanel on %s · Change what you receive: Server → Notifications.</p></div>`,
		color, html.EscapeString(subject), html.EscapeString(body), html.EscapeString(notifyHostname()))
	part("text/html", htmlBody)
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes()
}

func mimeHeader(s string) string {
	for _, r := range s {
		if r > 127 {
			return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
		}
	}
	return s
}

func notifyFrom(s NotifySettings) string {
	if s.SMTP.On && s.SMTP.From != "" {
		return s.SMTP.From
	}
	if s.SMTP.On && validEmail(s.SMTP.Username) {
		return s.SMTP.Username
	}
	return "akpanel@" + notifyHostname()
}

func sendNotifyEmail(s NotifySettings, event, severity, to, subject, body string) NotifyLogEntry {
	id := newNotifyID()
	from := notifyFrom(s)
	domain := from[strings.LastIndex(from, "@")+1:]
	msgID := "akpanel-" + id + "@" + domain
	e := NotifyLogEntry{ID: id, Time: time.Now().Unix(), Event: event, Subject: subject, Channel: "email", To: to, Status: "queued"}
	msg := buildNotifyMail(from, to, subject, body, severity, msgID)
	var err error
	if s.SMTP.On {
		var resp string
		resp, err = sendViaRelay(s.SMTP, from, to, msg)
		if err == nil {
			e.Status, e.Detail = "delivered", "accepted by "+s.SMTP.Host+": "+resp
		}
	} else {
		err = sendViaPostfix(from, msg)
		if err == nil {
			e.Detail = "queued in the local mail server"
			go trackPostfixDelivery(id, msgID)
		}
	}
	if err != nil {
		e.Status, e.Detail = "failed", err.Error()
		log.Printf("⚠️ [AKpanel] notify: mail to %s: %v", to, err)
	}
	e.Updated = time.Now().Unix()
	appendNotifyLog(e)
	return e
}

func sendViaPostfix(from string, msg []byte) error {
	sm := "/usr/sbin/sendmail"
	if _, err := os.Stat(sm); err != nil {
		return fmt.Errorf("no local mail server (%s); set an SMTP relay", sm)
	}
	cmd := exec.Command(sm, "-t", "-oi", "-f", from)
	cmd.Stdin = bytes.NewReader(msg)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("sendmail: %v %s", err, updFirstLine(string(out)))
	}
	return nil
}

// sendViaRelay sends through an SMTP server; it returns the server's final reply.
func sendViaRelay(r SMTPRelay, from, to string, msg []byte) (string, error) {
	addr := net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
	tlsCfg := &tls.Config{ServerName: r.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	var err error
	dialer := &net.Dialer{Timeout: 20 * time.Second}
	if r.Security == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return "", fmt.Errorf("connect %s: %v", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	c, err := smtp.NewClient(conn, r.Host)
	if err != nil {
		conn.Close()
		return "", fmt.Errorf("%s: %v", addr, err)
	}
	defer c.Close()
	if err := c.Hello(notifyHostname()); err != nil {
		return "", err
	}
	if r.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return "", fmt.Errorf("%s does not offer STARTTLS", r.Host)
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return "", fmt.Errorf("STARTTLS: %v", err)
		}
	}
	if r.Username != "" {
		pw := readSecret(notifySMTPPassFile)
		if r.Security == "none" {
			return "", fmt.Errorf("refusing to send the SMTP password without TLS")
		}
		if err := c.Auth(smtp.PlainAuth("", r.Username, pw, r.Host)); err != nil {
			return "", fmt.Errorf("sign-in to %s: %v", r.Host, err)
		}
	}
	if err := c.Mail(from); err != nil {
		return "", fmt.Errorf("MAIL FROM: %v", err)
	}
	if err := c.Rcpt(to); err != nil {
		return "", fmt.Errorf("RCPT TO %s: %v", to, err)
	}
	w, err := c.Data()
	if err != nil {
		return "", err
	}
	if _, err := w.Write(msg); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", fmt.Errorf("the relay refused the message: %v", err)
	}
	_ = c.Quit()
	return "250 OK", nil
}

var (
	mlQueueRe  = regexp.MustCompile(`postfix/cleanup\[\d+\]: ([0-9A-Za-z]{6,}): message-id=<([^>]+)>`)
	mlStatusRe = regexp.MustCompile(`: ([0-9A-Za-z]{6,}): to=<([^>]*)>.*?status=(sent|deferred|bounced|expired) \((.*)\)\s*$`)
)

// trackPostfixDelivery follows a message through the mail log until the receiving server
// accepts it or it bounces (up to an hour; a deferral is reported as it happens).
func trackPostfixDelivery(id, msgID string) {
	deadline := time.Now().Add(time.Hour)
	queue := ""
	for wait := 3 * time.Second; time.Now().Before(deadline); wait = min(wait*2, 2*time.Minute) {
		time.Sleep(wait)
		logText := tailMailLog(4000)
		sc := bufio.NewScanner(strings.NewReader(logText))
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		var last []string
		for sc.Scan() {
			line := sc.Text()
			if queue == "" {
				if m := mlQueueRe.FindStringSubmatch(line); m != nil && m[2] == msgID {
					queue = m[1]
				}
				continue
			}
			if m := mlStatusRe.FindStringSubmatch(line); m != nil && m[1] == queue {
				last = m
			}
		}
		if last == nil {
			continue
		}
		status, detail := last[3], last[4]
		switch status {
		case "sent":
			updateNotifyLog(id, "delivered", "accepted by the recipient's mail server: "+detail)
			return
		case "bounced", "expired":
			updateNotifyLog(id, "bounced", detail)
			return
		default:
			updateNotifyLog(id, "deferred", detail)
		}
	}
}

// warnUndelivered tells Telegram when an e-mail notification did not get through.
func warnUndelivered(s NotifySettings, ids []string, subject string) {
	time.Sleep(10 * time.Minute)
	for _, e := range ReadNotifyLog() {
		for _, id := range ids {
			if e.ID == id && (e.Status == "failed" || e.Status == "bounced" || e.Status == "deferred" || e.Status == "queued") {
				_ = sendNotifyTelegram(s, "mail_problem", SevWarning, "E-mail notification not delivered",
					fmt.Sprintf("%q to %s: %s — %s\nUse an SMTP relay (Server → Notifications) if mail from this server does not arrive.", subject, e.To, e.Status, e.Detail))
			}
		}
	}
}

// ── Telegram ─────────────────────────────────────────────────────────────────

func telegramAPI() string {
	if v := strings.TrimRight(os.Getenv("AKPANEL_TELEGRAM_API"), "/"); v != "" {
		return v
	}
	return "https://api.telegram.org"
}

var sevIcon = map[string]string{SevInfo: "ℹ️", SevWarning: "⚠️", SevCritical: "🚨"}

func telegramCall(token, method string, payload any, out any) error {
	b, _ := json.Marshal(payload)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Post(telegramAPI()+"/bot"+token+"/"+method, "application/json", bytes.NewReader(b))
	if err != nil {
		// The URL carries the token: never show it.
		return fmt.Errorf("Telegram is not reachable")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return fmt.Errorf("Telegram answered %s", resp.Status)
	}
	if !r.OK {
		return fmt.Errorf("Telegram: %s", r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func sendNotifyTelegram(s NotifySettings, event, severity, subject, body string) NotifyLogEntry {
	e := NotifyLogEntry{ID: newNotifyID(), Time: time.Now().Unix(), Event: event, Subject: subject, Channel: "telegram", To: s.TelegramChat}
	text := fmt.Sprintf("%s <b>%s</b>\n<i>%s</i>\n\n%s", sevIcon[severity], html.EscapeString(subject), html.EscapeString(notifyHostname()), html.EscapeString(body))
	if len(text) > 4000 {
		text = text[:4000]
	}
	err := telegramCall(readSecret(notifyTGTokenFile), "sendMessage", map[string]any{
		"chat_id": s.TelegramChat, "text": text, "parse_mode": "HTML", "disable_web_page_preview": true,
	}, nil)
	if err != nil {
		e.Status, e.Detail = "failed", err.Error()
	} else {
		e.Status, e.Detail = "delivered", "accepted by Telegram"
	}
	e.Updated = time.Now().Unix()
	appendNotifyLog(e)
	return e
}

// TelegramChat is a chat that wrote to the bot.
type TelegramChat struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// DetectTelegramChats lists the chats that sent the bot a message recently (the
// administrator sends /start to the bot, then picks the chat here). token "" = the stored one.
func DetectTelegramChats(token string) ([]TelegramChat, string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		token = readSecret(notifyTGTokenFile)
	}
	if !tgTokenRe.MatchString(token) {
		return nil, "", fmt.Errorf("enter the bot token from @BotFather first")
	}
	var me struct {
		Username string `json:"username"`
	}
	if err := telegramCall(token, "getMe", map[string]any{}, &me); err != nil {
		return nil, "", err
	}
	var ups []struct {
		Message *struct {
			Chat struct {
				ID        int64  `json:"id"`
				Type      string `json:"type"`
				Title     string `json:"title"`
				Username  string `json:"username"`
				FirstName string `json:"first_name"`
			} `json:"chat"`
		} `json:"message"`
		ChannelPost *struct {
			Chat struct {
				ID    int64  `json:"id"`
				Type  string `json:"type"`
				Title string `json:"title"`
			} `json:"chat"`
		} `json:"channel_post"`
	}
	if err := telegramCall(token, "getUpdates", map[string]any{"limit": 100}, &ups); err != nil {
		return nil, me.Username, err
	}
	seen := map[string]bool{}
	var out []TelegramChat
	for _, u := range ups {
		var c TelegramChat
		switch {
		case u.Message != nil:
			m := u.Message.Chat
			name := m.Title
			if name == "" {
				name = m.FirstName
				if m.Username != "" {
					name = strings.TrimSpace(name + " @" + m.Username)
				}
			}
			c = TelegramChat{ID: strconv.FormatInt(m.ID, 10), Title: name, Type: m.Type}
		case u.ChannelPost != nil:
			m := u.ChannelPost.Chat
			c = TelegramChat{ID: strconv.FormatInt(m.ID, 10), Title: m.Title, Type: m.Type}
		default:
			continue
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	return out, me.Username, nil
}

// SendTestNotification sends a test to every channel that is on and returns the results.
func SendTestNotification() ([]NotifyLogEntry, error) {
	s := GetNotifySettings()
	if (!s.EmailOn || len(notifyRecipients(s)) == 0) && !s.TelegramOn {
		return nil, fmt.Errorf("turn on e-mail (with a contact address) or Telegram first")
	}
	return sendNotification(s, "test", SevInfo, "Test notification",
		"This is a test from your AKpanel server.\nIf you read this, notifications reach you.\n\nSent "+time.Now().Format(time.RFC1123)), nil
}

// ── Log ──────────────────────────────────────────────────────────────────────

func ReadNotifyLog() []NotifyLogEntry {
	notifyLogMu.Lock()
	defer notifyLogMu.Unlock()
	return readNotifyLogLocked()
}

func readNotifyLogLocked() []NotifyLogEntry {
	var list []NotifyLogEntry
	if b, err := os.ReadFile(notifyLogPath); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	return list
}

func writeNotifyLogLocked(list []NotifyLogEntry) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].Time > list[j].Time })
	if len(list) > notifyLogKeep {
		list = list[:notifyLogKeep]
	}
	b, _ := json.Marshal(list)
	_ = os.MkdirAll(filepath.Dir(notifyLogPath), 0711)
	_ = writeFileAtomic(notifyLogPath, b, 0600)
}

func appendNotifyLog(e NotifyLogEntry) {
	notifyLogMu.Lock()
	defer notifyLogMu.Unlock()
	writeNotifyLogLocked(append(readNotifyLogLocked(), e))
}

func updateNotifyLog(id, status, detail string) {
	notifyLogMu.Lock()
	defer notifyLogMu.Unlock()
	list := readNotifyLogLocked()
	for i := range list {
		if list[i].ID == id {
			list[i].Status, list[i].Detail, list[i].Updated = status, detail, time.Now().Unix()
		}
	}
	writeNotifyLogLocked(list)
}

// NotifyRootLogin reports a successful root sign-in to the server panel.
func NotifyRootLogin(ip, ua string, twoFactor bool) {
	second := "no (turn it on in Security → Panel access)"
	if twoFactor {
		second = "yes"
	}
	Notify("root_login", SevWarning, "Root signed in to the server panel from "+ip,
		fmt.Sprintf("Someone signed in to the AKpanel server panel as root.\n\nAddress: %s\nBrowser: %s\nTwo-factor code: %s\nTime: %s\n\nIf this was not you, change the root password now (akpanel-reset-password on the server) and sign out every session in Security → Panel access.",
			ip, ua, second, time.Now().Format(time.RFC1123)))
}

// NotifyLoginBlocked reports an address that is blocked after wrong passwords (once an hour
// per address).
func NotifyLoginBlocked(scope, ip, user string, wait time.Duration) {
	panel := map[string]string{"admin": "server panel", "client": "client panel"}[scope]
	NotifyOnce("login_blocked", "blocked:"+scope+":"+ip, time.Hour, SevWarning, "Sign-ins from "+ip+" blocked",
		fmt.Sprintf("%s tried wrong passwords on the %s (last user name: %q) and is blocked for %s.\n\nIf this keeps happening, limit the panel to known addresses in Security → Panel access, or block the address in Security → Firewall.",
			ip, panel, user, wait.Round(time.Second)))
}
