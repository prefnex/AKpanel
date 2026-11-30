package services

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SSH server settings. Values go into /etc/ssh/sshd_config.d/00-akpanel.conf: sshd keeps
// the first value it reads and the drop-ins are read in name order, so this file wins over
// cloud-init's 50-cloud-init.conf and friends. On Ubuntu 22.10 and later sshd is started by
// ssh.socket, whose listening port comes from a generator: a port change needs
// daemon-reload and a socket restart, and is only trusted once something really listens
// on the new port — otherwise everything is put back, so a change can never lock the
// administrator out.

const sshDropIn = "/etc/ssh/sshd_config.d/00-akpanel.conf"

// SSHSettings are the options the panel manages.
type SSHSettings struct {
	Port            int    `json:"port"`
	PermitRootLogin string `json:"permit_root_login"` // yes | prohibit-password | no
	PasswordAuth    bool   `json:"password_authentication"`
	MaxAuthTries    int    `json:"max_auth_tries"`
	LoginGraceTime  int    `json:"login_grace_time"` // seconds
	RootHasKeys     bool   `json:"root_has_keys"`
	SocketActivated bool   `json:"socket_activated"`
	Listening       []int  `json:"listening"`
}

func sshdEffective() map[string]string {
	out, _ := exec.Command("sshd", "-T").Output()
	m := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			if _, seen := m[f[0]]; !seen {
				m[f[0]] = strings.Join(f[1:], " ")
			}
		}
	}
	return m
}

func sshSocketActivated() bool {
	return exec.Command("systemctl", "is-enabled", "--quiet", "ssh.socket").Run() == nil
}

// sshListeningPorts lists the TCP ports SSH accepts connections on.
func sshListeningPorts() []int {
	seen := map[int]bool{}
	var ports []int
	add := func(p int) {
		if p > 0 && !seen[p] {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	if sshSocketActivated() {
		out, _ := exec.Command("systemctl", "show", "ssh.socket", "-p", "Listen", "--value").Output()
		for _, f := range strings.Fields(string(out)) {
			if i := strings.LastIndex(f, ":"); i >= 0 {
				p, _ := strconv.Atoi(strings.TrimRight(f[i+1:], "()Stream"))
				add(p)
			}
		}
	}
	out, _ := exec.Command("ss", "-Hltnp").Output()
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, "\"sshd\"") {
			continue
		}
		if f := strings.Fields(line); len(f) >= 4 {
			p, _ := strconv.Atoi(f[3][strings.LastIndex(f[3], ":")+1:])
			add(p)
		}
	}
	return ports
}

func rootHasAuthorizedKeys() bool {
	b, err := os.ReadFile("/root/.ssh/authorized_keys")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(line)
		if t != "" && !strings.HasPrefix(t, "#") && (strings.Contains(t, "ssh-") || strings.Contains(t, "ecdsa-")) {
			return true
		}
	}
	return false
}

// GetSSHSettings reports the effective sshd settings.
func GetSSHSettings() SSHSettings {
	m := sshdEffective()
	s := SSHSettings{Port: CurrentSSHPort(), PermitRootLogin: m["permitrootlogin"], PasswordAuth: m["passwordauthentication"] != "no",
		RootHasKeys: rootHasAuthorizedKeys(), SocketActivated: sshSocketActivated(), Listening: sshListeningPorts()}
	if s.PermitRootLogin == "without-password" {
		s.PermitRootLogin = "prohibit-password"
	}
	s.MaxAuthTries, _ = strconv.Atoi(m["maxauthtries"])
	s.LoginGraceTime, _ = strconv.Atoi(m["logingracetime"])
	return s
}

func sshReload(socket bool) {
	if socket {
		_ = exec.Command("systemctl", "daemon-reload").Run()
		_ = exec.Command("systemctl", "restart", "ssh.socket").Run()
	}
	_ = exec.Command("systemctl", "reload-or-restart", "ssh").Run()
	_ = exec.Command("systemctl", "reload-or-restart", "sshd").Run()
}

func waitSSHPort(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, _ := exec.Command("ss", "-Hltn", fmt.Sprintf("sport = :%d", port)).Output()
		if strings.TrimSpace(string(out)) != "" {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// ApplySSHSettings validates, writes and activates the settings, rolling back on failure.
func ApplySSHSettings(s SSHSettings) error {
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("the SSH port must be between 1 and 65535")
	}
	if name, ok := reservedSSHPorts[s.Port]; ok {
		return fmt.Errorf("port %d is used by %s", s.Port, name)
	}
	switch s.PermitRootLogin {
	case "yes", "prohibit-password", "no":
	default:
		return fmt.Errorf("root login must be yes, prohibit-password or no")
	}
	keys := rootHasAuthorizedKeys()
	if !s.PasswordAuth && !keys {
		return fmt.Errorf("add an SSH key for root first: without a key and without passwords nobody could sign in")
	}
	if s.PermitRootLogin == "prohibit-password" && !keys {
		return fmt.Errorf("add an SSH key for root first: root could not sign in any more")
	}
	if s.MaxAuthTries < 1 || s.MaxAuthTries > 10 {
		s.MaxAuthTries = 3
	}
	if s.LoginGraceTime < 10 || s.LoginGraceTime > 600 {
		s.LoginGraceTime = 30
	}

	old := CurrentSSHPort()
	socket := sshSocketActivated()
	prev, prevErr := os.ReadFile(sshDropIn)
	legacy, legacyErr := os.ReadFile(sshPortDropIn)
	restore := func() {
		if prevErr == nil {
			_ = os.WriteFile(sshDropIn, prev, 0644)
		} else {
			_ = os.Remove(sshDropIn)
		}
		if legacyErr == nil {
			_ = os.WriteFile(sshPortDropIn, legacy, 0644)
		}
		sshReload(socket)
	}

	if s.Port != old {
		if err := runUFW("allow", fmt.Sprintf("%d/tcp", s.Port), "comment", "SSH"); err != nil && ufwInstalled() {
			return fmt.Errorf("could not open port %d in the firewall: %w", s.Port, err)
		}
	}
	pw := "no"
	if s.PasswordAuth {
		pw = "yes"
	}
	body := fmt.Sprintf(`# Managed by AKpanel (Security → SSH). Read before the other drop-ins, so it wins.
Port %d
PermitRootLogin %s
PasswordAuthentication %s
KbdInteractiveAuthentication %s
MaxAuthTries %d
LoginGraceTime %d
PermitEmptyPasswords no
X11Forwarding no
`, s.Port, s.PermitRootLogin, pw, pw, s.MaxAuthTries, s.LoginGraceTime)
	_ = os.MkdirAll(filepath.Dir(sshDropIn), 0755)
	if err := os.WriteFile(sshDropIn, []byte(body), 0644); err != nil {
		return err
	}
	_ = os.Remove(sshPortDropIn) // the older single-purpose drop-in
	commentSSHPortInMainConfig()
	if out, err := exec.Command("sshd", "-t").CombinedOutput(); err != nil {
		restore()
		return fmt.Errorf("sshd rejected the settings: %s", strings.TrimSpace(string(out)))
	}
	sshReload(socket)
	if !waitSSHPort(s.Port, 10*time.Second) {
		restore()
		return fmt.Errorf("SSH did not start listening on port %d; the previous settings are back", s.Port)
	}
	if s.Port != old {
		writeFail2banSSHPort(s.Port)
		_ = os.WriteFile(sshPortState, []byte(strconv.Itoa(s.Port)+"\n"), 0600)
		// Close the old port only now that the new one demonstrably works.
		if old > 0 {
			_ = NewSecurityService().deleteRulesForPort(strconv.Itoa(old))
		}
	}
	return nil
}

// RootAuthorizedKeys lists root's public keys.
func RootAuthorizedKeys() []string {
	b, _ := os.ReadFile("/root/.ssh/authorized_keys")
	out := []string{}
	for _, line := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
			out = append(out, t)
		}
	}
	return out
}

// SetRootAuthorizedKeys replaces root's keys. Refuses to remove the last key while
// password sign-in is off.
func SetRootAuthorizedKeys(keys []string) error {
	clean := []string{}
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		f := strings.Fields(k)
		if len(f) < 2 || !(strings.HasPrefix(f[0], "ssh-") || strings.HasPrefix(f[0], "ecdsa-") || strings.HasPrefix(f[0], "sk-")) || strings.ContainsAny(k, "\n\r") {
			return fmt.Errorf("%q is not an OpenSSH public key", shorten(k, 40))
		}
		clean = append(clean, k)
	}
	if cur := GetSSHSettings(); len(clean) == 0 && (!cur.PasswordAuth || cur.PermitRootLogin == "prohibit-password") {
		return fmt.Errorf("root signs in with keys only: keep at least one key")
	}
	_ = os.MkdirAll("/root/.ssh", 0700)
	return os.WriteFile("/root/.ssh/authorized_keys", []byte(strings.Join(clean, "\n")+"\n"), 0600)
}

func shorten(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func ufwInstalled() bool {
	_, err := exec.LookPath("ufw")
	return err == nil
}
