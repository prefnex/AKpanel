package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The cluster channel: an HTTPS listener on port 2090 that only speaks mutual TLS with
// certificates from the cluster CA. The one exception is the primary's /v1/join, which a
// new server calls before it has a certificate; it is protected by the one-time token and
// by the address the token was made for.

var (
	clusterSrvMu sync.Mutex
	clusterSrv   *http.Server
	pollOnce     sync.Once
)

func writeClusterJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func clusterErr(w http.ResponseWriter, code int, msg string) {
	writeClusterJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func remoteIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// StartClusterServer starts the cluster listener when this server is in a cluster.
func StartClusterServer() error {
	cfg := GetClusterConfig()
	if cfg.Role == "standalone" {
		return nil
	}
	clusterSrvMu.Lock()
	defer clusterSrvMu.Unlock()
	if clusterSrv != nil {
		return nil
	}
	pool, _, err := clusterCAPool()
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		writeClusterJSON(w, 200, map[string]any{"ok": true, "role": GetClusterConfig().Role})
	})
	mux.HandleFunc("/v1/join", handleClusterJoin)
	// Self-update, asked by the primary one server at a time (cluster_update.go).
	mux.HandleFunc("/v1/update", handleClusterUpdate)
	mux.HandleFunc("/v1/info", func(w http.ResponseWriter, r *http.Request) {
		if peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true, "info": CollectNodeInfo()})
	})
	// Account actions the primary forwards (cluster_accounts.go).
	mux.HandleFunc("/v1/panel", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		var c panelCall
		if json.NewDecoder(r.Body).Decode(&c) != nil {
			clusterErr(w, 400, "bad request")
			return
		}
		res, err := runLocalPanelCall(c)
		if err != nil {
			clusterErr(w, 400, err.Error())
			return
		}
		writeClusterJSON(w, 200, res)
	})
	mux.HandleFunc("/v1/client-check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			clusterErr(w, 400, "bad request")
			return
		}
		u, ok := checkAccountPassword(req.Username, req.Password)
		if !ok {
			writeClusterJSON(w, 200, map[string]any{"ok": false})
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true, "main_domain": u.MainDomain})
	})
	// DNS replication (cluster_dns.go).
	mux.HandleFunc("/v1/dns/zones", func(w http.ResponseWriter, r *http.Request) {
		if peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true, "zones": localMasterZones()})
	})
	mux.HandleFunc("/v1/dns/apply", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		var p ClusterDNSPlan
		if json.NewDecoder(r.Body).Decode(&p) != nil {
			clusterErr(w, 400, "bad request")
			return
		}
		if err := ApplyClusterDNS(p); err != nil {
			clusterDNSMu.Lock()
			clusterDNSState.LastError = err.Error()
			clusterDNSMu.Unlock()
			clusterErr(w, 400, err.Error())
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true})
	})
	// High-availability group storage steps (cluster_storage.go).
	mux.HandleFunc("/v1/ha/step", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		var st HAStep
		if json.NewDecoder(r.Body).Decode(&st) != nil {
			clusterErr(w, 400, "bad request")
			return
		}
		out, err := RunHAStep(st)
		if err != nil {
			clusterErr(w, 400, err.Error())
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true, "output": out})
	})
	// Data failover of high-availability groups (cluster_failover.go): any server of a
	// group may call another; each request checks the caller is in that group.
	mux.HandleFunc("/v1/ha/", func(w http.ResponseWriter, r *http.Request) {
		cn := peerCN(r.TLS)
		if r.Method != http.MethodPost || cn == "" || GetClusterConfig().Role == "standalone" {
			clusterErr(w, 403, "cluster servers only")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			clusterErr(w, 400, "bad request")
			return
		}
		out, err := HAHandle(strings.TrimPrefix(r.URL.Path, "/v1/ha/"), cn, body)
		if err != nil {
			clusterErr(w, 400, err.Error())
			return
		}
		if out == nil {
			out = map[string]any{"ok": true}
		}
		writeClusterJSON(w, 200, out)
	})
	// Private network (cluster_wg.go).
	mux.HandleFunc("/v1/wg/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		switch r.URL.Path {
		case "/v1/wg/key":
			k, err := WGPublicKey()
			if err != nil {
				clusterErr(w, 400, err.Error())
				return
			}
			writeClusterJSON(w, 200, map[string]any{"ok": true, "public_key": k})
		case "/v1/wg/apply":
			var p WGPlan
			if json.NewDecoder(r.Body).Decode(&p) != nil {
				clusterErr(w, 400, "bad request")
				return
			}
			if err := ApplyWG(p); err != nil {
				clusterErr(w, 400, err.Error())
				return
			}
			writeClusterJSON(w, 200, map[string]any{"ok": true})
		case "/v1/wg/off":
			RemoveWG()
			writeClusterJSON(w, 200, map[string]any{"ok": true})
		default:
			clusterErr(w, 404, "unknown")
		}
	})
	mux.HandleFunc("/v1/packages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may ask")
			return
		}
		var req struct {
			Packages []HostingPackage `json:"packages"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			clusterErr(w, 400, "bad request")
			return
		}
		if err := upsertPackages(req.Packages); err != nil {
			clusterErr(w, 400, err.Error())
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("/v1/leave", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
			clusterErr(w, 403, "only the primary may remove a server")
			return
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(time.Second); RemoveClusterDNS(); RemoveWG(); leaveClusterLocal() }()
	})
	mux.HandleFunc("/v1/node/leave", func(w http.ResponseWriter, r *http.Request) {
		cn := peerCN(r.TLS)
		if r.Method != http.MethodPost || !strings.HasPrefix(cn, "node:") || GetClusterConfig().Role != "primary" {
			clusterErr(w, 403, "only a member server may leave")
			return
		}
		if n, ok := dropClusterNode(strings.TrimPrefix(cn, "node:")); ok {
			disallowClusterPeer(hostOnly(n.Address))
			forgetPlan(n.ID)
			go SyncClusterDNS(true)
			log.Printf("[AKpanel] cluster: %s (%s) left the cluster", n.Name, n.Address)
		}
		writeClusterJSON(w, 200, map[string]any{"ok": true})
	})
	srv := &http.Server{
		Addr:              ":" + strconv.Itoa(ClusterPort),
		Handler:           http.MaxBytesHandler(mux, 4<<20),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Minute, // storage steps install packages
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
			ClientAuth: tls.VerifyClientCertIfGiven,
			ClientCAs:  pool,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				c, err := clusterSelfTLS()
				return &c, err
			},
		},
	}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("cluster port %d: %w", ClusterPort, err)
	}
	clusterSrv = srv
	StartHAAgent()
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && err != http.ErrServerClosed {
			log.Printf("⚠️ [AKpanel] cluster listener: %v", err)
		}
	}()
	if cfg.Role == "primary" {
		pollOnce.Do(func() {
			markInterruptedBuilds()
			go pollClusterNodes()
		})
	}
	return nil
}

// StopClusterServer closes the cluster listener.
func StopClusterServer() {
	clusterSrvMu.Lock()
	defer clusterSrvMu.Unlock()
	if clusterSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = clusterSrv.Shutdown(ctx)
		cancel()
		clusterSrv = nil
	}
}

func hostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func clusterURL(host, path string) string {
	return "https://" + net.JoinHostPort(hostOnly(host), strconv.Itoa(ClusterPort)) + path
}

// clusterClient talks to the server whose certificate names cn, as this server.
func clusterClient(cn string, timeout time.Duration) (*http.Client, error) {
	pool, _, err := clusterCAPool()
	if err != nil {
		return nil, err
	}
	self, err := tls.LoadX509KeyPair(clusterSelfCert, clusterSelfKey)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			RootCAs:      pool,
			Certificates: []tls.Certificate{self},
			ServerName:   clusterServerName(cn),
		},
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   true,
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

func clusterCall(cn, host, method, path string, body any, out any, timeout time.Duration) error {
	c, err := clusterClient(cn, timeout)
	if err != nil {
		return err
	}
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, clusterURL(host, path), rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s", e.Error)
		}
		return fmt.Errorf("%s answered %s", host, resp.Status)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// ── Join ─────────────────────────────────────────────────────────────────────

type joinRequest struct {
	Token   string    `json:"token"`
	CSR     string    `json:"csr"`
	Address string    `json:"address"`
	Info    *NodeInfo `json:"info"`
}

type joinResponse struct {
	OK          bool   `json:"ok"`
	NodeID      string `json:"node_id"`
	Name        string `json:"name"`
	Region      string `json:"region"`
	Cert        string `json:"cert"`
	CA          string `json:"ca"`
	PrimaryName string `json:"primary_name"`
}

func handleClusterJoin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || GetClusterConfig().Role != "primary" {
		clusterErr(w, 404, "not a primary")
		return
	}
	var req joinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		clusterErr(w, 400, "bad request")
		return
	}
	ip := remoteIP(r)
	j, err := consumeJoin(req.Token, ip)
	if err != nil {
		log.Printf("⚠️ [AKpanel] cluster: refused a join from %s: %v", ip, err)
		clusterErr(w, 403, err.Error())
		return
	}
	address := strings.TrimSpace(req.Address)
	if !validHost(address) {
		address = ip
	}
	n := registerNode(j, address, req.Info)
	certPEM, err := signClusterCSR([]byte(req.CSR), n.ID)
	if err != nil {
		dropClusterNode(n.ID)
		clusterErr(w, 400, "certificate request refused: "+err.Error())
		return
	}
	caPEM, _ := os.ReadFile(clusterCACert)
	log.Printf("[AKpanel] cluster: %s (%s) joined as %s", n.Name, address, n.ID)
	writeClusterJSON(w, 200, joinResponse{OK: true, NodeID: n.ID, Name: n.Name, Region: n.Region, Cert: string(certPEM), CA: string(caPEM), PrimaryName: GetClusterConfig().Name})
}

// JoinCluster makes this standalone server a node of the cluster in the join code.
func JoinCluster(code, address string) error {
	if c := GetClusterConfig(); c.Role != "standalone" {
		return fmt.Errorf("this server is already the %s of a cluster", c.Role)
	}
	jc, err := parseJoinCode(code)
	if err != nil {
		return err
	}
	address = strings.TrimSpace(address)
	if address == "" {
		address = NewDNSService().GetSystemIPv4()
	}
	if !validHost(address) {
		return fmt.Errorf("%q is not an address the primary can reach", address)
	}
	if len(NewUserAccountService().ListUsersNoRefresh()) > 0 {
		return fmt.Errorf("this server already hosts accounts: join with an empty server (moving existing accounts comes with account migration)")
	}
	key, csr, err := newNodeKeyAndCSR()
	if err != nil {
		return err
	}
	// Trust the primary only if it shows the CA named in the code.
	var pinned *x509.Certificate
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true, // replaced by the pinned-CA check below
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				var leaf *x509.Certificate
				for i, der := range raw {
					c, err := x509.ParseCertificate(der)
					if err != nil {
						return err
					}
					if i == 0 {
						leaf = c
					}
					if certFingerprint(c) == jc.FP {
						pinned = c
					}
				}
				if pinned == nil || leaf == nil {
					return fmt.Errorf("the server is not the primary in the join code")
				}
				pool := x509.NewCertPool()
				pool.AddCert(pinned)
				_, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: clusterServerName(clusterPrimaryCN)})
				return err
			},
		},
		TLSHandshakeTimeout: 10 * time.Second,
	}
	body, _ := json.Marshal(joinRequest{Token: jc.Tok, CSR: string(csr), Address: address, Info: CollectNodeInfo()})
	resp, err := (&http.Client{Transport: tr, Timeout: 30 * time.Second}).Post("https://"+jc.Addr+"/v1/join", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("could not reach the primary at %s: %w", jc.Addr, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var jr joinResponse
	if err := json.Unmarshal(raw, &jr); err != nil || !jr.OK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("the primary refused: %s", e.Error)
	}
	if blk, _ := pem.Decode([]byte(jr.CA)); blk == nil {
		return fmt.Errorf("the primary sent no CA")
	} else if c, err := x509.ParseCertificate(blk.Bytes); err != nil || certFingerprint(c) != jc.FP {
		return fmt.Errorf("the primary sent a different CA than the join code names")
	}
	_ = os.MkdirAll(clusterSecretsDir, 0700)
	if err := writeECKey(clusterSelfKey, key); err != nil {
		return err
	}
	if err := os.WriteFile(clusterSelfCert, []byte(jr.Cert), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(clusterCACert, []byte(jr.CA), 0644); err != nil {
		return err
	}
	cfg := ClusterConfig{Role: "node", ID: jr.NodeID, Name: jr.Name, Region: jr.Region, Address: address,
		PrimaryAddr: jc.Addr, PrimaryName: jr.PrimaryName, Since: time.Now().Unix()}
	if err := saveClusterConfig(cfg); err != nil {
		return err
	}
	allowClusterPeer(hostOnly(jc.Addr))
	return StartClusterServer()
}

// ── Heartbeat (primary) ──────────────────────────────────────────────────────

func pollClusterNodes() {
	n := 0
	for {
		if GetClusterConfig().Role == "primary" {
			PollClusterNodesNow()
			// Zones change when accounts and domains do; every server gets the new catalog
			// within a minute (and the full plan again every 30 minutes).
			// Takeovers the failover agents made, then health: the DNS plan carries the
			// GeoDNS answers of this round.
			SyncHAFailover()
			CheckHAGroups()
			SyncClusterDNS(n%60 == 0)
			SyncHACerts(false)
		}
		n++
		time.Sleep(30 * time.Second)
	}
}

// PollClusterNodesNow asks every node for its health once.
func PollClusterNodesNow() {
	nodes := readClusterNodes()
	type res struct {
		id   string
		info *NodeInfo
		err  error
	}
	ch := make(chan res, len(nodes))
	for _, n := range nodes {
		go func(n ClusterNode) {
			var out struct {
				Info *NodeInfo `json:"info"`
			}
			err := clusterCall("node:"+n.ID, n.Address, "GET", "/v1/info", nil, &out, 15*time.Second)
			ch <- res{n.ID, out.Info, err}
		}(n)
	}
	results := map[string]res{}
	for range nodes {
		r := <-ch
		results[r.id] = r
	}
	clusterMu.Lock()
	defer clusterMu.Unlock()
	list := readClusterNodes()
	now := time.Now().Unix()
	for i := range list {
		r, ok := results[list[i].ID]
		if !ok {
			continue
		}
		if r.err != nil {
			list[i].Error = r.err.Error()
			if now-list[i].LastSeen > int64(clusterOfflineAge.Seconds()) {
				if list[i].Status == "online" {
					Notify("node_offline", SevCritical, "Cluster server "+list[i].Name+" is not answering",
						fmt.Sprintf("%s (%s) has not answered the primary for %s.\n\nLast error: %s", list[i].Name, list[i].Address, clusterOfflineAge, r.err.Error()))
				}
				list[i].Status = "offline"
			}
			continue
		}
		list[i].Info, list[i].LastSeen, list[i].Status, list[i].Error = r.info, now, "online", ""
	}
	_ = writeClusterNodes(list)
}

// RemoveClusterNode tells a node to leave and forgets it.
func RemoveClusterNode(id string) error {
	if GetClusterConfig().Role != "primary" {
		return fmt.Errorf("only the primary server removes servers")
	}
	var node *ClusterNode
	for _, n := range readClusterNodes() {
		if n.ID == id {
			n := n
			node = &n
		}
	}
	if node == nil {
		return fmt.Errorf("unknown server")
	}
	// Ask now: the last report can be half a minute old.
	var live struct {
		Info *NodeInfo `json:"info"`
	}
	if clusterCall("node:"+node.ID, node.Address, "GET", "/v1/info", nil, &live, 15*time.Second) == nil && live.Info != nil {
		node.Info = live.Info
	}
	if node.Info != nil && node.Info.Accounts > 0 {
		return fmt.Errorf("%s still hosts %d account(s): move them first", node.Name, node.Info.Accounts)
	}
	// Best effort: an unreachable node is forgotten anyway; its certificate is no longer
	// listed, and it can only be re-added with a new join code.
	callErr := clusterCall("node:"+id, node.Address, "POST", "/v1/leave", map[string]any{}, nil, 15*time.Second)
	dropClusterNode(id)
	disallowClusterPeer(hostOnly(node.Address))
	forgetPlan(id)
	go SyncClusterDNS(true) // the others stop serving its zones
	if callErr != nil {
		return fmt.Errorf("removed from the list, but %s could not be told (%v): run Leave cluster on it", node.Name, callErr)
	}
	return nil
}

// LeaveCluster removes this node from its cluster.
func LeaveCluster() error {
	c := GetClusterConfig()
	if c.Role != "node" {
		return fmt.Errorf("this server is not a node of a cluster")
	}
	err := clusterCall(clusterPrimaryCN, c.PrimaryAddr, "POST", "/v1/node/leave", map[string]any{}, nil, 15*time.Second)
	RemoveClusterDNS()
	RemoveWG()
	leaveClusterLocal()
	if err != nil {
		return fmt.Errorf("left the cluster here, but the primary could not be told (%v): remove this server there too", err)
	}
	return nil
}
