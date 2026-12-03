package services

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseSendmailArgs(t *testing.T) {
	p := parseSendmailArgs([]string{"-t", "-i", "-fbounce@example.com", "-F", "Shop", "-odb", "a@example.org", "--", "b@example.org"})
	if !p.readHeaders || p.from != "bounce@example.com" || p.fullName != "Shop" || strings.Join(p.rcpts, ",") != "a@example.org,b@example.org" {
		t.Fatalf("parsed %+v", p)
	}
	if p := parseSendmailArgs([]string{"-r", "x@example.com"}); p.from != "x@example.com" {
		t.Fatalf("-r: %+v", p)
	}
	// An option-looking recipient never reaches sendmail as an option.
	if cleanAddress("-oQ/tmp@example.com") != "" {
		t.Fatal("option-like address accepted")
	}
}

func TestHeaderRecipientsAndBcc(t *testing.T) {
	msg := []byte("To: A <a@example.org>, b@example.org\r\nCc: c@example.org\r\nBcc: hidden@example.org\r\n  , more@example.org\r\nX-PHP-Originating-Script: 1001:form.php\r\nSubject: hi\r\n\r\nbody\r\nBcc: not-a-header\r\n")
	rcpts, script := headerRecipients(msg)
	if len(rcpts) != 5 || script != "1001:form.php" {
		t.Fatalf("rcpts %v script %q", rcpts, script)
	}
	out := string(stripBcc(msg))
	if strings.Contains(out, "hidden@") || strings.Contains(out, "more@") || !strings.Contains(out, "Bcc: not-a-header") || !strings.Contains(out, "Subject: hi") {
		t.Fatalf("stripBcc:\n%s", out)
	}
}

func TestHourWindow(t *testing.T) {
	var w hourWindow
	now := time.Unix(1_800_000_000, 0)
	w.add(now, 5)
	w.add(now.Add(30*time.Minute), 3)
	if got := w.total(now.Add(30 * time.Minute)); got != 8 {
		t.Fatalf("total %d", got)
	}
	if got := w.total(now.Add(61 * time.Minute)); got != 3 {
		t.Fatalf("after an hour %d", got)
	}
}

func TestDMARCPolicyOf(t *testing.T) {
	if p := dmarcPolicyOf("v=DMARC1; p=quarantine; sp=none"); p != "quarantine" {
		t.Fatal(p)
	}
}

// Live DNSBL lookup of the standard test address (127.0.0.2 is listed on every list).
func TestRBLTestAddress(t *testing.T) {
	if os.Getenv("AKP_NET_TEST") == "" {
		t.Skip("set AKP_NET_TEST=1 for live DNS")
	}
	r := lookupRBL("127.0.0.2", rblZone{Zone: "bl.spamcop.net", Name: "SpamCop"})
	if !r.Listed {
		t.Fatalf("127.0.0.2 not listed: %+v", r)
	}
	r = lookupRBL("127.0.0.1", rblZone{Zone: "bl.spamcop.net", Name: "SpamCop"})
	if r.Listed {
		t.Fatalf("127.0.0.1 listed: %+v", r)
	}
}

func TestIsWebRecord(t *testing.T) {
	for _, c := range []struct {
		typ, name string
		want      bool
	}{
		{"A", "example.com", true}, {"A", "www.example.com", true}, {"CNAME", "shop.example.com", true},
		{"A", "mail.example.com", false}, {"A", "ftp.example.com", false}, {"MX", "example.com", false},
		{"TXT", "example.com", false}, {"CNAME", "_dmarc.example.com", false}, {"A", "@", true},
	} {
		if got := isWebRecord(c.typ, c.name, "example.com"); got != c.want {
			t.Fatalf("%s %s: %v", c.typ, c.name, got)
		}
	}
}
