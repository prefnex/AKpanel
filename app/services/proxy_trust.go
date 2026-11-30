package services

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"os"
	"sync"
)

// Who may talk to the panel's internal port (127.0.0.1:2088). Hosting accounts run code
// on this machine, so "it came from loopback" proves nothing: a site's PHP could call the
// internal port, skip the front listener's checks (admin IP allowlist, client/admin port
// split) and pick its own X-Real-IP to dodge the sign-in rate limit. Only two callers are
// legitimate, and each proves itself with a secret header:
//
//   - the front listener (ports 2083/2087, same process): X-AKpanel-Front, a random value
//     made at every start and never written anywhere;
//   - nginx (cpanel.<domain>): X-AKpanel-Proxy, stored in a root-only snippet that nginx
//     reads as root while loading its configuration.
//
// X-Real-IP is trusted only on requests that carry one of them.

const (
	FrontHeader         = "X-AKpanel-Front"
	ProxyHeader         = "X-AKpanel-Proxy"
	proxySecretSnippet  = "/etc/nginx/snippets/akpanel-proxy-secret.conf"
	proxySecretFileName = "panel_proxy_secret"
)

var (
	frontOnce  sync.Once
	frontToken string
)

// FrontToken is the in-memory secret the front listener adds to every forwarded request.
func FrontToken() string {
	frontOnce.Do(func() {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		frontToken = hex.EncodeToString(b)
	})
	return frontToken
}

// ProxySecret is the secret our nginx sends (kept in /etc/akpanel/secrets).
func ProxySecret() string { return persistSecret(proxySecretFileName, 40) }

func secretMatch(got, want string) bool {
	return got != "" && want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// TrustedFront reports whether a request came through the front listener.
func TrustedFront(header string) bool { return secretMatch(header, FrontToken()) }

// TrustedProxy reports whether a request came through our nginx.
func TrustedProxy(header string) bool { return secretMatch(header, ProxySecret()) }

// WriteProxySecretSnippet writes the nginx snippet that adds the proxy secret (root-only).
func WriteProxySecretSnippet() error {
	_ = os.MkdirAll("/etc/nginx/snippets", 0755)
	body := "# Managed by AKpanel — proves to the panel that a request came through this nginx.\n" +
		"proxy_set_header " + ProxyHeader + " \"" + ProxySecret() + "\";\n"
	if _, err := writeFileIfChanged(proxySecretSnippet, body, 0600); err != nil {
		return err
	}
	return os.Chmod(proxySecretSnippet, 0600)
}
