package services

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"goravel/app/paths"
)

// Zones the panel serves accept dynamic updates (allow-update with the akpanel-acme key)
// so acme.sh can publish the DNS-01 TXT record behind wildcard certificates. A dynamic
// zone needs a directory named can write — its journal and the file it flushes on
// `rndc freeze` sit next to the zone file — and Ubuntu's AppArmor profile keeps /etc/bind
// read-only for named. So zone files live in /var/lib/bind/zones (paths.BINDZonesDir),
// and every rewrite by the panel goes freeze → write → thaw: `rndc reload` refuses a
// dynamic zone, which is why edits used to stay invisible until named restarted.

// legacyBINDZonesDir is where releases up to v0.4.0 kept zone files.
const legacyBINDZonesDir = "/etc/bind/zones"

const namedLocalConf = "/etc/bind/named.conf.local"

// ensureBindZonesDir creates the zones directory writable by named (root:bind 2775).
func ensureBindZonesDir() {
	dir := paths.BINDZonesDir
	_ = os.MkdirAll(dir, 0o2775)
	if g, err := user.LookupGroup("bind"); err == nil {
		if gid, err := strconv.Atoi(g.Gid); err == nil {
			_ = os.Chown(dir, 0, gid)
		}
	}
	_ = os.Chmod(dir, 0o2775)
}

// bindZoneBlock is the named.conf.local stanza of a zone the panel serves.
// In a server cluster (cluster_dns.go) the other servers are secondaries: they may
// transfer the zone with the cluster key and are notified of every change.
func bindZoneBlock(domainName, zoneFile string) string {
	transfer := "allow-transfer { none; };"
	if clusterDNSActive() {
		transfer = `allow-transfer { key "` + clusterDNSKeyName + `"; };`
		if clusterDNSPeersConfigured() {
			transfer += "\n    also-notify { " + clusterDNSPeerList + "; };"
		}
	}
	return fmt.Sprintf(`zone "%s" {
    type master;
    file "%s";
    %s
    allow-update { key "akpanel-acme"; };
    allow-query { any; };
};
`, domainName, zoneFile, transfer)
}

// findBindZoneBlock returns the byte range of `zone "<domain>" { … };` in conf, including
// the trailing newline, or ok=false.
func findBindZoneBlock(conf, domainName string) (start, end int, ok bool) {
	start = strings.Index(conf, fmt.Sprintf(`zone "%s"`, domainName))
	if start < 0 {
		return 0, 0, false
	}
	open := strings.IndexByte(conf[start:], '{')
	if open < 0 {
		return 0, 0, false
	}
	depth := 0
	for i := start + open; i < len(conf); i++ {
		switch conf[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
				if end < len(conf) && conf[end] == ';' {
					end++
				}
				if end < len(conf) && conf[end] == '\n' {
					end++
				}
				return start, end, true
			}
		}
	}
	return 0, 0, false
}

// upsertBindZoneBlock adds the zone's stanza, or replaces one that differs (older
// releases pointed it at /etc/bind/zones). changed reports whether conf changed.
func upsertBindZoneBlock(conf, domainName, zoneFile string) (string, bool) {
	block := bindZoneBlock(domainName, zoneFile)
	if start, end, ok := findBindZoneBlock(conf, domainName); ok {
		if conf[start:end] == block {
			return conf, false
		}
		return conf[:start] + block + conf[end:], true
	}
	if conf != "" && !strings.HasSuffix(conf, "\n") {
		conf += "\n"
	}
	return conf + "\n" + block, true
}

// removeBindZoneBlock drops the zone's stanza.
func removeBindZoneBlock(conf, domainName string) (string, bool) {
	start, end, ok := findBindZoneBlock(conf, domainName)
	if !ok {
		return conf, false
	}
	return conf[:start] + conf[end:], true
}

// zoneFileSerial reads the SOA serial of a zone file in any layout (the panel's, or the
// one named writes on freeze) via named-checkzone's canonical dump.
func zoneFileSerial(domainName, zoneFile string) (uint64, bool) {
	if _, err := os.Stat(zoneFile); err != nil {
		return 0, false
	}
	out, err := exec.Command("named-checkzone", "-D", "-o", "-", domainName, zoneFile).Output()
	if err != nil {
		return 0, false
	}
	return soaSerial(string(out))
}

// soaSerial finds the serial in a canonical dump line "name TTL IN SOA mname rname serial …".
func soaSerial(dump string) (uint64, bool) {
	for _, line := range strings.Split(dump, "\n") {
		f := strings.Fields(line)
		for i := 0; i+3 < len(f); i++ {
			if f[i] == "SOA" {
				n, err := strconv.ParseUint(f[i+3], 10, 32)
				return n, err == nil
			}
		}
	}
	return 0, false
}

// rndc runs one rndc command; the error carries its output.
func rndc(args ...string) error {
	// With GeoDNS views a zone is listed in several views: name the default one, where
	// the panel's zones live (rndc refuses "found in multiple views" otherwise).
	if len(args) == 2 && rndcZoneCommands[args[0]] && geoViewsActive() {
		args = append(args, "IN", geoDefaultView)
	}
	out, err := exec.Command("rndc", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("rndc %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

var rndcZoneCommands = map[string]bool{"freeze": true, "thaw": true, "reload": true, "sync": true, "notify": true,
	"retransfer": true, "refresh": true, "zonestatus": true}

// RepairBindStanzas moves zone files left in /etc/bind/zones by older releases to
// /var/lib/bind/zones and brings every zone's stanza in line with bindZoneBlock. Without
// this, wildcard certificates (DNS-01) fail with "journal open failed: permission denied"
// and the panel's DNS edits never load.
func (s *DNSService) RepairBindStanzas() (int, error) {
	b, err := os.ReadFile(namedLocalConf)
	if err != nil {
		return 0, nil // BIND not installed
	}
	list, err := s.readZones()
	if err != nil {
		return 0, err
	}
	ensureBindZonesDir()
	conf, fixed := string(b), 0
	var moved []string
	for _, z := range list {
		if z.Domain == "" {
			continue
		}
		zoneFile := filepath.Join(s.bindZonesDir, "db."+z.Domain)
		if _, err := os.Stat(zoneFile); err != nil {
			legacy := filepath.Join(legacyBINDZonesDir, "db."+z.Domain)
			data, lerr := os.ReadFile(legacy)
			if lerr != nil {
				continue
			}
			if err := os.WriteFile(zoneFile, data, 0o644); err != nil {
				return fixed, err
			}
			moved = append(moved, legacy)
		}
		if next, changed := upsertBindZoneBlock(conf, z.Domain, zoneFile); changed {
			conf = next
			fixed++
		}
	}
	if fixed == 0 {
		return 0, nil
	}
	NewACMEService().EnsureBindACMETSIG() // the stanzas reference its key
	if err := os.WriteFile(namedLocalConf, []byte(conf), 0o644); err != nil {
		return 0, err
	}
	refreshGeoViews()
	if out, err := exec.Command("named-checkconf").CombinedOutput(); err != nil {
		_ = os.WriteFile(namedLocalConf, b, 0o644)
		refreshGeoViews()
		return 0, fmt.Errorf("named-checkconf: %s", strings.TrimSpace(string(out)))
	}
	// A loaded zone whose file moved is only picked up cleanly by a restart.
	if err := restartNamed(); err != nil {
		return fixed, err
	}
	for _, f := range moved {
		_ = os.Remove(f)
	}
	return fixed, nil
}

func restartNamed() error {
	for _, unit := range []string{"named", "bind9"} {
		if exec.Command("systemctl", "cat", unit).Run() == nil {
			out, err := exec.Command("systemctl", "restart", unit).CombinedOutput()
			if err != nil {
				return fmt.Errorf("restart %s: %s", unit, strings.TrimSpace(string(out)))
			}
			return nil
		}
	}
	return exec.Command("service", "named", "restart").Run()
}
