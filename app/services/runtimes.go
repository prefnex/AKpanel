package services

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"goravel/app/paths"
	"goravel/app/services/tasks"
)

// Optional server components the administrator installs on demand: PostgreSQL (with the
// Adminer web client), MongoDB and Node.js versions. Accounts can use them once they are
// installed; nothing here runs unless the administrator asks for it.

const (
	nodeRoot          = "/opt/akpanel/node"
	adminerRoot       = "/usr/share/akpanel-adminer"
	adminerVersion    = "6.3.1"
	adminerSHA256     = "a9aed04e4e68c4e46283804a69ee70cad4fbf23203b46470b760868b2fd9bd76"
	mongoSecretPath   = "/etc/akpanel/secrets/mongodb.json"
	internalAdminAddr = "127.0.0.1:8087"
)

// RuntimeStatus is what the administrator's page shows.
type RuntimeStatus struct {
	PostgreSQL   ComponentStatus `json:"postgresql"`
	MongoDB      ComponentStatus `json:"mongodb"`
	Adminer      ComponentStatus `json:"adminer"`
	NodeVersions []NodeVersion   `json:"node_versions"`
}

// ComponentStatus is the state of one component.
type ComponentStatus struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Version   string `json:"version"`
}

// NodeVersion is an installed or installable Node.js major version.
type NodeVersion struct {
	Major     string `json:"major"`
	Version   string `json:"version"`
	Installed bool   `json:"installed"`
	LTS       string `json:"lts,omitempty"`
	Apps      int    `json:"apps"`
}

func cmdVersion(re string, name string, args ...string) string {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return ""
	}
	return regexp.MustCompile(re).FindString(string(out))
}

// PostgresInstalled reports whether the PostgreSQL server is installed here.
func PostgresInstalled() bool {
	_, err := exec.LookPath("psql")
	if err != nil {
		return false
	}
	matches, _ := filepath.Glob("/usr/lib/postgresql/*/bin/postgres")
	return len(matches) > 0
}

// MongoInstalled reports whether mongod and mongosh are installed and the panel has its
// administrator credentials.
func MongoInstalled() bool {
	_, e1 := exec.LookPath("mongod")
	_, e2 := exec.LookPath("mongosh")
	_, e3 := os.Stat(mongoSecretPath)
	return e1 == nil && e2 == nil && e3 == nil
}

// GetRuntimeStatus reports every optional component.
func GetRuntimeStatus() RuntimeStatus {
	st := RuntimeStatus{}
	if PostgresInstalled() {
		st.PostgreSQL = ComponentStatus{Installed: true, Running: unitActive("postgresql"), Version: cmdVersion(`\d+(\.\d+)?`, "psql", "--version")}
	}
	if MongoInstalled() {
		st.MongoDB = ComponentStatus{Installed: true, Running: unitActive("mongod"), Version: cmdVersion(`\d+\.\d+\.\d+`, "mongod", "--version")}
	}
	if _, err := os.Stat(filepath.Join(adminerRoot, "adminer.php")); err == nil {
		st.Adminer = ComponentStatus{Installed: true, Running: true, Version: adminerVersion}
	}
	st.NodeVersions = ListNodeVersions(false)
	return st
}

// ── Node.js ──────────────────────────────────────────────────────────────────

func nodeArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64"
	case "amd64":
		return "x64"
	}
	return runtime.GOARCH
}

// NodeBin returns the bin folder of an installed major version ("" when missing).
func NodeBin(major string) string {
	bin := filepath.Join(nodeRoot, major, "bin")
	if _, err := os.Stat(filepath.Join(bin, "node")); err != nil {
		return ""
	}
	return bin
}

// InstalledNodeMajors lists the installed majors, newest first.
func InstalledNodeMajors() []string {
	entries, _ := os.ReadDir(nodeRoot)
	var out []string
	for _, e := range entries {
		if e.IsDir() && NodeBin(e.Name()) != "" {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool { return compareVersions(out[i], out[j]) > 0 })
	return out
}

type nodeIndexEntry struct {
	Version string `json:"version"`
	LTS     any    `json:"lts"`
}

var (
	nodeIndexCache []nodeIndexEntry
	nodeIndexAt    time.Time
)

func nodeIndex() []nodeIndexEntry {
	if time.Since(nodeIndexAt) < 6*time.Hour && nodeIndexCache != nil {
		return nodeIndexCache
	}
	b, err := fetchBytes("https://nodejs.org/dist/index.json", 8<<20)
	if err != nil {
		return nodeIndexCache
	}
	var list []nodeIndexEntry
	if json.Unmarshal(b, &list) == nil {
		nodeIndexCache, nodeIndexAt = list, time.Now()
	}
	return nodeIndexCache
}

// ListNodeVersions lists installed majors plus, when online, the current LTS and
// current majors that can be installed.
func ListNodeVersions(withRemote bool) []NodeVersion {
	apps := map[string]int{}
	for _, a := range readNodeApps() {
		apps[a.Node]++
	}
	byMajor := map[string]*NodeVersion{}
	for _, m := range InstalledNodeMajors() {
		v := cmdVersion(`v\d+\.\d+\.\d+`, filepath.Join(NodeBin(m), "node"), "--version")
		byMajor[m] = &NodeVersion{Major: m, Version: strings.TrimPrefix(v, "v"), Installed: true, Apps: apps[m]}
	}
	if withRemote {
		seen := map[string]bool{}
		for _, e := range nodeIndex() {
			if strings.Contains(e.Version, "-") {
				continue // prereleases
			}
			major := strings.TrimPrefix(strings.Split(e.Version, ".")[0], "v")
			if seen[major] {
				continue
			}
			seen[major] = true
			lts, _ := e.LTS.(string)
			if n, ok := byMajor[major]; ok {
				n.LTS = lts
				continue
			}
			if len(seen) > 8 {
				continue
			}
			if lts != "" || len(seen) <= 2 {
				byMajor[major] = &NodeVersion{Major: major, Version: strings.TrimPrefix(e.Version, "v"), LTS: lts}
			}
		}
	}
	out := make([]NodeVersion, 0, len(byMajor))
	for _, v := range byMajor {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return compareVersions(out[i].Major, out[j].Major) > 0 })
	return out
}

// InstallNode downloads the latest release of a major version from nodejs.org, checks it
// against SHASUMS256.txt and unpacks it into /opt/akpanel/node/<major>.
func InstallNode(major string, logf func(string)) error {
	if !regexp.MustCompile(`^\d{1,3}$`).MatchString(major) {
		return fmt.Errorf("invalid Node.js version")
	}
	base := fmt.Sprintf("https://nodejs.org/dist/latest-v%s.x/", major)
	sums, err := fetchBytes(base+"SHASUMS256.txt", 1<<20)
	if err != nil {
		return fmt.Errorf("Node.js %s is not available: %w", major, err)
	}
	var file, want string
	suffix := "-linux-" + nodeArch() + ".tar.gz"
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.HasPrefix(f[1], "node-v") && strings.HasSuffix(f[1], suffix) {
			want, file = f[0], f[1]
		}
	}
	if file == "" {
		return fmt.Errorf("no Linux %s build of Node.js %s", nodeArch(), major)
	}
	logf("Downloading " + file)
	body, err := fetchBytes(base+file, 200<<20)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != want {
		return fmt.Errorf("%s failed its checksum", file)
	}
	logf("Checksum verified, unpacking")
	dest := filepath.Join(nodeRoot, major)
	tmp := dest + ".new"
	_ = os.RemoveAll(tmp)
	if err := untarGz(body, tmp, 1); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	_ = os.RemoveAll(dest + ".old")
	_ = os.Rename(dest, dest+".old")
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	_ = os.RemoveAll(dest + ".old")
	// Restart the apps on this version so they pick up the new release.
	for _, a := range readNodeApps() {
		if a.Node == major && a.Enabled {
			_ = exec.Command("systemctl", "try-restart", nodeUnit(a)).Run()
		}
	}
	logf("Node.js " + strings.TrimPrefix(cmdVersion(`v\d+\.\d+\.\d+`, filepath.Join(dest, "bin", "node"), "--version"), "v") + " installed")
	return nil
}

// RemoveNode deletes an installed major version that no application uses.
func RemoveNode(major string) error {
	for _, a := range readNodeApps() {
		if a.Node == major {
			return fmt.Errorf("Node.js %s is used by %s (%s)", major, a.Name, a.Owner)
		}
	}
	if NodeBin(major) == "" {
		return fmt.Errorf("Node.js %s is not installed", major)
	}
	return os.RemoveAll(filepath.Join(nodeRoot, major))
}

// untarGz unpacks a .tar.gz, dropping the first strip path components.
func untarGz(data []byte, dest string, strip int) error {
	gz, err := gzip.NewReader(strings.NewReader(string(data)))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		parts := strings.Split(strings.TrimPrefix(h.Name, "./"), "/")
		if len(parts) <= strip {
			continue
		}
		rel := filepath.Join(parts[strip:]...)
		if rel == "" || rel == "." {
			continue
		}
		target := filepath.Join(dest, rel)
		if !strings.HasPrefix(target, filepath.Clean(dest)+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path in archive: %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) || strings.Contains(h.Linkname, "..") && !strings.HasPrefix(filepath.Clean(filepath.Join(filepath.Dir(target), h.Linkname)), filepath.Clean(dest)) {
				continue
			}
			_ = os.MkdirAll(filepath.Dir(target), 0755)
			_ = os.Symlink(h.Linkname, target)
		case tar.TypeReg:
			_ = os.MkdirAll(filepath.Dir(target), 0755)
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0755|0644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, 1<<30))
			f.Close()
			if err != nil {
				return err
			}
		}
	}
}

// ── PostgreSQL ───────────────────────────────────────────────────────────────

func aptInstall(logf func(string), pkgs ...string) error {
	logf("apt-get install " + strings.Join(pkgs, " "))
	cmd := exec.Command("apt-get", append([]string{"install", "-y", "--no-install-recommends"}, pkgs...)...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("apt-get install failed: %s", lastLine(string(out)))
	}
	return nil
}

// InstallPostgres installs the PostgreSQL server, the PHP driver for the panel tools and
// sites, and Adminer.
func InstallPostgres(logf func(string)) error {
	_ = exec.Command("apt-get", "update").Run()
	pkgs := []string{"postgresql", "postgresql-contrib"}
	for _, v := range paths.InstalledPHPVersions() {
		pkgs = append(pkgs, "php"+v+"-pgsql")
	}
	if err := aptInstall(logf, pkgs...); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "enable", "--now", "postgresql").Run()
	time.Sleep(2 * time.Second)
	// Accounts must not see each other's databases through the shared ones.
	for _, db := range []string{"postgres", "template1"} {
		_, _ = pgExec("postgres", fmt.Sprintf(`REVOKE CONNECT ON DATABASE %s FROM PUBLIC`, pgIdent(db)))
	}
	// FPM loads the new pgsql extension on restart.
	for _, v := range paths.InstalledPHPVersions() {
		_ = exec.Command("systemctl", "restart", "php"+v+"-fpm").Run()
		_ = NewPHPManagerService().ReloadFPM(v)
	}
	return EnsureAdminer(logf)
}

// pgExec runs SQL as the postgres superuser in db and returns tab-separated rows.
func pgExec(db, sql string) (string, error) {
	cmd := exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-At", "-F", "\t", "-v", "ON_ERROR_STOP=1", "-d", db, "-c", sql)
	cmd.Dir = "/tmp"
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("%s", strings.TrimPrefix(lastLine(s), "ERROR:  "))
	}
	return s, nil
}

func pgIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func pgLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// ── MongoDB ──────────────────────────────────────────────────────────────────

type mongoCreds struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func readMongoCreds() (mongoCreds, error) {
	var c mongoCreds
	b, err := os.ReadFile(mongoSecretPath)
	if err != nil {
		return c, fmt.Errorf("MongoDB is not installed on this server")
	}
	err = json.Unmarshal(b, &c)
	return c, err
}

// InstallMongo adds the official MongoDB repository, installs the server and the shell,
// binds it to 127.0.0.1, turns on authentication with a panel administrator, and turns
// off server-side JavaScript.
func InstallMongo(logf func(string)) error {
	codename := strings.TrimSpace(cmdVersion(`\S+`, "bash", "-c", ". /etc/os-release; echo $VERSION_CODENAME"))
	series := "8.0"
	// A repository can exist for a new Ubuntu release before it carries any packages, so
	// look for the package itself and fall back to the latest LTS build.
	repoCodename := "noble"
	if mongoRepoHasServer(codename, series) {
		repoCodename = codename
	}
	logf(fmt.Sprintf("Adding the MongoDB %s repository (%s)", series, repoCodename))
	key, err := fetchBytes(fmt.Sprintf("https://pgp.mongodb.com/server-%s.asc", series), 1<<20)
	if err != nil {
		return err
	}
	keyring := fmt.Sprintf("/usr/share/keyrings/mongodb-server-%s.gpg", series)
	gpg := exec.Command("gpg", "--dearmor", "--yes", "-o", keyring)
	gpg.Stdin = strings.NewReader(string(key))
	if out, err := gpg.CombinedOutput(); err != nil {
		return fmt.Errorf("gpg: %s", lastLine(string(out)))
	}
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	src := fmt.Sprintf("deb [ arch=%s signed-by=%s ] https://repo.mongodb.org/apt/ubuntu %s/mongodb-org/%s multiverse\n", arch, keyring, repoCodename, series)
	if err := os.WriteFile(fmt.Sprintf("/etc/apt/sources.list.d/mongodb-org-%s.list", series), []byte(src), 0644); err != nil {
		return err
	}
	if out, err := exec.Command("apt-get", "update").CombinedOutput(); err != nil {
		return fmt.Errorf("apt-get update: %s", lastLine(string(out)))
	}
	if err := aptInstall(logf, "mongodb-org"); err != nil {
		return err
	}

	conf := `# Managed by AKpanel
storage:
  dbPath: /var/lib/mongodb
systemLog:
  destination: file
  logAppend: true
  path: /var/log/mongodb/mongod.log
net:
  port: 27017
  bindIp: 127.0.0.1
processManagement:
  timeZoneInfo: /usr/share/zoneinfo
security:
  javascriptEnabled: false
`
	if err := os.WriteFile("/etc/mongod.conf", []byte(conf), 0644); err != nil {
		return err
	}
	_ = exec.Command("systemctl", "enable", "mongod").Run()
	if out, err := exec.Command("systemctl", "restart", "mongod").CombinedOutput(); err != nil {
		return fmt.Errorf("mongod did not start: %s", lastLine(string(out)))
	}
	if err := waitMongo(30 * time.Second); err != nil {
		return err
	}
	creds := mongoCreds{User: "akpanel", Password: randomHex(20)}
	logf("Creating the panel administrator")
	if _, err := mongoshRaw("", `
const conn = new Mongo('mongodb://127.0.0.1:27017');
const admin = conn.getDB('admin');
const a = JSON.parse(process.env.AKP_ARGS);
if (admin.getUser(a.user)) { admin.updateUser(a.user, {pwd: a.password}); }
else { admin.createUser({user: a.user, pwd: a.password, roles: ['root']}); }
print(JSON.stringify({ok: 1}));
`, map[string]any{"user": creds.User, "password": creds.Password}); err != nil {
		return err
	}
	b, _ := json.Marshal(creds)
	_ = os.MkdirAll(filepath.Dir(mongoSecretPath), 0700)
	if err := os.WriteFile(mongoSecretPath, b, 0600); err != nil {
		return err
	}
	if err := os.WriteFile("/etc/mongod.conf", []byte(strings.Replace(conf, "security:\n", "security:\n  authorization: enabled\n", 1)), 0644); err != nil {
		return err
	}
	if out, err := exec.Command("systemctl", "restart", "mongod").CombinedOutput(); err != nil {
		return fmt.Errorf("mongod did not restart: %s", lastLine(string(out)))
	}
	if err := waitMongo(30 * time.Second); err != nil {
		return err
	}
	_, err = mongoAdmin(`print(JSON.stringify(db.getSiblingDB('admin').runCommand({ping: 1})))`, nil)
	return err
}

// mongoRepoHasServer reports whether the MongoDB repository for an Ubuntu codename lists
// the mongodb-org package for this architecture.
func mongoRepoHasServer(codename, series string) bool {
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	resp, err := appHTTP.Get(fmt.Sprintf("https://repo.mongodb.org/apt/ubuntu/dists/%s/mongodb-org/%s/multiverse/binary-%s/Packages.gz", codename, series, arch))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	gz, err := gzip.NewReader(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return false
	}
	b, _ := io.ReadAll(io.LimitReader(gz, 64<<20))
	return strings.Contains(string(b), "\nPackage: mongodb-org\n") || strings.HasPrefix(string(b), "Package: mongodb-org\n")
}

func waitMongo(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if out, err := exec.Command("mongosh", "--quiet", "--nodb", "--eval", `try { new Mongo('mongodb://127.0.0.1:27017'); print('up') } catch (e) { print('down') }`).Output(); err == nil && strings.Contains(string(out), "up") {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("MongoDB did not answer on 127.0.0.1:27017")
}

// mongoshRaw runs a script with no connection; args reach it as JSON in AKP_ARGS so
// nothing the user typed is ever part of the code.
func mongoshRaw(_ string, script string, args any) (string, error) {
	b, _ := json.Marshal(args)
	cmd := exec.Command("mongosh", "--quiet", "--nodb", "--eval", script)
	cmd.Env = append(os.Environ(), "AKP_ARGS="+string(b), "HOME=/root")
	cmd.Dir = "/tmp"
	out, err := runWithTimeout(cmd, 90*time.Second)
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("%s", lastLine(s))
	}
	return s, nil
}

// mongoAdmin runs a script authenticated as the panel administrator. The script sees the
// connection as `conn` and the request as `A` (parsed AKP_ARGS); it must print JSON.
func mongoAdmin(script string, args any) (string, error) {
	creds, err := readMongoCreds()
	if err != nil {
		return "", err
	}
	payload := map[string]any{"_u": creds.User, "_p": creds.Password, "a": args}
	prelude := `
const _R = JSON.parse(process.env.AKP_ARGS);
const conn = new Mongo('mongodb://127.0.0.1:27017');
conn.getDB('admin').auth(_R._u, _R._p);
const A = _R.a || {};
const db = conn.getDB('admin');
`
	out, err := mongoshRaw("", prelude+script, payload)
	if err != nil {
		return out, err
	}
	// The JSON result is the last line.
	return lastLine(out), nil
}

// ── Adminer ──────────────────────────────────────────────────────────────────

// adminerIndex wraps Adminer: connections only to this server, and a one-time sign-in
// token handed over by the panel.
const adminerIndex = `<?php
// AKpanel wrapper for Adminer — managed by AKpanel.
$tok = isset($_GET['akp_sso']) ? preg_replace('/[^a-f0-9]/', '', (string) $_GET['akp_sso']) : '';
if ($tok !== '') {
    $f = '/var/lib/akpanel/adminer-sso/' . $tok . '.json';
    $d = json_decode((string) @file_get_contents($f), true);
    @unlink($f);
    if (is_array($d) && (int) ($d['expires'] ?? 0) > time()) {
        $_POST['auth'] = array('driver' => $d['driver'], 'server' => '127.0.0.1', 'username' => $d['user'], 'password' => $d['pass'], 'db' => $d['db'] ?? '', 'permanent' => '');
        $_SERVER['REQUEST_METHOD'] = 'POST';
        $GLOBALS['akp_sso_login'] = true;
    }
}
function adminer_object() {
    class AKpanelAdminer extends \Adminer\Adminer {
        function name() { return 'Adminer'; }
        function credentials() {
            $c = parent::credentials();
            $c[0] = '127.0.0.1';
            return $c;
        }
        function databases($flush = true) {
            // An account's panel role (<account>__panel) only sees the account's databases.
            $u = (string) ($_GET['username'] ?? '');
            $list = parent::databases($flush);
            if (substr($u, -7) !== '__panel') { return $list; }
            $prefix = substr($u, 0, -7) . '_';
            return array_values(array_filter($list, function ($d) use ($prefix) { return strpos($d, $prefix) === 0; }));
        }
        function verifyLoginToken() {
            // The panel's one-time token replaces the login form's CSRF token.
            return empty($GLOBALS['akp_sso_login']) ? parent::verifyLoginToken() : false;
        }
        function loginFormField($name, $heading, $value) {
            if ($name == 'server') { return ''; }
            return parent::loginFormField($name, $heading, $value);
        }
    }
    return new AKpanelAdminer;
}
include __DIR__ . '/adminer.php';
`

// EnsureAdminer installs the pinned Adminer release (checksum-checked) and its wrapper.
func EnsureAdminer(logf func(string)) error {
	target := filepath.Join(adminerRoot, "adminer.php")
	if b, err := os.ReadFile(target); err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != adminerSHA256 {
		logf("Installing Adminer " + adminerVersion)
		body, err := fetchBytes(fmt.Sprintf("https://github.com/vrana/adminer/releases/download/v%s/adminer-%s.php", adminerVersion, adminerVersion), 8<<20)
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(body)) != adminerSHA256 {
			return fmt.Errorf("adminer.php failed its checksum")
		}
		if err := os.MkdirAll(adminerRoot, 0755); err != nil {
			return err
		}
		if err := os.WriteFile(target, body, 0644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(adminerRoot, "index.php"), []byte(adminerIndex), 0644); err != nil {
		return err
	}
	// www-data deletes each token as it uses it (one-time sign-in).
	_ = os.MkdirAll("/var/lib/akpanel/adminer-sso", 0770)
	_ = os.Chmod("/var/lib/akpanel/adminer-sso", 0770)
	_ = exec.Command("chown", "root:www-data", "/var/lib/akpanel/adminer-sso").Run()
	_, err := GetWebStack().RebuildServices()
	return err
}

// AdminerSSO stores a one-time sign-in for Adminer and returns the URL that uses it.
func AdminerSSO(driver, user, pass, db string) (string, error) {
	if _, err := os.Stat(filepath.Join(adminerRoot, "index.php")); err != nil {
		return "", fmt.Errorf("Adminer is not installed on this server")
	}
	token := randomHex(24)
	rec, _ := json.Marshal(map[string]any{"driver": driver, "user": user, "pass": pass, "db": db, "expires": time.Now().Add(2 * time.Minute).Unix()})
	p := filepath.Join("/var/lib/akpanel/adminer-sso", token+".json")
	if err := os.WriteFile(p, rec, 0640); err != nil {
		return "", err
	}
	_ = exec.Command("chown", "root:www-data", p).Run()
	return "/adminer/?akp_sso=" + token, nil
}

// ── Tasks for the administrator ──────────────────────────────────────────────

// StartRuntimeTask installs or removes a component in the background.
func StartRuntimeTask(action, target string) (string, error) {
	title := map[string]string{
		"install-postgresql": "Install PostgreSQL", "install-mongodb": "Install MongoDB",
		"install-node": "Install Node.js " + target, "install-adminer": "Install Adminer",
	}[action]
	if title == "" {
		return "", fmt.Errorf("unknown action")
	}
	t, err := tasks.GetRegistry().Create("runtime", "root:"+action, title)
	if err != nil {
		return "", err
	}
	go func() {
		reg := tasks.GetRegistry()
		logf := func(s string) { _ = reg.UpdateProgress(t.ID, "", -1, s) }
		_ = reg.UpdateProgress(t.ID, "Install", 10, title)
		var err error
		switch action {
		case "install-postgresql":
			err = InstallPostgres(logf)
		case "install-mongodb":
			err = InstallMongo(logf)
		case "install-node":
			err = InstallNode(target, logf)
		case "install-adminer":
			err = EnsureAdminer(logf)
		}
		if err != nil {
			_ = reg.Fail(t.ID, err.Error(), "")
			return
		}
		_ = reg.Complete(t.ID, title+": done")
	}()
	return t.ID, nil
}
