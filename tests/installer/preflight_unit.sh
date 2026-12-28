#!/usr/bin/env bash
# Fast checks of install.sh's server checks (no docker, network or root).
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
T=$(mktemp -d) || exit 2
trap 'rm -rf "${T:?}"' EXIT
sed -n '/^# >>> akpanel-preflight/,/^# <<< akpanel-preflight/p' "$ROOT/install.sh" > "$T/b.sh"
LOG_FILE=/dev/null PF_MEMINFO=$T/mem ACME_WEBROOT=$T/www RED="" GREEN="" YELLOW="" NC=""
. "$T/b.sh"
fail=0
check() { if [ "$2" = "$3" ]; then echo "ok    $1"; else echo "FAIL  $1: got '$2' want '$3'"; fail=$((fail+1)); fi; }
lines() { printf '%s' "$1" | grep -c . ; }
result() { PF_BLOCKERS=""; PF_WARNINGS=""; "$@"; echo "$(lines "$PF_BLOCKERS")/$(lines "$PF_WARNINGS")"; }  # blockers/warnings

mem() { printf 'MemTotal: %s kB\nSwapTotal: %s kB\n' $(($1 * 1024)) $(($2 * 1024)) > "$PF_MEMINFO"; result pf_memory; }
check "512 MB RAM"           "$(mem 480 2048)" 1/0
check "1 GB, no swap"        "$(mem 955 0)" 0/1
check "1 GB with swap"       "$(mem 955 2047)" 0/0
check "2 GB"                 "$(mem 1970 0)" 0/0

pf_free_mb() { [ "$1" = /var ] && echo "$FREE" || echo 50000; }
FREE=2000;  check "2 GB on /var"              "$(result pf_disk)" 1/0
FREE=2000;  check "2 GB, already installed"   "$(result pf_disk existing)" 0/1
FREE=500;   check "0.5 GB, already installed" "$(result pf_disk existing)" 1/0
FREE=6000;  check "6 GB"                      "$(result pf_disk)" 0/1
FREE=20000; check "20 GB"                     "$(result pf_disk)" 0/0

SOCKETS=""; ss() { printf '%s\n' "$SOCKETS"; }
sock() { SOCKETS="$1 LISTEN 0 511 $2 0.0.0.0:* users:((\"$3\",pid=77,fd=6))"; }
sock tcp 0.0.0.0:22 sshd;            check "ssh is not a conflict"      "$(result pf_ports)" 0/0
sock tcp 0.0.0.0:80 docker-proxy;    check "docker on 80"               "$(result pf_ports)" 1/0
check "conflict names the process" "$(pf_ports; echo "$PF_BLOCKERS" | head -1)" "Port 80 (web sites) is used by docker-proxy (PID 77). Stop or remove it first."
sock tcp '[::]:80' caddy;            check "IPv6 listener on 80"        "$(result pf_ports)" 1/0
sock tcp 0.0.0.0:80 nginx;           check "nginx on a new server"      "$(result pf_ports)" 0/1
sock tcp 0.0.0.0:80 nginx;           check "nginx, already installed"   "$(result pf_ports existing)" 0/0
sock tcp 0.0.0.0:2087 cpsrvd;        check "another panel on 2087"      "$(result pf_ports existing)" 1/0
sock udp 127.0.0.53%lo:53 systemd-resolve; check "systemd-resolved"     "$(result pf_ports)" 0/0
sock udp 0.0.0.0:53 dnsmasq;         check "dnsmasq on 53"              "$(result pf_ports)" 1/0
sock tcp 127.0.0.1:25 exim4;         check "exim4 (replaced by apt)"    "$(result pf_ports)" 0/0
sock tcp 127.0.0.1:25 sendmail-mta;  check "sendmail on 25"             "$(result pf_ports)" 0/1

OPEN=""; pf_tcp() { [[ " $OPEN " == *" $2 "* ]]; }
smtp() { PF_WARNINGS=""; pf_smtp25; echo "$PF_SMTP25/$(lines "$PF_WARNINGS")"; }
OPEN="25 443"; check "port 25 open"    "$(smtp)" open/0
OPEN="443";    check "port 25 blocked" "$(smtp)" blocked/1
OPEN="";       check "offline"         "$(smtp)" unknown/1

ANSWER=""; ASKED=0; dns_lookup() { [ -n "$ANSWER" ] && printf '%s\n' $ANSWER; return $ASKED; }
curl() { [ "$SERVES" = yes ] && cat "$T/www/.well-known/acme-challenge/"*; }
can() { acme_can_validate h.example.com 192.0.2.1 >/dev/null && echo try || echo skip; }
SERVES=no
ANSWER="";                       check "dns missing"        "$(hostname_dns_state h 192.0.2.1) $(can)" "missing skip"
ANSWER="192.0.2.9 192.0.2.1";    check "dns here"           "$(hostname_dns_state h 192.0.2.1) $(can)" "here try"
ANSWER="192.0.2.9";              check "dns elsewhere"      "$(hostname_dns_state h 192.0.2.1) $(can)" "elsewhere:192.0.2.9 skip"
SERVES=yes;                      check "behind a proxy"     "$(can)" try
check "test file removed" "$(ls "$T/www/.well-known/acme-challenge" | wc -l)" 0
ANSWER=""; ASKED=1;              check "dns unreachable"    "$(hostname_dns_state h 192.0.2.1) $(can)" "unknown try"

crt() { openssl req -x509 -newkey rsa:2048 -nodes -keyout "$T/$1.key" -out "$T/$1.pem" -days "$3" -subj "/CN=$2" >/dev/null 2>&1; }
crt ca "Test CA" 90; crt self h.example.com 90
openssl req -newkey rsa:2048 -nodes -keyout "$T/l.key" -out "$T/l.csr" -subj "/CN=h.example.com" >/dev/null 2>&1
for d in 90 3; do openssl x509 -req -in "$T/l.csr" -CA "$T/ca.pem" -CAkey "$T/ca.key" -CAcreateserial -days $d -extfile <(echo "subjectAltName=DNS:h.example.com") -out "$T/leaf$d.pem" >/dev/null 2>&1; done
trusted() { cert_is_trusted "$T/$1.pem" "$2" && echo keep || echo replace; }
check "cert: issued by a CA"  "$(trusted leaf90 h.example.com)" keep
check "cert: expiring"        "$(trusted leaf3 h.example.com)" replace
check "cert: self-signed"     "$(trusted self h.example.com)" replace
check "cert: other hostname"  "$(trusted leaf90 x.example.com)" replace
check "cert: missing"         "$(trusted none h.example.com)" replace
echo "failures: $fail"; exit $fail
