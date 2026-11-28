package services

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"goravel/app/paths"
)

// Roundcube and phpMyAdmin run on their own pinned PHP version (paths.PanelToolsPHPVersion),
// not on the server default. Changing the default for websites, installing a newer PHP or
// removing an old one therefore never takes webmail or phpMyAdmin down.

var panelToolsMu sync.Mutex

// PanelToolsStatus reports what the tools run on and whether they answered.
type PanelToolsStatus struct {
	Version    string `json:"version"`
	Roundcube  string `json:"roundcube"`  // ok | failing | unreachable | not_installed
	PhpMyAdmin string `json:"phpmyadmin"` // ok | failing | unreachable | not_installed
	Message    string `json:"message,omitempty"`
}

// EnsurePanelToolsPHP pins the tools to a usable version, renders their loopback listeners
// and checks that they answer. A version on which Roundcube dies with a PHP fatal error is
// skipped in favour of the next candidate.
func EnsurePanelToolsPHP(logf func(string)) PanelToolsStatus {
	panelToolsMu.Lock()
	defer panelToolsMu.Unlock()
	if logf == nil {
		logf = func(string) {}
	}
	PatchRoundcubeForNewPHP()

	first := paths.PanelToolsPHPVersion()
	tried := map[string]bool{}
	order := append([]string{first}, paths.PanelToolsPHPCandidates("")...)
	var st PanelToolsStatus
	for _, v := range order {
		if tried[v] || !paths.PHPFPMInstalled(v) {
			continue
		}
		tried[v] = true
		st = applyPanelToolsVersion(v, logf)
		if st.Roundcube != "failing" && st.PhpMyAdmin != "failing" {
			return st
		}
		logf(fmt.Sprintf("panel tools: PHP %s fails (%s), trying the next version", v, st.Message))
	}
	if st.Version != first && paths.PHPFPMInstalled(first) {
		st = applyPanelToolsVersion(first, logf)
	}
	return st
}

func applyPanelToolsVersion(v string, logf func(string)) PanelToolsStatus {
	_ = os.MkdirAll(paths.EtcAKpanel, 0755)
	if paths.PinnedToolsPHPVersion() != v {
		_ = os.WriteFile(paths.PHPToolsConf, []byte(v+"\n"), 0644)
		logf("panel tools: Roundcube and phpMyAdmin now run on PHP " + v)
	}
	runTimeout(30*time.Second, "systemctl", "enable", "--now", "php"+v+"-fpm")
	if err := GetWebStack().EnsureBuiltinServices(); err != nil {
		logf("panel tools: rendering the loopback listeners failed: " + err.Error())
	}
	writeWebmailSnippet()
	_ = waitTCP(internalRoundcubeAddr, 5*time.Second)
	st := PanelToolsStatus{Version: v}
	st.Roundcube = probePanelTool(internalRoundcubeAddr, "/", paths.RoundcubeWebRoot())
	st.PhpMyAdmin = probePanelTool(internalPMAAddr, "/index.php", pmaRoot())
	var bad []string
	if st.Roundcube == "failing" {
		bad = append(bad, "Roundcube")
	}
	if st.PhpMyAdmin == "failing" {
		bad = append(bad, "phpMyAdmin")
	}
	if len(bad) > 0 {
		st.Message = strings.Join(bad, " and ") + " stopped with a PHP error on PHP " + v
	}
	return st
}

// probePanelTool classifies a loopback request. Only a PHP-level failure (5xx with an
// empty body or a fatal error) counts as "failing": a database outage renders a proper
// error page and must not make the panel hop between PHP versions.
func probePanelTool(addr, path, root string) string {
	if _, err := os.Stat(filepath.Join(root, "index.php")); err != nil {
		return "not_installed"
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := client.Do(req)
	if err != nil {
		return "unreachable"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if phpFatal(resp.StatusCode, body) {
		return "failing"
	}
	return "ok"
}

func phpFatal(status int, body []byte) bool {
	b := string(body)
	if strings.Contains(b, "Fatal error") || strings.Contains(b, "Cannot redeclare") {
		return true
	}
	return status >= 500 && len(strings.TrimSpace(b)) < 64
}

// roundcubeArrayFirstRe matches Roundcube's own unguarded array_first() definition.
var roundcubeArrayFirstRe = regexp.MustCompile(`(?m)^function array_first\(\$array\)\n\{\n(?:.*\n)*?\}\n`)

// PatchRoundcubeForNewPHP guards Roundcube's array_first() with function_exists, the same
// change upstream made for 1.6.12. PHP 8.5 ships array_first() as a built-in with the same
// behaviour, and without the guard every Roundcube request dies with a fatal error.
// Idempotent; re-applied on boot because a package update restores the original file.
func PatchRoundcubeForNewPHP() {
	seen := map[string]bool{}
	for _, root := range []string{paths.RoundcubeWebRoot(), "/usr/share/roundcube"} {
		f := filepath.Join(root, "program", "lib", "Roundcube", "bootstrap.php")
		real, err := filepath.EvalSymlinks(f)
		if err != nil || seen[real] {
			continue
		}
		seen[real] = true
		b, err := os.ReadFile(real)
		if err != nil {
			continue
		}
		patched, ok := guardArrayFirst(string(b))
		if !ok {
			continue
		}
		info, _ := os.Stat(real)
		mode := os.FileMode(0644)
		if info != nil {
			mode = info.Mode().Perm()
		}
		tmp := real + ".akpanel-tmp"
		if os.WriteFile(tmp, []byte(patched), mode) == nil {
			_ = os.Rename(tmp, real)
		}
	}
}

// guardArrayFirst returns the patched source and true when a change was needed.
func guardArrayFirst(src string) (string, bool) {
	if strings.Contains(src, "function_exists('array_first')") {
		return src, false
	}
	loc := roundcubeArrayFirstRe.FindStringIndex(src)
	if loc == nil {
		return src, false
	}
	fn := src[loc[0]:loc[1]]
	var b strings.Builder
	b.WriteString("if (!function_exists('array_first')) {\n")
	for _, line := range strings.SplitAfter(strings.TrimSuffix(fn, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			b.WriteString(line)
			continue
		}
		b.WriteString("    " + line)
	}
	b.WriteString("\n}\n")
	return src[:loc[0]] + b.String() + src[loc[1]:], true
}

// writeWebmailSnippet keeps the legacy /webmail nginx snippet on the tools version.
func writeWebmailSnippet() {
	rcRoot := paths.RoundcubeWebRoot()
	if _, err := os.Stat(filepath.Join(rcRoot, "index.php")); err != nil {
		return
	}
	phpSock := "unix:" + paths.PHPSocket(paths.PanelToolsPHPVersion())
	_ = os.MkdirAll("/etc/nginx/snippets", 0755)
	snippet := fmt.Sprintf(`location /webmail {
    alias %s;
    index index.php index.html;
    try_files $uri $uri/ /webmail/index.php?$query_string;
    location ~ \.php$ {
        try_files $uri =404;
        include fastcgi_params;
        fastcgi_pass %s;
        fastcgi_param SCRIPT_FILENAME $request_filename;
        fastcgi_read_timeout 300;
    }
}
`, rcRoot, phpSock)
	p := "/etc/nginx/snippets/webmail.conf"
	if old, err := os.ReadFile(p); err == nil && string(old) == snippet {
		return
	}
	_ = os.WriteFile(p, []byte(snippet), 0644)
}

// movePanelToolsOff re-pins the tools before version is removed. It fails when no other
// installed version could run them.
func movePanelToolsOff(version string, logf func(string)) error {
	if paths.PanelToolsPHPVersion() != version {
		return nil
	}
	cands := paths.PanelToolsPHPCandidates(version)
	if len(cands) == 0 {
		return fmt.Errorf("PHP %s runs Roundcube and phpMyAdmin and no other installed version can take over", version)
	}
	panelToolsMu.Lock()
	st := applyPanelToolsVersion(cands[0], logfOrNop(logf))
	panelToolsMu.Unlock()
	if st.Roundcube == "failing" || st.PhpMyAdmin == "failing" {
		return fmt.Errorf("moving Roundcube/phpMyAdmin to PHP %s failed: %s", cands[0], st.Message)
	}
	return nil
}

func logfOrNop(logf func(string)) func(string) {
	if logf == nil {
		return func(string) {}
	}
	return logf
}
