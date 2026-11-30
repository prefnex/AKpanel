package services

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// The administrator's web terminal: a real login shell on a pseudo-terminal, so full-screen
// programs (top, nano, vim, htop), job control and Ctrl+C work. Each session is written to
// /var/log/akpanel/terminal.log (who, from where, when, how long — not what was typed).

const terminalLog = "/var/log/akpanel/terminal.log"

// TerminalSession is one running shell.
type TerminalSession struct {
	PTY     *os.File
	cmd     *exec.Cmd
	started time.Time
	ip      string
	once    sync.Once
}

// StartRootShell starts bash as root on a PTY of the given size.
func StartRootShell(ip string, cols, rows uint16) (*TerminalSession, error) {
	cmd := exec.Command("/bin/bash", "-l")
	cmd.Dir = "/root"
	cmd.Env = []string{
		"TERM=xterm-256color", "COLORTERM=truecolor", "HOME=/root", "USER=root", "LOGNAME=root", "SHELL=/bin/bash",
		"LANG=C.UTF-8", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"AKPANEL_WEB_TERMINAL=1",
	}
	if cols == 0 || rows == 0 {
		cols, rows = 120, 32
	}
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("could not start a shell: %w", err)
	}
	s := &TerminalSession{PTY: f, cmd: cmd, started: time.Now(), ip: ip}
	logTerminal(fmt.Sprintf("open  pid=%d from %s", cmd.Process.Pid, ip))
	return s, nil
}

// Resize changes the terminal size.
func (s *TerminalSession) Resize(cols, rows uint16) {
	if cols > 0 && rows > 0 && cols < 1000 && rows < 500 {
		_ = pty.Setsize(s.PTY, &pty.Winsize{Cols: cols, Rows: rows})
	}
}

// Close ends the shell and everything it started.
func (s *TerminalSession) Close(reason string) {
	s.once.Do(func() {
		_ = s.PTY.Close()
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Signal(syscall.SIGHUP) // a login shell ignores SIGINT
			done := make(chan struct{})
			go func() { _ = s.cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = s.cmd.Process.Kill()
			}
		}
		logTerminal(fmt.Sprintf("close pid=%d from %s after %s (%s)", s.cmd.Process.Pid, s.ip, time.Since(s.started).Round(time.Second), reason))
	})
}

func logTerminal(line string) {
	_ = os.MkdirAll("/var/log/akpanel", 0700)
	f, err := os.OpenFile(terminalLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
}
