package main

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	nethttp "net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"goravel/app/facades"
	"goravel/app/http/wsterm"
	"goravel/app/services"
	"goravel/bootstrap"
)

var (
	tlsCertCacheMu sync.RWMutex
	tlsCertCache   *tls.Certificate
	tlsCertKey     string
	tlsCertMod     time.Time
)

func resolveCertPaths() (certPath, keyPath string) {
	certPath = "/etc/akpanel/ssl/server/fullchain.pem"
	keyPath = "/etc/akpanel/ssl/server/privkey.pem"
	if _, err := os.Stat(certPath); os.IsNotExist(err) {
		certPath = "/etc/ssl/certs/akpanel-selfsigned.crt"
		keyPath = "/etc/ssl/private/akpanel-selfsigned.key"
	}
	if _, err := os.Stat(certPath); os.IsNotExist(err) {
		acme := services.NewACMEService()
		c, k, _ := acme.GenerateSelfSigned("localhost")
		certPath = c
		keyPath = k
	}
	return certPath, keyPath
}

// getHostCertificate loads the active panel TLS certificate (cached until file mtime changes).
func getHostCertificate(info *tls.ClientHelloInfo) (*tls.Certificate, error) {
	certPath, keyPath := resolveCertPaths()
	cacheKey := certPath + "|" + keyPath

	certInfo, err := os.Stat(certPath)
	if err != nil {
		return nil, err
	}
	keyInfo, err := os.Stat(keyPath)
	if err != nil {
		return nil, err
	}
	modTime := certInfo.ModTime()
	if keyInfo.ModTime().After(modTime) {
		modTime = keyInfo.ModTime()
	}

	tlsCertCacheMu.RLock()
	if tlsCertCache != nil && tlsCertKey == cacheKey && !modTime.After(tlsCertMod) {
		cached := tlsCertCache
		tlsCertCacheMu.RUnlock()
		return cached, nil
	}
	tlsCertCacheMu.RUnlock()

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, err
	}

	tlsCertCacheMu.Lock()
	tlsCertCache = &cert
	tlsCertKey = cacheKey
	tlsCertMod = modTime
	tlsCertCacheMu.Unlock()
	return &cert, nil
}

// cmuxListener inspects the first byte of incoming TCP connection to transparently handle both TLS (HTTPS) and plain HTTP on the same port
type cmuxListener struct {
	net.Listener
	tlsConfig *tls.Config
}

type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

func (l *cmuxListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}

		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 1)
		n, err := conn.Read(buf)
		_ = conn.SetReadDeadline(time.Time{})

		if err != nil {
			// Client disconnected before sending bytes (e.g. port scan, TCP probe, aborted conn).
			// Safely close this single connection and loop to accept the next one without killing the listener.
			conn.Close()
			continue
		}

		combinedReader := io.MultiReader(bytes.NewReader(buf[:n]), conn)
		bConn := &bufferedConn{
			Conn: conn,
			r:    combinedReader,
		}

		// 0x16 is the first byte of a TLS Handshake (Record Type: Handshake)
		if buf[0] == 0x16 && l.tlsConfig != nil {
			tlsConn := tls.Server(bConn, l.tlsConfig)
			return tlsConn, nil
		}

		// Plain HTTP connection
		return bConn, nil
	}
}

// peerClientIP is the caller's address. Our own nginx sends the real address in X-Real-IP
// together with its secret; anyone else's header is ignored.
func peerClientIP(r *nethttp.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	// Only our nginx (proved by its secret) may say who the client is; any other local
	// process (a hosting account's script) is just 127.0.0.1.
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() && services.TrustedProxy(r.Header.Get(services.ProxyHeader)) {
		if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(real) != nil {
			return real
		}
	}
	return host
}

// setSecurityHeaders applies baseline browser hardening to every panel response.
// The CSP itself is attached to the SPA shell (routes/spa.go) so proxied tools keep working.
func setSecurityHeaders(w nethttp.ResponseWriter, r *nethttp.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if r.TLS != nil {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

// createPanelHandler creates an HTTP/HTTPS handler with reverse proxy to internal Goravel backend and automatic HTTP->HTTPS redirect
func createPanelHandler(targetURL string, port string, scope string) nethttp.Handler {
	target, _ := url.Parse(targetURL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &nethttp.Transport{
		Proxy:                 nethttp.ProxyFromEnvironment,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	originalDirector := proxy.Director

	proxy.Director = func(req *nethttp.Request) {
		originalDirector(req)
		// Overwrite (never append) client-identity headers so callers cannot spoof them —
		// except that our own nginx (a loopback peer) passes the real client address on.
		req.Header.Set("X-Real-IP", peerClientIP(req))
		// Proves to the internal port that this came through the front listener; the nginx
		// secret is not passed on (it only vouches for X-Real-IP, checked above).
		req.Header.Set(services.FrontHeader, services.FrontToken())
		req.Header.Del(services.ProxyHeader)
		req.Header.Set("X-Forwarded-Port", port)
		req.Header.Set("X-Panel-Scope", scope)
		if req.TLS != nil {
			req.Header.Set("X-Forwarded-Proto", "https")
		} else {
			req.Header.Set("X-Forwarded-Proto", "http")
		}
	}

	allowPlainHTTP := os.Getenv("AKPANEL_ALLOW_PLAIN_HTTP") == "1"

	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		setSecurityHeaders(w, r)
		// The admin panel can be limited to known addresses (Security → Panel access).
		if scope == "admin" && !services.AdminIPAllowed(peerClientIP(r)) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(nethttp.StatusForbidden)
			_, _ = w.Write([]byte("403 Forbidden: this address may not reach the server panel.\nOn the server, run: akpanel-security-reset\n"))
			return
		}
		// The web terminal is a long-lived WebSocket: served here, never through the framework.
		if scope == "admin" && r.URL.Path == wsterm.Path {
			wsterm.Serve(w, r, peerClientIP(r))
			return
		}
		if r.TLS == nil && !allowPlainHTTP {
			// Credentials must never cross the wire in clear text, including when the panel is
			// reached by bare IP: the self-signed fallback certificate covers that case.
			host := r.Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			targetHTTPS := fmt.Sprintf("https://%s:%s%s", host, port, r.URL.RequestURI())
			nethttp.Redirect(w, r, targetHTTPS, nethttp.StatusMovedPermanently)
			return
		}

		proxy.ServeHTTP(w, r)
	})
}

func startPanelListener(addr string, port string, scope string, targetURL string, tlsConfig *tls.Config) {
	for {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			log.Printf("❌ Failed to bind %s on %s: %v", scope, addr, err)
			time.Sleep(2 * time.Second)
			continue
		}

		muxLn := &cmuxListener{
			Listener:  ln,
			tlsConfig: tlsConfig,
		}

		handler := createPanelHandler(targetURL, port, scope)
		server := &nethttp.Server{
			Handler:      handler,
			ReadTimeout:  120 * time.Second,
			WriteTimeout: 120 * time.Second,
			IdleTimeout:  120 * time.Second,
			TLSConfig:    tlsConfig,
		}

		log.Printf("🌟 [AKpanel] %s Panel listening on https://%s (HTTP auto-redirect enabled)", strings.Title(scope), addr)
		if err := server.Serve(muxLn); err != nil && err != nethttp.ErrServerClosed {
			log.Printf("⚠️ [AKpanel] %s server restarted after error: %v", scope, err)
			time.Sleep(1 * time.Second)
		} else {
			break
		}
	}
}

// Version is set at build time (-X main.Version=vX.Y.Z).
var Version = "dev"

func main() {
	services.PanelVersion = Version
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(Version)
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "--apply-update" {
		// Second half of a self-update, run outside the akpanel service (panel_update_apply.go).
		if err := services.ApplyPanelUpdate(os.Args[2]); err != nil {
			log.Printf("update: %v", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--security-reset" {
		// Lockout recovery: turns off the admin IP allowlist and root two-factor sign-in.
		if err := services.ResetAdminAccessSecurity(); err != nil {
			log.Fatalf("security reset failed: %v", err)
		}
		log.Println("Admin IP allowlist and root two-factor sign-in are off.")
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--bootstrap-services" {
		if err := services.BootstrapPanelServices(); err != nil {
			log.Printf("⚠️ [AKpanel] bootstrap finished with errors: %v", err)
			os.Exit(1)
		}
		log.Println("✅ [AKpanel] service bootstrap complete")
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "--server-defaults" {
		// Used by install.sh, which shows the FAIL and NOTE lines.
		r := services.SetupServerDefaults()
		for _, m := range r.Failures {
			fmt.Println("FAIL|" + m)
		}
		for _, m := range r.Notes {
			fmt.Println("NOTE|" + m)
		}
		fmt.Println("DONE|")
		return
	}

	services.EnsurePanelMariaDB()
	app := bootstrap.Boot()
	go services.KeepDiskQuotaOn()

	tlsConfig := &tls.Config{
		GetCertificate: getHostCertificate,
		MinVersion:     tls.VersionTLS12,
	}

	// 1. Start concurrent Admin Panel listener on Port 2087 (HTTPS/HTTP)
	go func() {
		// Wait for internal Goravel backend on 2088
		for i := 0; i < 30; i++ {
			time.Sleep(300 * time.Millisecond)
			hreq, _ := nethttp.NewRequest("GET", "http://127.0.0.1:2088/api/auth/me", nil)
			hreq.Header.Set(services.FrontHeader, services.FrontToken())
			resp, err := nethttp.DefaultClient.Do(hreq)
			if err == nil {
				resp.Body.Close()
				break
			}
		}

		go startPanelListener("0.0.0.0:2087", "2087", "admin", "http://127.0.0.1:2088", tlsConfig)
		go startPanelListener("0.0.0.0:2083", "2083", "client", "http://127.0.0.1:2088", tlsConfig)
	}()

	_ = facades.Artisan().Call("migrate")
	go services.StartPanelDBReplica()
	go services.RepairOnBoot()
	go services.StartPanelUpdater()

	log.Println("👑 [AKpanel] Starting Goravel Core Backend Engine on 127.0.0.1:2088...")
	app.Start()
}
