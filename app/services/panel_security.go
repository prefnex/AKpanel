package services

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Panel access security: session lifetime and idle timeout, sessions that survive restarts
// (and can be listed and revoked), optional binding of a session to its IP address, IP
// allowlists, two-factor sign-in (TOTP) and a login history. Everything that can lock
// someone out is off until the administrator (or the account, for its own panel) turns it
// on; "akpanel --security-reset" on the server turns the admin allowlist and the root
// two-factor sign-in off again.

const (
	securitySettingsPath = "/etc/akpanel/security.json"
	sessionsPath         = "/var/lib/akpanel/sessions.json"
	loginHistoryPath     = "/var/lib/akpanel/login_history.json"
	totpDir              = "/etc/akpanel/secrets/totp"
	clientAllowlistDir   = "/etc/akpanel/secrets/allowlist"
)

// SecuritySettings are the administrator's panel access settings.
type SecuritySettings struct {
	AdminSessionHours  int      `json:"admin_session_hours"`  // absolute lifetime
	AdminIdleMinutes   int      `json:"admin_idle_minutes"`   // 0 = no idle timeout
	ClientSessionHours int      `json:"client_session_hours"` //
	ClientIdleMinutes  int      `json:"client_idle_minutes"`  //
	BindSessionIP      bool     `json:"bind_session_ip"`      // a session only works from the IP it signed in from
	AdminAllowlistOn   bool     `json:"admin_allowlist_enabled"`
	AdminAllowlist     []string `json:"admin_allowlist"` // IPs or CIDRs allowed to reach port 2087
	Require2FAForRoot  bool     `json:"require_2fa_root"`
}

func defaultSecuritySettings() SecuritySettings {
	return SecuritySettings{AdminSessionHours: 8, AdminIdleMinutes: 30, ClientSessionHours: 12, ClientIdleMinutes: 120}
}

var (
	secMu       sync.Mutex
	secCache    SecuritySettings
	secCacheMod time.Time
	secLoaded   bool
)

// GetSecuritySettings returns the settings (cached; re-read when the file changes).
func GetSecuritySettings() SecuritySettings {
	secMu.Lock()
	defer secMu.Unlock()
	fi, err := os.Stat(securitySettingsPath)
	if err != nil {
		if !secLoaded {
			secCache, secLoaded = defaultSecuritySettings(), true
		}
		return secCache
	}
	if secLoaded && fi.ModTime().Equal(secCacheMod) {
		return secCache
	}
	s := defaultSecuritySettings()
	if b, err := os.ReadFile(securitySettingsPath); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	secCache, secCacheMod, secLoaded = s, fi.ModTime(), true
	return s
}

// SaveSecuritySettings validates and stores the settings. currentIP is the administrator's
// address: enabling the allowlist without it would lock them out, so it is refused.
func SaveSecuritySettings(s SecuritySettings, currentIP string) error {
	clamp := func(v *int, lo, hi int) {
		if *v < lo {
			*v = lo
		}
		if *v > hi {
			*v = hi
		}
	}
	clamp(&s.AdminSessionHours, 1, 72)
	clamp(&s.ClientSessionHours, 1, 168)
	if s.AdminIdleMinutes != 0 {
		clamp(&s.AdminIdleMinutes, 5, 24*60)
	}
	if s.ClientIdleMinutes != 0 {
		clamp(&s.ClientIdleMinutes, 5, 24*60)
	}
	list, err := normalizeIPList(s.AdminAllowlist)
	if err != nil {
		return err
	}
	s.AdminAllowlist = list
	if s.AdminAllowlistOn {
		if len(list) == 0 {
			return fmt.Errorf("add at least one IP address before turning the allowlist on")
		}
		if currentIP != "" && !ipInList(currentIP, list) {
			return fmt.Errorf("your current address %s is not in the list: add it, or you would be locked out", currentIP)
		}
	}
	if s.Require2FAForRoot && !TOTPEnabled("root") {
		return fmt.Errorf("set up two-factor sign-in for root first")
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	if err := os.WriteFile(securitySettingsPath, b, 0600); err != nil {
		return err
	}
	secMu.Lock()
	secLoaded = false
	secMu.Unlock()
	return nil
}

// ResetAdminAccessSecurity turns off the allowlist and root two-factor sign-in (server CLI).
func ResetAdminAccessSecurity() error {
	s := GetSecuritySettings()
	s.AdminAllowlistOn = false
	s.Require2FAForRoot = false
	b, _ := json.MarshalIndent(s, "", "  ")
	if err := os.WriteFile(securitySettingsPath, b, 0600); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(totpDir, "root.json"))
	return nil
}

// securityResetScript is the lockout recovery command (run as root on the server). It does
// not need the panel to start.
const securityResetScript = `#!/usr/bin/env bash
# Managed by AKpanel: turns off the admin IP allowlist and root two-factor sign-in.
if [ "$(id -u)" -ne 0 ]; then echo "Run this as root." >&2; exit 1; fi
F=/etc/akpanel/security.json
if [ -f "$F" ]; then
  python3 - "$F" <<'PY' || sed -i -e 's/"admin_allowlist_enabled": *true/"admin_allowlist_enabled": false/' -e 's/"require_2fa_root": *true/"require_2fa_root": false/' "$F"
import json, sys
p = sys.argv[1]
d = json.load(open(p))
d["admin_allowlist_enabled"] = False
d["require_2fa_root"] = False
json.dump(d, open(p, "w"), indent=2)
PY
fi
rm -f /etc/akpanel/secrets/totp/root.json
echo "Admin IP allowlist and root two-factor sign-in are off. Sign in with the root password."
`

// InstallSecurityResetTool writes /usr/local/bin/akpanel-security-reset.
func InstallSecurityResetTool() {
	_, _ = writeFileIfChanged("/usr/local/bin/akpanel-security-reset", securityResetScript, 0755)
	_ = os.Chmod("/usr/local/bin/akpanel-security-reset", 0755)
}

func normalizeIPList(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, n, err := net.ParseCIDR(v); err == nil {
			v = n.String()
		} else if ip := net.ParseIP(v); ip != nil {
			v = ip.String()
		} else {
			return nil, fmt.Errorf("%q is not an IP address or CIDR range", raw)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) > 200 {
		return nil, fmt.Errorf("at most 200 entries")
	}
	return out, nil
}

func ipInList(ipStr string, list []string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	for _, e := range list {
		if strings.Contains(e, "/") {
			if _, n, err := net.ParseCIDR(e); err == nil && n.Contains(ip) {
				return true
			}
		} else if other := net.ParseIP(e); other != nil && other.Equal(ip) {
			return true
		}
	}
	return false
}

// AddressCovers reports whether entry (an IP or CIDR) includes ip.
func AddressCovers(entry, ip string) bool {
	list, err := normalizeIPList([]string{entry})
	return err == nil && len(list) == 1 && ipInList(ip, list)
}

// AdminIPAllowed reports whether ip may reach the admin panel.
func AdminIPAllowed(ip string) bool {
	s := GetSecuritySettings()
	if !s.AdminAllowlistOn || len(s.AdminAllowlist) == 0 {
		return true
	}
	if p := net.ParseIP(ip); p != nil && p.IsLoopback() {
		return true // the server itself (CLI, health checks)
	}
	return ipInList(ip, s.AdminAllowlist)
}

// ── Client allowlists (set by each account for its own portal) ───────────────

// ClientAllowlist returns an account's list (empty = any address).
func ClientAllowlist(username string) []string {
	list := []string{}
	if b, err := os.ReadFile(filepath.Join(clientAllowlistDir, username+".json")); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	return list
}

// SetClientAllowlist stores an account's list; the caller's address must be in it.
func SetClientAllowlist(username string, list []string, currentIP string) error {
	norm, err := normalizeIPList(list)
	if err != nil {
		return err
	}
	if len(norm) > 0 && currentIP != "" && !ipInList(currentIP, norm) {
		return fmt.Errorf("your current address %s is not in the list: add it, or you would be locked out", currentIP)
	}
	_ = os.MkdirAll(clientAllowlistDir, 0700)
	p := filepath.Join(clientAllowlistDir, username+".json")
	if len(norm) == 0 {
		_ = os.Remove(p)
		return nil
	}
	b, _ := json.Marshal(norm)
	return os.WriteFile(p, b, 0600)
}

// ClientIPAllowed reports whether ip may use the account's portal.
func ClientIPAllowed(username, ip string) bool {
	list := ClientAllowlist(username)
	return len(list) == 0 || ipInList(ip, list)
}

// ── Sessions ─────────────────────────────────────────────────────────────────

// PanelSession is one signed-in browser.
type PanelSession struct {
	ID        string `json:"id"` // token jti
	Scope     string `json:"scope"`
	User      string `json:"user"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	Created   int64  `json:"created"`
	LastSeen  int64  `json:"last_seen"`
	Expires   int64  `json:"expires"`
}

type sessionStore struct {
	mu      sync.Mutex
	loaded  bool
	items   map[string]*PanelSession
	dirty   bool
	flushAt time.Time
}

var sessions = &sessionStore{items: map[string]*PanelSession{}}

func (st *sessionStore) load() {
	if st.loaded {
		return
	}
	st.loaded = true
	var list []*PanelSession
	if b, err := os.ReadFile(sessionsPath); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	now := time.Now().Unix()
	for _, s := range list {
		if s.Expires > now {
			st.items[s.ID] = s
		}
	}
}

// flush writes the store at most every 30 seconds unless forced.
func (st *sessionStore) flush(force bool) {
	if !st.dirty || (!force && time.Now().Before(st.flushAt)) {
		return
	}
	now := time.Now().Unix()
	list := make([]*PanelSession, 0, len(st.items))
	for id, s := range st.items {
		if s.Expires <= now {
			delete(st.items, id)
			continue
		}
		list = append(list, s)
	}
	b, _ := json.Marshal(list)
	_ = os.MkdirAll(filepath.Dir(sessionsPath), 0711)
	if os.WriteFile(sessionsPath+".tmp", b, 0600) == nil {
		_ = os.Rename(sessionsPath+".tmp", sessionsPath)
	}
	st.dirty = false
	st.flushAt = time.Now().Add(30 * time.Second)
}

func recordSession(s *PanelSession) {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	sessions.load()
	sessions.items[s.ID] = s
	sessions.dirty = true
	sessions.flush(true)
}

// checkSession validates the stored session of a token and refreshes its activity.
func checkSession(jti, scope, ip string) bool {
	set := GetSecuritySettings()
	idle := set.AdminIdleMinutes
	if scope == TokenScopeClient {
		idle = set.ClientIdleMinutes
	}
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	sessions.load()
	s, ok := sessions.items[jti]
	if !ok || s.Scope != scope {
		return false
	}
	now := time.Now().Unix()
	if s.Expires <= now || (idle > 0 && now-s.LastSeen > int64(idle*60)) {
		delete(sessions.items, jti)
		sessions.dirty = true
		sessions.flush(true)
		return false
	}
	if set.BindSessionIP && ip != "" && s.IP != "" && ip != s.IP {
		return false
	}
	if now-s.LastSeen > 15 {
		s.LastSeen = now
		sessions.dirty = true
		sessions.flush(false)
	}
	return true
}

func dropSession(jti string) {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	sessions.load()
	if _, ok := sessions.items[jti]; ok {
		delete(sessions.items, jti)
		sessions.dirty = true
		sessions.flush(true)
	}
}

// ListSessions returns the sessions of a scope (and user, when not empty), newest first.
func ListSessions(scope, user string) []PanelSession {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	sessions.load()
	out := []PanelSession{}
	now := time.Now().Unix()
	for _, s := range sessions.items {
		if s.Scope == scope && (user == "" || s.User == user) && s.Expires > now {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen > out[j].LastSeen })
	return out
}

// RevokeSession ends one session of a scope/user; "others" ends all but keep.
func RevokeSessions(scope, user, id, keep string) int {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	sessions.load()
	n := 0
	for sid, s := range sessions.items {
		if s.Scope != scope || (user != "" && s.User != user) || sid == keep {
			continue
		}
		if id == "" || id == sid {
			delete(sessions.items, sid)
			n++
		}
	}
	if n > 0 {
		sessions.dirty = true
		sessions.flush(true)
	}
	return n
}

// SessionTTL is the absolute lifetime for a scope.
func SessionTTL(scope string) time.Duration {
	s := GetSecuritySettings()
	if scope == TokenScopeClient {
		return time.Duration(s.ClientSessionHours) * time.Hour
	}
	return time.Duration(s.AdminSessionHours) * time.Hour
}

// ── Login history ────────────────────────────────────────────────────────────

// LoginEvent is one sign-in attempt.
type LoginEvent struct {
	Time      int64  `json:"time"`
	Scope     string `json:"scope"`
	User      string `json:"user"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	OK        bool   `json:"ok"`
	Reason    string `json:"reason,omitempty"`
}

var historyMu sync.Mutex

// RecordLogin appends to the login history (last 1000 events).
func RecordLogin(e LoginEvent) {
	historyMu.Lock()
	defer historyMu.Unlock()
	var list []LoginEvent
	if b, err := os.ReadFile(loginHistoryPath); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	e.Time = time.Now().Unix()
	if !e.OK {
		LogPanelAuthFailure(e.Scope, e.User, e.IP)
	}
	if len(e.UserAgent) > 200 {
		e.UserAgent = e.UserAgent[:200]
	}
	list = append(list, e)
	if len(list) > 1000 {
		list = list[len(list)-1000:]
	}
	b, _ := json.Marshal(list)
	_ = os.WriteFile(loginHistoryPath, b, 0600)
}

// LoginHistory returns events of a scope (and user), newest first.
func LoginHistory(scope, user string, limit int) []LoginEvent {
	historyMu.Lock()
	defer historyMu.Unlock()
	var list []LoginEvent
	if b, err := os.ReadFile(loginHistoryPath); err == nil {
		_ = json.Unmarshal(b, &list)
	}
	out := []LoginEvent{}
	for i := len(list) - 1; i >= 0 && len(out) < limit; i-- {
		e := list[i]
		if (scope == "" || e.Scope == scope) && (user == "" || e.User == user) {
			out = append(out, e)
		}
	}
	return out
}

// ── Two-factor sign-in (TOTP, RFC 6238) ──────────────────────────────────────

type totpRecord struct {
	Secret      string   `json:"secret"`
	Enabled     bool     `json:"enabled"`
	LastCounter int64    `json:"last_counter"`
	Recovery    []string `json:"recovery"` // sha256 of unused recovery codes
}

var totpMu sync.Mutex

func totpPath(user string) string { return filepath.Join(totpDir, user+".json") }

func readTOTP(user string) (totpRecord, bool) {
	var r totpRecord
	b, err := os.ReadFile(totpPath(user))
	if err != nil || json.Unmarshal(b, &r) != nil || r.Secret == "" {
		return r, false
	}
	return r, true
}

func writeTOTP(user string, r totpRecord) error {
	_ = os.MkdirAll(totpDir, 0700)
	b, _ := json.Marshal(r)
	return os.WriteFile(totpPath(user), b, 0600)
}

// TOTPEnabled reports whether the user signs in with a second factor.
func TOTPEnabled(user string) bool {
	r, ok := readTOTP(user)
	return ok && r.Enabled
}

func totpCode(secret string, counter int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return ""
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := (uint32(sum[off])&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	return fmt.Sprintf("%06d", v%1000000)
}

// BeginTOTP creates (or replaces) a pending secret and returns it with its otpauth URI.
func BeginTOTP(user, issuer string) (string, string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	totpMu.Lock()
	defer totpMu.Unlock()
	if r, ok := readTOTP(user); ok && r.Enabled {
		return "", "", fmt.Errorf("two-factor sign-in is already on; turn it off first")
	}
	if err := writeTOTP(user, totpRecord{Secret: secret}); err != nil {
		return "", "", err
	}
	label := url.PathEscape(issuer + ":" + user)
	uri := fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=%s&algorithm=SHA1&digits=6&period=30", label, secret, url.QueryEscape(issuer))
	return secret, uri, nil
}

// ConfirmTOTP turns two-factor sign-in on once a code from the app matches, and returns
// one-time recovery codes.
func ConfirmTOTP(user, code string) ([]string, error) {
	totpMu.Lock()
	defer totpMu.Unlock()
	r, ok := readTOTP(user)
	if !ok {
		return nil, fmt.Errorf("start the setup first")
	}
	if r.Enabled {
		return nil, fmt.Errorf("two-factor sign-in is already on")
	}
	counter, ok := matchTOTP(r.Secret, code, 0)
	if !ok {
		return nil, fmt.Errorf("the code does not match: check the phone's clock and try the next code")
	}
	codes := make([]string, 8)
	r.Recovery = make([]string, 8)
	for i := range codes {
		b := make([]byte, 5)
		_, _ = rand.Read(b)
		c := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
		codes[i] = c[:4] + "-" + c[4:8]
		r.Recovery[i] = hashRecovery(codes[i])
	}
	r.Enabled, r.LastCounter = true, counter
	return codes, writeTOTP(user, r)
}

func hashRecovery(code string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))))
	return hex.EncodeToString(sum[:])
}

// matchTOTP accepts the current code and one step either side, but never a counter at or
// below last (a code can be used once).
func matchTOTP(secret, code string, last int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return 0, false
	}
	now := time.Now().Unix() / 30
	for _, c := range []int64{now, now - 1, now + 1} {
		if c <= last {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(totpCode(secret, c)), []byte(code)) == 1 {
			return c, true
		}
	}
	return 0, false
}

// VerifySecondFactor checks a TOTP code or an unused recovery code.
func VerifySecondFactor(user, code string) bool {
	totpMu.Lock()
	defer totpMu.Unlock()
	r, ok := readTOTP(user)
	if !ok || !r.Enabled {
		return true
	}
	if counter, ok := matchTOTP(r.Secret, code, r.LastCounter); ok {
		r.LastCounter = counter
		_ = writeTOTP(user, r)
		return true
	}
	h := hashRecovery(code)
	for i, rc := range r.Recovery {
		if subtle.ConstantTimeCompare([]byte(rc), []byte(h)) == 1 {
			r.Recovery = append(r.Recovery[:i], r.Recovery[i+1:]...)
			_ = writeTOTP(user, r)
			return true
		}
	}
	return false
}

// DisableTOTP turns two-factor sign-in off (needs a valid code).
func DisableTOTP(user, code string) error {
	if !TOTPEnabled(user) {
		_ = os.Remove(totpPath(user))
		return nil
	}
	if !VerifySecondFactor(user, code) {
		return fmt.Errorf("the code does not match")
	}
	return os.Remove(totpPath(user))
}

// TOTPRecoveryLeft returns how many recovery codes are unused.
func TOTPRecoveryLeft(user string) int {
	r, _ := readTOTP(user)
	return len(r.Recovery)
}
