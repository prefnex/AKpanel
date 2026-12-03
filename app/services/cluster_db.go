package services

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A high-availability group's databases and sessions, built after its storage. All the
// traffic runs over the cluster's private network when it is on.
//
//   single   one MariaDB on the data server; the web servers connect to it.
//   replica  the data server is the primary (binary log, GTID); every other database
//            server is a read-only replica seeded with a consistent dump, then following
//            the primary. One can be promoted if the primary fails.
//   galera   every database server is a Galera node (all write; a majority must agree).
//
// Sessions: a Redis on the data server with a password, reachable from the members only;
// the group's PHP keeps sessions there so a visitor stays signed in on any web server.

const (
	haDBConf      = "/etc/mysql/mariadb.conf.d/99-zz-akpanel-ha.cnf" // after 99-akpanel.cnf (bind, skip-log-bin)
	haSessionPort = 6379 + 1000                                      // 7379: group session Redis on the data server
	haReplUser    = "akp_repl"
)

func mysqlRootCmd(args ...string) *exec.Cmd {
	pass := mysqlRootPassword()
	cmd := exec.Command("mariadb", append([]string{"-u", "root"}, args...)...)
	if pass != "" {
		cmd = WithMySQLPassword(cmd, pass)
	}
	return cmd
}

func runSQL(sql string) (string, error) {
	cmd := mysqlRootCmd("-N", "-B")
	cmd.Stdin = strings.NewReader(sql)
	out, err := runWithTimeout(cmd, 5*time.Minute)
	if err != nil {
		return "", fmt.Errorf("SQL: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// runSQLStatus runs a \G status query with column names (runSQL drops them with -N).
func runSQLStatus(sql string) (string, error) {
	cmd := mysqlRootCmd()
	cmd.Stdin = strings.NewReader(sql)
	out, err := runWithTimeout(cmd, time.Minute)
	if err != nil {
		return "", fmt.Errorf("SQL: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func sqlQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func restartMariaDB() error {
	for _, u := range []string{"mariadb", "mysql"} {
		if exec.Command("systemctl", "cat", u).Run() == nil {
			_, err := runOut(3*time.Minute, "systemctl", "restart", u)
			return err
		}
	}
	return fmt.Errorf("MariaDB is not installed")
}

// writeDBConf writes the group's MariaDB settings; reports a change.
func writeDBConf(body string) bool {
	return writeIfChanged(haDBConf, "# Managed by AKpanel: high-availability group database settings.\n[mysqld]\n"+body, 0644)
}

// dbStep runs the database and session steps on this server.
func dbStep(st HAStep) (string, error) {
	listen := st.Params["listen_ip"]
	if listen != "" && net.ParseIP(listen) == nil {
		return "", fmt.Errorf("bad address")
	}
	id, _ := strconv.Atoi(st.Params["server_id"])
	// Listen on localhost and the address the other servers use (the private network).
	bind := "127.0.0.1"
	if listen != "" {
		bind += "," + listen
	}
	// With failover, every database server starts read-only: only the failover agent of
	// the data server makes it writable, once a majority of the group agrees.
	ro := ""
	if st.Params["failover"] == "1" {
		// A replica notices a dead primary in seconds (not the default minute), so a
		// promotion is not held up by a replication thread still waiting on it.
		ro = "read_only = ON\nslave_net_timeout = 10\n"
	}
	switch st.Op {
	case "db-primary":
		body := fmt.Sprintf("bind-address = %s\nserver-id = %d\nlog_bin = mysql-bin\nbinlog_format = ROW\nlog_slave_updates = ON\ngtid_strict_mode = ON\nexpire_logs_days = 7\nskip-name-resolve = ON\n%s", bind, id, ro)
		if writeDBConf(body) {
			if err := restartMariaDB(); err != nil {
				return "", err
			}
		}
		allowFrom(st.List, "3306", "AKpanel HA database")
		writeDBClients(st.List)
		if len(st.Password) < 24 {
			return "", fmt.Errorf("bad replication password")
		}
		var b strings.Builder
		for _, ip := range st.List {
			u := sqlQuote(haReplUser) + "@" + sqlQuote(ip)
			fmt.Fprintf(&b, "CREATE USER IF NOT EXISTS %s IDENTIFIED BY %s;\nALTER USER %s IDENTIFIED BY %s;\n", u, sqlQuote(st.Password), u, sqlQuote(st.Password))
			fmt.Fprintf(&b, "GRANT REPLICATION SLAVE, REPLICATION CLIENT, SELECT, RELOAD, LOCK TABLES, SHOW VIEW, EVENT, TRIGGER ON *.* TO %s;\n", u)
		}
		b.WriteString("FLUSH PRIVILEGES;\n")
		if _, err := runSQL(b.String()); err != nil {
			return "", err
		}
		return "primary: binary log on, replication users for " + strings.Join(st.List, ", "), nil
	case "db-replica":
		primary := st.Params["primary_ip"]
		if net.ParseIP(primary) == nil {
			return "", fmt.Errorf("bad primary address")
		}
		// Only the accounts' databases come from the primary: this server's own panel,
		// webmail and phpMyAdmin databases and its users stay its own, and its local
		// writes use their own GTID domain so they never collide with the primary's.
		var ign strings.Builder
		for _, d := range haLocalDatabases {
			fmt.Fprintf(&ign, "replicate_wild_ignore_table = %s.%%\n", d)
		}
		body := fmt.Sprintf("bind-address = %s\nserver-id = %d\ngtid_domain_id = %d\nlog_bin = mysql-bin\nbinlog_format = ROW\nlog_slave_updates = ON\ngtid_strict_mode = ON\nrelay_log = relay-bin\nskip-name-resolve = ON\n%s%s", bind, id, id, ro, ign.String())
		changed := writeDBConf(body)
		if changed {
			if err := restartMariaDB(); err != nil {
				return "", err
			}
		} else if out, _ := runSQLStatus("SHOW SLAVE STATUS\\G"); strings.Contains(out, "Slave_SQL_Running: Yes") &&
			strings.Contains(out, "Last_SQL_Errno: 0") && strings.Contains(out, primary) {
			return "already replicating from " + primary, nil
		}
		// Seed with a consistent dump that carries the primary's GTID position.
		args := []string{"-h", primary, "-u", haReplUser, "--all-databases", "--single-transaction",
			"--gtid", "--master-data=1", "--routines", "--events", "--triggers"}
		for _, d := range haLocalDatabases {
			args = append(args, "--ignore-database="+d)
		}
		dump := exec.Command("mariadb-dump", args...)
		dump.Env = append(os.Environ(), "MYSQL_PWD="+st.Password)
		// The accounts' databases are replaced by the primary's; the binary log is reset and
		// the dump is loaded without logging, so only the primary's GTIDs remain.
		if _, err := runSQL("STOP SLAVE;\nRESET SLAVE ALL;\nRESET MASTER;\n"); err != nil {
			return "", err
		}
		load := mysqlRootCmd()
		pipe, err := dump.StdoutPipe()
		if err != nil {
			return "", err
		}
		load.Stdin = io.MultiReader(strings.NewReader("SET SESSION sql_log_bin=0;\n"), pipe)
		var dumpErr strings.Builder
		dump.Stderr = &dumpErr
		if err := dump.Start(); err != nil {
			return "", err
		}
		loadOut, loadErr := runWithTimeout(load, 2*time.Hour)
		if err := dump.Wait(); err != nil {
			return "", fmt.Errorf("dump from the primary failed: %s", strings.TrimSpace(dumpErr.String()))
		}
		if loadErr != nil {
			return "", fmt.Errorf("loading the dump failed: %s", strings.TrimSpace(string(loadOut)))
		}
		sql := fmt.Sprintf("STOP SLAVE;\nCHANGE MASTER TO MASTER_HOST=%s, MASTER_USER=%s, MASTER_PASSWORD=%s, MASTER_USE_GTID=slave_pos, MASTER_CONNECT_RETRY=5;\nSTART SLAVE;\n",
			sqlQuote(primary), sqlQuote(haReplUser), sqlQuote(st.Password))
		if _, err := runSQL(sql); err != nil {
			return "", err
		}
		for i := 0; i < 60; i++ {
			out, _ := runSQLStatus("SHOW SLAVE STATUS\\G")
			if strings.Contains(out, "Slave_IO_Running: Yes") && strings.Contains(out, "Slave_SQL_Running: Yes") {
				// Still running a few seconds later: it applied what was waiting.
				time.Sleep(3 * time.Second)
				out, _ = runSQLStatus("SHOW SLAVE STATUS\\G")
				if strings.Contains(out, "Slave_SQL_Running: Yes") && strings.Contains(out, "Last_SQL_Errno: 0") {
					return "replicating from " + primary, nil
				}
			}
			time.Sleep(time.Second)
		}
		out, _ := runSQLStatus("SHOW SLAVE STATUS\\G")
		return "", fmt.Errorf("replication did not start: %s", lastErrorLine(out))
	case "db-galera":
		members := strings.Join(st.List, ",")
		body := fmt.Sprintf("bind-address = "+bind+"\nbinlog_format = ROW\ndefault_storage_engine = InnoDB\ninnodb_autoinc_lock_mode = 2\nwsrep_on = ON\n"+
			"wsrep_provider = /usr/lib/galera/libgalera_smm.so\nwsrep_cluster_name = akp-%s\nwsrep_cluster_address = gcomm://%s\nwsrep_node_address = %s\nwsrep_sst_method = mariabackup\nwsrep_sst_auth = %s:%s\n",
			st.Group, members, listen, haReplUser, st.Password)
		if _, err := os.Stat("/usr/lib/galera/libgalera_smm.so"); err != nil {
			if _, err := runOut(15*time.Minute, "apt-get", "install", "-y", "galera-4", "mariadb-backup"); err != nil {
				return "", err
			}
		}
		allowFrom(st.List, "3306", "AKpanel HA database")
		allowFrom(st.List, "4567:4568", "AKpanel HA Galera")
		allowFrom(st.List, "4444", "AKpanel HA Galera SST")
		writeDBClients(st.List)
		writeDBConf(body)
		if st.Params["bootstrap"] == "1" {
			_, _ = runOut(2*time.Minute, "systemctl", "stop", "mariadb")
			if _, err := runOut(3*time.Minute, "galera_new_cluster"); err != nil {
				return "", err
			}
			u := sqlQuote(haReplUser) + "@'localhost'"
			if _, err := runSQL(fmt.Sprintf("CREATE USER IF NOT EXISTS %s IDENTIFIED BY %s;\nGRANT RELOAD, PROCESS, LOCK TABLES, BINLOG MONITOR, REPLICATION CLIENT ON *.* TO %s;\n", u, sqlQuote(st.Password), u)); err != nil {
				return "", err
			}
			return "Galera cluster started here", nil
		}
		if err := restartMariaDB(); err != nil {
			return "", err
		}
		out, _ := runSQL("SHOW STATUS LIKE 'wsrep_cluster_size'")
		return "joined Galera: " + out, nil
	case "db-status":
		out, err := runSQLStatus("SHOW SLAVE STATUS\\G")
		if err != nil {
			return "", err
		}
		if out == "" {
			size, _ := runSQL("SHOW STATUS LIKE 'wsrep_cluster_size'")
			if size != "" {
				return "galera " + size, nil
			}
			return "primary", nil
		}
		if strings.Contains(out, "Slave_SQL_Running: Yes") && strings.Contains(out, "Slave_IO_Running: Yes") {
			lag := "?"
			for _, l := range strings.Split(out, "\n") {
				if strings.Contains(l, "Seconds_Behind_Master:") {
					lag = strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
				}
			}
			return "replica, " + lag + "s behind", nil
		}
		return "", fmt.Errorf("replica stopped: %s", lastErrorLine(out))
	case "sess-redis":
		return setupSessionRedis(st)
	case "sess-acl":
		return sessACLStep(st)
	}
	return "", fmt.Errorf("unknown step %s", st.Op)
}

// haLocalDatabases belong to each server itself and are never replicated.
var haLocalDatabases = []string{"mysql", "sys", "performance_schema", "information_schema", panelDBName, "roundcubemail", "phpmyadmin"}

// haDBClientsPath lists the servers whose sites use this server's databases; account
// database users are created for each of them too (AccountDBHosts).
const haDBClientsPath = "/etc/akpanel/ha_db_clients"

func writeDBClients(ips []string) {
	var keep []string
	for _, ip := range ips {
		if net.ParseIP(ip) != nil && ip != "127.0.0.1" {
			keep = append(keep, ip)
		}
	}
	_ = os.WriteFile(haDBClientsPath, []byte(strings.Join(keep, "\n")+"\n"), 0600)
}

func lastErrorLine(status string) string {
	for _, l := range strings.Split(status, "\n") {
		if strings.Contains(l, "Last_IO_Error:") || strings.Contains(l, "Last_SQL_Error:") {
			if v := strings.TrimSpace(strings.SplitN(l, ":", 2)[1]); v != "" {
				return v
			}
		}
	}
	return "see SHOW SLAVE STATUS"
}

// setupSessionRedis runs the group's session store on the data server.
func setupSessionRedis(st HAStep) (string, error) {
	bin := redisServerBin()
	if bin == "" {
		if _, err := runOut(10*time.Minute, "apt-get", "install", "-y", "redis-server"); err != nil {
			return "", err
		}
		bin = redisServerBin()
	}
	if len(st.Password) < 24 || strings.ContainsAny(st.Password, " \"\n") {
		return "", fmt.Errorf("bad password")
	}
	dir := filepath.Join("/var/lib/akpanel/hasess", st.Group)
	_ = os.MkdirAll(dir, 0700)
	conf := filepath.Join("/etc/akpanel/hasess", st.Group+".conf")
	_ = os.MkdirAll(filepath.Dir(conf), 0700)
	body := fmt.Sprintf(`# Managed by AKpanel: sessions of high-availability group %s.
bind 0.0.0.0
port %d
protected-mode no
aclfile %s
dir %s
appendonly yes
appendfsync everysec
maxmemory 256mb
maxmemory-policy volatile-lru
daemonize no
supervised systemd
rename-command FLUSHALL ""
rename-command CONFIG ""
rename-command DEBUG ""
`, st.Group, haSessionPort, haSessACLPath(st.Group), dir)
	if ip := st.Params["replicaof"]; ip != "" { // a live copy on a database replica
		body += fmt.Sprintf("replicaof %s %d\nmasterauth %s\n", ip, haSessionPort, st.Password)
	}
	if err := os.WriteFile(conf, []byte(body), 0600); err != nil {
		return "", err
	}
	// Users: "default" (the panel) and one per account, each limited to its own keys.
	if err := writeSessACL(st.Group, st.Password, nil); err != nil {
		return "", err
	}
	unitName := "akpanel-hasess-" + st.Group + ".service"
	unit := fmt.Sprintf("# Managed by AKpanel\n[Unit]\nDescription=AKpanel HA group %s sessions\nAfter=network.target\n\n[Service]\nType=notify\nExecStart=%s %s\nRestart=always\nRestartSec=2\n\n[Install]\nWantedBy=multi-user.target\n", st.Group, bin, conf)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", unitName), []byte(unit), 0644); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	if _, err := runOut(30*time.Second, "systemctl", "enable", "--now", unitName); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "restart", unitName).Run()
	allowFrom(st.List, strconv.Itoa(haSessionPort), "AKpanel HA sessions")
	return fmt.Sprintf("session store on port %d", haSessionPort), nil
}

var haSessDir = "/etc/akpanel/hasess"

func haSessACLPath(group string) string { return filepath.Join(haSessDir, group+".acl") }

// writeSessACL rewrites a group's session-store users. defaultPass "" keeps the current
// one; change adds (pass != "") or removes (pass == "") account users.
func writeSessACL(group, defaultPass string, change map[string]string) error {
	path := haSessACLPath(group)
	users := map[string]string{}
	if b, err := os.ReadFile(path); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) >= 4 && f[0] == "user" && strings.HasPrefix(f[3], ">") {
				users[f[1]] = strings.TrimPrefix(f[3], ">")
			}
		}
	}
	if defaultPass != "" {
		users["default"] = defaultPass
	}
	if users["default"] == "" {
		return fmt.Errorf("the session store has no password")
	}
	for u, p := range change {
		if !IsValidAccountUsername(u) {
			return fmt.Errorf("bad account name")
		}
		if p == "" {
			delete(users, "acct_"+u)
		} else if len(p) >= 24 && !strings.ContainsAny(p, " \n") {
			users["acct_"+u] = p
		}
	}
	names := make([]string, 0, len(users))
	for n := range users {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		if n == "default" {
			fmt.Fprintf(&b, "user default on >%s ~* &* +@all\n", users[n])
			continue
		}
		acct := strings.TrimPrefix(n, "acct_")
		fmt.Fprintf(&b, "user %s on >%s ~PHPREDIS_SESSION:%s:* resetchannels -@all +@read +@write +@connection -@dangerous\n", n, users[n], acct)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		return err
	}
	// A running store reloads its users (on first build it reads the file at start).
	cli := exec.Command("redis-cli", "-p", strconv.Itoa(haSessionPort), "--no-auth-warning", "ACL", "LOAD")
	cli.Env = append(os.Environ(), "REDISCLI_AUTH="+users["default"])
	_ = cli.Run()
	return nil
}

// sessACLStep adds or removes one account's user on this server's session store.
func sessACLStep(st HAStep) (string, error) {
	// A store built before per-account users had one password: move it to the users file.
	conf := filepath.Join("/etc/akpanel/hasess", st.Group+".conf")
	if b, err := os.ReadFile(conf); err == nil && !strings.Contains(string(b), "aclfile") {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] == "requirepass" {
				if _, err := setupSessionRedis(HAStep{Group: st.Group, Password: strings.Trim(f[1], `"`)}); err != nil {
					return "", err
				}
			}
		}
	}
	if err := writeSessACL(st.Group, "", map[string]string{st.Params["user"]: st.Password}); err != nil {
		return "", err
	}
	if st.Password == "" {
		return "session user removed", nil
	}
	return "session user ready", nil
}

// buildData builds the group's databases and session store (after its storage).
func buildData(g HAGroup, logf func(int, string, string)) error {
	servers := clusterServers()
	ipOf := func(id string) string { return clusterPrivateIP(id, servers) }
	name := func(id string) string { return servers[id].Name }
	sec := readHASecrets(g.ID)
	if sec.ReplPassword == "" || sec.SessPassword == "" {
		if sec.ReplPassword == "" {
			sec.ReplPassword = randomToken(24)
		}
		if sec.SessPassword == "" {
			sec.SessPassword = randomToken(24)
		}
		_ = writeHASecrets(g.ID, sec)
	}
	var memberIPs, dbIPs []string
	for _, m := range g.Members {
		memberIPs = append(memberIPs, ipOf(m))
	}
	for _, m := range g.Database.Members {
		dbIPs = append(dbIPs, ipOf(m))
	}
	step := func(pct int, server, title string, st HAStep) error {
		logf(pct, title, name(server)+": "+title+"…")
		out, err := runStepOn(server, st)
		if err != nil {
			return fmt.Errorf("%s on %s: %w", title, name(server), err)
		}
		logf(pct, title, name(server)+": "+out)
		return nil
	}
	clients := uniqueStrings(append(append([]string{}, memberIPs...), dbIPs...))
	switch g.Database.Mode {
	case "single", "replica":
		fo := ""
		if g.DataHost != "" && g.Database.Mode == "replica" {
			fo = "1"
		}
		if err := step(70, g.DataServer, "Database primary", HAStep{Op: "db-primary", Group: g.ID, List: clients, Password: sec.ReplPassword,
			Params: map[string]string{"server_id": "1", "listen_ip": ipOf(g.DataServer), "failover": fo}}); err != nil {
			return err
		}
		if g.Database.Mode == "replica" {
			n := 2
			for _, m := range g.Database.Members {
				if m == g.DataServer {
					continue
				}
				if err := step(78, m, "Database replica", HAStep{Op: "db-replica", Group: g.ID, Password: sec.ReplPassword,
					Params: map[string]string{"server_id": strconv.Itoa(n), "primary_ip": ipOf(g.DataServer), "listen_ip": ipOf(m), "failover": fo}}); err != nil {
					return err
				}
				n++
			}
		}
	case "galera":
		for i, m := range g.Database.Members {
			p := map[string]string{"listen_ip": ipOf(m)}
			if i == 0 {
				p["bootstrap"] = "1"
			}
			if err := step(70+i*4, m, "Galera node", HAStep{Op: "db-galera", Group: g.ID, List: dbIPs, Password: sec.ReplPassword, Params: p}); err != nil {
				return err
			}
		}
	}
	if err := step(90, g.DataServer, "Session store", HAStep{Op: "sess-redis", Group: g.ID, List: memberIPs, Password: sec.SessPassword}); err != nil {
		return err
	}
	if g.DataHost == "" {
		return nil
	}
	if g.Database.Mode == "replica" {
		for _, r := range g.Database.Members {
			if r == g.DataServer {
				continue
			}
			if err := step(92, r, "Session store copy", HAStep{Op: "sess-redis", Group: g.ID, List: memberIPs, Password: sec.SessPassword,
				Params: map[string]string{"replicaof": ipOf(g.DataServer)}}); err != nil {
				return err
			}
		}
	}
	// The failover agents: every server of the group gets the configuration (the data
	// server is read-only until its agent has it).
	for _, x := range readHAGroups() { // with what the build stored (metadata port)
		if x.ID == g.ID {
			g = x
		}
	}
	g.Status = "ready"
	c, err := buildHAFailoverConfig(g)
	if err != nil {
		return fmt.Errorf("failover configuration: %w", err)
	}
	logf(96, "Failover", "Failover agents: "+map[bool]string{true: "automatic failover on", false: "manual promotion only (" + haFailoverReason(g) + ")"}[c.Auto])
	if err := pushHAConfig(c, true); err != nil {
		return fmt.Errorf("failover configuration: %w", err)
	}
	return nil
}
