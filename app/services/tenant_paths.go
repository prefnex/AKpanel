package services

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"

	"goravel/app/paths"
)

// Root working inside a home directory. The account owns every folder there and can swap any
// of them for a symlink at any moment, so root never resolves such a path by name: work is
// either done as the account (TenantIdentity.Do) or through descriptors opened with
// RESOLVE_NO_SYMLINKS, which the kernel refuses when any component is a link.

// openBeneath opens rel under base. base itself is trusted; no component of rel may be a
// symlink or leave base.
func openBeneath(base, rel string, flags int, perm os.FileMode) (*os.File, error) {
	dir, err := unix.Open(base, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: base, Err: err}
	}
	defer unix.Close(dir)
	rel = strings.Trim(filepath.Clean("/"+rel), "/")
	if rel == "" {
		rel = "."
	}
	how := unix.OpenHow{Flags: uint64(flags | unix.O_CLOEXEC), Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS}
	if flags&(unix.O_CREAT|unix.O_TMPFILE) != 0 {
		how.Mode = uint64(perm.Perm())
	}
	for try := 0; ; try++ {
		fd, err := unix.Openat2(dir, rel, &how)
		if (errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR)) && try < 20 {
			continue
		}
		if err != nil {
			return nil, &os.PathError{Op: "open", Path: filepath.Join(base, rel), Err: err}
		}
		return os.NewFile(uintptr(fd), filepath.Join(base, rel)), nil
	}
}

// accountBase splits a path inside a home into that home and the rest; paths elsewhere get
// their own folder as base (only the last component is then checked).
func accountBase(p string) (base, rel string) {
	p = filepath.Clean(p)
	if acc := linuxAccountFromPath(p); acc != "" {
		return paths.UserHome(acc), strings.Trim(strings.TrimPrefix(p, paths.UserHome(acc)), "/")
	}
	return filepath.Dir(p), filepath.Base(p)
}

// openRegularNoLinks opens an existing regular file for reading without following a link.
func openRegularNoLinks(p string) (*os.File, os.FileInfo, error) {
	base, rel := accountBase(p)
	f, err := openBeneath(base, rel, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("%s is not a regular file", p)
	}
	return f, fi, nil
}

// readAccountFile reads a small file from a home without following a link.
func readAccountFile(p string, max int64) ([]byte, error) {
	f, _, err := openRegularNoLinks(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max))
}

// chownTree hands rel under home (and everything in it) to uid:gid without following links.
// Modes stay as they are.
func chownTree(home, rel string, uid, gid int) error {
	f, err := openBeneath(home, rel, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chown(uid, gid); err != nil {
		return err
	}
	return chownDirContents(int(f.Fd()), uid, gid, 0)
}

func chownDirContents(dirfd, uid, gid, depth int) error {
	return eachDirEntry(dirfd, func(fd int, name string) {
		var st unix.Stat_t
		if unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			return
		}
		if int(st.Uid) != uid || int(st.Gid) != gid {
			_ = unix.Fchownat(fd, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR || depth >= maxFixDepth {
			return
		}
		sub, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return
		}
		_ = chownDirContents(sub, uid, gid, depth+1)
		unix.Close(sub)
	})
}

// SecureHome closes a home directory to other accounts: the owner has full access and the
// web server passes through as a member of the account's group. Other accounts must not get
// in, or they could read any site file by its path.
func SecureHome(username string) error {
	home := paths.UserHome(username)
	if _, err := LookupTenant(username); err != nil {
		return err
	}
	_ = exec.Command("usermod", "-aG", username, "www-data").Run()
	_ = exec.Command("setfacl", "-m", "u:www-data:--x", home).Run()
	// After setfacl: chmod's group bits are the ACL mask, so www-data keeps its --x.
	return os.Chmod(home, 0710)
}

// SecureAllHomes applies SecureHome to every account; returns how many homes were open.
func SecureAllHomes() int {
	n := 0
	for _, u := range NewUserAccountService().ListUsersNoRefresh() {
		fi, err := os.Stat(paths.UserHome(u.Username))
		if err != nil || fi.Mode().Perm()&0007 == 0 {
			continue
		}
		if SecureHome(u.Username) == nil {
			n++
		}
	}
	return n
}

// PrepareDocroot creates a site's document root with a starter page when it is empty. In a
// home this runs as the account; elsewhere (root's own sites) the tree goes to www-data.
// Returns true when the folder is new.
func PrepareDocroot(root, domainName, owner string, fixOwner bool) (bool, error) {
	root = filepath.Clean(root)
	if !safeConfigPath(root) {
		return false, fmt.Errorf("%q cannot be a document root", root)
	}
	created := false
	build := func() error {
		if _, err := os.Stat(root); os.IsNotExist(err) {
			if err := os.MkdirAll(root, 0755); err != nil {
				return fmt.Errorf("failed to create document root: %w", err)
			}
			created = true
		}
		if _, err := os.Stat(filepath.Join(root, "index.html")); os.IsNotExist(err) {
			_ = WriteWelcomeIndex(filepath.Join(root, "index.php"), domainName, owner)
		}
		return nil
	}
	acc := linuxAccountFromPath(root)
	if acc == "" {
		if err := build(); err != nil {
			return false, err
		}
		if fixOwner {
			_ = exec.Command("chown", "-R", "-h", "-P", "--", "www-data:www-data", filepath.Dir(root)).Run()
		}
		return created, nil
	}
	t, err := LookupTenant(acc)
	if err != nil {
		return false, err
	}
	if fixOwner {
		// Folders an older release left owned by root would refuse the account.
		if _, rel := accountBase(root); rel != "" {
			_ = chownTree(paths.UserHome(acc), rel, t.UID, t.GID)
		}
	}
	err = t.Do(build)
	return created, err
}

// RemoveDocroot deletes a document root PrepareDocroot created.
func RemoveDocroot(root string) error {
	acc := linuxAccountFromPath(root)
	if acc == "" {
		return os.RemoveAll(root)
	}
	t, err := LookupTenant(acc)
	if err != nil {
		return err
	}
	return t.Do(func() error { return os.RemoveAll(root) })
}

// PrepareHomeLayout gives the home to its account and creates the standard folders and the
// main site's document root, all as the account.
func PrepareHomeLayout(username, docroot string) error {
	t, err := LookupTenant(username)
	if err != nil {
		return err
	}
	home := paths.UserHome(username)
	if err := ChrootHome(username); err != nil {
		return err
	}
	if docroot != "" && !strings.HasPrefix(filepath.Clean(docroot), home+"/") {
		return fmt.Errorf("the document root must be inside %s", home)
	}
	err = t.Do(func() error {
		for _, d := range []string{"logs", "ssl", "backups", "tmp", "mail", "domains"} {
			_ = os.MkdirAll(filepath.Join(home, d), 0755)
		}
		if docroot != "" {
			return os.MkdirAll(docroot, 0755)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// As the account: setfacl follows a link given on its command line.
	acl := func(args ...string) { _ = t.Command("setfacl", args...).Run() }
	acl("-R", "-P", "-m", "u:www-data:r-X", home+"/domains")
	acl("-R", "-P", "-d", "-m", "u:www-data:r-X", home+"/domains")
	return nil
}

// ── Values that end up in web server configuration ───────────────────────────

var configHostRe = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9._-]*[A-Za-z0-9_])?$`)

func safeConfigHost(h string) bool {
	return len(h) <= 253 && configHostRe.MatchString(h) && !strings.Contains(h, "..")
}

// safeConfigPath accepts absolute, clean paths that nginx and Apache read as one plain word.
func safeConfigPath(p string) bool {
	if !strings.HasPrefix(p, "/") || filepath.Clean(p) != p || p == "/" {
		return false
	}
	for _, r := range p {
		if r <= ' ' || r == 0x7f || strings.ContainsRune(";{}\"'`\\$#%<>*?[]|", r) {
			return false
		}
	}
	return true
}

// errUnsafeSite marks a site whose stored name or folder must not reach a config file.
var errUnsafeSite = errors.New("unsafe site definition")

func checkSiteConfigValues(domainName, root, siteType string) error {
	if !safeConfigHost(domainName) {
		return fmt.Errorf("%w: domain %q", errUnsafeSite, domainName)
	}
	if siteType != "proxy" && !safeConfigPath(strings.TrimRight(root, "/")) {
		return fmt.Errorf("%w: document root %q", errUnsafeSite, root)
	}
	return nil
}
