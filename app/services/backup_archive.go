package services

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"

	"golang.org/x/sys/unix"

	"goravel/app/models"
	"goravel/app/paths"
)

// BackupManifest is manifest.json inside every archive.
type BackupManifest struct {
	Format    int            `json:"format"`
	Account   string         `json:"account"`
	Kind      string         `json:"kind"`
	CreatedAt string         `json:"created_at"`
	Host      string         `json:"host"`
	Job       string         `json:"job"`
	Contents  BackupContents `json:"contents"`
	Domains   []string       `json:"domains"`
	Databases []string       `json:"databases"`
	Files     int            `json:"files"`
	Bytes     int64          `json:"bytes"`
	Warnings  []string       `json:"warnings,omitempty"`
}

type archiveWriter struct {
	f        *os.File
	zw       *zstd.Encoder
	tw       *tar.Writer
	files    int
	bytes    int64
	warnings []string
}

func zstdLevel(c string) zstd.EncoderLevel {
	switch c {
	case "small":
		return zstd.SpeedBetterCompression
	case "balanced":
		return zstd.SpeedDefault
	}
	return zstd.SpeedFastest
}

func newArchiveWriter(path, compression string) (*archiveWriter, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return nil, err
	}
	threads := runtime.NumCPU() / 2
	if threads < 1 {
		threads = 1
	}
	zw, err := zstd.NewWriter(f, zstd.WithEncoderLevel(zstdLevel(compression)), zstd.WithEncoderConcurrency(threads))
	if err != nil {
		f.Close()
		return nil, err
	}
	return &archiveWriter{f: f, zw: zw, tw: tar.NewWriter(zw)}, nil
}

func (w *archiveWriter) Close() error {
	err1 := w.tw.Close()
	err2 := w.zw.Close()
	err3 := w.f.Close()
	for _, e := range []error{err1, err2, err3} {
		if e != nil {
			return e
		}
	}
	return nil
}

func (w *archiveWriter) warn(format string, a ...any) {
	if len(w.warnings) < 200 {
		w.warnings = append(w.warnings, fmt.Sprintf(format, a...))
	}
}

func (w *archiveWriter) addBytes(name string, data []byte) error {
	hdr := &tar.Header{Name: name, Mode: 0600, Size: int64(len(data)), ModTime: time.Now(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := w.tw.Write(data)
	return err
}

// addPath stores one filesystem entry under name. Symlinks are stored as links (never
// followed); sockets, devices and FIFOs are skipped.
func (w *archiveWriter) addPath(name, full string, info fs.FileInfo) error {
	mode := info.Mode()
	var link string
	switch {
	case mode.IsRegular(), mode.IsDir():
	case mode&fs.ModeSymlink != 0:
		l, err := os.Readlink(full)
		if err != nil {
			return nil
		}
		link = l
	default:
		return nil
	}
	hdr, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return nil
	}
	hdr.Name = name
	if mode.IsDir() {
		hdr.Name += "/"
	}
	hdr.Format = tar.FormatPAX
	hdr.Uname, hdr.Gname = "", ""
	if !mode.IsRegular() {
		return w.tw.WriteHeader(hdr)
	}
	// A file, or a folder on the way to it, swapped for a link after the walk is skipped.
	f, opened, err := openRegularNoLinks(full)
	if err == nil && !os.SameFile(info, opened) {
		f.Close()
		err = fmt.Errorf("replaced while being backed up")
	}
	if err != nil {
		w.warn("skipped %s: %v", name, err)
		return nil
	}
	defer f.Close()
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	n, err := io.CopyN(w.tw, f, hdr.Size)
	if err != nil && err != io.EOF {
		return err
	}
	if n < hdr.Size {
		// The file shrank while being read: pad so the archive stays valid.
		w.warn("%s changed while being backed up", name)
		if _, err := io.CopyN(w.tw, zeroReader{}, hdr.Size-n); err != nil {
			return err
		}
	}
	w.files++
	w.bytes += hdr.Size
	return nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

// addTree walks root (without following symlinks) and stores entries as prefix/<rel>.
func (w *archiveWriter) addTree(prefix, root string, skip func(rel string, d fs.DirEntry) bool) error {
	info, err := os.Lstat(root)
	if err != nil {
		return nil
	}
	if !info.IsDir() {
		return w.addPath(prefix, root, info)
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			w.warn("%s: %v", p, err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if skip != nil && skip(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		return w.addPath(prefix+"/"+rel, p, fi)
	})
}

// addFileFrom stores a temp file (e.g. a SQL dump) under name.
func (w *archiveWriter) addFileFrom(name, tmp string) error {
	info, err := os.Stat(tmp)
	if err != nil {
		return err
	}
	f, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := &tar.Header{Name: name, Mode: 0600, Size: info.Size(), ModTime: time.Now(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(w.tw, f)
	w.bytes += info.Size()
	return err
}

// ── what goes in ─────────────────────────────────────────────────────────────

var cacheDirNames = map[string]bool{".cache": true, ".npm": true, ".composer": false}

// cacheSkip leaves out caches, temp files, logs and the account's own backup folder.
func cacheSkip(rel string, d fs.DirEntry) bool {
	if !d.IsDir() {
		return false
	}
	base := d.Name()
	if cacheDirNames[base] {
		return true
	}
	switch rel {
	case "tmp", "logs", "backups", ".trash":
		return true
	}
	for _, suffix := range []string{"/wp-content/cache", "/storage/framework/cache", "/storage/framework/views", "/var/cache", "/bootstrap/cache"} {
		if strings.HasSuffix("/"+rel, suffix) {
			return true
		}
	}
	return false
}

func excludeMatcher(patterns []string) func(rel string) bool {
	return func(rel string) bool {
		base := filepath.Base(rel)
		for _, p := range patterns {
			p = strings.Trim(p, "/")
			if ok, _ := filepath.Match(p, rel); ok {
				return true
			}
			if ok, _ := filepath.Match(p, base); ok {
				return true
			}
			if strings.HasPrefix(rel, p+"/") {
				return true
			}
		}
		return false
	}
}

// AccountDatabases lists the MariaDB databases that belong to an account.
func AccountDatabases(username string) []string {
	if !IsValidMySQLIdent(username) {
		return nil
	}
	prefix := strings.ReplaceAll(username, "_", `\\_`) + `\\_%`
	dbs, _ := mysqlRootQuery(fmt.Sprintf("SELECT schema_name FROM information_schema.schemata WHERE schema_name LIKE '%s'", prefix))
	var out []string
	for _, db := range dbs {
		if IsValidMySQLIdent(db) && strings.HasPrefix(db, username+"_") {
			out = append(out, db)
		}
	}
	sort.Strings(out)
	return out
}

// accountDomains lists the domains an account owns (sites table + main domain).
func accountDomains(username string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(d string) {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && !seen[d] && !strings.ContainsAny(d, "/\\") {
			seen[d] = true
			out = append(out, d)
		}
	}
	if acc, err := NewUserAccountService().GetUser(username); err == nil && acc != nil {
		add(acc.MainDomain)
	}
	if o := panelOrm(); o != nil {
		var rows []models.Website
		if o.Query().Where("owner_username = ?", username).Find(&rows) == nil {
			for _, r := range rows {
				add(r.Domain)
			}
		}
	}
	sort.Strings(out)
	return out
}

// lowPriority wraps a command with nice/ionice when available, so dumps do not starve sites.
func lowPriority(name string, args ...string) *exec.Cmd {
	full := append([]string{name}, args...)
	if _, err := exec.LookPath("ionice"); err == nil {
		full = append([]string{"ionice", "-c2", "-n7"}, full...)
	}
	if _, err := exec.LookPath("nice"); err == nil {
		full = append([]string{"nice", "-n", "10"}, full...)
	}
	return exec.Command(full[0], full[1:]...)
}

// dumpDatabase writes a consistent dump without locking InnoDB tables.
func dumpDatabase(db, dst string) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	args := []string{"--single-transaction", "--quick", "--skip-lock-tables", "--routines", "--triggers",
		"--events", "--hex-blob", "--default-character-set=utf8mb4", "--no-tablespaces"}
	rootPass := ""
	if b, err := os.ReadFile(filepath.Join(paths.EtcAKpanelSecrets, "mysql_root")); err == nil {
		rootPass = strings.TrimSpace(string(b))
	}
	run := func(conn []string) error {
		_, _ = out.Seek(0, 0)
		_ = out.Truncate(0)
		cmd := lowPriority("mysqldump", append(append(conn, args...), db)...)
		if rootPass != "" && conn[0] != "--protocol=socket" {
			cmd = WithMySQLPassword(cmd, rootPass)
		}
		cmd.Stdout = out
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("mysqldump %s: %v %s", db, err, lastLines(stderr.String(), 2))
		}
		return nil
	}
	if rootPass != "" {
		if err := run([]string{"-u", "root", "-h", "127.0.0.1"}); err == nil {
			return nil
		}
	}
	return run([]string{"--protocol=socket", "-u", "root"})
}

// buildAccountArchive writes one account's archive to dst and returns its manifest.
func buildAccountArchive(account string, job BackupJob, dst string, logf func(string)) (*BackupManifest, error) {
	home := paths.UserHome(account)
	if acc, err := NewUserAccountService().GetUser(account); err == nil && acc != nil && strings.TrimSpace(acc.HomeDir) != "" {
		home = acc.HomeDir
	}
	w, err := newArchiveWriter(dst, job.Compression)
	if err != nil {
		return nil, err
	}
	m := &BackupManifest{
		Format: 1, Account: account, Kind: "accounts", CreatedAt: time.Now().Format(time.RFC3339),
		Host: panelHostname(), Job: job.Name, Contents: job.Contents, Domains: accountDomains(account),
	}
	c := job.Contents
	fail := func(err error) (*BackupManifest, error) {
		w.Close()
		_ = os.Remove(dst)
		return nil, err
	}

	if c.Files {
		logf(account + ": files")
		exclude := excludeMatcher(c.ExcludePatterns)
		skip := func(rel string, d fs.DirEntry) bool {
			if exclude(rel) {
				return true
			}
			return c.SkipCaches && cacheSkip(rel, d)
		}
		roots := c.IncludePaths
		if len(roots) == 0 {
			roots = []string{""}
		}
		for _, r := range roots {
			src := filepath.Join(home, filepath.FromSlash(r))
			prefix := strings.TrimSuffix("files/"+r, "/")
			if r != "" {
				// The archive is the account's to download: a link in the path would put
				// files root can read into it.
				if d, err := openBeneath(home, r, unix.O_PATH, 0); err != nil {
					w.warn("skipped %s: %v", r, err)
					continue
				} else {
					d.Close()
				}
				// Parent folders first so a restore recreates them with the right modes.
				if err := w.addTree(prefix, src, func(rel string, d fs.DirEntry) bool { return skip(r+"/"+rel, d) }); err != nil {
					return fail(err)
				}
				continue
			}
			if err := w.addTree("files", home, skip); err != nil {
				return fail(err)
			}
		}
	}

	if c.Databases {
		dbs := AccountDatabases(account)
		if len(c.DatabaseNames) > 0 {
			var picked []string
			for _, d := range dbs {
				if contains(c.DatabaseNames, d) {
					picked = append(picked, d)
				}
			}
			dbs = picked
		}
		_ = os.MkdirAll(backupStagingDir, 0700)
		for _, db := range dbs {
			logf(account + ": database " + db)
			tmp := filepath.Join(backupStagingDir, fmt.Sprintf(".%s-%s.sql", db, randomAlnum(6)))
			err := dumpDatabase(db, tmp)
			if err == nil {
				err = w.addFileFrom("databases/"+db+".sql", tmp)
			}
			_ = os.Remove(tmp)
			if err != nil {
				return fail(err)
			}
			m.Databases = append(m.Databases, db)
		}
	}

	if c.Email {
		logf(account + ": mailboxes")
		for _, d := range m.Domains {
			if err := w.addTree("email/"+d, filepath.Join("/var/vmail", d), nil); err != nil {
				return fail(err)
			}
		}
	}

	if c.Config {
		logf(account + ": configuration")
		if acc, err := NewUserAccountService().GetUser(account); err == nil && acc != nil {
			b, _ := json.Marshal(acc)
			var mm map[string]any
			_ = json.Unmarshal(b, &mm)
			for k := range mm {
				if strings.Contains(strings.ToLower(k), "pass") {
					delete(mm, k)
				}
			}
			b, _ = json.MarshalIndent(mm, "", "  ")
			_ = w.addBytes("config/account.json", b)
		}
		if o := panelOrm(); o != nil {
			var rows []models.Website
			if o.Query().Where("owner_username = ?", account).Find(&rows) == nil {
				b, _ := json.MarshalIndent(rows, "", "  ")
				_ = w.addBytes("config/websites.json", b)
			}
		}
		for _, d := range m.Domains {
			if b, err := os.ReadFile(filepath.Join(paths.BINDZonesDir, "db."+d)); err == nil {
				_ = w.addBytes("config/dns/db."+d, b)
			}
			_ = w.addTree("config/ssl/"+d, filepath.Join(paths.EtcAKpanel, "ssl", d), nil)
		}
		if b, err := os.ReadFile(filepath.Join(cronDir, "akpanel-"+account)); err == nil {
			_ = w.addBytes("config/crontab", b)
		}
		var ftp []ClientFTPUser
		for _, u := range GetClientService().readFTPUsers() {
			if u.OwnerUser == account {
				ftp = append(ftp, u)
			}
		}
		b, _ := json.MarshalIndent(ftp, "", "  ")
		_ = w.addBytes("config/ftp_users.json", b)
	}

	m.Files, m.Bytes, m.Warnings = w.files, w.bytes, w.warnings
	mb, _ := json.MarshalIndent(m, "", "  ")
	if err := w.addBytes("manifest.json", mb); err != nil {
		return fail(err)
	}
	if err := w.Close(); err != nil {
		_ = os.Remove(dst)
		return nil, err
	}
	return m, nil
}

// panelBackupPaths is what a "panel" job stores: the panel's own state and server config.
var panelBackupPaths = []string{
	"/etc/akpanel", "/var/lib/akpanel/backups/archives.json", "/etc/nginx", "/etc/apache2",
	"/etc/bind", "/etc/php", "/etc/postfix", "/etc/dovecot", "/etc/pure-ftpd", "/etc/cron.d",
	"/etc/roundcube", "/etc/phpmyadmin",
}

func buildPanelArchive(job BackupJob, dst string, logf func(string)) (*BackupManifest, error) {
	w, err := newArchiveWriter(dst, job.Compression)
	if err != nil {
		return nil, err
	}
	m := &BackupManifest{Format: 1, Account: "_panel", Kind: "panel", CreatedAt: time.Now().Format(time.RFC3339), Host: panelHostname(), Job: job.Name}
	for _, p := range panelBackupPaths {
		logf("panel: " + p)
		if err := w.addTree("panel"+p, p, nil); err != nil {
			w.Close()
			_ = os.Remove(dst)
			return nil, err
		}
	}
	tmp := filepath.Join(backupStagingDir, ".panel-db-"+randomAlnum(6)+".sql")
	if err := dumpDatabase("akpanel", tmp); err == nil {
		_ = w.addFileFrom("databases/akpanel.sql", tmp)
		m.Databases = []string{"akpanel"}
	} else {
		w.warn("panel database: %v", err)
	}
	_ = os.Remove(tmp)
	m.Files, m.Bytes, m.Warnings = w.files, w.bytes, w.warnings
	mb, _ := json.MarshalIndent(m, "", "  ")
	_ = w.addBytes("manifest.json", mb)
	if err := w.Close(); err != nil {
		_ = os.Remove(dst)
		return nil, err
	}
	return m, nil
}

// ── restore ──────────────────────────────────────────────────────────────────

// BackupRestoreRequest says what to bring back from an archive.
type BackupRestoreRequest struct {
	ArchiveID string `json:"archive_id"`
	Files     bool   `json:"files"`
	// FilesPath restores one folder or file only (home-relative; "" = everything).
	FilesPath string `json:"files_path"`
	// Overwrite replaces existing files; otherwise existing files are kept.
	Overwrite bool     `json:"overwrite"`
	Databases []string `json:"databases"` // names to restore (empty = none)
	Email     bool     `json:"email"`
}

type restoreStats struct {
	files, skipped, dbs, mails int
}

// restoreArchive streams the archive once and applies the selected parts.
func restoreArchive(src io.Reader, account string, req BackupRestoreRequest, logf func(string)) (restoreStats, error) {
	var st restoreStats
	zr, err := zstd.NewReader(src, zstd.WithDecoderConcurrency(0))
	if err != nil {
		return st, err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)

	tenant, err := LookupTenant(account)
	if err != nil && req.Files {
		return st, err
	}
	home := paths.UserHome(account)
	domains := map[string]bool{}
	for _, d := range accountDomains(account) {
		domains[d] = true
	}
	wantPath := strings.Trim(filepath.ToSlash(filepath.Clean("/"+req.FilesPath)), "/")
	var vmail *TenantIdentity
	if req.Email {
		if u, err := user.Lookup("vmail"); err == nil {
			uid, _ := strconv.Atoi(u.Uid)
			gid, _ := strconv.Atoi(u.Gid)
			vmail = &TenantIdentity{Username: "vmail", UID: uid, GID: gid, Home: "/var/vmail"}
		}
	}

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return st, fmt.Errorf("archive is damaged: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		switch {
		case req.Files && strings.HasPrefix(name, "files/"):
			rel := strings.Trim(strings.TrimPrefix(name, "files/"), "/")
			if rel == "" || strings.Contains(rel, "..") {
				continue
			}
			if wantPath != "" && rel != wantPath && !strings.HasPrefix(rel, wantPath+"/") {
				continue
			}
			wrote, err := restoreEntry(tenant, home, rel, hdr, tr, req.Overwrite)
			if err != nil {
				logf(fmt.Sprintf("%s: %v", rel, err))
				continue
			}
			if wrote {
				st.files++
			} else {
				st.skipped++
			}
		case strings.HasPrefix(name, "databases/") && strings.HasSuffix(name, ".sql"):
			db := strings.TrimSuffix(strings.TrimPrefix(name, "databases/"), ".sql")
			if !contains(req.Databases, db) {
				continue
			}
			if !IsValidMySQLIdent(db) || !strings.HasPrefix(db, account+"_") {
				logf("skipped database " + db + ": it does not belong to " + account)
				continue
			}
			logf("restoring database " + db)
			if err := restoreDatabase(account, db, tr); err != nil {
				return st, err
			}
			st.dbs++
		case req.Email && vmail != nil && strings.HasPrefix(name, "email/"):
			rest := strings.Trim(strings.TrimPrefix(name, "email/"), "/")
			parts := strings.SplitN(rest, "/", 2)
			if len(parts) < 2 || !domains[parts[0]] || strings.Contains(rest, "..") {
				continue
			}
			if hdr.Typeflag == tar.TypeSymlink {
				continue // all mailboxes share one Linux user: a link could reach another account's mail
			}
			if wrote, err := restoreEntry(vmail, filepath.Join("/var/vmail", parts[0]), parts[1], hdr, tr, req.Overwrite); err == nil && wrote {
				st.mails++
			}
		}
	}
	return st, nil
}

// restoreEntry recreates one entry under root with the given identity's filesystem rights:
// the kernel refuses anything the account could not do itself (symlinks planted in the home
// cannot redirect the restore). Returns false when an existing file was kept.
func restoreEntry(id *TenantIdentity, root, rel string, hdr *tar.Header, r io.Reader, overwrite bool) (bool, error) {
	target := filepath.Join(root, filepath.FromSlash(rel))
	if !strings.HasPrefix(target, filepath.Clean(root)+string(os.PathSeparator)) {
		return false, fmt.Errorf("outside the destination")
	}
	mode := os.FileMode(hdr.Mode).Perm() // no setuid/setgid/sticky from archives
	wrote := false
	err := id.Do(func() error {
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			wrote = true
			return os.Chmod(target, mode|0700)
		case tar.TypeSymlink:
			if _, err := os.Lstat(target); err == nil {
				if !overwrite {
					return nil
				}
				if err := os.Remove(target); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			wrote = true
			return os.Symlink(hdr.Linkname, target)
		case tar.TypeReg:
			if info, err := os.Lstat(target); err == nil {
				if !overwrite {
					return nil
				}
				if info.Mode()&fs.ModeSymlink != 0 || info.IsDir() {
					if err := os.RemoveAll(target); err != nil {
						return err
					}
				}
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, r); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			_ = os.Chmod(target, mode)
			_ = os.Chtimes(target, hdr.ModTime, hdr.ModTime)
			wrote = true
		}
		return nil
	})
	return wrote, err
}

// restoreDatabase recreates db (if needed), grants it to the account's MariaDB user and
// loads the dump into it.
func restoreDatabase(account, db string, sql io.Reader) error {
	_ = ExecMySQL(fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", db))
	for _, host := range []string{"localhost", "127.0.0.1"} {
		if rows, _ := mysqlRootQuery(fmt.Sprintf("SELECT 1 FROM mysql.user WHERE User='%s' AND Host='%s'", MySQLEscape(account), host)); len(rows) > 0 {
			_ = ExecMySQL(fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s';", db, MySQLEscape(account), host))
		}
	}
	// Loaded as the account, not as root: table and column names in a dump are the account's
	// own text, and a crafted one can carry SQL or client commands.
	if err := ImportDatabase(context.Background(), account, db, "", "", sql); err != nil {
		return fmt.Errorf("loading %s failed: %w", db, err)
	}
	return nil
}

// readArchiveManifest reads manifest.json (stored last, so this streams the archive).
func readArchiveManifest(src io.Reader) (*BackupManifest, error) {
	zr, err := zstd.NewReader(src)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return nil, fmt.Errorf("manifest not found: %w", err)
		}
		if hdr.Name == "manifest.json" {
			var m BackupManifest
			if err := json.NewDecoder(tr).Decode(&m); err != nil {
				return nil, err
			}
			return &m, nil
		}
	}
}
