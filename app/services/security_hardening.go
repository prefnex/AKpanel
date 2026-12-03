package services

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Panel data must never be readable by hosting accounts: they have shells and cron, and
// files such as dns_settings.json (Cloudflare token), dns_cluster.json, every account's
// forwarders, auto-replies and DNS zones, and the panel's own database and logs used to be
// world-readable. HardenPanelFiles closes them; it runs at boot and every hour, since many
// writers still create files with 0644.

// panelPrivateTrees are made root-only: directories 0700 (or 0711 where a service needs
// to pass through), files 0600.
var panelPrivateTrees = []struct {
	path     string
	dirMode  os.FileMode
	recurse  bool
	keepRead map[string]bool // relative paths left as they are (read by other services)
}{
	{"/etc/akpanel", 0711, true, map[string]bool{
		"php-cli": true, // the account's jailed CLI reads its own entry
		"redis":   true, // account Redis configs: root:<account> 0640
		"fpm":     true, // read by the FPM masters (root)
		"ssl":     true, // certificates; private keys are already 0600
		// Suspension flags: nginx/apache (www-data) test for them on every request.
		"account-flags": true,
	}},
	{"/var/lib/akpanel", 0711, true, map[string]bool{
		"pma-sso": true, "adminer-sso": true, "webmail-sso": true, // root:www-data 0770
	}},
	{"/var/log/akpanel", 0700, true, nil},
	{"/opt/akpanel/storage", 0700, true, nil},
}

var hardenMu sync.Mutex

// HardenPanelFiles applies the permissions above. Certificates' private keys stay 0600;
// public certificate files may stay readable.
func HardenPanelFiles() int {
	hardenMu.Lock()
	defer hardenMu.Unlock()
	fixed := 0
	for _, tree := range panelPrivateTrees {
		info, err := os.Lstat(tree.path)
		if err != nil || !info.IsDir() {
			continue
		}
		if info.Mode().Perm() != tree.dirMode {
			_ = os.Chmod(tree.path, tree.dirMode)
			fixed++
		}
		_ = filepath.WalkDir(tree.path, func(p string, d fs.DirEntry, err error) error {
			if err != nil || p == tree.path {
				return nil
			}
			rel, _ := filepath.Rel(tree.path, p)
			top := strings.Split(rel, string(os.PathSeparator))[0]
			if tree.keepRead[top] {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			mode := fi.Mode().Perm()
			if d.IsDir() {
				if mode&0077 != 0 {
					_ = os.Chmod(p, 0700)
					fixed++
				}
				if !tree.recurse {
					return filepath.SkipDir
				}
				return nil
			}
			if mode&0077 != 0 {
				// Keep the owner's execute bit (scripts), drop group/other access.
				_ = os.Chmod(p, mode&0700|0600)
				fixed++
			}
			return nil
		})
	}
	return fixed
}

var hardenOnce sync.Once

// StartPermissionGuard re-applies HardenPanelFiles every hour.
func StartPermissionGuard() {
	hardenOnce.Do(func() {
		go func() {
			for {
				time.Sleep(time.Hour)
				HardenPanelFiles()
			}
		}()
	})
}
