package services

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCompareReleaseTags(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"v0.7.0", "v0.6.0", 1, true},
		{"v0.6.0", "v0.6.0", 0, true},
		{"v0.6.10", "v0.6.9", 1, true},
		{"v1.0.0-rc1", "v1.0.0", -1, true},
		{"v1.0.0", "dev", 0, false},
	}
	for _, c := range cases {
		got, ok := compareReleaseTags(c.a, c.b)
		if got != c.want || ok != c.ok {
			t.Errorf("compare(%s,%s) = %d,%v; want %d,%v", c.a, c.b, got, ok, c.want, c.ok)
		}
	}
	if !updateAvailable("v0.9.1", "v0.10.0") || updateAvailable("v0.10.0", "v0.9.1") {
		t.Fatal("v0.10.0 is newer than v0.9.1")
	}
	if updateAvailable("dev", "v1.0.0") {
		t.Error("a dev build must not be offered automatic updates")
	}
}

func TestInUpdateWindow(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.Local) }
	night := UpdateSettings{WindowStart: "23:00", WindowEnd: "02:00"}
	if !inUpdateWindow(night, at(23, 30)) || !inUpdateWindow(night, at(1, 0)) || inUpdateWindow(night, at(12, 0)) {
		t.Error("window across midnight")
	}
	day := UpdateSettings{WindowStart: "03:00", WindowEnd: "05:00"}
	if !inUpdateWindow(day, at(3, 0)) || inUpdateWindow(day, at(5, 0)) {
		t.Error("window bounds")
	}
	if !inUpdateWindow(UpdateSettings{}, at(12, 0)) {
		t.Error("no window means any time")
	}
}

func writeTar(t *testing.T, path string, files map[string]string) {
	f, _ := os.Create(path)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	f.Close()
}

func TestExtractBundle(t *testing.T) {
	dir := t.TempDir()
	tp := filepath.Join(dir, "a.tar.gz")
	writeTar(t, tp, map[string]string{"./akpanel": "bin", "./public/build/app.js": "js"})
	out := filepath.Join(dir, "out")
	if err := extractBundle(tp, out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "public/build/app.js")); string(b) != "js" {
		t.Fatal("not unpacked")
	}
	items := updateItems(out)
	if len(items) != 2 || items[0] != "akpanel" || items[1] != "public/build" {
		t.Fatalf("items = %v", items)
	}
	// Names are rooted at the target: "../x" cannot escape.
	writeTar(t, tp, map[string]string{"../../evil": "x"})
	out2 := filepath.Join(dir, "out2")
	if err := extractBundle(tp, out2); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(dir, "evil")) || !fileExists(filepath.Join(out2, "evil")) {
		t.Fatal("path escaped the target directory")
	}
}

func TestReleaseChecksum(t *testing.T) {
	sum := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  akpanel_v1.0.0_linux_amd64.tar.gz\n%s  install.sh\n", sum, "00")
	}))
	defer srv.Close()
	got, err := releaseChecksum(srv.URL, "akpanel_v1.0.0_linux_amd64.tar.gz")
	if err != nil || got != sum {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := releaseChecksum(srv.URL, "akpanel_v1.0.0_linux_arm64.tar.gz"); err == nil {
		t.Fatal("missing entry must fail")
	}
}
