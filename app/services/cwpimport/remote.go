// Package cwpimport moves hosting accounts from a CWP (Control Web Panel) server, either
// live over SSH or from a CWP backup that is already on this server.
package cwpimport

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"goravel/app/services"
)

// Conn is how to reach the CWP server. It lives in memory only while it is needed and is
// never written to disk or logged.
type Conn struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	AuthType string `json:"auth_type"` // "password" | "key"
	Secret   string `json:"secret"`
	// HostKey is the server key the administrator saw in the first step ("type base64").
	HostKey string `json:"host_key"`
}

type remote struct {
	c       *ssh.Client
	hostKey string
	host    string
	stop    chan struct{}
}

func dial(ctx context.Context, c Conn) (*remote, error) {
	host := strings.TrimSpace(c.Host)
	if host == "" || strings.ContainsAny(host, " /@\n") {
		return nil, fmt.Errorf("enter the CWP server's IP address or host name")
	}
	if c.Port <= 0 || c.Port > 65535 {
		c.Port = 22
	}
	if strings.TrimSpace(c.Secret) == "" {
		return nil, fmt.Errorf("enter the root password or private key of the CWP server")
	}
	var auth []ssh.AuthMethod
	if c.AuthType == "key" {
		signer, err := ssh.ParsePrivateKey([]byte(strings.TrimSpace(c.Secret) + "\n"))
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	} else {
		auth = []ssh.AuthMethod{ssh.Password(c.Secret), ssh.KeyboardInteractive(
			func(_, _ string, questions []string, _ []bool) ([]string, error) {
				out := make([]string, len(questions))
				for i := range out {
					out[i] = c.Secret
				}
				return out, nil
			})}
	}
	r := &remote{host: host, stop: make(chan struct{})}
	cfg := &ssh.ClientConfig{
		User: "root", Auth: auth, Timeout: 20 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			r.hostKey = key.Type() + " " + base64.StdEncoding.EncodeToString(key.Marshal())
			if c.HostKey != "" && c.HostKey != r.hostKey {
				return fmt.Errorf("the server's identity changed since you checked it (now %s): connect again", services.HostKeyFingerprint(r.hostKey))
			}
			return nil
		},
	}
	if c.HostKey != "" { // ask for the same kind of key, so the comparison is like for like
		cfg.HostKeyAlgorithms = hostKeyAlgorithms(strings.Fields(c.HostKey)[0])
	}
	d := net.Dialer{Timeout: 20 * time.Second}
	addr := net.JoinHostPort(host, strconv.Itoa(c.Port))
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("cannot reach %s: %w", addr, err)
	}
	_ = raw.SetDeadline(time.Now().Add(40 * time.Second))
	sc, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	if err != nil {
		raw.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, fmt.Errorf("the CWP server refused the root login: check the password or key, and that root may sign in over SSH there")
		}
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	r.c = ssh.NewClient(sc, chans, reqs)
	go func() { // a dead link must not hang a copy forever
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-t.C:
				ok := make(chan error, 1)
				go func() {
					_, _, err := r.c.SendRequest("keepalive@openssh.com", true, nil)
					ok <- err
				}()
				select {
				case err := <-ok:
					if err == nil {
						continue
					}
				case <-r.stop:
					return
				case <-time.After(90 * time.Second):
				}
				r.c.Close()
				return
			}
		}
	}()
	return r, nil
}

func hostKeyAlgorithms(keyType string) []string {
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{keyType}
}

func (r *remote) Close() {
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	r.c.Close()
}

// run executes a command on the CWP server and returns its output (at most 64 MB).
func (r *remote) run(ctx context.Context, cmd string) (string, error) {
	var out bytes.Buffer
	err := r.stream(ctx, cmd, func(rd io.Reader) error {
		_, err := io.Copy(&out, io.LimitReader(rd, 64<<20))
		return err
	})
	return out.String(), err
}

// stream executes a command and hands its output to fn while it is still running. The
// command's own failure is reported even when fn was satisfied with what it read.
func (r *remote) stream(ctx context.Context, cmd string, fn func(io.Reader) error) error {
	s, err := r.c.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	var stderr bytes.Buffer
	s.Stderr = &limitWriter{w: &stderr, n: 4096}
	pipe, err := s.StdoutPipe()
	if err != nil {
		return err
	}
	if err := s.Start("LC_ALL=C bash -c " + shq("set -o pipefail; "+cmd)); err != nil {
		return err
	}
	if err := fn(pipe); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	_, _ = io.Copy(io.Discard, pipe)
	if err := s.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		q := p[:min(len(p), l.n)]
		l.n -= len(q)
		_, _ = l.w.Write(q)
	}
	return len(p), nil
}

// shq quotes a value for the remote shell.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// ── tables ───────────────────────────────────────────────────────────────────

type row map[string]string

// get returns the first column that exists and is not empty. CWP does not document its
// tables, so every value is looked up under the names its versions are known to use.
func (r row) get(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(r[n]); v != "" && v != "NULL" {
			return v
		}
	}
	return ""
}

// parseTable reads `mysql -B` output (header line, tab separated, escaped values).
func parseTable(out string) []row {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 {
		return nil
	}
	head := strings.Split(strings.ToLower(lines[0]), "\t")
	un := strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\t`, "\t", `\0`, "\x00")
	var rows []row
	for _, l := range lines[1:] {
		cells := strings.Split(l, "\t")
		m := row{}
		for i, h := range head {
			if i < len(cells) {
				m[strings.TrimSpace(h)] = un.Replace(cells[i])
			}
		}
		rows = append(rows, m)
	}
	return rows
}

func (r *remote) query(ctx context.Context, sql string) ([]row, error) {
	out, err := r.run(ctx, "mysql -B -e "+shq(sql))
	if err != nil {
		return nil, err
	}
	return parseTable(out), nil
}
