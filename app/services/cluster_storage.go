package services

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"goravel/app/services/tasks"
)

// Building a high-availability group's shared storage. The primary runs the steps in
// order, each on the server it concerns (locally, or over the cluster channel with
// /v1/ha/step); every step is safe to run again, so a failed build can simply be retried.
//
//   JuiceFS: the data server runs the metadata store (a dedicated Redis with a password
//   and append-only persistence, reachable from the members only); the bucket is
//   formatted once; every member mounts it at /srv/akpanel/ha/<group> with a local cache.
//
//   GlusterFS: every member with the storage role keeps a brick; the volume replicates
//   across all bricks; every member mounts it at /srv/akpanel/ha/<group>.
//
// At the end every member writes a probe file and must read the probes of all the others.

const (
	juicefsVersion = "1.4.2"
	juicefsBin     = "/usr/local/bin/juicefs"
	haMountRoot    = "/srv/akpanel/ha"
	haMetaPortBase = 6390
)

// HAStep is one storage operation on one server.
type HAStep struct {
	Op       string            `json:"op"`
	Group    string            `json:"group"`
	Params   map[string]string `json:"params,omitempty"`
	List     []string          `json:"list,omitempty"`
	Password string            `json:"password,omitempty"`
}

func haMountPoint(group string) string { return filepath.Join(haMountRoot, group) }
func haUnit(group string) string       { return "akpanel-ha-" + group + ".service" }
func haMetaUnit(group string) string   { return "akpanel-hameta-" + group + ".service" }
func haEnvFile(group string) string    { return "/etc/akpanel/secrets/ha-" + group + ".env" }

func validGroupID(g string) bool {
	if len(g) < 2 || len(g) > 20 || g[0] != 'g' {
		return false
	}
	for _, r := range g[1:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func runOut(timeout time.Duration, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := runWithTimeout(cmd, timeout)
	s := strings.TrimSpace(string(out))
	if err != nil {
		if len(s) > 800 {
			s = s[len(s)-800:]
		}
		return s, fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, s)
	}
	return s, nil
}

// RunHAStep executes one step on this server.
func RunHAStep(st HAStep) (string, error) {
	if !validGroupID(st.Group) {
		return "", fmt.Errorf("bad group id")
	}
	for _, ip := range st.List {
		if net.ParseIP(ip) == nil {
			return "", fmt.Errorf("bad address %q", ip)
		}
	}
	// Addresses that end up in units and configurations: an IP, or the group's data name.
	for _, k := range []string{"meta_ip", "replicaof"} {
		if v, ok := st.Params[k]; ok && v != "" && net.ParseIP(v) == nil && v != HADataHost(st.Group) {
			return "", fmt.Errorf("bad address %q", v)
		}
	}
	if v, ok := st.Params["port"]; ok {
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("bad port")
		}
	}
	switch st.Op {
	case "ha-hosts":
		if err := setHAHost(HADataHost(st.Group), st.Params["ip"]); err != nil {
			return "", err
		}
		return HADataHost(st.Group) + " → " + st.Params["ip"], nil
	case "jfs-install":
		return installJuiceFS()
	case "jfs-meta":
		return setupJFSMeta(st)
	case "jfs-format":
		return formatJFS(st)
	case "jfs-mount":
		return mountShared(st, "juicefs")
	case "gl-install":
		return installGluster(st)
	case "gl-volume":
		return createGlusterVolume(st)
	case "gl-mount":
		return mountShared(st, "glusterfs")
	case "nfs-server":
		return setupNFSServer(st)
	case "nfs-mount":
		return mountNFS(st)
	case "probe-write":
		srv := st.Params["server"]
		if srv == "" || len(srv) > 40 || strings.Trim(srv, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
			return "", fmt.Errorf("bad server name")
		}
		name := filepath.Join(haMountPoint(st.Group), ".akpanel-probe-"+srv)
		return "written", os.WriteFile(name, []byte(time.Now().Format(time.RFC3339)), 0600)
	case "probe-read":
		entries, err := os.ReadDir(haMountPoint(st.Group))
		if err != nil {
			return "", err
		}
		var seen []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".akpanel-probe-") {
				seen = append(seen, strings.TrimPrefix(e.Name(), ".akpanel-probe-"))
			}
		}
		sort.Strings(seen)
		return strings.Join(seen, ","), nil
	case "teardown":
		return teardownShared(st)
	case "acct-home":
		return mountHAHome(st)
	case "acct-home-off":
		return unmountHAHome(st)
	case "cert-get":
		return certGetStep(st)
	case "cert-put":
		return certPutStep(st)
	case "db-primary", "db-replica", "db-galera", "db-status", "sess-redis", "sess-acl":
		return dbStep(st)
	}
	return "", fmt.Errorf("unknown step %s", st.Op)
}

// allowFrom lets the listed addresses reach a TCP port (or range "a:b") through ufw.
func allowFrom(ips []string, port, comment string) {
	if !ufwInstalled() {
		return
	}
	for _, ip := range ips {
		// At the top: the panel's own hardening denies some of these ports (MariaDB, Redis)
		// to everyone, and ufw stops at the first matching rule.
		_ = runUFW("delete", "allow", "from", ip, "to", "any", "port", port, "proto", "tcp")
		if runUFW("prepend", "allow", "from", ip, "to", "any", "port", port, "proto", "tcp", "comment", comment) != nil {
			_ = runUFW("allow", "from", ip, "to", "any", "port", port, "proto", "tcp", "comment", comment)
		}
	}
}

// ── JuiceFS ──────────────────────────────────────────────────────────────────

func installJuiceFS() (string, error) {
	if out, err := exec.Command(juicefsBin, "version").Output(); err == nil && strings.Contains(string(out), juicefsVersion) {
		return "JuiceFS " + juicefsVersion + " already installed", nil
	}
	arch := runtime.GOARCH
	name := fmt.Sprintf("juicefs-%s-linux-%s.tar.gz", juicefsVersion, arch)
	base := "https://github.com/juicedata/juicefs/releases/download/v" + juicefsVersion + "/"
	sums, err := fetchBytes(base+"checksums.txt", 1<<20)
	if err != nil {
		return "", err
	}
	want := ""
	for _, l := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[1] == name {
			want = strings.ToLower(f[0])
		}
	}
	if len(want) != 64 {
		return "", fmt.Errorf("no published checksum for %s", name)
	}
	tgz, err := fetchBytes(base+name, 200<<20)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(tgz)
	if hex.EncodeToString(sum[:]) != want {
		return "", fmt.Errorf("%s failed its checksum", name)
	}
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return "", fmt.Errorf("no juicefs binary in %s", name)
		}
		if err != nil {
			return "", err
		}
		if filepath.Base(h.Name) == "juicefs" && h.Typeflag == tar.TypeReg {
			tmp := juicefsBin + ".new"
			f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
			if err != nil {
				return "", err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, 300<<20)); err != nil {
				f.Close()
				return "", err
			}
			f.Close()
			if err := os.Rename(tmp, juicefsBin); err != nil {
				return "", err
			}
			_ = exec.Command("modprobe", "fuse").Run()
			return "JuiceFS " + juicefsVersion + " installed (checksum verified)", nil
		}
	}
}

// setupJFSMeta runs the group's metadata Redis on the data server.
func setupJFSMeta(st HAStep) (string, error) {
	bin := redisServerBin()
	if bin == "" {
		if _, err := runOut(10*time.Minute, "apt-get", "install", "-y", "redis-server"); err != nil {
			return "", err
		}
		if bin = redisServerBin(); bin == "" {
			return "", fmt.Errorf("redis-server is not available")
		}
	}
	port, _ := strconv.Atoi(st.Params["port"])
	if port < 1024 || port > 65535 || len(st.Password) < 24 || strings.ContainsAny(st.Password, " \"\n") {
		return "", fmt.Errorf("bad port or password")
	}
	dir := filepath.Join("/var/lib/akpanel/hameta", st.Group)
	_ = os.MkdirAll(dir, 0700)
	conf := filepath.Join("/etc/akpanel/hameta", st.Group+".conf")
	_ = os.MkdirAll(filepath.Dir(conf), 0700)
	body := fmt.Sprintf(`# Managed by AKpanel: JuiceFS metadata of high-availability group %s.
bind 0.0.0.0
port %d
protected-mode no
requirepass "%s"
dir %s
appendonly yes
appendfsync everysec
save 900 1 300 10
maxmemory-policy noeviction
daemonize no
supervised systemd
rename-command FLUSHALL ""
rename-command FLUSHDB ""
rename-command CONFIG ""
rename-command DEBUG ""
`, st.Group, port, st.Password, dir)
	if ip := st.Params["replicaof"]; ip != "" { // a live copy on a database replica
		body += fmt.Sprintf("replicaof %s %d\nmasterauth %s\n", ip, port, st.Password)
	}
	if err := os.WriteFile(conf, []byte(body), 0600); err != nil {
		return "", err
	}
	unit := fmt.Sprintf(`# Managed by AKpanel
[Unit]
Description=AKpanel HA group %s metadata (JuiceFS)
After=network.target

[Service]
Type=notify
ExecStart=%s %s
Restart=always
RestartSec=2
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`, st.Group, bin, conf)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", haMetaUnit(st.Group)), []byte(unit), 0644); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	if _, err := runOut(30*time.Second, "systemctl", "enable", "--now", haMetaUnit(st.Group)); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "restart", haMetaUnit(st.Group)).Run()
	allowFrom(st.List, strconv.Itoa(port), "AKpanel HA metadata")
	for i := 0; i < 20; i++ {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second); err == nil {
			c.Close()
			return fmt.Sprintf("metadata store listening on port %d", port), nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", fmt.Errorf("the metadata store did not start (journalctl -u %s)", haMetaUnit(st.Group))
}

func jfsMetaURL(st HAStep) string {
	return fmt.Sprintf("redis://%s:%s/1", st.Params["meta_ip"], st.Params["port"])
}

// formatJFS creates the file system in the bucket once.
func formatJFS(st HAStep) (string, error) {
	meta := jfsMetaURL(st)
	env := append(os.Environ(), "META_PASSWORD="+st.Password)
	status := exec.Command(juicefsBin, "status", meta)
	status.Env = env
	if status.Run() == nil {
		return "already formatted", nil
	}
	args := []string{"format", "--storage", "s3", "--bucket", st.Params["bucket"], "--trash-days", "1", "--no-update"}
	if r := st.Params["region"]; r != "" {
		args = append(args, "--storage-region", r) // ignored by older JuiceFS; harmless
	}
	args = append(args, meta, "akp-"+st.Group)
	cmd := exec.Command(juicefsBin, args...)
	cmd.Env = append(env, "ACCESS_KEY="+st.Params["access_key"], "SECRET_KEY="+st.Params["secret_key"])
	out, err := runWithTimeout(cmd, 3*time.Minute)
	if err != nil {
		s := string(out)
		if i := strings.LastIndex(s, "\n"); i > 0 && len(s) > 600 {
			s = s[len(s)-600:]
		}
		return "", fmt.Errorf("juicefs format: %v: %s", err, strings.TrimSpace(s))
	}
	return "file system created in the bucket", nil
}

// ── GlusterFS ────────────────────────────────────────────────────────────────

func installGluster(st HAStep) (string, error) {
	if _, err := exec.LookPath("gluster"); err != nil {
		if _, err := runOut(15*time.Minute, "apt-get", "install", "-y", "glusterfs-server", "glusterfs-client", "attr"); err != nil {
			return "", err
		}
	}
	if _, err := runOut(30*time.Second, "systemctl", "enable", "--now", "glusterd"); err != nil {
		return "", err
	}
	allowFrom(st.List, "24007:24008", "AKpanel HA GlusterFS")
	// GlusterFS 10+ gives bricks ports from 49152 up to 60999.
	allowFrom(st.List, "49152:60999", "AKpanel HA GlusterFS bricks")
	brick := filepath.Join("/srv/akpanel/gluster", st.Group, "brick")
	if err := os.MkdirAll(brick, 0755); err != nil {
		return "", err
	}
	// A brick left by a volume that was taken down cannot simply join a new one (its
	// copies may disagree): it is kept aside, untouched, and a clean brick takes its place.
	vol := "akp-" + st.Group
	note := ""
	if exec.Command("gluster", "volume", "info", vol).Run() != nil {
		if out, err := exec.Command("getfattr", "-n", "trusted.glusterfs.volume-id", "--absolute-names", brick).CombinedOutput(); err == nil && strings.Contains(string(out), "volume-id") {
			kept := brick + ".old-" + time.Now().Format("20060102-150405")
			if err := os.Rename(brick, kept); err != nil {
				return "", err
			}
			if err := os.MkdirAll(brick, 0755); err != nil {
				return "", err
			}
			note = "; the previous brick's files are kept in " + kept
		}
	}
	return "GlusterFS ready, brick at " + brick + note, nil
}

// createGlusterVolume (on the first storage member): peers, volume, start.
func createGlusterVolume(st HAStep) (string, error) {
	vol := "akp-" + st.Group
	self := st.Params["self_ip"]
	for _, ip := range st.List {
		if ip == self {
			continue
		}
		if _, err := runOut(60*time.Second, "gluster", "--mode=script", "peer", "probe", ip); err != nil && !strings.Contains(err.Error(), "already") {
			return "", err
		}
	}
	// Peers need a moment to be "Connected".
	for i := 0; i < 30; i++ {
		out, _ := exec.Command("gluster", "peer", "status").Output()
		if strings.Count(string(out), "(Connected)") >= len(st.List)-1 {
			break
		}
		time.Sleep(time.Second)
	}
	if out, _ := exec.Command("gluster", "volume", "info", vol).CombinedOutput(); strings.Contains(string(out), "Volume Name: "+vol) {
		_, _ = runOut(60*time.Second, "gluster", "--mode=script", "volume", "start", vol)
		return "volume " + vol + " exists", nil
	}
	args := []string{"--mode=script", "volume", "create", vol, "replica", strconv.Itoa(len(st.List)), "transport", "tcp"}
	for _, ip := range st.List {
		args = append(args, ip+":"+filepath.Join("/srv/akpanel/gluster", st.Group, "brick"))
	}
	args = append(args, "force") // bricks on the root filesystem
	if _, err := runOut(2*time.Minute, "gluster", args...); err != nil {
		return "", err
	}
	if _, err := runOut(60*time.Second, "gluster", "--mode=script", "volume", "set", vol, "auth.allow", strings.Join(st.List, ",")); err != nil {
		return "", err
	}
	// Client quorum: writes need a majority of the copies; with two copies, the first one
	// must be up ("auto"), so two halves of a split network can never both write.
	_, _ = runOut(60*time.Second, "gluster", "--mode=script", "volume", "set", vol, "cluster.quorum-type", "auto")
	if _, err := runOut(2*time.Minute, "gluster", "--mode=script", "volume", "start", vol); err != nil {
		return "", err
	}
	return fmt.Sprintf("volume %s: %d copies", vol, len(st.List)), nil
}

// ── NFS (one dedicated storage server) ──────────────────────────────────────

func nfsExportDir(group string) string { return filepath.Join("/srv/akpanel/nfs", group) }

func setupNFSServer(st HAStep) (string, error) {
	if _, err := exec.LookPath("exportfs"); err != nil {
		if _, err := runOut(15*time.Minute, "apt-get", "install", "-y", "nfs-kernel-server"); err != nil {
			return "", err
		}
	}
	dir := nfsExportDir(st.Group)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Managed by AKpanel: shared files of high-availability group " + st.Group + " (web servers only).\n")
	b.WriteString(dir)
	for _, ip := range st.List {
		// no_root_squash: the panel on each web server sets owners (accounts' UIDs) as root.
		b.WriteString(" " + ip + "(rw,sync,no_subtree_check,no_root_squash)")
	}
	b.WriteString("\n")
	_ = os.MkdirAll("/etc/exports.d", 0755)
	if err := os.WriteFile(filepath.Join("/etc/exports.d", "akpanel-"+st.Group+".exports"), []byte(b.String()), 0644); err != nil {
		return "", err
	}
	if _, err := runOut(60*time.Second, "systemctl", "enable", "--now", "nfs-server"); err != nil {
		return "", err
	}
	if _, err := runOut(60*time.Second, "exportfs", "-ra"); err != nil {
		return "", err
	}
	allowFrom(st.List, "2049", "AKpanel HA NFS")
	return "exporting " + dir + " to " + strings.Join(st.List, ", "), nil
}

func mountNFS(st HAStep) (string, error) {
	if _, err := os.Stat("/sbin/mount.nfs4"); err != nil {
		if _, err := runOut(15*time.Minute, "apt-get", "install", "-y", "nfs-common"); err != nil {
			return "", err
		}
	}
	mp := haMountPoint(st.Group)
	if err := os.MkdirAll(mp, 0755); err != nil {
		return "", err
	}
	server := st.Params["server_ip"]
	if net.ParseIP(server) == nil {
		return "", fmt.Errorf("bad storage server address")
	}
	unit := fmt.Sprintf(`# Managed by AKpanel: shared files of high-availability group %s (NFS from %s).
[Unit]
Description=AKpanel HA group %s shared files
After=network-online.target
Wants=network-online.target
Before=nginx.service apache2.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/mount -t nfs4 -o rw,hard,noatime,timeo=150 %s:%s %s
ExecStop=/bin/umount -l %s

[Install]
WantedBy=multi-user.target
`, st.Group, server, st.Group, server, nfsExportDir(st.Group), mp, mp)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", haUnit(st.Group)), []byte(unit), 0644); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	_ = exec.Command("systemctl", "stop", haUnit(st.Group)).Run()
	if _, err := runOut(90*time.Second, "systemctl", "enable", "--now", haUnit(st.Group)); err != nil {
		out, _ := exec.Command("journalctl", "-u", haUnit(st.Group), "-n", "6", "--no-pager", "-o", "cat").Output()
		return "", fmt.Errorf("the NFS mount failed: %s", strings.TrimSpace(string(out)))
	}
	return "mounted " + server + ":" + nfsExportDir(st.Group) + " at " + mp, nil
}

// ── Mount (both) ─────────────────────────────────────────────────────────────

func mountShared(st HAStep, kind string) (string, error) {
	mp := haMountPoint(st.Group)
	if err := os.MkdirAll(mp, 0755); err != nil {
		return "", err
	}
	var exec_ string
	envLine := ""
	switch kind {
	case "juicefs":
		cacheMB, _ := strconv.Atoi(st.Params["cache_mb"])
		if cacheMB <= 0 {
			cacheMB = 10240
		}
		cacheDir := filepath.Join("/var/cache/akpanel-jfs", st.Group)
		_ = os.MkdirAll(cacheDir, 0700)
		if err := os.WriteFile(haEnvFile(st.Group), []byte("META_PASSWORD="+st.Password+"\n"), 0600); err != nil {
			return "", err
		}
		envLine = "EnvironmentFile=" + haEnvFile(st.Group) + "\n"
		exec_ = fmt.Sprintf("%s mount --no-usage-report --cache-dir %s --cache-size %d -o allow_other %s %s",
			juicefsBin, cacheDir, cacheMB, jfsMetaURL(st), mp)
	case "glusterfs":
		var servers []string
		for _, ip := range st.List {
			servers = append(servers, "--volfile-server="+ip)
		}
		exec_ = fmt.Sprintf("/usr/sbin/glusterfs -N %s --volfile-id=akp-%s %s", strings.Join(servers, " "), st.Group, mp)
	}
	unit := fmt.Sprintf(`# Managed by AKpanel: shared files of high-availability group %s (%s).
[Unit]
Description=AKpanel HA group %s shared files
After=network-online.target
Wants=network-online.target
Before=nginx.service apache2.service

[Service]
Type=simple
%sExecStart=%s
ExecStop=/bin/umount -l %s
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
`, st.Group, kind, st.Group, envLine, exec_, mp)
	if err := os.WriteFile(filepath.Join("/etc/systemd/system", haUnit(st.Group)), []byte(unit), 0644); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	if _, err := runOut(30*time.Second, "systemctl", "enable", haUnit(st.Group)); err != nil {
		return "", err
	}
	_ = exec.Command("systemctl", "restart", haUnit(st.Group)).Run()
	for i := 0; i < 60; i++ {
		if exec.Command("mountpoint", "-q", mp).Run() == nil {
			return "mounted at " + mp, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	out, _ := exec.Command("journalctl", "-u", haUnit(st.Group), "-n", "8", "--no-pager", "-o", "cat").Output()
	return "", fmt.Errorf("the shared files did not mount: %s", strings.TrimSpace(string(out)))
}

// teardownShared stops the mount (and, on the data server, the metadata store). Data in
// the bucket or the bricks is kept.
func teardownShared(st HAStep) (string, error) {
	// Databases: back to a standalone server (data stays).
	if _, err := os.Stat(haDBConf); err == nil {
		_, _ = runSQL("STOP SLAVE;\nRESET SLAVE ALL;\n")
		_ = os.Remove(haDBConf)
		_ = restartMariaDB()
	}
	_ = os.Remove(haDBClientsPath)
	_ = os.Remove(haSessACLPath(st.Group))
	for _, u := range []string{haUnit(st.Group), haMetaUnit(st.Group), "akpanel-hasess-" + st.Group + ".service"} {
		_ = exec.Command("systemctl", "disable", "--now", u).Run()
		_ = os.Remove(filepath.Join("/etc/systemd/system", u))
	}
	_ = exec.Command("umount", "-l", haMountPoint(st.Group)).Run()
	_ = exec.Command("systemctl", "daemon-reload").Run()
	_ = os.Remove(haEnvFile(st.Group))
	if st.Params["nfs_server"] == "1" {
		_ = os.Remove(filepath.Join("/etc/exports.d", "akpanel-"+st.Group+".exports"))
		_ = exec.Command("exportfs", "-ra").Run()
	}
	if st.Params["gluster_first"] == "1" {
		vol := "akp-" + st.Group
		_, _ = runOut(60*time.Second, "gluster", "--mode=script", "volume", "stop", vol)
		_, _ = runOut(60*time.Second, "gluster", "--mode=script", "volume", "delete", vol)
	}
	return "stopped", nil
}

// ── Orchestration (primary) ─────────────────────────────────────────────────

// runStepOn runs a step on a server of the cluster.
func runStepOn(serverID string, st HAStep) (string, error) {
	if serverID == ClusterLocalID {
		return RunHAStep(st)
	}
	n := clusterNodeByID(serverID)
	if n == nil {
		return "", fmt.Errorf("unknown server %s", serverID)
	}
	var res struct {
		Output string `json:"output"`
	}
	if err := clusterCall("node:"+n.ID, n.Address, "POST", "/v1/ha/step", st, &res, 20*time.Minute); err != nil {
		return "", fmt.Errorf("%s: %w", n.Name, err)
	}
	return res.Output, nil
}

func setGroupStatus(id, status, errMsg string, mut func(*HAGroup)) {
	groupsMu.Lock()
	defer groupsMu.Unlock()
	list := readHAGroups()
	for i := range list {
		if list[i].ID == id {
			list[i].Status, list[i].Error = status, errMsg
			if mut != nil {
				mut(&list[i])
			}
		}
	}
	_ = writeHAGroups(list)
}

// BuildHAGroupStorage builds a group's shared storage in the background; it returns the
// task id the page follows.
func BuildHAGroupStorage(id string) (string, error) {
	var g *HAGroup
	for _, x := range ListHAGroups() {
		if x.ID == id {
			if !x.Ready {
				return "", fmt.Errorf("fix the group's checks first")
			}
			gg := x.HAGroup
			g = &gg
		}
	}
	if g == nil {
		return "", fmt.Errorf("unknown group")
	}
	if g.Status == "building" {
		return "", fmt.Errorf("the group is being built")
	}
	t, err := tasks.GetRegistry().Create("ha_build", "root:ha", "Build group · "+g.Name)
	if err != nil {
		return "", err
	}
	// With the private network on, the sites reach their data by a name that a failover
	// can move (cluster_failover.go).
	if readWGState().Enabled {
		g.DataHost = HADataHost(g.ID)
	}
	dataHost := g.DataHost
	setGroupStatus(id, "building", "", func(x *HAGroup) { x.DataHost = dataHost })
	go func() {
		reg := tasks.GetRegistry()
		logf := func(pct int, step, line string) { _ = reg.UpdateProgress(t.ID, step, pct, line) }
		if g.DataHost != "" {
			servers := clusterServers()
			ip := clusterPrivateIP(g.DataServer, servers)
			all := uniqueStrings(append(append(append([]string{}, g.Members...), g.Database.Members...), g.DataServer))
			for _, s := range all {
				if _, err := runStepOn(s, HAStep{Op: "ha-hosts", Group: g.ID, Params: map[string]string{"ip": ip}}); err != nil {
					err = fmt.Errorf("data address on %s: %w", servers[s].Name, err)
					setGroupStatus(id, "error", err.Error(), nil)
					_ = reg.Fail(t.ID, err.Error(), "")
					return
				}
			}
		}
		if err := buildStorage(*g, logf); err != nil {
			setGroupStatus(id, "error", err.Error(), nil)
			_ = reg.Fail(t.ID, err.Error(), "")
			return
		}
		setGroupStatus(id, "storage-ready", "", nil)
		if err := buildData(*g, logf); err != nil {
			setGroupStatus(id, "error", "files are ready; databases: "+err.Error(), nil)
			_ = reg.Fail(t.ID, err.Error(), "")
			return
		}
		setGroupStatus(id, "ready", "", nil)
		_ = reg.Complete(t.ID, "The group is built: shared files, databases and sessions on every member.")
	}()
	return t.ID, nil
}

func buildStorage(g HAGroup, logf func(int, string, string)) error {
	servers := clusterServers()
	// Over the private network when it is on (encrypted, not on the public internet).
	ipOf := func(id string) string { return clusterPrivateIP(id, servers) }
	var memberIPs []string
	for _, m := range g.Members {
		memberIPs = append(memberIPs, ipOf(m))
	}
	name := func(id string) string { return servers[id].Name }
	step := func(pct int, server, title string, st HAStep) error {
		logf(pct, title, name(server)+": "+title+"…")
		out, err := runStepOn(server, st)
		if err != nil {
			return fmt.Errorf("%s on %s: %w", title, name(server), err)
		}
		logf(pct, title, name(server)+": "+out)
		return nil
	}
	sec := readHASecrets(g.ID)
	switch g.Storage.Type {
	case "juicefs":
		if sec.MetaPassword == "" {
			sec.MetaPassword = randomToken(24)
			_ = writeHASecrets(g.ID, sec)
		}
		port := g.MetaPort
		if port == 0 {
			port = nextMetaPort()
			setGroupStatus(g.ID, "building", "", func(x *HAGroup) { x.MetaPort = port })
		}
		metaHost := ipOf(g.DataServer)
		if g.DataHost != "" {
			metaHost = g.DataHost // follows the data server after a failover
		}
		params := map[string]string{"meta_ip": metaHost, "port": strconv.Itoa(port), "cache_mb": strconv.Itoa(g.Storage.CacheGB * 1024)}
		all := uniqueStrings(append(append([]string{}, g.Members...), g.DataServer))
		for i, s := range all {
			if err := step(5+i*5, s, "Install JuiceFS", HAStep{Op: "jfs-install", Group: g.ID}); err != nil {
				return err
			}
		}
		if err := step(30, g.DataServer, "Metadata store", HAStep{Op: "jfs-meta", Group: g.ID, Params: params, Password: sec.MetaPassword, List: memberIPs}); err != nil {
			return err
		}
		// A live copy on every database replica, to take over with it (failover).
		if g.DataHost != "" && g.Database.Mode == "replica" {
			for _, r := range g.Database.Members {
				if r == g.DataServer {
					continue
				}
				rp := map[string]string{"port": strconv.Itoa(port), "replicaof": ipOf(g.DataServer)}
				if err := step(35, r, "Metadata store copy", HAStep{Op: "jfs-meta", Group: g.ID, Params: rp, Password: sec.MetaPassword, List: memberIPs}); err != nil {
					return err
				}
			}
		}
		fp := map[string]string{"bucket": g.Storage.Endpoint, "region": g.Storage.Region, "access_key": sec.AccessKey, "secret_key": sec.SecretKey}
		for k, v := range params {
			fp[k] = v
		}
		if err := step(45, g.DataServer, "Format the bucket", HAStep{Op: "jfs-format", Group: g.ID, Params: fp, Password: sec.MetaPassword}); err != nil {
			return err
		}
		for i, m := range g.Members {
			if err := step(55+i*10, m, "Mount", HAStep{Op: "jfs-mount", Group: g.ID, Params: params, Password: sec.MetaPassword}); err != nil {
				return err
			}
		}
	case "nfs":
		if err := step(20, g.Storage.Server, "Storage server (NFS export)", HAStep{Op: "nfs-server", Group: g.ID, List: memberIPs}); err != nil {
			return err
		}
		for i, m := range g.Members {
			if err := step(40+i*10, m, "Mount", HAStep{Op: "nfs-mount", Group: g.ID, Params: map[string]string{"server_ip": ipOf(g.Storage.Server)}}); err != nil {
				return err
			}
		}
	case "glusterfs":
		var storageIDs, storageIPs []string
		for _, m := range g.Members {
			chosen := hasRole(servers[m].Roles, "storage")
			if len(g.Storage.Servers) > 0 {
				chosen = false
				for _, x := range g.Storage.Servers {
					chosen = chosen || x == m
				}
			}
			if chosen {
				storageIDs = append(storageIDs, m)
				storageIPs = append(storageIPs, ipOf(m))
			}
		}
		for i, s := range g.Members {
			if err := step(5+i*8, s, "Install GlusterFS", HAStep{Op: "gl-install", Group: g.ID, List: memberIPs}); err != nil {
				return err
			}
		}
		if err := step(45, storageIDs[0], "Create the replicated volume", HAStep{Op: "gl-volume", Group: g.ID, List: storageIPs, Params: map[string]string{"self_ip": storageIPs[0]}}); err != nil {
			return err
		}
		for i, m := range g.Members {
			if err := step(55+i*10, m, "Mount", HAStep{Op: "gl-mount", Group: g.ID, List: storageIPs}); err != nil {
				return err
			}
		}
	}
	// Every member writes a probe, then must see every other member's probe.
	for _, m := range g.Members {
		if _, err := runStepOn(m, HAStep{Op: "probe-write", Group: g.ID, Params: map[string]string{"server": m}}); err != nil {
			return fmt.Errorf("write test on %s: %w", name(m), err)
		}
	}
	want := strings.Join(func() []string { s := append([]string{}, g.Members...); sort.Strings(s); return s }(), ",")
	for _, m := range g.Members {
		var got string
		var err error
		for i := 0; i < 20; i++ {
			if got, err = runStepOn(m, HAStep{Op: "probe-read", Group: g.ID}); err == nil && got == want {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil || got != want {
			return fmt.Errorf("%s does not see the same files (sees %q, expected %q)", name(m), got, want)
		}
		logf(95, "Check", name(m)+" sees every member's files")
	}
	return nil
}

func nextMetaPort() int {
	used := map[int]bool{}
	for _, g := range readHAGroups() {
		used[g.MetaPort] = true
	}
	p := haMetaPortBase
	for used[p] {
		p++
	}
	return p
}

// TeardownHAGroupStorage stops the group's mounts and metadata store (data is kept).
func TeardownHAGroupStorage(id string) error {
	var g *HAGroup
	for _, x := range readHAGroups() {
		if x.ID == id {
			x := x
			g = &x
		}
	}
	if g == nil {
		return fmt.Errorf("unknown group")
	}
	if len(g.Accounts) > 0 {
		return fmt.Errorf("the group still serves %d account(s): delete them first", len(g.Accounts))
	}
	forgetHAOnAll(*g) // the failover agents stop before the services go
	servers := clusterServers()
	first := ""
	if g.Storage.Type == "glusterfs" {
		for _, m := range g.Members {
			if first == "" && hasRole(servers[m].Roles, "storage") {
				first = m
			}
		}
	}
	var errs []string
	all := uniqueStrings(append(append([]string{}, g.Members...), g.DataServer))
	if g.Storage.Server != "" {
		all = uniqueStrings(append(all, g.Storage.Server))
	}
	for _, s := range all {
		p := map[string]string{}
		if s == first {
			p["gluster_first"] = "1"
		}
		if g.Storage.Type == "nfs" && s == g.Storage.Server {
			p["nfs_server"] = "1"
		}
		if _, err := runStepOn(s, HAStep{Op: "teardown", Group: g.ID, Params: p}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	setGroupStatus(id, "draft", strings.Join(errs, "; "), nil)
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// markInterruptedBuilds runs at start: a build cut off by a restart is reported as
// failed, so it can be started again.
func markInterruptedBuilds() {
	groupsMu.Lock()
	defer groupsMu.Unlock()
	list := readHAGroups()
	changed := false
	for i := range list {
		if list[i].Status == "building" {
			list[i].Status, list[i].Error = "error", "the build was interrupted (the panel restarted): build again"
			changed = true
		}
	}
	if changed {
		_ = writeHAGroups(list)
	}
}
