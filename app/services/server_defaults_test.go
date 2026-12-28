package services

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestMariaDBConfMatchesInstaller(t *testing.T) {
	b, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "mariadb_conf() {")
	j := strings.Index(s, "# <<< akpanel-install-helpers")
	if i < 0 || j < i {
		t.Fatal("mariadb_conf not found in install.sh")
	}
	for _, ram := range []int{0, 955, 1699, 1700, 1970, 3499, 3500, 3900, 7000, 13999, 14000, 28000, 55999, 56000, 257000} {
		out, err := exec.Command("bash", "-c", s[i:j]+"\nmariadb_conf "+strconv.Itoa(ram)).Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != mariaDBConf(ram) {
			t.Errorf("%d MB: install.sh and mariaDBConf differ:\n%s\n%s", ram, out, mariaDBConf(ram))
		}
	}
}

func TestAddQuotaOptions(t *testing.T) {
	in := "# <file system>\nUUID=1 / ext4 defaults,discard 0 1\nUUID=2\t/boot\text4\tdefaults 0 2\n#x /home ext4 defaults 0 2\n"
	out, ok := addQuotaOptions(in, "/")
	want := strings.Replace(in, "UUID=1 / ext4 defaults,discard 0 1", "UUID=1\t/\text4\tdefaults,discard,"+quotaOptions+"\t0\t1", 1)
	if !ok || out != want {
		t.Fatalf("got %q", out)
	}
	if again, ok := addQuotaOptions(out, "/"); !ok || again != out {
		t.Fatal("a second run must not change fstab")
	}
	if same, ok := addQuotaOptions(in, "/home"); ok || same != in {
		t.Fatal("a commented line is not a mount")
	}
	if same, ok := addQuotaOptions("a / ext4 usrquota 0 1", "/"); !ok || same != "a / ext4 usrquota 0 1" {
		t.Fatal("an administrator's own quota option stays")
	}
}
