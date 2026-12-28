package cwpimport

import (
	"net"
	"strconv"
	"strings"

	"goravel/app/services"
)

// parseZone reads a BIND zone file into the panel's records (names relative to domain).
func parseZone(domain, text string) []services.DNSRecord {
	origin := domain + "."
	ttl := 14400
	last := "@"
	var out []services.DNSRecord
	for _, l := range zoneLines(text) {
		tok := l.tokens
		switch strings.ToUpper(tok[0]) {
		case "$ORIGIN":
			if len(tok) > 1 {
				origin = strings.ToLower(tok[1])
				if !strings.HasSuffix(origin, ".") {
					origin += "." + domain + "."
				}
			}
			continue
		case "$TTL":
			if len(tok) > 1 {
				ttl = zoneTTL(tok[1], ttl)
			}
			continue
		}
		if strings.HasPrefix(tok[0], "$") {
			continue
		}
		if !l.indented {
			last = relName(tok[0], origin, domain)
			tok = tok[1:]
		}
		rec := services.DNSRecord{Name: last, TTL: ttl}
		for len(tok) > 0 { // optional TTL and class, in any order
			if strings.EqualFold(tok[0], "IN") {
				tok = tok[1:]
			} else if t := zoneTTL(tok[0], -1); t >= 0 {
				rec.TTL = t
				tok = tok[1:]
			} else {
				break
			}
		}
		if len(tok) < 2 || rec.Name == "" {
			continue
		}
		rec.TTL = min(max(rec.TTL, 60), 86400*30)
		rec.Type = strings.ToUpper(tok[0])
		args := tok[1:]
		switch rec.Type {
		case "SOA":
			continue
		case "MX":
			if len(args) < 2 {
				continue
			}
			rec.Priority, _ = strconv.Atoi(args[0])
			rec.Value = absName(args[1], origin)
		case "CNAME", "NS", "PTR":
			rec.Value = absName(args[0], origin)
		case "TXT", "SPF":
			rec.Type = "TXT"
			rec.Value = strings.Join(args, "") // a long value is several quoted strings
		case "SRV":
			if len(args) < 4 {
				continue
			}
			rec.Priority, _ = strconv.Atoi(args[0])
			rec.Value = args[1] + " " + args[2] + " " + absName(args[3], origin)
		case "CAA":
			if len(args) < 3 {
				continue
			}
			rec.Value = args[0] + " " + args[1] + ` "` + args[2] + `"`
		default:
			rec.Value = strings.Join(args, " ")
		}
		out = append(out, rec)
	}
	return out
}

type zoneLine struct {
	tokens   []string
	indented bool
}

// zoneLines splits a zone file into records: comments go, ( ) join lines, "…" is one token.
func zoneLines(text string) []zoneLine {
	var out []zoneLine
	var cur zoneLine
	var tok strings.Builder
	inTok, quoted, depth, lineStart := false, false, 0, true
	flush := func() {
		if inTok {
			cur.tokens = append(cur.tokens, tok.String())
			tok.Reset()
			inTok = false
		}
	}
	text = strings.ReplaceAll(text, "\r", "") + "\n"
	for i := 0; i < len(text); i++ {
		c := text[i]
		if quoted {
			switch {
			case c == '\\' && i+1 < len(text):
				i++
				tok.WriteByte(text[i])
			case c == '"':
				quoted = false
			case c != '\n':
				tok.WriteByte(c)
			}
			continue
		}
		if lineStart && depth == 0 {
			cur.indented = c == ' ' || c == '\t'
		}
		lineStart = false
		switch c {
		case '"':
			flush()
			quoted, inTok = true, true
		case ';':
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		case '(':
			flush()
			depth++
		case ')':
			flush()
			depth = max(depth-1, 0)
		case ' ', '\t':
			flush()
		case '\n':
			flush()
			lineStart = true
			if depth == 0 {
				if len(cur.tokens) > 0 {
					out = append(out, cur)
				}
				cur = zoneLine{}
			}
		default:
			tok.WriteByte(c)
			inTok = true
		}
	}
	return out
}

// zoneTTL reads 3600, 1h, 2d…; anything else returns def.
func zoneTTL(s string, def int) int {
	total, n, digits := 0, 0, false
	for _, c := range strings.ToLower(s) {
		if c >= '0' && c <= '9' {
			n, digits = n*10+int(c-'0'), true
			if n > 1<<31 {
				return def
			}
			continue
		}
		mul := map[rune]int{'s': 1, 'm': 60, 'h': 3600, 'd': 86400, 'w': 604800}[c]
		if mul == 0 || !digits {
			return def
		}
		total, n, digits = total+n*mul, 0, false
	}
	if s == "" || (!digits && total == 0) {
		return def
	}
	return total + n
}

func absName(n, origin string) string {
	n = strings.ToLower(n)
	switch {
	case n == "@":
		return origin
	case strings.HasSuffix(n, "."):
		return n
	}
	return n + "." + origin
}

// relName makes a name relative to the zone ("" when it is outside of it).
func relName(n, origin, domain string) string {
	abs := absName(n, origin)
	if abs == domain+"." {
		return "@"
	}
	if rel, ok := strings.CutSuffix(abs, "."+domain+"."); ok {
		return rel
	}
	return ""
}

// panelHosts are the names every zone here gets on its own.
var panelHosts = map[string]bool{
	"@": true, "www": true, "ftp": true, "mail": true, "imap": true, "pop": true, "smtp": true, "cpanel": true,
	"whm": true, "webmail": true, "ns1": true, "ns2": true, "cwp": true,
}

// mergeZone carries the records the owner added on the old server into the zone this panel
// made. Whatever pointed at the old server points here; nameservers and DKIM stay ours.
func mergeZone(domain string, ours, src []services.DNSRecord, oldIPs map[string]bool, newIP string) []services.DNSRecord {
	isIP := func(t string) bool { return t == "A" || t == "AAAA" }
	selfHost := func(v string) bool {
		v = strings.TrimSuffix(strings.ToLower(v), ".")
		return v == domain || v == "mail."+domain
	}
	drop := map[string]bool{} // "name type" of our records the source replaces
	key := func(r services.DNSRecord) string {
		t := r.Type
		if isIP(t) || t == "CNAME" {
			t = "host" // a name is either an address or an alias
		}
		if t == "TXT" {
			switch v := strings.ToLower(strings.Trim(r.Value, `"`)); {
			case strings.HasPrefix(v, "v=spf1"):
				t = "spf"
			case strings.HasPrefix(v, "v=dmarc1"):
				t = "dmarc"
			}
		}
		return r.Name + " " + t
	}
	seen := map[string]bool{}
	for _, r := range ours {
		seen[r.Name+" "+r.Type+" "+strings.TrimSuffix(strings.ToLower(r.Value), ".")] = true
	}
	var add []services.DNSRecord
	for _, r := range src {
		switch {
		case r.Type == "NS" && r.Name == "@",
			strings.HasSuffix(r.Name, "_domainkey") && strings.HasPrefix(r.Name, "default."),
			(r.Name == "ns1" || r.Name == "ns2") && isIP(r.Type):
			continue
		case isIP(r.Type):
			ip := net.ParseIP(r.Value)
			if ip == nil || ip.IsLoopback() {
				continue
			}
			if oldIPs[ip.String()] {
				if r.Type == "AAAA" || panelHosts[r.Name] {
					continue // our own record already covers it (IPv6 is published by its own setting)
				}
				r.Value = newIP
			} else if panelHosts[r.Name] {
				drop[key(r)] = true // points somewhere else on purpose
			}
		case r.Type == "CNAME":
			if panelHosts[r.Name] {
				if selfHost(r.Value) {
					continue
				}
				drop[key(r)] = true
			}
		case r.Type == "MX" && r.Name == "@":
			if selfHost(r.Value) {
				continue
			}
			drop[key(r)] = true
		case r.Type == "TXT":
			for ip := range oldIPs {
				r.Value = strings.ReplaceAll(r.Value, "ip4:"+ip, "ip4:"+newIP)
			}
			switch k := key(r); {
			case k == "@ spf":
				if !strings.Contains(r.Value, "include:") && !strings.Contains(r.Value, "redirect=") {
					continue // only named the old server: ours says the same for this one
				}
				if !strings.Contains(r.Value, "ip4:"+newIP) && strings.HasPrefix(strings.ToLower(r.Value), "v=spf1") {
					r.Value = "v=spf1 ip4:" + newIP + r.Value[len("v=spf1"):]
				}
				drop[k] = true
			case strings.HasSuffix(k, " dmarc"):
				drop[k] = true
			}
		}
		id := r.Name + " " + r.Type + " " + strings.TrimSuffix(strings.ToLower(r.Value), ".")
		if seen[id] && !drop[key(r)] {
			continue
		}
		if seen["+"+id] {
			continue
		}
		seen["+"+id] = true
		r.Comment = "Imported from CWP"
		add = append(add, r)
	}
	var out []services.DNSRecord
	for _, r := range ours {
		if !drop[key(r)] {
			out = append(out, r)
		}
	}
	return append(out, add...)
}
