#!/usr/bin/env bash
# Fast checks of install.sh's helpers and firewall rule matching (no docker, network or root).
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
sed -n '/^# >>> akpanel-install-helpers/,/^# <<< akpanel-install-helpers/p; /^# >>> akpanel-firewall/,/^# <<< akpanel-firewall/p' "$ROOT/install.sh" > "$T/b.sh"
LOG_FILE=$T/log FAILURES_FILE=$T/fail NOTES_FILE=$T/notes ROOT_AUTH_FILE=$T/root.auth PSL_FILE=$T/psl
. "$T/b.sh"
fail=0
check() { if [ "$2" = "$3" ]; then echo "ok    $1"; else echo "FAIL  $1: got '$2' want '$3'"; fail=$((fail+1)); fi; }
yes() { "${@:2}" && r=yes || r=no; check "$1" $r yes; }
no() { "${@:2}" && r=yes || r=no; check "$1" $r no; }

# Domains, without and with the Public Suffix List
check "com"             "$(registrable_domain server.example.com)" example.com
check "co.uk fallback"  "$(registrable_domain server.example.co.uk)" example.co.uk
check "com.eg fallback" "$(registrable_domain a.b.example.com.eg)" example.com.eg
printf '// list\ncom\nuk\nco.uk\n*.ck\n!www.ck\nduckdns.org\norg\n' > "$PSL_FILE"
check "psl com"       "$(registrable_domain a.b.example.com)" example.com
check "psl co.uk"     "$(registrable_domain server.example.co.uk)" example.co.uk
check "psl bare"      "$(registrable_domain example.co.uk)" example.co.uk
check "psl wildcard"  "$(registrable_domain x.shop.foo.ck)" shop.foo.ck
check "psl exception" "$(registrable_domain a.www.ck)" www.ck
check "psl private"   "$(registrable_domain p.me.duckdns.org)" me.duckdns.org
check "unknown tld"   "$(registrable_domain a.b.lan)" b.lan
check "single label"  "$(registrable_domain server)" server

# Swap: RAM, existing swap, free disk
check "swap 1 GB RAM"          "$(swap_plan 955 0 20000)" 2048
check "swap 8 GB RAM"          "$(swap_plan 7900 0 80000)" 4096
check "swap already there"     "$(swap_plan 955 2047 20000)" 0
check "swap small one there"   "$(swap_plan 955 500 20000)" 2048
check "swap little disk"       "$(swap_plan 955 0 6000)" 1000
check "swap no room"           "$(swap_plan 955 0 5300)" 0

# DNS zones
json() { python3 -c "import json;print(' '.join(z['domain'] for z in json.load(open('$T/z.json'))))"; }
add() { echo "  {\"domain\": \"$1\", \"records\": []}" | dns_zones_add "$T/z.json"; }
add one.com; check "zones: new file" "$(json)" "one.com"
add two.com; check "zones: append" "$(json)" "one.com two.com"
echo '[]' > "$T/z.json"; add a.com; check "zones: empty list" "$(json)" "a.com"
echo null > "$T/z.json"; add a.com; check "zones: null" "$(json)" "a.com"
python3 -c "import json;json.dump([{'domain':'x.com','records':[{'v':']'}]}],open('$T/z.json','w'),indent=2)"; add y.com
check "zones: panel format" "$(json)" "x.com y.com"
yes "zone known" dns_zone_known "$T/z.json" x.com
no "zone unknown (dot is literal)" dns_zone_known "$T/z.json" xxcom
echo '{broken' > "$T/z.json"; no "zones: broken file refused" add b.com
check "zones: broken file untouched" "$(cat "$T/z.json")" "{broken"

# Password
root_password_plan; check "password generated" "$ROOT_PASS_SOURCE ${#ROOT_ADMIN_PASS}" "generated 16"
echo '{"hash": "$2a$12$x"}' > "$ROOT_AUTH_FILE"; root_password_plan; check "password kept" "$ROOT_PASS_SOURCE/$ROOT_ADMIN_PASS" "kept/"
AKPANEL_PASSWORD='Given#1' root_password_plan; check "password given" "$ROOT_PASS_SOURCE/$ROOT_ADMIN_PASS" "given/Given#1"

# Checksums
echo hello > "$T/f.tgz"; (cd "$T" && sha256sum f.tgz > sums; echo "$(printf 0%.0s {1..64})  f.tgz.old" >> sums)
yes "checksum ok" verify_sha256 "$T/f.tgz" "$(checksum_for "$T/sums" f.tgz)"
echo x >> "$T/f.tgz"; no "checksum mismatch" verify_sha256 "$T/f.tgz" "$(checksum_for "$T/sums" f.tgz)"
no "checksum missing" verify_sha256 "$T/f.tgz" "$(checksum_for "$T/sums" nope.tgz)"

# Which rules are general blocks
FW_IFACES=eth0
while IFS= read -r r; do [ -n "$r" ] && yes "blanket: $r" fw_is_blanket "$r"; done <<'R'
-A INPUT -j REJECT --reject-with icmp-host-prohibited
-A INPUT -j DROP
[12:840] -A INPUT -j DROP
-A INPUT ! -i lo -j DROP
-A INPUT -i eth0 -p tcp -j DROP
-A INPUT -m comment --comment "deny all the rest" -j REJECT --reject-with icmp6-adm-prohibited
-A INPUT -m conntrack --ctstate INVALID,NEW -j DROP
R
while IFS= read -r r; do [ -n "$r" ] && no "specific: $r" fw_is_blanket "$r"; done <<'R'
-A INPUT -s 192.0.2.0/24 -j DROP
-A INPUT -p tcp -m tcp --dport 3306 -j DROP
-A INPUT -m conntrack --ctstate INVALID -j DROP
-A INPUT -i docker0 -j DROP
-A INPUT -p icmp -j DROP
-A FORWARD -j REJECT --reject-with icmp-host-prohibited
-A INPUT -j ACCEPT
-A INPUT -m limit --limit 3/min -j DROP
R
echo "failures: $fail"; exit $fail
