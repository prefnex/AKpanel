#!/usr/bin/env bash
# Runs install.sh's firewall code in clean containers and checks from OUTSIDE the container
# that the panel ports open, whatever firewall was there first.
#
#   tests/installer/firewall_test.sh                          # all images, all cases
#   tests/installer/firewall_test.sh ubuntu:26.04             # one image
#   CASES="oracle nft" tests/installer/firewall_test.sh       # some cases
#
# Needs docker on Linux (the host connects to the containers' addresses). Containers get
# their own network namespace, so the host's firewall is never touched.
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
IMAGES=("$@"); [ $# -gt 0 ] || IMAGES=(ubuntu:22.04 ubuntu:24.04 ubuntu:26.04 debian:12 debian:13)
CASES="${CASES:-clean oracle saved nft legacy firewalld}"
WORK=$(mktemp -d); trap 'rm -rf "$WORK"' EXIT
{
    sed -n '/^# >>> akpanel-install-helpers/,/^# <<< akpanel-install-helpers/p; /^# >>> akpanel-firewall/,/^# <<< akpanel-firewall/p' "$ROOT/install.sh"
    sed -n '/^AKPANEL_PUBLIC_PORTS=(/,/^)/p; /^setup_firewall() {/,/^}/p' "$ROOT/install.sh"
} > "$WORK/fw.sh"
grep -q '^setup_firewall' "$WORK/fw.sh" && grep -q '^fw_verify' "$WORK/fw.sh" || { echo "firewall code not found in install.sh"; exit 2; }

cat > "$WORK/case.sh" <<'INNER'
# Runs inside the container: case.sh STAGE CASE
export LOG_FILE=/tmp/fw.log
. /t/fw.sh
die() { echo "FAIL: $*"; tail -15 /tmp/fw.log; iptables -S INPUT; cat "$FAILURES_FILE" 2>/dev/null; exit 1; }
count() { grep -cE -- "$1" || true; }
snapshot() { for c in $(fw_ipt_cmds); do "$c" -S; done; nft list ruleset 2>/dev/null | sed -E 's/packets [0-9]+ bytes [0-9]+//'; ls "$FW_BACKUP_ROOT" 2>/dev/null; ufw status; cat /etc/iptables/rules.* /etc/nftables.conf 2>/dev/null; }
oracle_rules() { # iptables|ip6tables -> the rules of Oracle's Ubuntu image
    local rej=icmp-host-prohibited icmp=icmp; [ "$1" = ip6tables ] && { rej=icmp6-adm-prohibited; icmp=ipv6-icmp; }
    cat <<R
*filter
:INPUT ACCEPT [0:0]
:FORWARD ACCEPT [0:0]
:OUTPUT ACCEPT [0:0]
:InstanceServices - [0:0]
:f2b-sshd - [0:0]
:DOCKER-USER - [0:0]
-A INPUT -p tcp -m tcp --dport 2222 -j f2b-sshd
-A INPUT -m state --state RELATED,ESTABLISHED -j ACCEPT
-A INPUT -p $icmp -j ACCEPT
-A INPUT -i lo -j ACCEPT
-A INPUT -p tcp -m state --state NEW -m tcp --dport 2222 -j ACCEPT
-A INPUT -p tcp -m tcp --dport 2087 -m state --state INVALID -j DROP
-A INPUT -j REJECT --reject-with $rej
-A FORWARD -j DOCKER-USER
-A OUTPUT -p tcp -m tcp --dport 3260 -j InstanceServices
-A InstanceServices -p tcp -j ACCEPT
-A DOCKER-USER -j RETURN
-A f2b-sshd -j RETURN
COMMIT
R
}
nft_conf() { cat <<'R'
#!/usr/sbin/nft -f

table inet guard {
	set banned {
		type ipv4_addr
		elements = { 192.0.2.1 }
	}
	chain input {
		type filter hook input priority filter; policy drop;
		ct state established,related accept
		iif "lo" accept
		ip saddr @banned drop
		tcp dport 2222 accept comment "ssh"
		counter drop
	}
	chain output {
		type filter hook output priority filter; policy accept;
	}
}
R
}
case "$1" in
plant)
    mkdir -p /run/sshd /etc/iptables; echo "Port 2222" >> /etc/ssh/sshd_config; /usr/sbin/sshd || die "sshd"
    for p in 2083 2087 9999; do (cd /tmp && nohup python3 -m http.server --bind 0.0.0.0 $p >/dev/null 2>&1 &); done
    case "$2" in
        clean) ;;
        oracle|saved)
            oracle_rules iptables > /tmp/r4; oracle_rules ip6tables > /tmp/r6
            iptables-restore < /tmp/r4 || die "plant v4"; ip6tables-restore < /tmp/r6 || die "plant v6"
            [ "$2" = saved ] && { cp /tmp/r4 /etc/iptables/rules.v4; cp /tmp/r6 /etc/iptables/rules.v6; }
            # What the installer used to do: allow + enable. It must NOT be enough.
            ufw allow 2222/tcp >/dev/null; ufw allow 2087/tcp >/dev/null; ufw allow 2083/tcp >/dev/null
            ufw --force enable >/dev/null || die "ufw enable"
            fw_verify 2083 2087 | grep -q 'iptables.* blocks before ufw' || die "verify does not report the REJECT rule" ;;
        nft) nft_conf > /etc/nftables.conf; nft -f /etc/nftables.conf || die "plant nft"
            fw_verify 2083 2087 | grep -q 'nftables chain inet guard input drops by policy' || die "verify does not report policy drop" ;;
        legacy) iptables-legacy -P INPUT DROP 2>/dev/null || { echo "SKIP: no iptables-legacy on this kernel"; exit 3; }
            iptables-legacy -A INPUT -p tcp --dport 2222 -j ACCEPT ;;
        firewalld) # a stand-in: the daemon needs systemd and D-Bus
            touch /tmp/firewalld.on
            printf '#!/bin/sh\ncase "$1" in --state) [ -f /tmp/firewalld.on ] ;; --list-ports) echo "9999/tcp 5000-5010/udp" ;; --list-services) echo "ssh cockpit" ;; esac\n' > /usr/local/bin/firewall-cmd
            printf '#!/bin/sh\ncase "$*" in "disable --now firewalld") rm -f /tmp/firewalld.on ;; esac\n' > /usr/local/bin/systemctl
            chmod +x /usr/local/bin/firewall-cmd /usr/local/bin/systemctl ;;
    esac ;;
setup)
    setup_firewall
    [ -s "$FAILURES_FILE" ] && die "setup reported failures"
    out=$(fw_verify 2083 2087) || die "verify: $out"
    ufw status verbose | grep -q 'deny (incoming)' || die "incoming is not denied by default"
    ufw status | grep -qE '^2222/tcp +ALLOW' || die "real SSH port not allowed"
    case "$2" in
        oracle|saved)
            for c in iptables ip6tables; do
                [ "$($c -S | count '^-A (InstanceServices|DOCKER-USER|f2b-sshd) ')" = 3 ] || die "$c lost provider/docker/fail2ban rules"
                $c -S INPUT | grep -q 'INVALID -j DROP' || die "$c lost a specific DROP rule"
                $c -S INPUT | grep -q -- '-j REJECT' && die "$c still has REJECT"
            done
            [ "$(ls "$FW_BACKUP_ROOT" | wc -l)" = 1 ] || die "no backup"
            grep -rqs 'icmp-host-prohibited' "$FW_BACKUP_ROOT" || die "backup lacks the removed rule" ;;
        nft) nft list ruleset | grep -q 'ip saddr @banned drop' || die "specific nft rule lost"
            nft list chain inet guard input | grep -qE 'policy drop|^[[:space:]]*counter.* drop' && die "nft still blocks"
            [ "$(grep -c 'policy accept' /etc/nftables.conf)" = 2 ] && grep -q '@banned drop' /etc/nftables.conf || die "nftables.conf edit" ;;
        firewalld) grep -q 'Stopped firewalld' "$NOTES_FILE" || die "no message about firewalld"
            ufw status | grep -q '^5000:5010/udp' || die "firewalld ports not moved" ;;
        clean) [ ! -e "$FW_BACKUP_ROOT" ] || die "clean server was modified" ;;
    esac ;;
again)
    snapshot > /tmp/s1; setup_firewall; snapshot > /tmp/s2
    [ -s "$FAILURES_FILE" ] && die "second run reported failures"
    diff /tmp/s1 /tmp/s2 || die "second run changed something"
    fw_verify 2083 2087 || die "verify after second run" ;;
reboot) # what boot does: saved rules first, ufw after them
    /usr/lib/ufw/ufw-init force-stop >/dev/null 2>&1 || /lib/ufw/ufw-init force-stop >/dev/null 2>&1
    [ -f /etc/iptables/rules.v4 ] && iptables-restore < /etc/iptables/rules.v4
    [ -f /etc/iptables/rules.v6 ] && ip6tables-restore < /etc/iptables/rules.v6
    [ "$2" = nft ] && { nft delete table inet guard; nft -f /etc/nftables.conf || die "nftables.conf does not load"; }
    ufw_init=/usr/lib/ufw/ufw-init; [ -x $ufw_init ] || ufw_init=/lib/ufw/ufw-init
    $ufw_init start >/dev/null 2>&1
    out=$(fw_verify 2083 2087) || die "verify after reload: $out" ;;
esac
echo OK
INNER

run_case() { # IMAGE TAG CASE
    local c ip st out want
    c=$(docker run -d --rm --cap-add NET_ADMIN -v "$WORK:/t:ro" "$2" sleep 600) || { echo "FAIL  $1 $3: container"; return 1; }
    ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$c")
    open() { timeout 3 bash -c "</dev/tcp/$ip/$1" 2>/dev/null; }
    finish() { docker kill "$c" >/dev/null 2>&1; echo "$1  $image $case${2:+: $2}"; }
    local image=$1 case=$3
    for st in plant setup again reboot; do
        out=$(docker exec "$c" bash /t/case.sh $st "$3" 2>&1)
        case $? in 0) ;; 3) finish SKIP "$out"; return 0 ;; *) finish FAIL "$st: $out"; return 1 ;; esac
        [ $st = plant ] && sleep 1
        if [ $st = plant ]; then
            case "$3" in oracle|saved|nft|legacy) open 2087 && { finish FAIL "2087 should be blocked before the fix"; return 1; } ;; esac
        else
            for want in 2222 2083 2087; do open $want || { finish FAIL "$want closed from outside after $st"; return 1; }; done
            [ "$3" = firewalld ] || { open 9999 && { finish FAIL "9999 open: ufw does not deny by default"; return 1; }; }
        fi
    done
    finish PASS
}

run_image() {
    local tag="akpanel-fwtest:$(echo "$1" | tr ':' '-')" case pids=() p rc=0
    docker build -q -t "$tag" - >/dev/null <<D || { echo "FAIL  $1: image build"; return 1; }
FROM $1
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends ufw iptables nftables iproute2 openssh-server python3 procps >/dev/null
D
    for case in $CASES; do run_case "$1" "$tag" "$case" & pids+=($!); done
    for p in "${pids[@]}"; do wait "$p" || rc=$((rc + 1)); done
    return $rc
}
pids=(); fail=0
for i in "${IMAGES[@]}"; do run_image "$i" & pids+=($!); done
for p in "${pids[@]}"; do wait "$p"; fail=$((fail + $?)); done
echo "failures: $fail"
exit $fail
