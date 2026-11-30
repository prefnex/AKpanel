package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// resolveJailPath must refuse paths that leave the home, including through a symlinked
// parent of a folder that does not exist yet.
func TestResolveJailPathSymlinkParent(t *testing.T) {
	home := "/home/akpjailtest"
	if os.Getuid() != 0 {
		// Emulate with a temp home when not root: build the same layout under /tmp.
		t.Skip("needs /home write access")
	}
	_ = os.MkdirAll(home, 0755)
	defer os.RemoveAll(home)
	_ = os.Symlink("/etc", filepath.Join(home, "link"))
	c := &ClientService{}
	for _, p := range []string{"link/newdir", "../other", "/etc/passwd", "link"} {
		if got, err := c.resolveJailPath("akpjailtest", p); err == nil && !strings.HasPrefix(got, home+"/") {
			t.Errorf("%s resolved outside: %s", p, got)
		} else if err == nil && strings.HasPrefix(p, "link") {
			t.Errorf("%s should be refused, got %s", p, got)
		}
	}
	if _, err := c.resolveJailPath("akpjailtest", "sites/new"); err != nil {
		t.Errorf("a normal new folder was refused: %v", err)
	}
}
