package services

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Writers used by the CWP import (app/services/cwpimport). Each one stores what another
// panel exported in this panel's own places, keeping password hashes as they are.

const ftpPasswdPath = "/etc/pure-ftpd/pureftpd.passwd"

// ── Files ────────────────────────────────────────────────────────────────────

// ImportEntry writes one tar entry under root with the identity's own filesystem rights.
// A file that is already there with the same size and time is left alone, which makes a
// second copy (before the DNS switch) quick. link maps a hard link's target to its new path.
func ImportEntry(id *TenantIdentity, root, rel string, hdr *tar.Header, r io.Reader, link func(string) string) (bool, error) {
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return false, fmt.Errorf("outside the destination")
		}
	}
	target := filepath.Join(root, filepath.FromSlash(rel))
	switch hdr.Typeflag {
	case tar.TypeReg:
		same := false
		_ = id.Do(func() error {
			info, err := os.Lstat(target)
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			if info.Size() == hdr.Size && info.ModTime().Unix() == hdr.ModTime.Unix() {
				same = true
				return nil
			}
			if info.Mode().Perm()&0200 == 0 {
				return os.Remove(target) // read-only files (git objects) cannot be reopened for writing
			}
			return nil
		})
		if same {
			return false, nil
		}
	case tar.TypeLink:
		if link == nil {
			return false, nil
		}
		from := filepath.Join(root, filepath.FromSlash(filepath.Clean("/"+link(hdr.Linkname))))
		if from == target {
			return false, nil
		}
		return true, id.Do(func() error {
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			// Only the account's own files, also when a folder on the way is a link.
			dir, err := filepath.EvalSymlinks(filepath.Dir(from))
			if err != nil {
				return err
			}
			from = filepath.Join(dir, filepath.Base(from))
			info, err := os.Lstat(from)
			if err != nil {
				return err
			}
			if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != id.UID || !info.Mode().IsRegular() ||
				!strings.HasPrefix(from, filepath.Clean(root)+"/") {
				return fmt.Errorf("the link points outside the account")
			}
			_ = os.Remove(target)
			return os.Link(from, target)
		})
	case tar.TypeDir, tar.TypeSymlink:
	default:
		return false, nil // devices, sockets and pipes are never recreated
	}
	return restoreEntry(id, root, rel, hdr, r, true)
}

// VmailIdentity is the owner of all mailboxes.
func VmailIdentity() (*TenantIdentity, error) {
	ensureVmailIdentity()
	u, err := user.Lookup("vmail")
	if err != nil {
		return nil, err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	if uid == 0 || gid == 0 {
		return nil, fmt.Errorf("the vmail user is not usable")
	}
	return &TenantIdentity{Username: "vmail", UID: uid, GID: gid, Home: "/var/vmail"}, nil
}

// FreeBytes is the space left on the filesystem that holds dir.
func FreeBytes(dir string) uint64 { return freeBytes(dir) }

// ── Databases ────────────────────────────────────────────────────────────────

var mysqlHashRe = regexp.MustCompile(`^\*[0-9A-F]{40}$`)

// ImportDBUser recreates a database user with the password hash it had. Returns false when
// the user is already here (its password is then left alone).
func ImportDBUser(account, name, hash string) (bool, error) {
	if !ownsDBObject(account, name) {
		return false, fmt.Errorf("the name does not start with %s_", account)
	}
	if !mysqlHashRe.MatchString(hash) {
		return false, fmt.Errorf("its password is stored in a format MariaDB cannot take over")
	}
	if rows, _ := mysqlRootQuery(fmt.Sprintf("SELECT 1 FROM mysql.user WHERE user = '%s' LIMIT 1", name)); len(rows) > 0 {
		return false, nil
	}
	var stmts []string
	for _, h := range AccountDBHosts() {
		stmts = append(stmts, fmt.Sprintf("CREATE USER '%s'@'%s' IDENTIFIED BY PASSWORD '%s';", name, h, hash))
	}
	return true, execMySQLErr(strings.Join(stmts, "\n"))
}

// AllowOldDBPassword lets the account's main database user sign in with the password it had
// on the old server as well as with the one this panel uses for phpMyAdmin.
func AllowOldDBPassword(account, hash string) error {
	pass := LoadAccountMySQLPassword(account)
	if !IsValidAccountUsername(account) || !IsValidMySQLIdent(account) || !mysqlHashRe.MatchString(hash) || pass == "" {
		return fmt.Errorf("the old password hash cannot be used")
	}
	var stmts []string
	for _, h := range AccountDBHosts() {
		stmts = append(stmts, fmt.Sprintf("ALTER USER '%s'@'%s' IDENTIFIED VIA mysql_native_password USING PASSWORD('%s') OR mysql_native_password USING '%s';",
			account, h, MySQLEscape(pass), hash))
	}
	return execMySQLErr(strings.Join(stmts, "\n"))
}

// ── Mail ─────────────────────────────────────────────────────────────────────

// ImportedMailbox is a mailbox with the password hash it had ("" = a random password).
type ImportedMailbox struct {
	Email   string
	Hash    string
	QuotaMB int
}

var (
	mailLocalRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}$`)
	mailDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9-]{2,63}$`)
	mailHashRe   = regexp.MustCompile(`^\{[A-Z0-9.-]{2,30}\}[A-Za-z0-9./$=,+*]{8,300}$`)
)

// IsMailAddress accepts the addresses this panel can host.
func IsMailAddress(s string) bool {
	local, dom, ok := strings.Cut(s, "@")
	return ok && mailLocalRe.MatchString(local) && !strings.Contains(local, "..") && mailDomainRe.MatchString(dom)
}

// MailHashFor returns a hash Dovecot understands on its own ("" when it cannot be used).
func MailHashFor(h string) string {
	h = strings.TrimSpace(h)
	switch {
	case strings.HasPrefix(h, "{"):
		if i := strings.Index(h, "}"); i > 0 {
			h = strings.ToUpper(h[:i]) + h[i:]
		}
	case strings.HasPrefix(h, "$1$"):
		h = "{MD5-CRYPT}" + h
	case strings.HasPrefix(h, "$5$"):
		h = "{SHA256-CRYPT}" + h
	case strings.HasPrefix(h, "$6$"):
		h = "{SHA512-CRYPT}" + h
	case strings.HasPrefix(h, "$2"):
		h = "{BLF-CRYPT}" + h
	}
	if !mailHashRe.MatchString(h) || strings.HasPrefix(h, "{PLAIN") || strings.HasPrefix(h, "{CLEAR") {
		return ""
	}
	return h
}

// ImportMailboxes adds mailboxes in one go (one map rebuild, one reload). Mailboxes that
// already exist are left as they are. Returns the addresses that were added.
func (s *EmailService) ImportMailboxes(boxes []ImportedMailbox) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	list, err := s.readEmails()
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, e := range list {
		have[e.Email] = true
	}
	vmail, err := VmailIdentity()
	if err != nil {
		return nil, err
	}
	auth := GetMailAuthService()
	var added []string
	for _, b := range boxes {
		email := strings.ToLower(strings.TrimSpace(b.Email))
		if have[email] || !IsMailAddress(email) {
			continue
		}
		hash := MailHashFor(b.Hash)
		if hash == "" {
			if hash, err = auth.hashPassword(randomAlnum(32)); err != nil {
				return added, err
			}
		}
		local, dom, _ := strings.Cut(email, "@")
		if err := prepareMaildir(vmail, dom, local); err != nil {
			return added, err
		}
		if err := auth.setMailboxHash(email, hash); err != nil {
			return added, err
		}
		have[email] = true
		list = append(list, EmailAccount{
			Email: email, Domain: dom, Username: local, QuotaMB: max(b.QuotaMB, 0), Status: "active",
			WebmailURL: "/webmail", CreatedAt: time.Now().Format("2006-01-02"),
		})
		added = append(added, email)
	}
	if len(added) == 0 {
		return nil, nil
	}
	if err := s.writeEmails(list); err != nil {
		return nil, err
	}
	s.syncPostfixMailboxMaps(list)
	_ = auth.EnsureDovecotConfig()
	_ = auth.EnsurePostfixVirtualConfig()
	return added, nil
}

func prepareMaildir(vmail *TenantIdentity, domain, local string) error {
	base := filepath.Join("/var/vmail", domain)
	if err := os.MkdirAll(base, 0755); err != nil {
		return err
	}
	if err := os.Lchown(base, vmail.UID, vmail.GID); err != nil {
		return err
	}
	return vmail.Do(func() error {
		for _, d := range []string{"cur", "new", "tmp"} {
			if err := os.MkdirAll(filepath.Join(base, local, "Maildir", d), 0700); err != nil {
				return err
			}
		}
		return nil
	})
}

// setMailboxHash stores a ready hash (with its {SCHEME}) for a mailbox.
func (m *MailAuthService) setMailboxHash(email, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	content, err := os.ReadFile(m.passwdFile)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(m.passwdFile), 0755)
	var out []string
	for _, l := range strings.Split(string(content), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, email+":") {
			out = append(out, l)
		}
	}
	out = append(out, email+":"+hash)
	return writeDovecotPasswdFile(m.passwdFile, strings.Join(out, "\n")+"\n")
}

// ImportAliases adds forwarders in one go; the ones that exist are skipped.
func (s *EmailService) ImportAliases(aliases []EmailAlias) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []EmailAlias
	if content, err := os.ReadFile(s.aliasesPath); err == nil {
		_ = json.Unmarshal(content, &list)
	}
	have := map[string]bool{}
	for _, a := range list {
		have[a.Source+" "+a.Destination] = true
	}
	added := 0
	for _, a := range aliases {
		_, dom, _ := strings.Cut(a.Source, "@")
		if have[a.Source+" "+a.Destination] || !mailDomainRe.MatchString(dom) || !IsMailAddress(a.Destination) ||
			(!strings.HasPrefix(a.Source, "@") && !IsMailAddress(a.Source)) {
			continue
		}
		have[a.Source+" "+a.Destination] = true
		a.Domain, a.CreatedAt = dom, time.Now().Format("2006-01-02")
		list = append(list, a)
		added++
	}
	if added > 0 {
		raw, _ := json.MarshalIndent(list, "", "  ")
		if os.WriteFile(s.aliasesPath, raw, 0644) != nil {
			return 0
		}
		s.syncPostfixVirtualAliases()
	}
	return added
}

// ── DNS, cron, FTP, passwords ────────────────────────────────────────────────

// ReplaceZoneRecords stores a whole record set for an existing zone. Records that do not
// pass validation are left out and returned.
func (s *DNSService) ReplaceZoneRecords(domain string, records []DNSRecord) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var good []DNSRecord
	var bad []string
	for _, r := range records {
		if err := ValidateDNSRecord(domain, r); err != nil {
			bad = append(bad, fmt.Sprintf("%s %s: %v", r.Name, r.Type, err))
			continue
		}
		good = append(good, r)
	}
	list, err := s.readZones()
	if err != nil {
		return bad, err
	}
	for i := range list {
		if list[i].Domain != domain {
			continue
		}
		before := list[i].Records
		list[i].Records = good
		list[i].Serial = time.Now().Format("2006010215")
		list[i].UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
		if err := s.syncBindZone(&list[i]); err != nil {
			list[i].Records = before
			_ = s.syncBindZone(&list[i])
			return bad, err
		}
		return bad, s.writeZones(list)
	}
	return bad, fmt.Errorf("zone not found")
}

// ImportedCronNote marks the scheduled jobs an import brought.
const ImportedCronNote = "Imported from CWP"

// ImportCronJobs stores jobs switched off: while the old server is still running, both
// servers would send the same e-mails and run the same payments.
func (c *ClientService) ImportCronJobs(username string, jobs []ClientCronItem) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored := c.readCronJobs()
	have := map[string]bool{}
	mine := 0
	for _, j := range stored {
		if j.Username == username {
			have[j.Schedule+" "+j.Command] = true
			mine++
		}
	}
	added := 0
	for _, j := range jobs {
		schedule, err := NormalizeCronSchedule(j.Schedule)
		cmd := strings.TrimSpace(j.Command)
		if err != nil || ValidateCronCommand(cmd) != nil || have[schedule+" "+cmd] || mine >= maxCronJobs {
			continue
		}
		have[schedule+" "+cmd] = true
		mine++
		added++
		stored = append(stored, ClientCronItem{
			ID: fmt.Sprintf("cron_%d", time.Now().UnixNano()+int64(added)), Username: username, Schedule: schedule, Command: cmd,
			Description: ImportedCronNote, IsEnabled: false, CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
		})
	}
	if added == 0 {
		return 0, nil
	}
	return added, c.writeCronJobs(stored)
}

var (
	ftpNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)
	ftpHashRe = regexp.MustCompile(`^\$[A-Za-z0-9./$=,+]{8,250}$`)
)

// ImportFTPUser recreates an FTP login with its name and password hash. home is absolute and
// inside the account's home. Returns false when the name is already in use.
func (c *ClientService) ImportFTPUser(account, name, hash, home string) (bool, error) {
	if !ftpNameRe.MatchString(name) || !ftpHashRe.MatchString(hash) {
		return false, fmt.Errorf("the name or password format is not supported")
	}
	tenant, err := LookupTenant(account)
	if err != nil {
		return false, err
	}
	home = filepath.Clean(home)
	if home != tenant.Home && !strings.HasPrefix(home, tenant.Home+"/") {
		return false, fmt.Errorf("its folder is outside the account")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if content, err := os.ReadFile(ftpPasswdPath); err == nil {
		for _, l := range strings.Split(string(content), "\n") {
			if strings.HasPrefix(l, name+":") {
				return false, nil
			}
		}
	}
	if err := tenant.Do(func() error { return os.MkdirAll(home, 0755) }); err != nil {
		return false, err
	}
	if err := GetFTPService().CreateSubAccount(name, randomAlnum(32), account, home, 0); err != nil {
		return false, err
	}
	stored := append(c.readFTPUsers(), ClientFTPUser{
		Username: name, OwnerUser: account, HomeDir: home, CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
	})
	if err := c.writeFTPUsers(stored); err != nil {
		return false, err
	}
	return true, GetFTPService().setHash(name, hash)
}

// setHash replaces the stored password hash of an existing FTP login.
func (f *FTPService) setHash(name, hash string) error {
	if !ftpHashRe.MatchString(hash) {
		return fmt.Errorf("unsupported password hash")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	content, err := os.ReadFile(ftpPasswdPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(content), "\n")
	found := false
	for i, l := range lines {
		if parts := strings.SplitN(l, ":", 3); len(parts) == 3 && parts[0] == name {
			lines[i] = name + ":" + hash + ":" + parts[2]
			found = true
		}
	}
	if !found {
		return fmt.Errorf("FTP login %s not found", name)
	}
	tmp := ftpPasswdPath + ".akp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, ftpPasswdPath); err != nil {
		return err
	}
	if out, err := exec.Command("pure-pw", "mkdb").CombinedOutput(); err != nil {
		return fmt.Errorf("pure-pw mkdb failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// ImportAccountPassword makes the account's old Linux password work here for SSH/SFTP, FTP
// and the panel.
func ImportAccountPassword(username, hash string) error {
	if !IsCryptHash(hash) {
		return fmt.Errorf("the old password hash cannot be used")
	}
	if _, err := LookupTenant(username); err != nil {
		return err
	}
	cmd := exec.Command("chpasswd", "-e")
	cmd.Stdin = strings.NewReader(username + ":" + hash + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("chpasswd: %s", strings.TrimSpace(string(out)))
	}
	uas := NewUserAccountService()
	u, err := uas.GetUser(username)
	if err != nil {
		return err
	}
	u.PasswordHash = hash
	if err := uas.SaveUser(*u); err != nil {
		return err
	}
	return GetFTPService().setHash(username, hash)
}

// HostKeyFingerprint renders a pinned "type base64" host key the way ssh prints it.
func HostKeyFingerprint(hostKey string) string { return fingerprint(hostKey) }

// RandomPassword returns an alphanumeric password.
func RandomPassword(n int) string { return randomAlnum(n) }

// tenantFileLimit bounds what ReadTenantFile returns.
const tenantFileLimit = 64 << 10

// ReadTenantFile reads a small file with the account's own rights.
func ReadTenantFile(id *TenantIdentity, path string) (string, error) {
	var out []byte
	err := id.Do(func() error {
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("not a regular file")
		}
		out, err = io.ReadAll(io.LimitReader(f, tenantFileLimit))
		return err
	})
	return string(out), err
}
