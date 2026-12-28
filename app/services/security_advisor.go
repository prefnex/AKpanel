package services

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The security advisor: a list of checks over the server's real state. Each finding says
// what is wrong, why it matters and — when the panel can do it safely — offers a fix.

// AdvisorCheck is one result.
type AdvisorCheck struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"` // ok | warn | critical | info
	Detail   string `json:"detail"`
	Fix      string `json:"fix,omitempty"`  // id of an automatic fix
	Link     string `json:"link,omitempty"` // panel page that handles it
	Category string `json:"category"`
}

func check(id, cat, title, status, detail string) AdvisorCheck {
	return AdvisorCheck{ID: id, Category: cat, Title: title, Status: status, Detail: detail}
}

// listensPublicly reports whether a TCP port listens on a non-loopback address.
func listensPublicly(port int) bool {
	out, _ := exec.Command("ss", "-Hltn", fmt.Sprintf("sport = :%d", port)).Output()
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		host := f[3][:strings.LastIndex(f[3], ":")]
		host = strings.Trim(host, "[]")
		if host != "127.0.0.1" && host != "::1" && !strings.HasPrefix(host, "127.") {
			return true
		}
	}
	return false
}

func sysctlValue(key string) string {
	out, _ := exec.Command("sysctl", "-n", key).Output()
	return strings.TrimSpace(string(out))
}

// sysctlHardening is applied by the "sysctl" fix.
var sysctlHardening = map[string]string{
	"kernel.randomize_va_space":                  "2",
	"kernel.kptr_restrict":                       "2",
	"kernel.dmesg_restrict":                      "1",
	"fs.protected_symlinks":                      "1",
	"fs.protected_hardlinks":                     "1",
	"fs.protected_fifos":                         "2",
	"fs.protected_regular":                       "2",
	"fs.suid_dumpable":                           "0",
	"net.ipv4.tcp_syncookies":                    "1",
	"net.ipv4.conf.all.rp_filter":                "1",
	"net.ipv4.conf.all.accept_redirects":         "0",
	"net.ipv4.conf.all.send_redirects":           "0",
	"net.ipv4.conf.all.accept_source_route":      "0",
	"net.ipv6.conf.all.accept_redirects":         "0",
	"net.ipv4.icmp_echo_ignore_broadcasts":       "1",
	"net.ipv4.icmp_ignore_bogus_error_responses": "1",
}

func procHidden() bool {
	b, _ := os.ReadFile("/proc/self/mountinfo")
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, " /proc ") && strings.Contains(line, " proc ") {
			return strings.Contains(line, "hidepid=2") || strings.Contains(line, "hidepid=invisible")
		}
	}
	return false
}

// RunSecurityAdvisor runs every check.
func RunSecurityAdvisor() []AdvisorCheck {
	var out []AdvisorCheck
	add := func(c AdvisorCheck) { out = append(out, c) }

	// Firewall and brute force.
	fw := GetFirewallState()
	switch {
	case !fw.Installed || !fw.Active:
		c := check("firewall", "Network", "Firewall", "critical", "The firewall is off: every service that listens on a public address can be reached from the internet. Turning it on keeps SSH, web and the panels open.")
		c.Fix, c.Link = "firewall", "/security/firewall"
		add(c)
	default:
		open := []string{}
		for _, p := range fw.Listening {
			if p.Allowed && p.Port != 80 && p.Port != 443 && p.Port != fw.SSHPort && p.Port != 2083 && p.Port != 2087 {
				open = append(open, fmt.Sprintf("%d/%s (%s)", p.Port, p.Proto, p.Process))
			}
		}
		c := check("firewall", "Network", "Firewall", "ok", "On, incoming connections denied unless allowed.")
		if len(open) > 0 {
			c.Detail += " Also reachable: " + strings.Join(open, ", ") + "."
		}
		// ufw can be on and still have no effect when another rule blocks before it.
		if out, err := runFirewallGuard("fw_verify", "2083", "2087"); err != nil && out != "" {
			c = check("firewall", "Network", "Firewall", "warning", "On, but "+firewallProblems(out)+".")
			c.Fix = "firewall"
		}
		c.Link = "/security/firewall"
		add(c)
	}
	if !fw.Fail2ban || !fw.Fail2banActive {
		c := check("fail2ban", "Network", "Brute-force protection (fail2ban)", "warn", "Nothing blocks addresses that keep guessing SSH, mail or panel passwords.")
		c.Fix, c.Link = "fail2ban", "/security/firewall"
		add(c)
	} else {
		add(check("fail2ban", "Network", "Brute-force protection (fail2ban)", "ok", fmt.Sprintf("%d jails active.", len(fw.Jails))))
	}

	// Services that must not be public.
	for _, svc := range []struct {
		port int
		name string
	}{{3306, "MySQL / MariaDB"}, {5432, "PostgreSQL"}, {27017, "MongoDB"}, {6379, "Redis"}, {11211, "Memcached"}} {
		if listensPublicly(svc.port) {
			c := check(fmt.Sprintf("public-%d", svc.port), "Network", svc.name+" on a public address", "critical",
				fmt.Sprintf("%s listens on port %d on a public address; it should only listen on 127.0.0.1.", svc.name, svc.port))
			if fw.Active && !portAllowed(fw.Rules, svc.port, "tcp") {
				c.Status = "warn"
				c.Detail += " The firewall blocks it for now."
			}
			add(c)
		}
	}
	if redisServerBin() != "" {
		if outp, err := exec.Command("redis-cli", "PING").CombinedOutput(); err == nil && strings.Contains(string(outp), "PONG") {
			c := check("redis-auth", "Services", "Redis without a password", "critical", "Any program on the server can read, change or wipe Redis data and use it to write files.")
			c.Fix = "redis"
			add(c)
		} else {
			add(check("redis-auth", "Services", "Redis access", "ok", "The shared Redis needs a password; accounts get their own private Redis."))
		}
	}

	// SSH.
	ssh := GetSSHSettings()
	if ssh.PermitRootLogin == "yes" && ssh.PasswordAuth {
		c := check("ssh-root", "SSH", "Root can sign in over SSH with a password", "warn", "Password guessing against root is the most common attack. Use an SSH key and set root login to keys only.")
		c.Link = "/security/ssh"
		add(c)
	} else {
		add(check("ssh-root", "SSH", "Root SSH sign-in", "ok", "Root: "+ssh.PermitRootLogin+", passwords "+map[bool]string{true: "allowed", false: "off"}[ssh.PasswordAuth]+"."))
	}
	if ssh.Port == 22 {
		c := check("ssh-port", "SSH", "SSH on port 22", "info", "Moving SSH to another port removes most automated login noise (it is not a defence on its own).")
		c.Link = "/security/ssh"
		add(c)
	}

	// Panel access.
	if !TOTPEnabled("root") {
		c := check("panel-2fa", "Panel", "Two-factor sign-in for the server panel", "warn", "A stolen or guessed root password is enough to take the server.")
		c.Link = "/security/access"
		add(c)
	} else {
		add(check("panel-2fa", "Panel", "Two-factor sign-in for the server panel", "ok", "On."))
	}
	if !GetSecuritySettings().AdminAllowlistOn {
		c := check("panel-allowlist", "Panel", "Server panel open to every address", "info", "If you always manage the server from known addresses, allow only those.")
		c.Link = "/security/access"
		add(c)
	}

	// Updates.
	up := GetUpdateSummary(false)
	switch {
	case up.Security > 0:
		c := check("updates", "Updates", "Security updates waiting", "critical", fmt.Sprintf("%d security updates are not installed.", up.Security))
		c.Link = "/maintenance"
		add(c)
	case up.Total > 0:
		c := check("updates", "Updates", "Package updates waiting", "info", fmt.Sprintf("%d updates (none marked security).", up.Total))
		c.Link = "/maintenance"
		add(c)
	default:
		add(check("updates", "Updates", "Packages", "ok", "Up to date (as of the last package list refresh)."))
	}
	if up.RebootRequired {
		c := check("reboot", "Updates", "Restart needed", "warn", "An installed update (often the kernel) only takes effect after a restart.")
		c.Link = "/maintenance"
		add(c)
	}
	if !up.AutoSecurity {
		c := check("auto-updates", "Updates", "Automatic security updates", "warn", "Security fixes are only installed when someone remembers to.")
		c.Fix, c.Link = "auto-updates", "/maintenance"
		add(c)
	} else {
		add(check("auto-updates", "Updates", "Automatic security updates", "ok", "Installed every day."))
	}

	// Isolation between accounts.
	if !procHidden() {
		c := check("hidepid", "Isolation", "Accounts can see each other's processes", "warn", "Without hidepid, every account can list all processes and their command lines (which can contain passwords).")
		c.Fix = "hidepid"
		add(c)
	} else {
		add(check("hidepid", "Isolation", "Process list", "ok", "Each account only sees its own processes."))
	}
	if n := worldReadablePanelFiles(); n > 0 {
		c := check("panel-files", "Isolation", "Panel files readable by accounts", "critical", fmt.Sprintf("%d panel files or folders can be read by hosting accounts.", n))
		c.Fix = "panel-files"
		add(c)
	} else {
		add(check("panel-files", "Isolation", "Panel files", "ok", "Readable by root only."))
	}

	// Kernel.
	weak := []string{}
	for k, v := range sysctlHardening {
		if cur := sysctlValue(k); cur != "" && cur != v {
			weak = append(weak, k)
		}
	}
	if len(weak) > 0 {
		c := check("sysctl", "Kernel", "Kernel network and memory hardening", "warn", fmt.Sprintf("%d settings are weaker than recommended (%s…).", len(weak), weak[0]))
		c.Fix = "sysctl"
		add(c)
	} else {
		add(check("sysctl", "Kernel", "Kernel hardening", "ok", "Recommended settings in place."))
	}

	// Malware.
	ms := LatestMalwareSummary()
	switch {
	case ms.LastScan == 0:
		c := check("malware", "Malware", "Never scanned for malware", "warn", "Uploaded web shells and back doors go unnoticed until they are used.")
		c.Link = "/security/malware"
		add(c)
	case ms.Infected > 0:
		c := check("malware", "Malware", "Malware found", "critical", fmt.Sprintf("The last scan found %d suspicious files.", ms.Infected))
		c.Link = "/security/malware"
		add(c)
	default:
		add(check("malware", "Malware", "Malware scan", "ok", "The last scan found nothing."))
	}

	// Outgoing mail: blacklists and the mail guard.
	if _, err := exec.LookPath("postconf"); err == nil {
		if r := ReadRBLReport(); r != nil && r.Listed > 0 {
			names := []string{}
			for _, x := range r.Results {
				if x.Listed {
					names = append(names, x.Name)
				}
			}
			c := check("mail-rbl", "Mail", "Server IP on mail blacklists", "critical", "Listed on "+strings.Join(names, ", ")+": mail from this server lands in spam or is refused.")
			c.Link = "/emails/outgoing"
			add(c)
		} else if r != nil {
			add(check("mail-rbl", "Mail", "Mail blacklists", "ok", fmt.Sprintf("Not listed on any of the %d lists checked.", len(rblZones))))
		}
		st := mailGuardStatus()
		gs := GetMailGuardSettings()
		switch {
		case st.LocalRelay:
			c := check("mail-relay", "Mail", "Local programs can send mail without logging in", "warn", "Any script on the server can relay mail through port 25, with no limits.")
			c.Link = "/emails/outgoing"
			add(c)
		case !st.Milter || gs.AccountPerHour == 0:
			c := check("mail-guard", "Mail", "No limit on outgoing mail", "warn", "One hacked site could send thousands of spam messages and get the server blacklisted.")
			c.Link = "/emails/outgoing"
			add(c)
		case !st.SenderCheck:
			c := check("mail-sender", "Mail", "Mailboxes can send as any address", "warn", "A logged-in mailbox can forge other domains' addresses.")
			c.Link = "/emails/outgoing"
			add(c)
		default:
			add(check("mail-guard", "Mail", "Outgoing mail protection", "ok", "Sending limits, the sender check and local relay protection are on."))
		}
	}
	return out
}

func worldReadablePanelFiles() int {
	n := 0
	for _, root := range []string{"/etc/akpanel", "/var/lib/akpanel"} {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			top := strings.Split(rel, "/")[0]
			if top == "ssl" || top == "php-cli" || top == "redis" || top == "fpm" || strings.HasSuffix(top, "-sso") {
				if d.IsDir() && p != root {
					return filepath.SkipDir
				}
				return nil
			}
			if fi, err := d.Info(); err == nil && !d.IsDir() && fi.Mode().Perm()&0004 != 0 {
				n++
			}
			return nil
		})
	}
	return n
}

// ApplyAdvisorFix runs one automatic fix.
func ApplyAdvisorFix(id string) error {
	switch id {
	case "firewall":
		return EnableFirewall()
	case "fail2ban":
		return InstallFail2ban()
	case "redis":
		return GetRedisService().EnsureHardened()
	case "panel-files":
		HardenPanelFiles()
		return nil
	case "auto-updates":
		return SetAutoSecurityUpdates(true)
	case "sysctl":
		var b strings.Builder
		b.WriteString("# Managed by AKpanel (Security center)\n")
		keys := make([]string, 0, len(sysctlHardening))
		for k := range sysctlHardening {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s = %s\n", k, sysctlHardening[k])
		}
		if err := os.WriteFile("/etc/sysctl.d/90-akpanel-hardening.conf", []byte(b.String()), 0644); err != nil {
			return err
		}
		_ = exec.Command("sysctl", "--system").Run()
		return nil
	case "hidepid":
		return enableHidePID()
	}
	return fmt.Errorf("no automatic fix for %s", id)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// enableHidePID remounts /proc so accounts only see their own processes. Root and the
// members of the "akpanel-proc" group (none by default) still see everything.
func enableHidePID() error {
	_ = exec.Command("groupadd", "-f", "akpanel-proc").Run()
	out, err := exec.Command("getent", "group", "akpanel-proc").Output()
	if err != nil {
		return fmt.Errorf("could not create the akpanel-proc group")
	}
	gid := strings.Split(strings.TrimSpace(string(out)), ":")[2]
	opts := "defaults,hidepid=invisible,gid=" + gid
	if o, err := exec.Command("mount", "-o", "remount,"+opts[len("defaults,"):], "/proc").CombinedOutput(); err != nil {
		return fmt.Errorf("remount /proc failed: %s", strings.TrimSpace(string(o)))
	}
	b, _ := os.ReadFile("/etc/fstab")
	fstab := regexp.MustCompile(`(?m)^proc\s+/proc\s+.*\n?`).ReplaceAllString(string(b), "")
	if !strings.HasSuffix(fstab, "\n") && fstab != "" {
		fstab += "\n"
	}
	fstab += "proc /proc proc " + opts + " 0 0\n"
	if err := os.WriteFile("/etc/fstab", []byte(fstab), 0644); err != nil {
		return err
	}
	// systemd-logind needs to see sessions' processes.
	_ = os.MkdirAll("/etc/systemd/system/systemd-logind.service.d", 0755)
	_ = os.WriteFile("/etc/systemd/system/systemd-logind.service.d/akpanel-hidepid.conf", []byte("[Service]\nSupplementaryGroups=akpanel-proc\n"), 0644)
	_ = exec.Command("systemctl", "daemon-reload").Run()
	return nil
}
