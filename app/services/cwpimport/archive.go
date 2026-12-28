package cwpimport

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"goravel/app/services"
)

// CWP does not document how its backup archives are laid out, and it changed between
// versions, so nothing here assumes one layout: the home folder is wherever public_html is,
// dumps are *.sql(.gz) files named after the account, mailboxes are <domain>/<user> folders.

// Backup describes what an archive or folder holds.
type Backup struct {
	Path      string         `json:"path"`
	Username  string         `json:"username"`
	Domains   []string       `json:"domains"` // seen in the mail folders
	Databases []string       `json:"databases"`
	Mailboxes map[string]int `json:"mailboxes"`
	HasFiles  bool           `json:"has_files"`
	Size      int64          `json:"size"`
	Entries   int            `json:"entries"`
	// Complete is false when the look inside stopped early (big archive).
	Complete bool     `json:"complete"`
	Sample   []string `json:"sample,omitempty"` // first names, when nothing was recognised
	Exists   bool     `json:"exists"`
	CanSync  bool     `json:"can_sync"`
	Problem  string   `json:"problem,omitempty"`
	Main     string   `json:"main_domain,omitempty"`

	prefix string // what stands before public_html, e.g. "home/alice/"
}

var errStop = errors.New("stop")

type entryFunc func(name string, hdr *tar.Header, r io.Reader) error

// walkBackup feeds every entry of a .tar, .tar.gz, .tar.zst or folder to fn.
func walkBackup(ctx context.Context, path string, fn entryFunc) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return walkFolder(ctx, path, fn)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return walkTar(ctx, f, fn)
}

func walkTar(ctx context.Context, src io.Reader, fn entryFunc) error {
	r, done, err := decompress(src)
	if err != nil {
		return err
	}
	defer done()
	tr := tar.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("the archive is damaged or not a tar file: %w", err)
		}
		name := strings.TrimLeft(strings.TrimPrefix(hdr.Name, "./"), "/")
		name = strings.TrimSuffix(name, "/")
		if name == "" || name == "." {
			continue
		}
		if err := fn(name, hdr, tr); err != nil {
			if err == errStop {
				return nil
			}
			return err
		}
	}
}

func walkFolder(ctx context.Context, root string, fn entryFunc) error {
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || p == root {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			link, _ = os.Readlink(p)
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return nil // sockets
		}
		rel, _ := filepath.Rel(root, p)
		var r io.Reader = bytes.NewReader(nil)
		if info.Mode().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return nil
			}
			defer f.Close()
			r = f
		}
		return fn(filepath.ToSlash(rel), hdr, r)
	})
	if err == errStop {
		return nil
	}
	return err
}

// decompress detects gzip and zstd by their first bytes; anything else passes through.
func decompress(src io.Reader) (io.Reader, func(), error) {
	br := bufio.NewReaderSize(src, 1<<20)
	magic, _ := br.Peek(4)
	switch {
	case bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		z, err := gzip.NewReader(br)
		if err != nil {
			return nil, nil, err
		}
		return z, func() { z.Close() }, nil
	case bytes.HasPrefix(magic, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		z, err := zstd.NewReader(br)
		if err != nil {
			return nil, nil, err
		}
		return z, z.Close, nil
	}
	return br, func() {}, nil
}

var (
	dumpNameRe    = regexp.MustCompile(`^([A-Za-z0-9_]{1,64})\.sql(\.gz)?$`)
	archiveNameRe = regexp.MustCompile(`^(?:\d{4}-\d{2}-\d{2}_)?([a-z0-9]+)\.(?:tar|tgz|tar\.gz|tar\.zst)$`)
	domainNameRe  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9-]{2,63}$`)
)

// IsDomain accepts plain lower-case host names.
func IsDomain(d string) bool { return len(d) <= 253 && domainNameRe.MatchString(d) }

// dumpIn returns the database a path is a dump of ("" when it is not one). A website may
// ship its own .sql files, so only dumps outside the document root count.
func dumpIn(name, user string) string {
	if strings.Contains("/"+name, "/public_html/") {
		return ""
	}
	m := dumpNameRe.FindStringSubmatch(name[strings.LastIndex(name, "/")+1:])
	if m == nil || (user != "" && !strings.HasPrefix(m[1], user+"_")) {
		return ""
	}
	dir := "/" + strings.ToLower(name[:strings.LastIndex(name, "/")+1])
	for _, d := range []string{"/mysql/", "/mysqldump/", "/databases/", "/database/", "/db/", "/sql/"} {
		if strings.Contains(dir, d) {
			return m[1]
		}
	}
	if dir == "/" {
		return m[1]
	}
	return ""
}

// mailIn splits …/vmail/<domain>/<user>/<rest>.
func mailIn(name string) (domain, user, rest string) {
	if strings.Contains("/"+name, "/public_html/") {
		return
	}
	parts := strings.Split(name, "/")
	for i, p := range parts {
		if (p == "vmail" || p == "mail" || p == "email" || p == "emails") && len(parts) > i+2 &&
			IsDomain(strings.ToLower(parts[i+1])) {
			return strings.ToLower(parts[i+1]), strings.ToLower(parts[i+2]), strings.Join(parts[i+3:], "/")
		}
	}
	return
}

// homePrefix returns what stands before the account's public_html, if name is inside it.
func homePrefix(name string) (string, bool) {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		if i > 5 {
			break
		}
		if p == "public_html" {
			if i == 0 {
				return "", true
			}
			return strings.Join(parts[:i], "/") + "/", true
		}
	}
	return "", false
}

// Inspect looks inside a backup without changing anything.
func Inspect(ctx context.Context, path string, limit time.Duration) (*Backup, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("enter the full path of the backup on this server, e.g. /root/alice.tar.gz")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s was not found on this server", path)
	}
	b := &Backup{Path: path, Size: info.Size(), Mailboxes: map[string]int{}, Domains: []string{}, Databases: []string{}, Complete: true}
	base := strings.ToLower(filepath.Base(path))
	if info.IsDir() {
		b.Size = 0
		b.Username = base
	} else if m := archiveNameRe.FindStringSubmatch(base); m != nil {
		b.Username = m[1]
	}
	deadline := time.Now().Add(limit)
	dbs, boxes := map[string]bool{}, map[string]map[string]bool{}
	err = walkBackup(ctx, path, func(name string, hdr *tar.Header, _ io.Reader) error {
		b.Entries++
		if limit > 0 && time.Now().After(deadline) {
			b.Complete = false
			return errStop
		}
		if len(b.Sample) < 15 {
			b.Sample = append(b.Sample, name)
		}
		if p, ok := homePrefix(name); ok && (!b.HasFiles || len(p) < len(b.prefix)) {
			b.HasFiles, b.prefix = true, p
		}
		if db := dumpIn(name, ""); db != "" {
			dbs[db] = true
		}
		if d, u, _ := mailIn(name); d != "" && (hdr.Typeflag == tar.TypeDir || strings.Count(name, "/") > 2) && services.IsMailAddress(u+"@"+d) {
			if boxes[d] == nil {
				boxes[d] = map[string]bool{}
			}
			boxes[d][u] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p := strings.Split(strings.TrimSuffix(b.prefix, "/"), "/"); services.IsValidNewAccountUsername(p[len(p)-1]) {
		b.Username = p[len(p)-1]
	}
	for d := range dbs {
		if strings.HasPrefix(d, b.Username+"_") {
			b.Databases = append(b.Databases, d)
		}
	}
	for d, u := range boxes {
		b.Domains = append(b.Domains, d)
		b.Mailboxes[d] = len(u)
	}
	sort.Strings(b.Databases)
	sort.Strings(b.Domains)
	if b.HasFiles || len(b.Databases) > 0 || len(b.Domains) > 0 {
		b.Sample = nil
	}
	b.Exists, b.CanSync, b.Problem, b.Main = accountState(b.Username)
	return b, nil
}

// accountState tells whether an account can be imported under this name.
func accountState(username string) (exists, canSync bool, problem, mainDomain string) {
	if !services.IsValidNewAccountUsername(username) {
		return false, false, "this panel needs 3-16 lowercase letters or digits, starting with a letter", ""
	}
	u, err := services.NewUserAccountService().GetUser(username)
	if err != nil || u == nil {
		return false, false, "", ""
	}
	if st := loadState(username); st != nil {
		return true, true, "", u.MainDomain
	}
	return true, false, "an account with this name already exists here", u.MainDomain
}
