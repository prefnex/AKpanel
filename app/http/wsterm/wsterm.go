// Package wsterm serves the administrator's web terminal over a WebSocket. It is called by
// the panel's front listener (main.go) before requests reach the framework, because the
// connection is hijacked and lives for the whole session.
package wsterm

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"goravel/app/services"
)

const (
	// Path is where the terminal WebSocket is served.
	Path        = "/api/terminal/ws"
	idleTimeout = 30 * time.Minute
	maxSession  = 12 * time.Hour
	maxInput    = 64 << 10
)

var (
	sessionsMu sync.Mutex
	open       int
)

// sameOrigin refuses cross-site WebSocket connections (a page on another site could
// otherwise open one with the administrator's cookie).
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// tokens are the credentials a request carries, in the order the rest of the API uses them:
// the stored token first (sent as the "akpanel.token.<jwt>" subprotocol — never in the
// URL), then the session cookie. A browser can hold an old cookie (a session that ended, or
// one from before the server was reinstalled) next to a valid stored token.
type credential struct{ token, proto string }

func tokens(r *http.Request) []credential {
	var out []credential
	for _, p := range websocket.Subprotocols(r) {
		if strings.HasPrefix(p, "akpanel.token.") {
			out = append(out, credential{strings.TrimPrefix(p, "akpanel.token."), p})
		}
	}
	if c, err := r.Cookie("ak_session"); err == nil && c.Value != "" {
		out = append(out, credential{c.Value, ""})
	}
	return out
}

// refuse upgrades the connection only to say why it is refused: a browser never sees the
// status of a failed handshake, only "connection closed" (code 1006).
func refuse(w http.ResponseWriter, r *http.Request, protos []string, msg string, status int) {
	log.Printf("[AKpanel] terminal refused for %s: %s", r.RemoteAddr, msg)
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var hdr http.Header
	if len(protos) > 0 {
		hdr = http.Header{"Sec-WebSocket-Protocol": {protos[0]}}
	}
	conn, err := up.Upgrade(w, r, hdr)
	if err != nil {
		http.Error(w, msg, status)
		return
	}
	b, _ := json.Marshal(map[string]string{"t": "error", "d": msg})
	_ = conn.WriteMessage(websocket.TextMessage, b)
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4000+status%1000, ""), time.Now().Add(time.Second))
	_ = conn.Close()
}

type message struct {
	T    string `json:"t"` // i = input, r = resize, p = ping
	D    string `json:"d"`
	Cols uint16 `json:"c"`
	Rows uint16 `json:"r"`
}

// Serve upgrades the request and runs one shell for it.
func Serve(w http.ResponseWriter, r *http.Request, clientIP string) {
	if !sameOrigin(r) {
		// Cross-site: no upgrade, so a foreign page learns nothing.
		log.Printf("[AKpanel] terminal refused for %s: origin %q is not %q", r.RemoteAddr, r.Header.Get("Origin"), r.Host)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var tok, proto string
	for _, c := range tokens(r) {
		if _, ok := services.NewAuthService().ValidateRequest(c.token, services.TokenScopeAdmin, clientIP); ok {
			tok, proto = c.token, c.proto
			break
		}
	}
	if tok == "" {
		refuse(w, r, websocket.Subprotocols(r), "Your panel session is not valid any more: sign in again.", http.StatusUnauthorized)
		return
	}
	sessionsMu.Lock()
	if open >= 8 {
		sessionsMu.Unlock()
		refuse(w, r, websocket.Subprotocols(r), "Too many terminal sessions are open (8): close one first.", http.StatusTooManyRequests)
		return
	}
	open++
	sessionsMu.Unlock()
	defer func() { sessionsMu.Lock(); open--; sessionsMu.Unlock() }()

	up := websocket.Upgrader{
		ReadBufferSize: 8192, WriteBufferSize: 32768,
		CheckOrigin: sameOrigin,
	}
	var hdr http.Header
	if proto != "" {
		hdr = http.Header{"Sec-WebSocket-Protocol": {proto}}
	}
	conn, err := up.Upgrade(w, r, hdr)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(maxInput)

	cols, rows := uint16(120), uint16(32)
	sh, err := services.StartRootShell(clientIP, cols, rows)
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"t":"error","d":"`+strings.ReplaceAll(err.Error(), `"`, `'`)+`"}`))
		return
	}
	var writeMu sync.Mutex
	send := func(kind int, b []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(kind, b)
	}
	reason := "closed"
	done := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)

	// When the shell ends, or the panel session behind this terminal is signed out, revoked
	// or expires, close the socket so the read loop below returns at once.
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-done:
				_ = conn.Close()
				return
			case <-tick.C:
				if _, ok := services.NewAuthService().ValidateRequest(tok, services.TokenScopeAdmin, clientIP); !ok {
					_ = send(websocket.TextMessage, []byte(`{"t":"error","d":"Your panel session ended: sign in again."}`))
					_ = conn.Close()
					return
				}
			}
		}
	}()

	// Shell → browser.
	go func() {
		defer close(done)
		buf := make([]byte, 32768)
		for {
			n, err := sh.PTY.Read(buf)
			if n > 0 {
				if send(websocket.BinaryMessage, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				_ = send(websocket.TextMessage, []byte(`{"t":"exit"}`))
				return
			}
		}
	}()

	// Browser → shell, with idle and lifetime limits.
	deadline := time.Now().Add(maxSession)
	for {
		limit := time.Now().Add(idleTimeout)
		if limit.After(deadline) {
			limit = deadline
		}
		_ = conn.SetReadDeadline(limit)
		kind, data, err := conn.ReadMessage()
		if err != nil {
			select {
			case <-done:
				reason = "shell exited"
			default:
			}
			if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
				reason = "idle timeout"
				_ = send(websocket.TextMessage, []byte(`{"t":"timeout"}`))
			}
			break
		}
		if kind == websocket.BinaryMessage {
			_, _ = sh.PTY.Write(data)
			continue
		}
		var m message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.T {
		case "i":
			_, _ = sh.PTY.Write([]byte(m.D))
		case "r":
			sh.Resize(m.Cols, m.Rows)
		case "p":
			_ = send(websocket.TextMessage, []byte(`{"t":"pong"}`))
		}
		select {
		case <-done:
			reason = "shell exited"
			sh.Close(reason)
			return
		default:
		}
	}
	sh.Close(reason)
	<-done
}
