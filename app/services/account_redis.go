package services

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Redis per hosting account. A shared Redis cannot isolate tenants: key-pattern ACLs still
// let SCAN, RANDOMKEY, DBSIZE and INFO reveal other accounts' keys, FUNCTION/SCRIPT FLUSH
// act on everyone, one account can evict everyone else's data, and applications cannot
// FLUSHDB. So each account that wants Redis gets its own redis-server: it runs as the
// account inside its resource slice, listens only on a Unix socket in its home
// (~/.redis/redis.sock, mode 0700 — no TCP port), and has its own memory cap.

const accountRedisConfDir = "/etc/akpanel/redis"

func accountRedisUnit(user string) string { return "akpanel-redis-" + user + ".service" }

func accountRedisSocket(home string) string { return filepath.Join(home, ".redis", "redis.sock") }

// AccountRedisStatus is what the account's Redis page shows.
type AccountRedisStatus struct {
	Available bool   `json:"available"` // redis-server installed on the server
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	Socket    string `json:"socket"`
	MaxMB     int    `json:"max_mb"`
	UsedMB    int    `json:"used_mb"`
	Keys      int64  `json:"keys"`
	Version   string `json:"version"`
}

// accountRedisMemoryMB: 1/4 of the account's RAM limit (16–512 MB), 128 MB when unlimited.
func accountRedisMemoryMB(user string) int {
	mb := 128
	if u, err := NewUserAccountService().GetUser(user); err == nil && u != nil {
		if lim := ResolveAccountLimits(u); lim.MemoryMB > 0 {
			mb = lim.MemoryMB / 4
		}
	}
	if mb < 16 {
		mb = 16
	}
	if mb > 512 {
		mb = 512
	}
	return mb
}

func redisServerBin() string {
	if p, err := exec.LookPath("redis-server"); err == nil {
		return p
	}
	return ""
}

// writeAccountRedis renders the account's Redis config and unit. Returns whether it changed.
func writeAccountRedis(user string) (bool, error) {
	t, err := LookupTenant(user)
	if err != nil {
		return false, err
	}
	bin := redisServerBin()
	if bin == "" {
		return false, fmt.Errorf("Redis is not installed on this server")
	}
	dir := filepath.Join(t.Home, ".redis")
	// As the account: the folder is its own, and a root chmod would follow a link the
	// account put in its place.
	if err := t.Do(func() error {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			return fmt.Errorf("%s must be a folder", dir)
		}
		return os.Chmod(dir, 0700)
	}); err != nil {
		return false, err
	}
	conf := fmt.Sprintf(`# Managed by AKpanel — Redis of account %s. Edits are overwritten.
port 0
unixsocket %s
unixsocketperm 700
dir %s
dbfilename dump.rdb
maxmemory %dmb
maxmemory-policy allkeys-lru
save 3600 1 300 100
appendonly no
daemonize no
supervised no
loglevel notice
logfile ""
databases 16
protected-mode yes
enable-debug-command no
enable-module-command no
enable-protected-configs no
`, user, accountRedisSocket(t.Home), dir, accountRedisMemoryMB(user))
	_ = os.MkdirAll(accountRedisConfDir, 0711)
	confPath := filepath.Join(accountRedisConfDir, user+".conf")
	changed, err := writeFileIfChanged(confPath, conf, 0640)
	if err != nil {
		return false, err
	}
	_ = os.Chown(confPath, 0, t.GID)

	slice := ""
	if _, err := os.Stat(fmt.Sprintf("/etc/systemd/system/akpuser-%s.slice", user)); err == nil {
		slice = fmt.Sprintf("Slice=akpuser-%s.slice\n", user)
	}
	unit := fmt.Sprintf(`# Managed by AKpanel
[Unit]
Description=Redis of hosting account %s
After=network.target

[Service]
Type=simple
User=%s
Group=%s
ExecStart=%s %s
Restart=on-failure
RestartSec=3
%sUMask=0077
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full
PrivateNetwork=yes

[Install]
WantedBy=multi-user.target
`, user, user, user, bin, confPath, slice)
	unitChanged, err := writeFileIfChanged(filepath.Join("/etc/systemd/system", accountRedisUnit(user)), unit, 0644)
	if err != nil {
		return false, err
	}
	if unitChanged {
		_ = exec.Command("systemctl", "daemon-reload").Run()
	}
	return changed || unitChanged, nil
}

// EnableAccountRedis starts the account's own Redis.
func (c *ClientService) EnableAccountRedis(user string) error {
	if _, err := writeAccountRedis(user); err != nil {
		return err
	}
	unit := accountRedisUnit(user)
	_ = exec.Command("systemctl", "enable", unit).Run()
	if out, err := exec.Command("systemctl", "restart", unit).CombinedOutput(); err != nil {
		return fmt.Errorf("Redis did not start: %s", lastLine(string(out)))
	}
	t, _ := LookupTenant(user)
	sock := accountRedisSocket(t.Home)
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(sock); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("Redis started but its socket did not appear: %s", lastLine(unitJournal(unit)))
}

// DisableAccountRedis stops it; the data file stays in ~/.redis.
func (c *ClientService) DisableAccountRedis(user string) error {
	unit := accountRedisUnit(user)
	_ = exec.Command("systemctl", "disable", "--now", unit).Run()
	return nil
}

// RemoveAccountRedis deletes the unit and config (account deletion).
func RemoveAccountRedis(user string) {
	unit := accountRedisUnit(user)
	_ = exec.Command("systemctl", "disable", "--now", unit).Run()
	_ = os.Remove(filepath.Join("/etc/systemd/system", unit))
	_ = os.Remove(filepath.Join(accountRedisConfDir, user+".conf"))
	_ = exec.Command("systemctl", "daemon-reload").Run()
}

// redisCLIAs runs redis-cli as the account against its socket.
func redisCLIAs(t *TenantIdentity, args ...string) (string, error) {
	cmd := t.Command("redis-cli", append([]string{"-s", accountRedisSocket(t.Home)}, args...)...)
	out, err := runWithTimeout(cmd, 10*time.Second)
	return strings.TrimSpace(string(out)), err
}

// AccountRedis reports the account's Redis.
func (c *ClientService) AccountRedis(user string) (*AccountRedisStatus, error) {
	st := &AccountRedisStatus{Available: redisServerBin() != "", MaxMB: accountRedisMemoryMB(user)}
	t, err := LookupTenant(user)
	if err != nil {
		return st, err
	}
	st.Socket = accountRedisSocket(t.Home)
	if !st.Available {
		return st, nil
	}
	st.Enabled = exec.Command("systemctl", "is-enabled", "--quiet", accountRedisUnit(user)).Run() == nil
	st.Running = unitActive(accountRedisUnit(user))
	if st.Running {
		if out, err := redisCLIAs(t, "INFO", "memory"); err == nil {
			if m := regexp.MustCompile(`used_memory:(\d+)`).FindStringSubmatch(out); m != nil {
				n, _ := strconv.ParseInt(m[1], 10, 64)
				st.UsedMB = int(n / 1048576)
			}
		}
		if out, err := redisCLIAs(t, "DBSIZE"); err == nil {
			st.Keys, _ = strconv.ParseInt(out, 10, 64)
		}
		if out, err := redisCLIAs(t, "INFO", "server"); err == nil {
			if m := regexp.MustCompile(`redis_version:(\S+)`).FindStringSubmatch(out); m != nil {
				st.Version = m[1]
			}
		}
	}
	return st, nil
}

// FlushAccountRedis empties the account's Redis.
func (c *ClientService) FlushAccountRedis(user string) error {
	t, err := LookupTenant(user)
	if err != nil {
		return err
	}
	out, err := redisCLIAs(t, "FLUSHALL")
	if err != nil {
		return fmt.Errorf("flush failed: %s", out)
	}
	return nil
}

// RefreshAccountRedis re-renders the config of every enabled account Redis (memory cap
// follows the plan) and restarts the ones whose config changed.
func RefreshAccountRedis() {
	if redisServerBin() == "" {
		return
	}
	matches, _ := filepath.Glob("/etc/systemd/system/akpanel-redis-*.service")
	for _, m := range matches {
		user := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(m), "akpanel-redis-"), ".service")
		if !IsValidAccountUsername(user) {
			continue
		}
		if changed, err := writeAccountRedis(user); err == nil && changed && unitActive(accountRedisUnit(user)) {
			_ = exec.Command("systemctl", "restart", accountRedisUnit(user)).Run()
		}
	}
}
