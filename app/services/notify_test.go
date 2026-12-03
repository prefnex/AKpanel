package services

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildNotifyMailHighPriority(t *testing.T) {
	m := string(buildNotifyMail("akpanel@host.example", "you@example.com", "Disk / is 95% full", "body <b>", SevCritical, "id@host.example"))
	for _, want := range []string{"X-Priority: 1 (Highest)", "Importance: High", "X-MSMail-Priority: High", "Message-ID: <id@host.example>",
		"multipart/alternative", "text/plain", "text/html", "body &lt;b&gt;"} {
		if !strings.Contains(m, want) {
			t.Errorf("mail lacks %q", want)
		}
	}
	if h := mimeHeader("تحديث"); !strings.HasPrefix(h, "=?UTF-8?B?") {
		t.Errorf("non-ASCII subject not encoded: %s", h)
	}
}

// fakeSMTP accepts one message and returns what it received.
func fakeSMTP(t *testing.T) (string, chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		defer ln.Close()
		r := bufio.NewReader(c)
		w := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
		w("220 fake ESMTP")
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				w("250 fake")
			case strings.HasPrefix(cmd, "DATA"):
				w("354 go")
				for {
					l, _ := r.ReadString('\n')
					if strings.TrimRight(l, "\r\n") == "." {
						break
					}
					data.WriteString(l)
				}
				w("250 2.0.0 queued as ABC123")
				got <- data.String()
			case strings.HasPrefix(cmd, "QUIT"):
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	return ln.Addr().String(), got
}

func TestSendViaRelay(t *testing.T) {
	addr, got := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	p := 0
	for _, ch := range port {
		p = p*10 + int(ch-'0')
	}
	msg := buildNotifyMail("a@x.test", "b@y.test", "Hello", "Body", SevInfo, "m@x.test")
	if _, err := sendViaRelay(SMTPRelay{On: true, Host: host, Port: p, Security: "none"}, "a@x.test", "b@y.test", msg); err != nil {
		t.Fatal(err)
	}
	if d := <-got; !strings.Contains(d, "Subject: Hello") || !strings.Contains(d, "Importance: High") {
		t.Fatalf("relay got %q", d)
	}
	// A password is never sent in the clear.
	if _, err := sendViaRelay(SMTPRelay{On: true, Host: host, Port: p, Security: "none", Username: "u"}, "a@x.test", "b@y.test", msg); err == nil {
		t.Fatal("sent credentials without TLS")
	}
}

func TestTelegramDetectAndSend(t *testing.T) {
	const tok = "123456789:AAEXAMPLEexampleEXAMPLEexample0001"
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/bot"+tok+"/") {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"ok":false,"description":"Unauthorized"}`)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, "/bot"+tok+"/") {
		case "getMe":
			_, _ = io.WriteString(w, `{"ok":true,"result":{"username":"akp_test_bot"}}`)
		case "getUpdates":
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"message":{"chat":{"id":4242,"type":"private","first_name":"Admin","username":"adm"}}},{"message":{"chat":{"id":4242,"type":"private"}}}]}`)
		case "sendMessage":
			_ = json.NewDecoder(r.Body).Decode(&sent)
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
		}
	}))
	defer srv.Close()
	t.Setenv("AKPANEL_TELEGRAM_API", srv.URL)
	chats, bot, err := DetectTelegramChats(tok)
	if err != nil || bot != "akp_test_bot" || len(chats) != 1 || chats[0].ID != "4242" {
		t.Fatalf("detect: %v %q %+v", err, bot, chats)
	}
	if _, _, err := DetectTelegramChats("not-a-token"); err == nil {
		t.Fatal("accepted a bad token")
	}
	if err := telegramCall(tok, "sendMessage", map[string]any{"chat_id": "4242", "text": "hi"}, nil); err != nil || sent["chat_id"] != "4242" {
		t.Fatalf("send: %v %v", err, sent)
	}
	if err := telegramCall("1:bad", "getMe", map[string]any{}, nil); err == nil || strings.Contains(err.Error(), "1:bad") {
		t.Fatalf("error must not leak the token: %v", err)
	}
}

func TestMailLogTracking(t *testing.T) {
	q := "Dec  3 10:00:00 h postfix/cleanup[123]: 4AbCdEf123: message-id=<akpanel-1@h.example>"
	m := mlQueueRe.FindStringSubmatch(q)
	if m == nil || m[1] != "4AbCdEf123" || m[2] != "akpanel-1@h.example" {
		t.Fatalf("queue: %v", m)
	}
	st := "Dec  3 10:00:02 h postfix/smtp[456]: 4AbCdEf123: to=<you@example.com>, relay=mx.example.com[1.2.3.4]:25, delay=1.2, dsn=2.0.0, status=sent (250 2.0.0 OK 1234 - gsmtp)"
	s := mlStatusRe.FindStringSubmatch(st)
	if s == nil || s[1] != "4AbCdEf123" || s[3] != "sent" || !strings.Contains(s[4], "250 2.0.0 OK") {
		t.Fatalf("status: %v", s)
	}
}
