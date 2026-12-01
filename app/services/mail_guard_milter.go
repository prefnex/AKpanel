package services

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-milter"
)

// The mail guard's milter. Postfix asks it about every message received over SMTP; only
// messages from a logged-in mailbox (outgoing mail) are checked, everything else is
// accepted at once. It listens on a Unix socket inside Postfix's queue directory, readable
// by the postfix group only, so no hosting account can talk to it.

const (
	guardMilterDir  = "/var/spool/postfix/akpanel-guard"
	guardMilterSock = guardMilterDir + "/milter.sock"
	guardMilterAddr = "unix:/akpanel-guard/milter.sock" // relative to the queue directory
	maxScanSize     = 2 << 20
)

var (
	guardListenerMu sync.Mutex
	guardListening  bool
)

func guardMilterListening() bool {
	guardListenerMu.Lock()
	defer guardListenerMu.Unlock()
	if !guardListening {
		return false
	}
	fi, err := os.Stat(guardMilterSock)
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

func startGuardMilter() error {
	pf, err := user.LookupGroup("postfix")
	if err != nil {
		return fmt.Errorf("no postfix group: %w", err)
	}
	gid, _ := strconv.Atoi(pf.Gid)
	if err := os.MkdirAll(guardMilterDir, 0750); err != nil {
		return err
	}
	_ = os.Chown(guardMilterDir, 0, gid)
	_ = os.Chmod(guardMilterDir, 0750)
	_ = os.Remove(guardMilterSock)
	ln, err := net.Listen("unix", guardMilterSock)
	if err != nil {
		return err
	}
	_ = os.Chown(guardMilterSock, 0, gid)
	_ = os.Chmod(guardMilterSock, 0660)
	srv := &milter.Server{
		NewMilter: func() milter.Milter { return &guardSession{} },
		Actions:   0,
		Protocol:  milter.OptNoConnect | milter.OptNoHelo,
	}
	guardListenerMu.Lock()
	guardListening = true
	guardListenerMu.Unlock()
	go func() {
		_ = srv.Serve(ln)
		guardListenerMu.Lock()
		guardListening = false
		guardListenerMu.Unlock()
	}()
	return nil
}

// guardSession is one SMTP connection; it is reset after each message.
type guardSession struct {
	milter.NoOpMilter
	login   string
	from    string
	rcpts   int
	head    bytes.Buffer
	body    bytes.Buffer
	tooBig  bool
	subject string
}

func (s *guardSession) reset() {
	s.login, s.from, s.rcpts, s.tooBig, s.subject = "", "", 0, false, ""
	s.head.Reset()
	s.body.Reset()
}

func (s *guardSession) MailFrom(from string, m *milter.Modifier) (milter.Response, error) {
	s.reset()
	s.login = strings.ToLower(strings.TrimSpace(m.Macros["{auth_authen}"]))
	if s.login == "" {
		// Not logged in: incoming mail (relaying without a login is refused by Postfix).
		return milter.RespAccept, nil
	}
	s.from = strings.ToLower(strings.Trim(from, "<> "))
	return milter.RespContinue, nil
}

func (s *guardSession) RcptTo(rcpt string, m *milter.Modifier) (milter.Response, error) {
	s.rcpts++
	return milter.RespContinue, nil
}

func (s *guardSession) Header(name, value string, m *milter.Modifier) (milter.Response, error) {
	if strings.EqualFold(name, "Subject") {
		s.subject = value
	}
	if s.head.Len() < 256<<10 {
		s.head.WriteString(name + ": " + value + "\r\n")
	}
	return milter.RespContinue, nil
}

func (s *guardSession) BodyChunk(chunk []byte, m *milter.Modifier) (milter.Response, error) {
	if s.body.Len()+len(chunk) > maxScanSize {
		s.tooBig = true
	} else {
		s.body.Write(chunk)
	}
	return milter.RespContinue, nil
}

func (s *guardSession) Body(m *milter.Modifier) (milter.Response, error) {
	defer s.reset()
	account := accountOfAddress(s.login)
	v := checkOutgoing(account, s.login, s.rcpts, "")
	if !v.OK {
		return smtpReply(v), nil
	}
	if !s.tooBig {
		msg := append(append(s.head.Bytes(), []byte("\r\n")...), s.body.Bytes()...)
		if spam, detail := scanOutgoingSpam(msg); spam {
			refundOutgoing(account, s.login, s.rcpts)
			recordSpam(account, s.login, detail+subjectNote(s.subject), "", s.rcpts)
			return smtpReply(mailVerdict{Message: "This message looks like spam and was not sent (" + detail + ")."}), nil
		}
	}
	return milter.RespAccept, nil
}

func (s *guardSession) Abort(m *milter.Modifier) error {
	s.reset()
	return nil
}

func subjectNote(subj string) string {
	subj = strings.TrimSpace(subj)
	if subj == "" {
		return ""
	}
	if len(subj) > 80 {
		subj = subj[:80] + "…"
	}
	return " · subject: " + subj
}

// smtpReply turns a refusal into a 451 (try later) or 550 (refused) SMTP answer.
func smtpReply(v mailVerdict) milter.Response {
	code := "550 5.7.1 "
	if v.Temporary {
		code = "451 4.7.1 "
	}
	text := strings.NewReplacer("\r", " ", "\n", " ", "%", "%%").Replace(v.Message)
	return milter.NewResponseStr(byte(milter.ActReplyCode), code+text)
}

// ── SpamAssassin ─────────────────────────────────────────────────────────────

var (
	spamdMu      sync.Mutex
	spamdChecked time.Time
	spamdUp      bool
)

// spamdAvailable reports whether spamc can reach spamd (cached for a minute).
func spamdAvailable() bool {
	spamdMu.Lock()
	defer spamdMu.Unlock()
	if time.Since(spamdChecked) < time.Minute {
		return spamdUp
	}
	spamdChecked = time.Now()
	spamdUp = false
	if _, err := exec.LookPath("spamc"); err != nil {
		return false
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:783", time.Second); err == nil {
		c.Close()
		spamdUp = true
	}
	return spamdUp
}

// scanOutgoingSpam asks SpamAssassin about a message when outgoing scanning is on.
func scanOutgoingSpam(msg []byte) (bool, string) {
	s := GetMailGuardSettings()
	if !s.ScanOutgoing || len(msg) > maxScanSize || !spamdAvailable() {
		return false, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "spamc", "-c", "-t", "25")
	cmd.Stdin = bytes.NewReader(msg)
	out, _ := cmd.Output() // exit 1 means "spam" by spamd's own threshold: we use ours
	score, _, ok := strings.Cut(strings.TrimSpace(string(out)), "/")
	if !ok {
		return false, ""
	}
	v, err := strconv.ParseFloat(score, 64)
	if err != nil || v < s.SpamScore {
		return false, ""
	}
	return true, fmt.Sprintf("spam score %.1f, limit %.1f", v, s.SpamScore)
}
