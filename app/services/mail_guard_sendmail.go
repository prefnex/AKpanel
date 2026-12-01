package services

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/mail"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// PHP's mail() for hosting accounts: PHP runs "akpanel-sendmail -t -i" (a wrapper around
// "akpanel --sendmail"), which hands the message to the panel over a Unix socket. The
// panel learns the account from the socket's peer credentials (the kernel's word, not the
// caller's), applies the account's limits and the spam scan, and only then queues the
// message with Postfix's sendmail. Accounts cannot run Postfix's sendmail themselves
// (authorized_submit_users), so this is the only way PHP mail leaves the server.

const (
	sendmailSockDir = "/run/akpanel"
	sendmailSock    = sendmailSockDir + "/sendmail.sock"
	maxMailSize     = 30 << 20
)

type sendmailRequest struct {
	Args []string `json:"args"`
}

func sendmailWrapperReady() bool {
	fi, err := os.Stat(sendmailSock)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return false
	}
	f, err := os.Open(sendmailWrapperPath)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 4)
	_, _ = io.ReadFull(f, b)
	return string(b[1:4]) == "ELF" // the client program (not a leftover script)
}

func startSendmailSocket() error {
	if err := os.MkdirAll(sendmailSockDir, 0755); err != nil {
		return err
	}
	_ = os.Chmod(sendmailSockDir, 0755)
	_ = os.Remove(sendmailSock)
	ln, err := net.Listen("unix", sendmailSock)
	if err != nil {
		return err
	}
	_ = os.Chmod(sendmailSock, 0666)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSendmail(c.(*net.UnixConn))
		}
	}()
	return nil
}

func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if credErr != nil {
		return -1, credErr
	}
	return int(cred.Uid), nil
}

func handleSendmail(c *net.UnixConn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Minute))
	reply := func(code int, msg string) { fmt.Fprintf(c, "%d %s\n", code, strings.ReplaceAll(msg, "\n", " ")) }
	uid, err := peerUID(c)
	if err != nil {
		reply(75, "cannot identify the caller")
		return
	}
	r := bufio.NewReader(c)
	line, err := r.ReadString('\n')
	if err != nil || len(line) > 64<<10 {
		reply(64, "bad request")
		return
	}
	var req sendmailRequest
	if json.Unmarshal([]byte(line), &req) != nil {
		reply(64, "bad request")
		return
	}
	msg, err := io.ReadAll(io.LimitReader(r, maxMailSize+1))
	if err != nil {
		reply(75, "read failed")
		return
	}
	if len(msg) > maxMailSize {
		reply(69, "the message is too large")
		return
	}
	code, text := deliverPHPMail(uid, req.Args, msg)
	reply(code, text)
}

// parsedSendmail is what the wrapper was asked to do.
type parsedSendmail struct {
	readHeaders bool
	from        string
	fullName    string
	rcpts       []string
}

// parseSendmailArgs accepts the sendmail options PHP and common scripts use and ignores the
// rest; nothing from the caller reaches the real sendmail unchecked.
func parseSendmailArgs(args []string) parsedSendmail {
	var p parsedSendmail
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			for _, r := range args[i+1:] {
				p.rcpts = append(p.rcpts, r)
			}
			i = len(args)
		case a == "-t":
			p.readHeaders = true
		case a == "-f" || a == "-r":
			if i+1 < len(args) {
				p.from = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-r"):
			p.from = a[2:]
		case a == "-F":
			if i+1 < len(args) {
				p.fullName = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "-F"):
			p.fullName = a[2:]
		case strings.HasPrefix(a, "-"):
			// -i, -oi, -odb, -oem…: harmless for this use, dropped.
		default:
			p.rcpts = append(p.rcpts, a)
		}
	}
	return p
}

func cleanAddress(a string) string {
	if ad, err := mail.ParseAddress(strings.TrimSpace(a)); err == nil {
		a = ad.Address
	}
	a = strings.ToLower(strings.Trim(strings.TrimSpace(a), "<>"))
	if !emailAddrRe.MatchString(a) || strings.HasPrefix(a, "-") {
		return ""
	}
	return a
}

// headerRecipients reads To, Cc and Bcc (for -t) and the PHP script header.
func headerRecipients(msg []byte) ([]string, string) {
	end := bytes.Index(msg, []byte("\r\n\r\n"))
	if end < 0 {
		end = bytes.Index(msg, []byte("\n\n"))
	}
	if end < 0 {
		end = len(msg)
	}
	hm, err := mail.ReadMessage(bytes.NewReader(append(append([]byte{}, msg[:end]...), []byte("\r\n\r\n")...)))
	if err != nil {
		return nil, ""
	}
	var out []string
	for _, h := range []string{"To", "Cc", "Bcc"} {
		if v := hm.Header.Get(h); v != "" {
			if list, err := mail.ParseAddressList(v); err == nil {
				for _, a := range list {
					out = append(out, a.Address)
				}
			} else {
				for _, part := range strings.Split(v, ",") {
					out = append(out, part)
				}
			}
		}
	}
	return out, hm.Header.Get("X-PHP-Originating-Script")
}

// deliverPHPMail checks and queues one message; it returns a sysexits code and a message.
func deliverPHPMail(uid int, args []string, msg []byte) (int, string) {
	p := parseSendmailArgs(args)
	hdrRcpts, script := headerRecipients(msg)
	var rcpts []string
	seen := map[string]bool{}
	add := func(list []string) {
		for _, r := range list {
			if a := cleanAddress(r); a != "" && !seen[a] {
				seen[a] = true
				rcpts = append(rcpts, a)
			}
		}
	}
	add(p.rcpts)
	if p.readHeaders {
		add(hdrRcpts)
	}
	if len(rcpts) == 0 {
		return 64, "no valid recipients"
	}

	account := uidAccount(uid)
	from := cleanAddress(p.from)
	if account != "" {
		// The envelope sender must be one of the account's own domains.
		owned := GetClientService().accountDomainSet(account)
		if _, d, ok := strings.Cut(from, "@"); !ok || !owned[d] {
			from = ""
		}
		if from == "" {
			if u, err := NewUserAccountService().GetUser(account); err == nil && u != nil && u.MainDomain != "" {
				from = account + "@" + strings.ToLower(u.MainDomain)
			}
		}
		v := checkOutgoing(account, "", len(rcpts), script)
		if !v.OK {
			code := 69
			if v.Temporary {
				code = 75
			}
			return code, v.Message
		}
		if spam, detail := scanOutgoingSpam(msg); spam {
			refundOutgoing(account, "", len(rcpts))
			recordSpam(account, "PHP mail() of "+account, detail, script, len(rcpts))
			return 69, "This message looks like spam and was not sent (" + detail + ")."
		}
	}
	// Root and system users (the administrator's own sites run as www-data) may use
	// Postfix's sendmail directly anyway, so their mail is queued without account limits.

	cmdArgs := []string{"-i"}
	if from != "" {
		cmdArgs = append(cmdArgs, "-f", from)
	}
	if name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, p.fullName); name != "" && len(name) < 200 {
		cmdArgs = append(cmdArgs, "-F", name)
	}
	cmdArgs = append(cmdArgs, "--")
	cmdArgs = append(cmdArgs, rcpts...)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/sendmail", cmdArgs...)
	cmd.Stdin = bytes.NewReader(stripBcc(msg))
	if out, err := cmd.CombinedOutput(); err != nil {
		if account != "" {
			refundOutgoing(account, "", len(rcpts))
		}
		return 75, "sendmail: " + strings.TrimSpace(string(out))
	}
	return 0, "queued"
}

// stripBcc drops Bcc headers (with -t sendmail would; recipients are passed explicitly here).
func stripBcc(msg []byte) []byte {
	end := bytes.Index(msg, []byte("\n\n"))
	if alt := bytes.Index(msg, []byte("\r\n\r\n")); alt >= 0 && (end < 0 || alt < end) {
		end = alt
	}
	if end < 0 {
		return msg
	}
	var out bytes.Buffer
	lines := strings.SplitAfter(string(msg[:end]), "\n")
	skip := false
	for _, l := range lines {
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
			if !skip {
				out.WriteString(l)
			}
			continue
		}
		skip = strings.HasPrefix(strings.ToLower(l), "bcc:")
		if !skip {
			out.WriteString(l)
		}
	}
	out.Write(msg[end:])
	return out.Bytes()
}
