package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goravel/app/models"
)

// Service subdomains (cpanel. webmail. mail. ftp. …) ride on their domain's certificate.
// Let's Encrypt fails the whole order when one name does not validate, so names whose
// public DNS does not point at this server are left out up front, and any name the
// domain's certificate still does not cover gets a certificate of its own.

// publicResolvers answer the way Let's Encrypt sees DNS; the server's own resolver may
// be the local BIND, which knows zones the world has not been delegated yet.
var publicResolvers = []string{"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53"}

// lookupPublic resolves host through public resolvers. known is false when none answered.
func lookupPublic(host string) (ips []net.IP, known bool) {
	for _, server := range publicResolvers {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, "udp", server)
		}}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		addrs, err := r.LookupIPAddr(ctx, host)
		cancel()
		if err == nil {
			for _, a := range addrs {
				ips = append(ips, a.IP)
			}
			return ips, true
		}
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, true // NXDOMAIN / no records: a definite answer
		}
	}
	return nil, false
}

// localIPs lists every address on this host plus the detected public IPv4 (NAT setups).
func localIPs() map[string]bool {
	out := map[string]bool{}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				out[n.IP.String()] = true
			}
		}
	}
	if ip := strings.TrimSpace(NewDNSService().GetSystemIPv4()); ip != "" {
		out[ip] = true
	}
	return out
}

// hostPointsHere: (true, true) when public DNS resolves host to this server,
// (false, true) when it resolves elsewhere or not at all, (_, false) when DNS could not
// be asked (offline resolvers) — callers then keep the name and let the CA decide.
func hostPointsHere(host string, local map[string]bool) (bool, bool) {
	ips, known := lookupPublic(host)
	if !known {
		return false, false
	}
	for _, ip := range ips {
		if local[ip.String()] {
			return true, true
		}
	}
	return false, true
}

// acmeReadyHosts keeps the hosts that can pass HTTP-01 here (or whose DNS is unknown).
func acmeReadyHosts(hosts []string, logf func(string)) []string {
	if len(hosts) == 0 {
		return nil
	}
	local := localIPs()
	var keep []string
	for _, h := range hosts {
		here, known := hostPointsHere(h, local)
		if known && !here {
			logf(fmt.Sprintf("%s: public DNS does not point at this server — left out of the certificate", h))
			continue
		}
		keep = append(keep, h)
	}
	return keep
}

// issueUncoveredServiceHosts gives every service subdomain in hosts that the domain's
// certificate does not cover a certificate of its own (/etc/akpanel/ssl/<host>/), and
// returns how many it issued. Caller holds a.mu.
func (a *ACMEService) issueUncoveredServiceHosts(domain string, hosts []string, logf func(string)) int {
	if !a.isAcmeAvailable() {
		return 0
	}
	missing := a.uncoveredServiceHosts(domain, hosts)
	issued := 0
	for _, h := range acmeReadyHosts(missing, logf) {
		dir := filepath.Join(a.sslBaseDir, h)
		_ = os.MkdirAll("/var/www/html/.well-known/acme-challenge", 0755)
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		out, err := a.command(ctx, "--issue", "-d", h, "-w", "/var/www/html", "--server", "letsencrypt", "--force")
		cancel()
		a.logACME("service host "+h, string(out))
		if err != nil {
			logf(h + ": certificate request failed (see /var/log/akpanel/acme.log)")
			continue
		}
		_ = os.MkdirAll(dir, 0755)
		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		_, err = a.command(ctx, "--install-cert", "-d", h,
			"--key-file", filepath.Join(dir, "privkey.pem"),
			"--fullchain-file", filepath.Join(dir, "fullchain.pem"),
			"--reloadcmd", "service nginx reload 2>/dev/null || true; service apache2 reload 2>/dev/null || true")
		cancel()
		if err == nil {
			issued++
			logf(h + ": certificate issued")
		}
	}
	return issued
}

// uncoveredServiceHosts: hosts that neither the domain's trusted certificate nor a valid
// certificate of their own covers.
func (a *ACMEService) uncoveredServiceHosts(domain string, hosts []string) []string {
	var names []string
	if info, ok := InspectCertificateFile(filepath.Join(a.sslBaseDir, domain, "fullchain.pem")); ok && !info.SelfSigned {
		names = info.DNSNames
	}
	var missing []string
	for _, h := range hosts {
		if certCovers(names, h) {
			continue
		}
		if own, ok := InspectCertificateFile(filepath.Join(a.sslBaseDir, h, "fullchain.pem")); ok &&
			!own.SelfSigned && own.DaysLeft > 30 && certCovers(own.DNSNames, h) {
			continue
		}
		missing = append(missing, h)
	}
	return missing
}

// EnsureServiceHostCertificates gives the service subdomains of every site with a trusted
// certificate the certificate they are missing, then re-renders their vhosts. It repairs
// sites whose certificate was issued before their DNS pointed here, or before the site
// existed (accounts created by older releases), and retries names that failed earlier.
func (a *ACMEService) EnsureServiceHostCertificates() int {
	if panelOrm() == nil || !a.isAcmeAvailable() {
		return 0
	}
	var rows []models.Website
	if err := panelOrm().Query().Find(&rows); err != nil {
		return 0
	}
	total := 0
	for _, row := range rows {
		d := strings.ToLower(strings.TrimSpace(row.Domain))
		info, ok := InspectCertificateFile(filepath.Join(a.sslBaseDir, d, "fullchain.pem"))
		if d == "" || !ok || info.SelfSigned {
			continue // no trusted certificate for the site itself yet
		}
		hosts := SiteServiceHosts(d)
		if len(a.uncoveredServiceHosts(d, hosts)) == 0 {
			continue
		}
		a.mu.Lock()
		n := a.issueUncoveredServiceHosts(d, hosts, func(m string) { a.logACME("note "+d, m) })
		a.mu.Unlock()
		if n > 0 {
			total += n
			_ = GetWebStack().RefreshDomainAndServices(d)
		}
	}
	return total
}

var serviceCertWatcher sync.Once

// StartServiceCertWatcher runs EnsureServiceHostCertificates shortly after start and then
// every 6 hours (Let's Encrypt allows 5 failed validations per host per hour).
func StartServiceCertWatcher() {
	serviceCertWatcher.Do(func() {
		go func() {
			time.Sleep(90 * time.Second)
			for {
				NewACMEService().EnsureServiceHostCertificates()
				time.Sleep(6 * time.Hour)
			}
		}()
	})
}

func (a *ACMEService) command(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, a.acmeBin, args...).CombinedOutput()
}

func (a *ACMEService) logACME(title, output string) {
	_ = os.MkdirAll("/var/log/akpanel", 0755)
	f, err := os.OpenFile("/var/log/akpanel/acme.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "\n=== ACME %s [%s] ===\n%s\n", title, time.Now().Format(time.RFC3339), output)
}
