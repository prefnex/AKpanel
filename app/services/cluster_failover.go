package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Automatic data failover for high-availability groups (database mode "replica").
//
// The sites reach their data through one name, akp-data-<group>, that every server of the
// group resolves in /etc/hosts to the current data server: the writable MariaDB, the
// session Redis and the JuiceFS metadata Redis. Failing over moves that name, so no
// site's configuration changes.
//
// Every server of the group (web servers, database servers and an optional witness)
// runs the same agent. Decisions need a majority of these voters, so automatic failover
// is only on with three voters or more: with two, a network cut and a dead server look
// the same, and both sides would write. Then a replica is promoted by hand only.
//
//   - The data server keeps a lease: if it cannot reach a majority of the voters for
//     haFenceAfter, it fences itself (MariaDB read-only, metadata writes paused).
//   - A replica that cannot reach the data server's database for haPromoteAfter asks the
//     voters for their vote for the next epoch. A voter gives it only if it cannot reach
//     the data server either. With a majority, the replica promotes itself and tells
//     everyone; every server points akp-data-<group> at it.
//   - haFenceAfter < haPromoteAfter, so the old data server has stopped writing before
//     the new one starts. MariaDB also starts read-only on every database server; only
//     the agent of the data server makes it writable, once it holds the lease.
//   - A server that comes back with an older epoch follows the newer one: an old data
//     server is seeded again from the new one (writes it had not sent are lost:
//     replication is asynchronous, so up to a few seconds of writes).

const (
	haFailoverDir    = "/etc/akpanel/ha_failover"
	haHostsPath      = "/etc/akpanel/ha_hosts.json"
	haTick           = 5 * time.Second
	haFenceAfter     = 30 * time.Second
	haPromoteAfter   = 60 * time.Second
	haVoteAfter      = 20 * time.Second // a voter must see the data server down this long
	haCandidateDelay = 30 * time.Second // extra wait per place in the promotion order
	haUserSyncEvery  = 60 * time.Second
)

var haGroupIDRe = regexp.MustCompile(`^g[a-z0-9]{1,30}$`)

// HADataHost is the name the group's sites use for their data.
func HADataHost(group string) string { return "akp-data-" + group }

// HAServerRef is how the agents reach one server of a group.
type HAServerRef struct {
	Name string `json:"name"`
	CN   string `json:"cn"` // certificate name: "primary" or "node:<id>"
	IP   string `json:"ip"` // private network address
}

// HAFailoverConfig is what every server of a group knows (sent by the primary panel;
// Epoch and Data move with failovers and never go back).
type HAFailoverConfig struct {
	Group        string                 `json:"group"`
	Name         string                 `json:"name"`
	Epoch        int64                  `json:"epoch"`
	Data         string                 `json:"data"`       // server holding the writable data
	DBServers    []string               `json:"db_servers"` // in promotion order
	Members      []string               `json:"members"`    // web servers
	Voters       []string               `json:"voters"`
	Servers      map[string]HAServerRef `json:"servers"` // voters, plus the primary panel
	Host         string                 `json:"host"`
	Auto         bool                   `json:"auto"`
	ReplPassword string                 `json:"repl_password"`
	SessPassword string                 `json:"sess_password"`
	MetaPassword string                 `json:"meta_password,omitempty"`
	MetaPort     int                    `json:"meta_port,omitempty"`
}

// haLocal is a group's agent state on this server.
type haLocal struct {
	Config     HAFailoverConfig  `json:"config"`
	VotedEpoch int64             `json:"voted_epoch"`
	VotedFor   string            `json:"voted_for"`
	Synced     map[string]string `json:"synced_users,omitempty"` // account database users copied here → hash
	Events     []HAEvent         `json:"events,omitempty"`
}

// HAEvent is one line of a group's failover history.
type HAEvent struct {
	At   int64  `json:"at"`
	Text string `json:"text"`
}

// haRuntime is what the agent keeps in memory per group.
type haRuntime struct {
	downSince    time.Time // data server's database unreachable since
	lastMajority time.Time // data server: last time a majority answered
	fenced       bool
	writable     bool
	lastConverge time.Time
	lastUserSync time.Time
	lastGossip   time.Time
	lastErr      string
	converging   bool // a converge runs (it may seed a database: minutes)
}

var (
	haMu      sync.Mutex
	haRT      = map[string]*haRuntime{}
	haStarted sync.Once
	haKick    = make(chan string, 8)
)

func haSelfID() string {
	cfg := GetClusterConfig()
	if cfg.Role == "primary" {
		return ClusterLocalID
	}
	return cfg.ID
}

func haPath(group string) string { return filepath.Join(haFailoverDir, group+".json") }

func readHALocal(group string) (*haLocal, bool) {
	b, err := os.ReadFile(haPath(group))
	if err != nil {
		return nil, false
	}
	var l haLocal
	if json.Unmarshal(b, &l) != nil || l.Config.Group != group {
		return nil, false
	}
	return &l, true
}

func writeHALocal(l *haLocal) error {
	_ = os.MkdirAll(haFailoverDir, 0o700)
	if len(l.Events) > 30 {
		l.Events = l.Events[len(l.Events)-30:]
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	tmp := haPath(l.Config.Group) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, haPath(l.Config.Group))
}

func localHAGroups() []string {
	var out []string
	entries, _ := os.ReadDir(haFailoverDir)
	for _, e := range entries {
		if g := strings.TrimSuffix(e.Name(), ".json"); g != e.Name() && haGroupIDRe.MatchString(g) {
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}

func rt(group string) *haRuntime {
	r, ok := haRT[group]
	if !ok {
		r = &haRuntime{} // no majority seen yet: a data server starts read-only
		haRT[group] = r
	}
	return r
}

func (l *haLocal) event(format string, a ...any) {
	text := fmt.Sprintf(format, a...)
	l.Events = append(l.Events, HAEvent{At: time.Now().Unix(), Text: text})
	log.Printf("[AKpanel] HA %s: %s", l.Config.Group, text)
}

// ── Pure decisions (unit-tested) ─────────────────────────────────────────────

// validHAConfig checks a configuration before it is stored or used.
func validHAConfig(c HAFailoverConfig) error {
	if !haGroupIDRe.MatchString(c.Group) || c.Host != HADataHost(c.Group) {
		return fmt.Errorf("bad group")
	}
	if _, ok := c.Servers[c.Data]; !ok {
		return fmt.Errorf("the data server is not in the group")
	}
	for id, s := range c.Servers {
		if net.ParseIP(s.IP) == nil {
			return fmt.Errorf("bad address for %s", id)
		}
		if (id == ClusterLocalID && s.CN != clusterPrimaryCN) || (id != ClusterLocalID && s.CN != "node:"+id) {
			return fmt.Errorf("bad certificate name for %s", id)
		}
	}
	for _, list := range [][]string{c.DBServers, c.Members, c.Voters} {
		for _, id := range list {
			if _, ok := c.Servers[id]; !ok {
				return fmt.Errorf("unknown server %s", id)
			}
		}
	}
	for _, p := range []string{c.ReplPassword, c.SessPassword, c.MetaPassword} {
		if strings.ContainsAny(p, " \"'\\\n\r") {
			return fmt.Errorf("bad password")
		}
	}
	if len(c.ReplPassword) < 24 {
		return fmt.Errorf("bad replication password")
	}
	return nil
}

// haLeaseHeld: a data server may write only while a majority answered within haFenceAfter
// (never before it has seen one, so a server that restarts stays read-only until then).
func haLeaseHeld(lastMajority, now time.Time) bool {
	return !lastMajority.IsZero() && now.Sub(lastMajority) <= haFenceAfter
}

// haMajority reports whether n of the voters is a majority.
func haMajority(n, voters int) bool { return voters > 0 && n*2 > voters }

// haCandidates are the database servers that may take over, in order.
func haCandidates(c HAFailoverConfig) []string {
	var out []string
	for _, id := range c.DBServers {
		if id != c.Data {
			out = append(out, id)
		}
	}
	return out
}

// haShouldGrant decides a vote request on a voter.
func haShouldGrant(l haLocal, self, candidate string, epoch int64, dataDownFor time.Duration) (bool, string) {
	c := l.Config
	switch {
	case !c.Auto:
		return false, "automatic failover is off"
	case epoch <= c.Epoch:
		return false, "old epoch"
	case l.VotedEpoch >= epoch && l.VotedFor != candidate:
		return false, "already voted for another server"
	case self == c.Data:
		return false, "the data server is alive (it is asking)"
	case !contains(haCandidates(c), candidate):
		return false, "not a replica of the group"
	case dataDownFor < haVoteAfter:
		return false, "the data server still answers here"
	}
	return true, ""
}

// haPromoteWait is how long a candidate waits before asking for votes.
func haPromoteWait(c HAFailoverConfig, self string) (time.Duration, bool) {
	for i, id := range haCandidates(c) {
		if id == self {
			return haPromoteAfter + time.Duration(i)*haCandidateDelay, true
		}
	}
	return 0, false
}

// mergeHAConfig keeps the newer of the failover facts (epoch, data server).
func mergeHAConfig(local *haLocal, in HAFailoverConfig) HAFailoverConfig {
	if local != nil && local.Config.Epoch > in.Epoch {
		if _, ok := in.Servers[local.Config.Data]; ok {
			in.Epoch, in.Data = local.Config.Epoch, local.Config.Data
		}
	}
	return in
}

// renderHAHosts is the managed block of /etc/hosts.
func renderHAHosts(hosts map[string]string) string {
	names := make([]string, 0, len(hosts))
	for h := range hosts {
		names = append(names, h)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("# BEGIN AKpanel HA (managed: data address of each high-availability group)\n")
	for _, h := range names {
		fmt.Fprintf(&b, "%s %s\n", hosts[h], h)
	}
	b.WriteString("# END AKpanel HA\n")
	return b.String()
}

var haHostsBlockRe = regexp.MustCompile(`(?s)# BEGIN AKpanel HA[^\n]*\n.*?# END AKpanel HA\n?`)

// ── /etc/hosts ───────────────────────────────────────────────────────────────

var haHostsMu sync.Mutex

// setHAHost points a group's data name at an address on this server ("" removes it).
func setHAHost(host, ip string) error {
	if !strings.HasPrefix(host, "akp-data-") || !haGroupIDRe.MatchString(strings.TrimPrefix(host, "akp-data-")) {
		return fmt.Errorf("bad name")
	}
	if ip != "" && net.ParseIP(ip) == nil {
		return fmt.Errorf("bad address")
	}
	haHostsMu.Lock()
	defer haHostsMu.Unlock()
	hosts := map[string]string{}
	if b, err := os.ReadFile(haHostsPath); err == nil {
		_ = json.Unmarshal(b, &hosts)
	}
	if ip == "" {
		delete(hosts, host)
	} else {
		hosts[host] = ip
	}
	cur, _ := os.ReadFile("/etc/hosts")
	s := haHostsBlockRe.ReplaceAllString(string(cur), "")
	if len(hosts) > 0 {
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		s += renderHAHosts(hosts)
	}
	b, _ := json.MarshalIndent(hosts, "", "  ")
	if err := os.WriteFile(haHostsPath, b, 0o600); err != nil {
		return err
	}
	if s == string(cur) { // what is in /etc/hosts decides, not the record of it
		return nil
	}
	tmp := "/etc/hosts.akpanel.tmp"
	if err := os.WriteFile(tmp, []byte(s), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, "/etc/hosts"); err != nil {
		// /etc/hosts is a mount point in containers: write it in place.
		_ = os.Remove(tmp)
		return os.WriteFile("/etc/hosts", []byte(s), 0o644)
	}
	return nil
}

// ── Local services ───────────────────────────────────────────────────────────

func haTCPUp(ip string, port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func mariadbLocalUp() bool {
	_, err := runSQL("SELECT 1")
	return err == nil
}

func slaveStatus() map[string]string {
	out, err := runSQLStatus("SHOW SLAVE STATUS\\G")
	m := map[string]string{}
	if err != nil {
		return m
	}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}

// haLocalServiceUsers may write on a read-only server (the panel, webmail, phpMyAdmin of
// this server itself; the accounts' users may not).
var haLocalServiceUsers = []string{"akpanel", "roundcube", "pma", "debian-sys-maint"}

func ensureReadOnlyAdmins() {
	out, err := runSQL("SELECT CONCAT(QUOTE(user),'@',QUOTE(host)) FROM mysql.user WHERE user IN ('" + strings.Join(haLocalServiceUsers, "','") + "')")
	if err != nil {
		return
	}
	var b strings.Builder
	b.WriteString("SET SESSION sql_log_bin=0;\n")
	for _, u := range strings.Split(out, "\n") {
		if u = strings.TrimSpace(u); u != "" {
			fmt.Fprintf(&b, "GRANT READ_ONLY ADMIN ON *.* TO %s;\n", u)
		}
	}
	_, _ = runSQL(b.String())
}

func setMariaDBReadOnly(on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	_, err := runSQL("SET GLOBAL read_only=" + v)
	return err
}

func redisCLI(port int, pass string, args ...string) (string, error) {
	cmd := exec.Command("redis-cli", append([]string{"-h", "127.0.0.1", "-p", strconv.Itoa(port), "--no-auth-warning"}, args...)...)
	cmd.Env = append(os.Environ(), "REDISCLI_AUTH="+pass)
	out, err := runWithTimeout(cmd, 15*time.Second)
	return strings.TrimSpace(string(out)), err
}

var replicaofRe = regexp.MustCompile(`(?m)^(replicaof|masterauth) .*\n`)

// setRedisRole makes a group Redis (sessions or metadata) a primary or a replica of ip.
// The role is written into its configuration (so a restart keeps it) and applied live.
func setRedisRole(conf, unit string, port int, pass, primaryIP string) error {
	b, err := os.ReadFile(conf)
	if err != nil {
		return nil // not on this server
	}
	body := replicaofRe.ReplaceAllString(string(b), "")
	if primaryIP != "" {
		body += fmt.Sprintf("replicaof %s %d\nmasterauth %s\n", primaryIP, port, pass)
	}
	if body == string(b) {
		return nil
	}
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		return err
	}
	if primaryIP == "" {
		// Promotion: no restart, the data stays in memory.
		if _, err := redisCLI(port, pass, "REPLICAOF", "NO", "ONE"); err == nil {
			return nil
		}
	}
	_, err = runOut(30*time.Second, "systemctl", "restart", unit)
	return err
}

func haRedisTargets(c HAFailoverConfig) []struct {
	conf, unit, pass string
	port             int
} {
	out := []struct {
		conf, unit, pass string
		port             int
	}{{filepath.Join("/etc/akpanel/hasess", c.Group+".conf"), "akpanel-hasess-" + c.Group + ".service", c.SessPassword, haSessionPort}}
	if c.MetaPort > 0 {
		out = append(out, struct {
			conf, unit, pass string
			port             int
		}{filepath.Join("/etc/akpanel/hameta", c.Group+".conf"), haMetaUnit(c.Group), c.MetaPassword, c.MetaPort})
	}
	return out
}

// pauseMetaWrites stops (or resumes) metadata writes on this server's metadata Redis.
func pauseMetaWrites(c HAFailoverConfig, on bool) {
	if c.MetaPort == 0 {
		return
	}
	if on {
		_, _ = redisCLI(c.MetaPort, c.MetaPassword, "CLIENT", "PAUSE", strconv.Itoa(int(2*haTick/time.Millisecond)+5000), "WRITE")
	} else {
		_, _ = redisCLI(c.MetaPort, c.MetaPassword, "CLIENT", "UNPAUSE")
	}
}

func haReplGrants(c HAFailoverConfig, self string) error {
	var b strings.Builder
	b.WriteString("SET SESSION sql_log_bin=0;\n")
	for id, s := range c.Servers {
		if id == self {
			continue
		}
		u := sqlQuote(haReplUser) + "@" + sqlQuote(s.IP)
		fmt.Fprintf(&b, "CREATE USER IF NOT EXISTS %s IDENTIFIED BY %s;\nALTER USER %s IDENTIFIED BY %s;\n", u, sqlQuote(c.ReplPassword), u, sqlQuote(c.ReplPassword))
		fmt.Fprintf(&b, "GRANT REPLICATION SLAVE, REPLICATION CLIENT, SELECT, RELOAD, LOCK TABLES, SHOW VIEW, EVENT, TRIGGER ON *.* TO %s;\n", u)
	}
	b.WriteString("FLUSH PRIVILEGES;\n")
	_, err := runSQL(b.String())
	return err
}

// promoteLocalDB turns this replica into the writable primary.
func promoteLocalDB(c HAFailoverConfig, self string) error {
	if !mariadbLocalUp() {
		return fmt.Errorf("MariaDB is not running here")
	}
	if st := slaveStatus(); len(st) > 0 {
		_, _ = runSQL("SET GLOBAL slave_net_timeout=10")
		_, _ = runSQL("STOP SLAVE IO_THREAD")
		// Apply what was already received before taking writes.
		for i := 0; i < 30; i++ {
			st = slaveStatus()
			if st["Slave_SQL_Running"] != "Yes" || strings.Contains(st["Slave_SQL_Running_State"], "read all relay log") {
				break
			}
			time.Sleep(time.Second)
		}
		if _, err := runSQL("STOP SLAVE;\nRESET SLAVE ALL;"); err != nil {
			return err
		}
	}
	if err := haReplGrants(c, self); err != nil {
		return err
	}
	var ips []string
	for id, s := range c.Servers {
		if id != self {
			ips = append(ips, s.IP)
		}
	}
	writeDBClients(ips)
	return nil
}

// followDB makes this server a replica of the data server.
func followDB(c HAFailoverConfig, self string) (string, error) {
	if !mariadbLocalUp() {
		return "", fmt.Errorf("MariaDB is not running here")
	}
	_ = setMariaDBReadOnly(true)
	dataIP := c.Servers[c.Data].IP
	st := slaveStatus()
	if st["Master_Host"] == dataIP {
		if st["Slave_IO_Running"] != "Yes" || st["Slave_SQL_Running"] != "Yes" {
			_, _ = runSQL("START SLAVE")
		}
		return "", nil
	}
	if len(st) > 0 && st["Master_Host"] != "" {
		// A replica of the old data server: the new one carries the same positions.
		sql := fmt.Sprintf("STOP SLAVE;\nCHANGE MASTER TO MASTER_HOST=%s, MASTER_USER=%s, MASTER_PASSWORD=%s, MASTER_USE_GTID=slave_pos, MASTER_CONNECT_RETRY=5;\nSTART SLAVE;\n",
			sqlQuote(dataIP), sqlQuote(haReplUser), sqlQuote(c.ReplPassword))
		if _, err := runSQL(sql); err != nil {
			return "", err
		}
		return "now replicating from " + c.Servers[c.Data].Name, nil
	}
	// The old data server: seed again from the new one (what it had not sent is lost).
	sid := "1"
	if b, err := os.ReadFile(haDBConf); err == nil {
		if m := regexp.MustCompile(`(?m)^server-id = (\d+)`).FindStringSubmatch(string(b)); m != nil {
			sid = m[1]
		}
	}
	out, err := dbStep(HAStep{Op: "db-replica", Group: c.Group, Password: c.ReplPassword,
		Params: map[string]string{"server_id": sid, "primary_ip": dataIP, "listen_ip": c.Servers[self].IP, "failover": "1"}})
	if err != nil {
		return "", err
	}
	return "seeded again from " + c.Servers[c.Data].Name + ": " + out, nil
}

// syncAccountUsers copies the accounts' database users from the data server (the mysql
// schema is not replicated: each server keeps its own panel users).
func syncAccountUsers(c HAFailoverConfig, synced map[string]string) error {
	dataIP := c.Servers[c.Data].IP
	remote := func(sql string) (string, error) {
		cmd := exec.Command("mariadb", "-h", dataIP, "-u", haReplUser, "-N", "-B", "--connect-timeout=5")
		cmd.Env = append(os.Environ(), "MYSQL_PWD="+c.ReplPassword)
		cmd.Stdin = strings.NewReader(sql)
		out, err := runWithTimeout(cmd, time.Minute)
		if err != nil {
			return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	skip := append([]string{"root", "mysql", "mariadb.sys", haReplUser, "PUBLIC"}, haLocalServiceUsers...)
	list, err := remote("SELECT CONCAT(QUOTE(user),'@',QUOTE(host)) FROM mysql.user WHERE user NOT IN ('" + strings.Join(skip, "','") + "') AND user <> ''")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var apply strings.Builder
	for _, u := range strings.Split(list, "\n") {
		if u = strings.TrimSpace(u); u == "" {
			continue
		}
		seen[u] = true
		create, err := remote("SHOW CREATE USER " + u)
		if err != nil {
			continue
		}
		grants, _ := remote("SHOW GRANTS FOR " + u)
		sum := sha256.Sum256([]byte(create + "\n" + grants))
		h := hex.EncodeToString(sum[:8])
		if synced[u] == h {
			continue
		}
		fmt.Fprintf(&apply, "DROP USER IF EXISTS %s;\n%s;\n", u, create)
		for _, g := range strings.Split(grants, "\n") {
			if g = strings.TrimSpace(g); g != "" {
				apply.WriteString(g + ";\n")
			}
		}
		synced[u] = h
	}
	for u := range synced {
		if !seen[u] { // removed on the data server: only users this sync made
			fmt.Fprintf(&apply, "DROP USER IF EXISTS %s;\n", u)
			delete(synced, u)
		}
	}
	if apply.Len() == 0 {
		return nil
	}
	_, err = runSQL("SET SESSION sql_log_bin=0;\n" + apply.String())
	return err
}

// ── Agent ────────────────────────────────────────────────────────────────────

var haStateMu sync.Mutex // serialises every change to a group's state file

// haUpdate re-reads a group's state, applies fn and writes it back (fn returns false to
// leave it unchanged). It never holds the lock across network calls.
func haUpdate(group string, fn func(l *haLocal) bool) (*haLocal, bool) {
	haStateMu.Lock()
	defer haStateMu.Unlock()
	l, ok := readHALocal(group)
	if !ok {
		return nil, false
	}
	if !fn(l) {
		return l, false
	}
	return l, writeHALocal(l) == nil
}

func haLog(group, format string, a ...any) {
	haUpdate(group, func(l *haLocal) bool { l.event(format, a...); return true })
}

// StartHAAgent runs the failover agent of this server (every role; it does nothing
// until the primary panel sends a group's configuration).
func StartHAAgent() {
	haStarted.Do(func() {
		go func() {
			t := time.NewTicker(haTick)
			defer t.Stop()
			for {
				for _, g := range localHAGroups() {
					haTickGroup(g)
				}
				select {
				case <-t.C:
				case <-haKick:
				}
			}
		}()
	})
}

func kickHA() {
	select {
	case haKick <- "":
	default:
	}
}

type haPeerState struct {
	ok    bool
	epoch int64
	data  string
}

// haPingAll asks every other server of the group, in parallel, for its view.
func haPingAll(c HAFailoverConfig, self string) map[string]haPeerState {
	out := map[string]haPeerState{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for id := range c.Servers {
		if id == self {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			var res struct {
				Epoch int64  `json:"epoch"`
				Data  string `json:"data"`
			}
			err := haCall(c, id, "/v1/ha/ping", map[string]any{"group": c.Group}, &res)
			mu.Lock()
			out[id] = haPeerState{ok: err == nil, epoch: res.Epoch, data: res.Data}
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return out
}

// haWatch records whether this server reaches the data server's database.
func haWatch(group, dataIP string) {
	up := haTCPUp(dataIP, 3306)
	haMu.Lock()
	r := rt(group)
	if up {
		r.downSince = time.Time{}
	} else if r.downSince.IsZero() {
		r.downSince = time.Now()
	}
	haMu.Unlock()
}

func haTickGroup(group string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("⚠️ [AKpanel] HA agent %s: %v", group, r)
		}
	}()
	l, ok := readHALocal(group)
	if !ok {
		return
	}
	self := haSelfID()
	if _, in := l.Config.Servers[self]; !in {
		return
	}
	now := time.Now()
	haMu.Lock()
	r := rt(group)
	gossipDue := now.Sub(r.lastGossip) >= 3*haTick || r.lastConverge.IsZero()
	isData := self == l.Config.Data
	if gossipDue || isData {
		r.lastGossip = now
	}
	haMu.Unlock()

	// The others' view: newer epochs (missed broadcasts, or coming back) and, for the
	// data server, its lease.
	if gossipDue || isData {
		peers := haPingAll(l.Config, self)
		best, bestData := l.Config.Epoch, l.Config.Data
		n := 1
		for id, p := range peers {
			if p.ok && contains(l.Config.Voters, id) {
				n++
			}
			if p.ok && p.epoch > best {
				if _, known := l.Config.Servers[p.data]; known {
					best, bestData = p.epoch, p.data
				}
			}
		}
		if best > l.Config.Epoch {
			adoptHA(group, best, bestData)
			if l, ok = readHALocal(group); !ok {
				return
			}
			isData = self == l.Config.Data
		}
		if isData && l.Config.Auto {
			haMu.Lock()
			if haMajority(n, len(l.Config.Voters)) {
				r.lastMajority = now
			}
			was := r.fenced
			r.fenced = !haLeaseHeld(r.lastMajority, now)
			changed, fenced := was != r.fenced, r.fenced
			haMu.Unlock()
			if changed && fenced && !r.lastMajority.IsZero() {
				haLog(group, "cannot reach a majority of the group for %s: the database is read-only and metadata writes are paused", haFenceAfter)
			} else if changed && !fenced {
				haLog(group, "a majority of the group answers: writes are on")
			}
		}
	}
	c := l.Config
	isDB := contains(c.DBServers, self)

	if isData {
		if isDB && mariadbLocalUp() {
			haMu.Lock()
			want := !r.fenced || !c.Auto
			refresh := want != r.writable || now.Sub(r.lastConverge) > 6*haTick
			fenced := r.fenced && c.Auto
			haMu.Unlock()
			if refresh && setMariaDBReadOnly(!want) == nil {
				haMu.Lock()
				r.writable = want
				haMu.Unlock()
			}
			pauseMetaWrites(c, fenced)
		}
	} else if c.Auto {
		haWatch(group, c.Servers[c.Data].IP)
		if isDB {
			haMu.Lock()
			down := r.downSince
			haMu.Unlock()
			if wait, ok := haPromoteWait(c, self); ok && !down.IsZero() && now.Sub(down) >= wait {
				if err := haTryPromote(group, self, false); err != nil {
					haMu.Lock()
					repeat := err.Error() == r.lastErr
					r.lastErr = err.Error()
					haMu.Unlock()
					if !repeat {
						haLog(group, "the data server has not answered for %s; promotion not possible yet: %v", now.Sub(down).Round(time.Second), err)
					}
				}
				if l, ok = readHALocal(group); !ok {
					return
				}
			}
		}
	}

	haMu.Lock()
	due := now.Sub(r.lastConverge) >= 3*haTick && !r.converging
	if due {
		r.lastConverge, r.converging = now, true
	}
	haMu.Unlock()
	if due {
		// Off the agent's loop: seeding a database again takes minutes, and the lease of
		// another group's data server must keep being checked meanwhile.
		go func(l *haLocal) {
			err := haConverge(l, self)
			haMu.Lock()
			prev := r.lastErr
			r.converging = false
			if err != nil {
				r.lastErr = err.Error()
			} else {
				r.lastErr = ""
			}
			haMu.Unlock()
			if err != nil && err.Error() != prev {
				haLog(group, "%v", err)
			}
		}(l)
	}
}

// haConverge makes this server's services match the group's current data server.
func haConverge(l *haLocal, self string) error {
	c := l.Config
	dataIP := c.Servers[c.Data].IP
	if contains(c.Members, self) || contains(c.DBServers, self) {
		if err := setHAHost(c.Host, dataIP); err != nil {
			return err
		}
	}
	if !contains(c.DBServers, self) || !mariadbLocalUp() {
		return nil
	}
	ensureReadOnlyAdmins()
	if self == c.Data {
		if st := slaveStatus(); len(st) > 0 && st["Master_Host"] != "" {
			if err := promoteLocalDB(c, self); err != nil {
				return err
			}
		}
		for _, t := range haRedisTargets(c) {
			if err := setRedisRole(t.conf, t.unit, t.port, t.pass, ""); err != nil {
				return err
			}
		}
		return nil
	}
	msg, err := followDB(c, self)
	if err != nil {
		return err
	}
	if msg != "" {
		haLog(c.Group, "%s", msg)
	}
	for _, t := range haRedisTargets(c) {
		if err := setRedisRole(t.conf, t.unit, t.port, t.pass, dataIP); err != nil {
			return err
		}
	}
	haMu.Lock()
	r := rt(c.Group)
	due := time.Since(r.lastUserSync) >= haUserSyncEvery
	if due {
		r.lastUserSync = time.Now()
	}
	haMu.Unlock()
	if due {
		synced := map[string]string{}
		for k, v := range l.Synced {
			synced[k] = v
		}
		if err := syncAccountUsers(c, synced); err != nil {
			return fmt.Errorf("copying the accounts' database users: %v", err)
		}
		haUpdate(c.Group, func(x *haLocal) bool { x.Synced = synced; return true })
	}
	return nil
}

// haTryPromote asks the voters, and promotes this server with a majority (or at once
// when forced by an administrator).
func haTryPromote(group, self string, force bool) error {
	l, ok := readHALocal(group)
	if !ok {
		return fmt.Errorf("unknown group")
	}
	c := l.Config
	if !contains(haCandidates(c), self) {
		return fmt.Errorf("this server is not a replica of the group")
	}
	epoch := c.Epoch + 1
	if !force {
		// Our own vote first (a server never votes twice in one epoch).
		if _, ok := haUpdate(group, func(x *haLocal) bool {
			if x.Config.Epoch >= epoch || (x.VotedEpoch >= epoch && x.VotedFor != self) {
				return false
			}
			x.VotedEpoch, x.VotedFor = epoch, self
			return true
		}); !ok {
			return fmt.Errorf("already voted in epoch %d", epoch)
		}
		votes := 1
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, id := range c.Voters {
			if id == self {
				continue
			}
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				var res struct {
					Granted bool `json:"granted"`
				}
				if haCall(c, id, "/v1/ha/vote", map[string]any{"group": group, "epoch": epoch, "candidate": self}, &res) == nil && res.Granted {
					mu.Lock()
					votes++
					mu.Unlock()
				}
			}(id)
		}
		wg.Wait()
		if !haMajority(votes, len(c.Voters)) {
			return fmt.Errorf("%d of %d votes", votes, len(c.Voters))
		}
	}
	started := time.Now()
	if err := promoteLocalDB(c, self); err != nil {
		haLog(group, "promotion failed: %v", err)
		return err
	}
	took := time.Since(started).Round(time.Second)
	haMu.Lock()
	down := time.Duration(0)
	if r := rt(group); !r.downSince.IsZero() {
		down = time.Since(r.downSince).Round(time.Second)
	}
	haMu.Unlock()
	old := c.Data
	l, ok = haUpdate(group, func(x *haLocal) bool {
		if x.Config.Epoch >= epoch {
			return false
		}
		how := "automatically, with a majority of the group"
		if force {
			how = "by an administrator"
		}
		x.Config.Epoch, x.Config.Data = epoch, self
		x.event("%s took over from %s (epoch %d, %s; the data server had not answered for %s, the switch took %s)", c.Servers[self].Name, c.Servers[old].Name, epoch, how, down, took)
		return true
	})
	if !ok {
		return fmt.Errorf("another server took over first")
	}
	haMu.Lock()
	r := rt(group)
	r.lastMajority, r.fenced, r.writable, r.lastConverge, r.lastErr = time.Now(), false, false, time.Time{}, ""
	haMu.Unlock()
	_ = setMariaDBReadOnly(false)
	for _, t := range haRedisTargets(l.Config) {
		_ = setRedisRole(t.conf, t.unit, t.port, t.pass, "")
	}
	_ = setHAHost(c.Host, c.Servers[self].IP)
	haBroadcast(l.Config, self)
	kickHA()
	return nil
}

func haBroadcast(c HAFailoverConfig, self string) {
	var wg sync.WaitGroup
	for id := range c.Servers {
		if id == self {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_ = haCall(c, id, "/v1/ha/adopt", map[string]any{"group": c.Group, "epoch": c.Epoch, "data": c.Data}, nil)
		}(id)
	}
	wg.Wait()
}

// adoptHA follows a newer epoch (another server took over).
func adoptHA(group string, epoch int64, data string) bool {
	self := haSelfID()
	var old string
	_, changed := haUpdate(group, func(l *haLocal) bool {
		if epoch <= l.Config.Epoch {
			return false
		}
		if _, ok := l.Config.Servers[data]; !ok {
			return false
		}
		old = l.Config.Data
		l.Config.Epoch, l.Config.Data = epoch, data
		l.event("%s is the data server now (epoch %d, was %s)", l.Config.Servers[data].Name, epoch, l.Config.Servers[old].Name)
		return true
	})
	if !changed {
		return false
	}
	if old == self && data != self {
		_ = setMariaDBReadOnly(true) // stop writing at once; converge seeds it again
	}
	haMu.Lock()
	r := rt(group)
	r.lastConverge, r.writable, r.fenced = time.Time{}, false, false
	haMu.Unlock()
	kickHA()
	return true
}

// haCall talks to another server of the group over the private network.
func haCall(c HAFailoverConfig, id, path string, body, out any) error {
	s, ok := c.Servers[id]
	if !ok {
		return fmt.Errorf("unknown server")
	}
	return clusterCall(s.CN, s.IP, "POST", path, body, out, 4*time.Second)
}

// ── Requests from the other servers (cluster_server.go) ──────────────────────

// HAHandle answers /v1/ha/* for a caller identified by its certificate name.
func HAHandle(op, cn string, body []byte) (any, error) {
	var req struct {
		Group     string           `json:"group"`
		Epoch     int64            `json:"epoch"`
		Candidate string           `json:"candidate"`
		Data      string           `json:"data"`
		Force     bool             `json:"force"`
		Config    HAFailoverConfig `json:"config"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("bad request")
	}
	if op == "config" {
		if cn != clusterPrimaryCN {
			return nil, fmt.Errorf("only the primary may send a configuration")
		}
		return nil, ApplyHAConfig(req.Config)
	}
	if !haGroupIDRe.MatchString(req.Group) {
		return nil, fmt.Errorf("bad group")
	}
	if op == "forget" {
		if cn != clusterPrimaryCN {
			return nil, fmt.Errorf("only the primary may remove a group")
		}
		RemoveHAConfig(req.Group)
		return nil, nil
	}
	l, ok := readHALocal(req.Group)
	if !ok {
		return nil, fmt.Errorf("unknown group")
	}
	caller := ""
	for id, s := range l.Config.Servers {
		if s.CN == cn {
			caller = id
		}
	}
	if caller == "" {
		return nil, fmt.Errorf("not a server of this group")
	}
	self := haSelfID()
	switch op {
	case "ping":
		return map[string]any{"epoch": l.Config.Epoch, "data": l.Config.Data}, nil
	case "adopt":
		adoptHA(req.Group, req.Epoch, req.Data)
		return map[string]any{"ok": true}, nil
	case "vote":
		if req.Candidate != caller {
			return map[string]any{"granted": false, "reason": "a server votes for itself only"}, nil
		}
		haMu.Lock()
		r := rt(req.Group)
		down := time.Duration(0)
		if !r.downSince.IsZero() {
			down = time.Since(r.downSince)
		}
		haMu.Unlock()
		granted, why := false, ""
		haUpdate(req.Group, func(x *haLocal) bool {
			granted, why = haShouldGrant(*x, self, req.Candidate, req.Epoch, down)
			if granted {
				x.VotedEpoch, x.VotedFor = req.Epoch, req.Candidate
			}
			return granted
		})
		return map[string]any{"granted": granted, "reason": why}, nil
	case "promote":
		if cn != clusterPrimaryCN {
			return nil, fmt.Errorf("only the primary may ask for a promotion")
		}
		if !contains(haCandidates(l.Config), self) {
			return nil, fmt.Errorf("this server is not a replica of the group")
		}
		if req.Force && haTCPUp(l.Config.Servers[l.Config.Data].IP, 3306) {
			return nil, fmt.Errorf("the data server's database still answers here: promoting now would leave two writable databases")
		}
		return nil, haTryPromote(req.Group, self, req.Force)
	}
	return nil, fmt.Errorf("unknown request")
}

// ApplyHAConfig stores a group's configuration on this server (keeping a newer epoch).
func ApplyHAConfig(c HAFailoverConfig) error {
	if err := validHAConfig(c); err != nil {
		return err
	}
	haStateMu.Lock()
	cur, _ := readHALocal(c.Group)
	c = mergeHAConfig(cur, c)
	l := &haLocal{Config: c}
	if cur != nil {
		l.VotedEpoch, l.VotedFor, l.Synced, l.Events = cur.VotedEpoch, cur.VotedFor, cur.Synced, cur.Events
	}
	err := writeHALocal(l)
	haStateMu.Unlock()
	if err != nil {
		return err
	}
	StartHAAgent()
	kickHA()
	return nil
}

// RemoveHAConfig forgets a group on this server.
func RemoveHAConfig(group string) {
	if !haGroupIDRe.MatchString(group) {
		return
	}
	_ = os.Remove(haPath(group))
	_ = setHAHost(HADataHost(group), "")
}

// ── This server's view (pages) ───────────────────────────────────────────────

// HALocalStatus is a group's failover state as this server sees it.
type HALocalStatus struct {
	Group      string    `json:"group"`
	Name       string    `json:"name"`
	Epoch      int64     `json:"epoch"`
	Data       string    `json:"data"`
	DataName   string    `json:"data_name"`
	Auto       bool      `json:"auto"`
	Voters     int       `json:"voters"`
	Role       string    `json:"role"` // data | replica | web | witness | observer
	Fenced     bool      `json:"fenced"`
	DataDown   int64     `json:"data_down"` // seconds this server has not reached the data server
	Candidates []string  `json:"candidates"`
	Events     []HAEvent `json:"events"`
	LastError  string    `json:"last_error,omitempty"`
}

// GetHALocalStatus lists the groups this server takes part in.
func GetHALocalStatus() []HALocalStatus {
	self := haSelfID()
	out := []HALocalStatus{}
	for _, g := range localHAGroups() {
		l, ok := readHALocal(g)
		if !ok {
			continue
		}
		c := l.Config
		s := HALocalStatus{Group: g, Name: c.Name, Epoch: c.Epoch, Data: c.Data, DataName: c.Servers[c.Data].Name, Auto: c.Auto,
			Voters: len(c.Voters), Candidates: haCandidates(c), Events: l.Events}
		switch {
		case self == c.Data:
			s.Role = "data"
		case contains(c.DBServers, self):
			s.Role = "replica"
		case contains(c.Members, self):
			s.Role = "web"
		case contains(c.Voters, self):
			s.Role = "witness"
		default:
			s.Role = "observer"
		}
		haMu.Lock()
		r := rt(g)
		s.Fenced, s.LastError = r.fenced, r.lastErr
		if !r.downSince.IsZero() {
			s.DataDown = int64(time.Since(r.downSince).Seconds())
		}
		haMu.Unlock()
		if s.Events == nil {
			s.Events = []HAEvent{}
		}
		out = append(out, s)
	}
	return out
}

// PromoteHAHere promotes this server's replica of a group by hand (an administrator on
// this server, when the primary panel cannot be reached).
func PromoteHAHere(group string) error {
	if !haGroupIDRe.MatchString(group) {
		return fmt.Errorf("bad group")
	}
	l, ok := readHALocal(group)
	if !ok {
		return fmt.Errorf("this server is not part of that group")
	}
	if haTCPUp(l.Config.Servers[l.Config.Data].IP, 3306) {
		return fmt.Errorf("the data server's database still answers: promoting now would leave two writable databases")
	}
	return haTryPromote(group, haSelfID(), true)
}
