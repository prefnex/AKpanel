package services

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"goravel/app/paths"
	"goravel/app/services/tasks"
)

// "Fix account issues": the common repairs after uploading a site from another host —
// ownership and permissions, Options FollowSymLinks (refused by the server, a 500 error)
// and AddHandler/SetHandler lines that map PHP to a handler this server does not have.

// AccountFixOptions selects the repairs to run.
type AccountFixOptions struct {
	Permissions   bool `json:"permissions"`    // owner user:user, folders 755, files 644
	ProtectPHP    bool `json:"protect_php"`    // .php files 640 (only the account can read them)
	SymLinks      bool `json:"symlinks"`       // FollowSymLinks → SymLinksIfOwnerMatch in .htaccess
	RemoveHandler bool `json:"remove_handler"` // drop PHP AddHandler/SetHandler lines from .htaccess
}

var (
	followSymLinksRe = regexp.MustCompile(`(?i)\bFollowSymLinks\b`)
	phpHandlerLineRe = regexp.MustCompile(`(?im)^[ \t]*(AddHandler|SetHandler|AddType)\b[^\n]*(php|x-httpd)[^\n]*\n?`)
)

// skipFixDir lists folders of the home the fixer never touches.
func skipFixDir(home, p string) bool {
	rel, _ := filepath.Rel(home, p)
	switch strings.Split(rel, string(os.PathSeparator))[0] {
	case ".ssh", "mail", ".akpanel", ".cache", ".config", ".local", ".npm", ".nvm":
		return true
	}
	return false
}

// StartAccountFix runs the selected repairs on the account's home in the background.
func (c *ClientService) StartAccountFix(username string, opt AccountFixOptions) (string, error) {
	if !opt.Permissions && !opt.SymLinks && !opt.RemoveHandler {
		return "", fmt.Errorf("select at least one repair")
	}
	tenant, err := LookupTenant(username)
	if err != nil {
		return "", err
	}
	task, err := tasks.GetRegistry().Create("account_fix", username+":fix", "Fix account issues")
	if err != nil {
		return "", err
	}
	go func() {
		reg := tasks.GetRegistry()
		home := paths.UserHome(username)
		if opt.Permissions {
			_ = reg.UpdateProgress(task.ID, "Ownership", 10, "Giving every file back to "+username)
			// Root is needed to reclaim files owned by others; the walk never follows a
			// symlink out of the home.
			if err := fixTreeOwnership(home, home, tenant.UID, tenant.GID); err != nil {
				_ = reg.Fail(task.ID, err.Error(), "")
				return
			}
			_ = os.Chmod(home, 0711)
		}
		var dirs, files, php, htaccess, symlinks, handlers int
		_ = reg.UpdateProgress(task.ID, "Scan", 40, "Checking files")
		// Permissions and .htaccess edits run as the account itself.
		err := tenant.Do(func() error {
			return filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
				if err != nil || p == home {
					return nil
				}
				if d.Type()&fs.ModeSymlink != 0 {
					return nil
				}
				if d.IsDir() {
					if skipFixDir(home, p) {
						return filepath.SkipDir
					}
					if opt.Permissions {
						if err := os.Chmod(p, 0755); err == nil {
							dirs++
						}
					}
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				if opt.Permissions {
					mode := os.FileMode(0644)
					if opt.ProtectPHP && strings.HasSuffix(strings.ToLower(p), ".php") {
						mode = 0640
						php++
					} else if info, err := d.Info(); err == nil && info.Mode()&0100 != 0 && !strings.Contains(p, "/public_html/") {
						mode = 0755 // keep scripts outside the web root runnable
					}
					if err := os.Chmod(p, mode); err == nil {
						files++
					}
				}
				if d.Name() == ".htaccess" && (opt.SymLinks || opt.RemoveHandler) {
					b, err := os.ReadFile(p)
					if err != nil || len(b) > 4<<20 {
						return nil
					}
					s := string(b)
					if opt.SymLinks {
						n := len(followSymLinksRe.FindAllStringIndex(s, -1))
						if n > 0 {
							s = followSymLinksRe.ReplaceAllString(s, "SymLinksIfOwnerMatch")
							symlinks += n
						}
					}
					if opt.RemoveHandler {
						n := len(phpHandlerLineRe.FindAllStringIndex(s, -1))
						if n > 0 {
							s = phpHandlerLineRe.ReplaceAllString(s, "")
							handlers += n
						}
					}
					if s != string(b) {
						if err := os.WriteFile(p, []byte(s), 0644); err == nil {
							htaccess++
							_ = reg.UpdateProgress(task.ID, "Scan", 60, "Fixed "+strings.TrimPrefix(p, home+"/"))
						}
					}
				}
				return nil
			})
		})
		if err != nil {
			_ = reg.Fail(task.ID, err.Error(), "")
			return
		}
		var parts []string
		if opt.Permissions {
			parts = append(parts, fmt.Sprintf("%d folders and %d files set", dirs, files))
			if opt.ProtectPHP {
				parts = append(parts, fmt.Sprintf("%d PHP files protected", php))
			}
		}
		if opt.SymLinks || opt.RemoveHandler {
			parts = append(parts, fmt.Sprintf("%d .htaccess files changed (%d FollowSymLinks, %d handler lines)", htaccess, symlinks, handlers))
		}
		_ = reg.Complete(task.ID, strings.Join(parts, "; "))
	}()
	return task.ID, nil
}
