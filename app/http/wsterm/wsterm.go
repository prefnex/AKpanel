// Package wsterm serves the administrator's web terminal over a WebSocket. It is called by
// the panel's front listener (main.go) before requests reach the framework, because the
// connection is hijacked and lives for the whole session.
package wsterm

import (
	"encoding/json"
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

// token comes from the session cookie or, for clients that keep it in storage, from the
// "akpanel.token.<jwt>" subprotocol — never from the URL.
func token(r *http.Request) (string, string) {
	if c, err := r.Cookie("ak_session"); err == nil && c.Value != "" {
		return c.Value, ""
	}
	for _, p := range websocket.Subprotocols(r) {
		if strings.HasPrefix(p, "akpanel.token.") {
			return strings.TrimPrefix(p, "akpanel.token."), p
		}
	}
	return "", ""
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
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	tok, proto := token(r)
	if _, ok := services.NewAuthService().ValidateRequest(tok, services.TokenScopeAdmin, clientIP); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	sessionsMu.Lock()
	if open >= 8 {
		sessionsMu.Unlock()
		http.Error(w, "too many terminal sessions", http.StatusTooManyRequests)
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
