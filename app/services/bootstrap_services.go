package services

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"goravel/app/paths"
	"goravel/app/templates"
)

// BootstrapPanelServices provisions everything the panel normally repairs lazily in
// background goroutines: the panel schema, Dovecot/Postfix wiring, Roundcube, phpMyAdmin
// and the two internal nginx listeners they are proxied to.
//
// The installer calls this synchronously (`akpanel --bootstrap-services`) so a freshly
// installed VPS can serve /webmail and /phpmyadmin on the very first click instead of
// returning 502 until the first panel boot happens to finish its goroutines.
func BootstrapPanelServices() error {
	steps := []struct {
		name string
		run  func() error
	}{
		{"panel database", func() error {
			EnsurePanelMariaDB()
			return nil
		}},
		{"dovecot auth", func() error {
			return GetMailAuthService().EnsureDovecotConfig()
		}},
		{"postfix virtual mailboxes", func() error {
			if err := GetMailAuthService().EnsurePostfixVirtualConfig(); err != nil {
				return err
			}
			return NewEmailService().RebuildPostfixMailboxMaps()
		}},
		{"postfix identity and milters", func() error {
			GetMailAuthService().EnsureMailIdentity()
			NewDNSService().RepairDKIMKeys()
			NewMailPolicyService().ApplyAll()
			return nil
		}},
		{"sieve autoresponders", func() error {
			NewMailSieveService().RenderAll()
			return nil
		}},
		{"roundcube webmail", func() error {
			NewEmailService().EnsureRoundcubeWebmail()
			return nil
		}},
		{"phpmyadmin", func() error {
			NewDatabaseService().EnsurePhpMyAdminSetup()
			return nil
		}},
		{"php cli default", func() error {
			NewPHPManagerService().EnsureCLIDefault()
			return nil
		}},
		{"panel tools php", func() error {
			PatchRoundcubeForNewPHP()
			if v := paths.PanelToolsPHPVersion(); paths.PinnedToolsPHPVersion() != v {
				_ = os.WriteFile(paths.PHPToolsConf, []byte(v+"\n"), 0644)
			}
			return nil
		}},
		{"ssh jail", func() error {
			EnsureSSHJail()
			SyncAccountCLIVersions()
			return nil
		}},
		{"pure-ftpd", func() error {
			ftp := GetFTPService()
			if err := ftp.EnsureConfigured(); err != nil {
				return err
			}
			ftp.EnsurePassiveFirewall()
			ftp.EnsureBruteForceProtection()
			return nil
		}},
		{"web server mode", func() error {
			// Applies the installer's chosen mode end to end: ports, modules, Varnish,
			// every vhost and the Roundcube/phpMyAdmin loopback listeners.
			res, err := GetWebStack().ApplyMode(CurrentMode())
			for _, l := range res.Log {
				fmt.Println("bootstrap: webstack:", l)
			}
			return err
		}},
	}

	var firstErr error
	for _, step := range steps {
		if err := step.run(); err != nil {
			fmt.Fprintf(os.Stderr, "bootstrap: %s failed: %v\n", step.name, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		fmt.Printf("bootstrap: %s ready\n", step.name)
	}

	for _, probe := range []struct {
		label string
		addr  string
		url   string
	}{
		{"roundcube", "127.0.0.1:8086", "http://127.0.0.1:8086/"},
		{"phpmyadmin", "127.0.0.1:8085", "http://127.0.0.1:8085/"},
	} {
		if err := waitForHTTP(probe.addr, probe.url, 20*time.Second); err != nil {
			fmt.Fprintf(os.Stderr, "bootstrap: %s backend not answering on %s: %v\n", probe.label, probe.addr, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		fmt.Printf("bootstrap: %s backend answering on %s\n", probe.label, probe.addr)
	}
	return firstErr
}

// RepairOnBoot re-applies the idempotent half of the bootstrap stack every time the panel
// process starts. BootstrapPanelServices only ever runs once, from the installer, and at
// that point the machine may still carry the provider's default hostname — which makes
// EnsureMailIdentity bail out and leaves Postfix announcing a non-FQDN HELO forever.
// Re-running here also picks up config that landed after the last daemon restart.
func RepairOnBoot() {
	steps := []struct {
		name string
		run  func()
	}{
		// First: the multi-server cluster listener (port 2090, mutual TLS) when this server is in one.
		{"cluster", func() {
			if err := StartClusterServer(); err != nil {
				log.Printf("⚠️ [AKpanel] cluster: %v", err)
			}
		}},
		{"panel file permissions", HardenPanelFilePermissions},
		{"php cli default", func() { NewPHPManagerService().EnsureCLIDefault() }},
		{"account php cli", SyncAccountCLIVersions},
		// Re-applies the Roundcube PHP 8.5 patch after package updates and keeps the tools
		// on a PHP version that runs them.
		{"panel tools php", func() {
			st := EnsurePanelToolsPHP(func(l string) { log.Printf("[AKpanel] %s", l) })
			if st.Message != "" {
				log.Printf("⚠️ [AKpanel] boot repair: %s", st.Message)
			}
		}},
		// Migrates servers off the frozen ondrej PPA and picks up new sury releases daily.
		{"php repository watch", func() { NewPHPManagerService().WatchPHPRepository() }},
		{"backup scheduler", StartBackupScheduler},
		{"phpmyadmin config", func() {
			if _, err := os.Stat("/usr/share/phpmyadmin"); err == nil {
				NewDatabaseService().EnsurePhpMyAdminSetup()
			}
		}},
		// Homes of older releases were open to every account on the server.
		{"private homes", func() {
			if n := SecureAllHomes(); n > 0 {
				log.Printf("[AKpanel] boot repair: %d home directories closed to other accounts", n)
			}
		}},
		// Re-renders every vhost so template fixes (isolation, upload size, streaming) reach
		// servers installed by an older release. nginx -t / configtest gate it; failures roll
		// back, and the panel's own vhosts are then tried alone.
		{"vhosts", func() {
			// A template edited before this protection existed renders sites without it.
			for _, e := range []string{"nginx", "apache"} {
				if src, edited, err := templates.Source(e, "site.conf.tmpl"); err == nil && edited && !strings.Contains(src, ".AccountHome") {
					log.Printf("⚠️ [AKpanel] your edited %s/site.conf.tmpl does not keep accounts apart (symlinks, .htaccess): reset it or merge the shipped version (Web Servers → Templates)", e)
				}
			}
			if _, err := GetWebStack().RebuildAll(); err != nil {
				log.Printf("⚠️ [AKpanel] boot repair: site vhosts kept as they were: %v", err)
				if _, err := GetWebStack().RebuildServices(); err != nil {
					log.Printf("⚠️ [AKpanel] boot repair: service vhosts: %v", err)
				}
			}
		}},
		{"postfix identity", func() { GetMailAuthService().EnsureMailIdentity() }},
		{"dkim key repair", func() {
			if repaired := NewDNSService().RepairDKIMKeys(); len(repaired) > 0 {
				log.Printf("🔑 [AKpanel] regenerated unusable DKIM keys for: %v", repaired)
			}
		}},
		{"mail policy and dkim", func() { NewMailPolicyService().ApplyAll() }},
		{"postfix mailbox maps", func() { _ = NewEmailService().RebuildPostfixMailboxMaps() }},
		{"pure-ftpd", func() {
			ftp := GetFTPService()
			if err := ftp.EnsureConfigured(); err != nil {
				log.Printf("⚠️ [AKpanel] boot repair: pure-ftpd: %v", err)
				return
			}
			ftp.EnsurePassiveFirewall()
			ftp.EnsureBruteForceProtection()
		}},
		// Resolve package/override limits for every account and apply them: resource slices,
		// per-account PHP-FPM masters (accounts from older panels move out of the shared
		// pool.d here), ulimits and quotas. Then keep measuring usage.
		{"account limits", func() {
			for _, u := range NewUserAccountService().ListUsersNoRefresh() {
				if err := ApplyAccountLimits(u.Username); err != nil {
					log.Printf("⚠️ [AKpanel] boot repair: limits for %s: %v", u.Username, err)
				}
			}
			StartAccountEnforcer()
		}},
		// Zone journals in /var/lib/bind, so DNS-01 (wildcard certificates) can update zones.
		{"bind zone stanzas", func() {
			if n, err := NewDNSService().RepairBindStanzas(); err != nil {
				log.Printf("⚠️ [AKpanel] boot repair: bind zone stanzas: %v", err)
			} else if n > 0 {
				log.Printf("[AKpanel] boot repair: %d BIND zone stanza(s) updated", n)
			}
		}},
		// Panel files are root-only; Redis never runs without authentication.
		{"panel file permissions", func() { HardenPanelFiles(); StartPermissionGuard(); InstallSecurityResetTool() }},
		{"malware scan schedule", StartMalwareSchedule},
		{"redis hardening", func() {
			if redisServerBin() != "" {
				_ = GetRedisService().EnsureHardened()
				RefreshAccountRedis()
			}
		}},
		// cpanel./webmail./… of a site whose certificate left them out get their own.
		{"service subdomain certificates", StartServiceCertWatcher},
		// Outgoing mail limits, spam scan, sender check, PHP mail() and the blacklist monitor.
		{"mail guard", StartMailGuard},
	}

	for _, step := range steps {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("⚠️ [AKpanel] boot repair: %s panicked: %v", step.name, r)
				}
			}()
			step.run()
		}()
	}
}

func waitForHTTP(addr, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 3 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			lastErr = err
			time.Sleep(500 * time.Millisecond)
			continue
		}
		_ = conn.Close()

		resp, err := client.Get(url)
		if err != nil {
			lastErr = err
			time.Sleep(500 * time.Millisecond)
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("http status %d", resp.StatusCode)
			time.Sleep(500 * time.Millisecond)
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("timed out")
	}
	return lastErr
}
