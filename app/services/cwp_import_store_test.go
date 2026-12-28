package services

import (
	"io"
	"os/exec"
	"strings"
	"testing"
)

func TestDumpFilter(t *testing.T) {
	long := "INSERT INTO `t` VALUES ('" + strings.Repeat("DEFINER=`a`@`b` utf8mb4_0900_ai_ci ", 20000) + "');\n"
	in := "/*M!999999\\- enable the sandbox mode */ \n" +
		"CREATE DATABASE /*!32312 IF NOT EXISTS*/ `other`;\nUSE `other`;\n" +
		"/*!50017 DEFINER=`old user`@`%`*/ /*!50003 TRIGGER x BEFORE INSERT ON t FOR EACH ROW SET @a=1 */;;\n" +
		"/*!50013 DEFINER=`old`@`localhost` SQL SECURITY DEFINER */\n" +
		"CREATE DEFINER='old'@'localhost' PROCEDURE p()\n" +
		"  `c` text COLLATE utf8mb4_0900_ai_ci,\n) ENGINE=InnoDB COLLATE=utf8mb4_0900_ai_ci;\n" + long + "-- end"
	raw, err := io.ReadAll(newDumpFilter(strings.NewReader(in)))
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	if !strings.Contains(out, long) || !strings.HasSuffix(out, "-- end") {
		t.Fatal("row data must pass through unchanged")
	}
	head := strings.Replace(out, long, "", 1)
	for _, bad := range []string{"DEFINER=", "old", "USE ", "CREATE DATABASE", "sandbox", "0900"} {
		if strings.Contains(head, bad) {
			t.Errorf("%q is still in:\n%s", bad, head)
		}
	}
	for _, want := range []string{"SQL SECURITY DEFINER", "TRIGGER x", "PROCEDURE p()"} {
		if !strings.Contains(head, want) {
			t.Errorf("%q is gone from:\n%s", want, head)
		}
	}
}

func TestMailHashFor(t *testing.T) {
	for in, want := range map[string]string{
		"$1$abcdefgh$0123456789012345678901":   "{MD5-CRYPT}$1$abcdefgh$0123456789012345678901",
		"{sha512-crypt}$6$abcdefgh$0123456789": "{SHA512-CRYPT}$6$abcdefgh$0123456789",
		"$2y$10$abcdefghijklmnopqrstuv":        "{BLF-CRYPT}$2y$10$abcdefghijklmnopqrstuv",
		"{PLAIN}hunter2hunter2":                "",
		"plain text":                           "",
		"$6$salt$hash:0:0::/root\nx":           "",
	} {
		if got := MailHashFor(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestVerifyCryptHash(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("perl is not installed")
	}
	out, err := exec.Command("openssl", "passwd", "-6", "-salt", "abcdefgh", "s3cret pass").Output()
	if err != nil {
		t.Skip("openssl is not installed")
	}
	h := strings.TrimSpace(string(out))
	if !VerifyCryptHash(h, "s3cret pass") {
		t.Error("the right password was refused")
	}
	if VerifyCryptHash(h, "s3cret") || VerifyCryptHash("!!", "s3cret pass") || VerifyCryptHash("", "") {
		t.Error("a wrong password was accepted")
	}
}
