# >>> akpanel-firewall ---------------------------------------------------------
# Finds every firewall on the server and leaves ufw as the only one that decides what
# comes in. Self-contained: the panel embeds the same text (app/services/firewall_guard.sh)
# and tests/installer/firewall_test.sh runs it in clean containers. Keep both copies equal.
#
# Cloud images (Oracle Cloud among others) ship "-A INPUT -j REJECT" in iptables. It is
# evaluated before ufw's chains, so "ufw allow" has no effect until it is removed. Only
# such catch-all rules are touched: nothing is ever flushed, because that would also drop
# the rules of Docker, fail2ban and the provider (Oracle's InstanceServices chain).

FW_BACKUP_ROOT="${FW_BACKUP_ROOT:-/var/backups/akpanel/firewall}"
FW_BACKUP_DIR=""

fw_log() { echo "firewall: $*" >> "${LOG_FILE:-/dev/null}"; }

# fw_ssh_ports — every port SSH is really reachable on, never an assumed 22 when sshd can tell.
fw_ssh_ports() {
    local bin ports=""
    bin=$(command -v sshd || echo /usr/sbin/sshd)
    if [ -x "$bin" ]; then
        mkdir -p /run/sshd 2>/dev/null
        ports=$("$bin" -T 2>/dev/null | awk '$1 == "port" {print $2}')
    fi
    # Socket activation (Ubuntu 22.10+) and the session running this script.
    ports="$ports $(systemctl show ssh.socket -p Listen 2>/dev/null | grep -oE ':[0-9]+ ' | tr -d ': ')"
    ports="$ports $(ss -H -tlnp 2>/dev/null | awk '/"sshd"/ {n = split($4, a, ":"); print a[n]}')"
    ports="$ports $(echo "${SSH_CONNECTION:-}" | awk '{print $4}')"
    ports=$(echo $ports | tr ' ' '\n' | grep -E '^[0-9]+$' | sort -un | xargs)
    echo "${ports:-22}"
}

# fw_ipt_cmds — the iptables commands that see a live filter table. The nft and legacy
# backends are separate hooks in the kernel, so a block in either one is final.
fw_ipt_cmds() {
    local base proc
    for base in iptables ip6tables; do
        if command -v "${base}-nft" >/dev/null 2>&1; then echo "${base}-nft"
        elif command -v "$base" >/dev/null 2>&1; then echo "$base"; fi
        [ "$base" = iptables ] && proc=/proc/net/ip_tables_names || proc=/proc/net/ip6_tables_names
        # Asking iptables-legacy creates its tables, so only ask when they are in use.
        if command -v "${base}-legacy" >/dev/null 2>&1 && command -v "${base}-nft" >/dev/null 2>&1 \
            && grep -qx filter "$proc" 2>/dev/null; then
            echo "${base}-legacy"
        fi
    done
}

# fw_ufw_backend CMD — true when ufw (which calls plain iptables/ip6tables) writes to CMD's backend.
fw_ufw_backend() {
    local base="${1%-nft}"; base="${base%-legacy}"
    case "$1" in
        *-legacy) "$base" -V 2>/dev/null | grep -q legacy ;;
        *-nft) ! "$base" -V 2>/dev/null | grep -q legacy ;;
        *) true ;;
    esac
}

fw_public_ifaces() {
    { awk '$2 == "00000000" {print $1}' /proc/net/route
      awk '$1 ~ /^0+$/ && $2 == "00" && $10 != "lo" {print $10}' /proc/net/ipv6_route; } 2>/dev/null | sort -u | paste -sd'|' -
}

# fw_is_blanket RULE — RULE ("-A INPUT ..." as printed by iptables -S / iptables-save) rejects
# or drops new traffic in general. Rules for an address, a port or an invalid state are not.
fw_is_blanket() {
    local rule ifaces="${FW_IFACES:-$(fw_public_ifaces)}"
    rule=$(echo "$1" | sed -E 's/^\[[0-9]+:[0-9]+\] //; s/-m comment --comment ("([^"\\]|\\.)*"|[^ ]+) ?//g; s/[[:space:]]+$//')
    echo "$rule" | grep -qE "^-A INPUT ((! -i lo|-i (${ifaces:-none})|-[sd] (0\.0\.0\.0/0|::/0)|-p (tcp|udp|all)|-m (tcp|udp|conntrack|state)|--(ctstate|state) ([A-Z]+,)*NEW(,[A-Z]+)*|--tcp-flags FIN,SYN,RST,ACK SYN) )*-j (DROP|REJECT)( --reject-with [a-z0-9-]+)?$"
}

# fw_ipt_blocks CMD — "NUMBER<tab>RULE" for each blanket rule in the live INPUT chain.
fw_ipt_blocks() {
    local line n=0 FW_IFACES
    FW_IFACES=$(fw_public_ifaces)
    while IFS= read -r line; do
        case "$line" in "-A INPUT "*) ;; *) continue ;; esac
        n=$((n + 1))
        case "$line" in *DROP*|*REJECT*) fw_is_blanket "$line" && printf '%s\t%s\n' "$n" "$line" ;; esac
    done < <("$1" -S INPUT 2>/dev/null)
    return 0
}

FW_NFT_BLANKET='^((iifname|iif) != "?lo"? |meta l4proto (tcp|udp|[{] tcp, udp [}]) |ct state new )*(counter( packets [0-9]+ bytes [0-9]+)? )?(log( prefix "[^"]*")?( (level|flags|group) [a-z0-9]+)* )?(counter( packets [0-9]+ bytes [0-9]+)? )?(drop|reject( with [a-z0-9 -]+)?)( comment "[^"]*")?$'

# fw_nft_blocks — input chains outside iptables that block in general, one per line:
# "policy FAMILY TABLE CHAIN" or "rule FAMILY TABLE CHAIN HANDLE". In nftables an accept in
# ufw's chain does not override a drop in another table.
fw_nft_blocks() {
    command -v nft >/dev/null 2>&1 || return 0
    local skip=" "
    iptables-nft -S INPUT >/dev/null 2>&1 && skip="${skip}ip/filter/INPUT "
    ip6tables-nft -S INPUT >/dev/null 2>&1 && skip="${skip}ip6/filter/INPUT "
    nft -a list ruleset 2>/dev/null | RE="$FW_NFT_BLANKET" awk -v skip="$skip" '
        /^table / { fam = $2; tbl = $3; next }
        /^\tchain / { chain = $2; hook = 0; next }
        /^\t}/ { chain = ""; next }
        chain == "" { next }
        /hook input/ {
            hook = (fam == "ip" || fam == "ip6" || fam == "inet") && tbl != "firewalld" && index(skip, " " fam "/" tbl "/" chain " ") == 0
            if (hook && /policy drop/) print "policy", fam, tbl, chain
            next
        }
        hook && match($0, / # handle [0-9]+$/) {
            h = substr($0, RSTART + 10); r = substr($0, 1, RSTART - 1); gsub(/^[ \t]+/, "", r)
            print "rule", fam, tbl, chain, h "\t" r
        }' | while IFS=$'\t' read -r head rule; do
            case "$head" in
                policy*) echo "$head" ;;
                *) echo "$rule" | grep -qE "$FW_NFT_BLANKET" && echo "$head" ;;
            esac
        done
    return 0
}

# fw_clean_iptables_file FILE — prints FILE (iptables-save format) without the blanket rules.
fw_clean_iptables_file() {
    local line table="" FW_IFACES
    FW_IFACES=$(fw_public_ifaces)
    while IFS= read -r line || [ -n "$line" ]; do
        case "$line" in
            \**) table="$line" ;;
            *"-A INPUT "*) [ "$table" = "*filter" ] && fw_is_blanket "$line" && continue ;;
        esac
        printf '%s\n' "$line"
    done < "$1"
}

# fw_clean_nft_file FILE — prints FILE with input chains set to "policy accept" and without
# their blanket drop/reject lines.
fw_clean_nft_file() {
    local line trimmed input=0 chain=0
    while IFS= read -r line || [ -n "$line" ]; do
        trimmed=$(echo "$line" | sed -E 's/^[[:space:]]+//; s/[[:space:]]*(#.*)?$//; s/;$//')
        echo "$trimmed" | grep -qE '^(add )?chain ' && { chain=1; input=0; }
        case "$line" in *"hook input"*) [ $chain = 1 ] && input=1 ;; esac
        if [ $input = 1 ]; then
            line=$(echo "$line" | sed -E 's/policy[[:space:]]+drop/policy accept/')
            echo "$trimmed" | grep -qE "$FW_NFT_BLANKET" && continue
        fi
        [[ "$trimmed" == *"}" && "$trimmed" != *"{"* ]] && { chain=0; input=0; }
        printf '%s\n' "$line"
    done < "$1"
}

fw_saved_iptables_files() { ls /etc/iptables/rules.v4 /etc/iptables/rules.v6 2>/dev/null; }
fw_saved_nft_files() { ls /etc/nftables.conf /etc/nftables.d/*.nft /etc/nftables/*.nft 2>/dev/null; }

# fw_dirty_files — saved rule files that would bring a block back at the next boot.
fw_dirty_files() {
    local f
    for f in $(fw_saved_iptables_files); do
        fw_clean_iptables_file "$f" | diff -q - <(sed '$a\' "$f") >/dev/null || echo "$f"
    done
    for f in $(fw_saved_nft_files); do
        fw_clean_nft_file "$f" | diff -q - <(sed '$a\' "$f") >/dev/null || echo "$f"
    done
}

# detect_firewalls — reads, never changes. Sets FW_OS, FW_UFW (absent|inactive|active),
# FW_FIREWALLD (absent|stopped|running), FW_IPT ("CMD<tab>NUMBER<tab>RULE" lines), FW_NFT and
# FW_FILES. The OS name is only logged: what is running decides, not the distribution.
detect_firewalls() {
    local cmd
    FW_OS=$(. /etc/os-release 2>/dev/null; echo "${ID:-unknown} ${VERSION_ID:-}")
    FW_UFW=absent; FW_FIREWALLD=absent; FW_IPT=""
    if command -v ufw >/dev/null 2>&1; then
        LC_ALL=C ufw status 2>/dev/null | grep -q '^Status: active' && FW_UFW=active || FW_UFW=inactive
    fi
    if command -v firewall-cmd >/dev/null 2>&1; then
        firewall-cmd --state >/dev/null 2>&1 && FW_FIREWALLD=running || FW_FIREWALLD=stopped
    fi
    for cmd in $(fw_ipt_cmds); do
        FW_IPT="${FW_IPT}$(fw_ipt_blocks "$cmd" | sed "s/^/${cmd}\t/")"$'\n'
        # ufw replaces the policy of its own backend; any other backend's DROP stays final.
        fw_ufw_backend "$cmd" || { "$cmd" -S INPUT 2>/dev/null | grep -qx -- '-P INPUT DROP' && FW_IPT="${FW_IPT}${cmd}"$'\tpolicy\t-P INPUT DROP\n'; }
    done
    FW_IPT=$(echo "$FW_IPT" | sed '/^$/d')
    FW_NFT=$(fw_nft_blocks)
    FW_FILES=$(fw_dirty_files)
    fw_log "os=${FW_OS} ufw=${FW_UFW} firewalld=${FW_FIREWALLD} iptables=[$(echo "$FW_IPT" | tr '\t\n' ' ;')] nft=[$(echo "$FW_NFT" | tr '\n' ';')] saved=[$(echo $FW_FILES)]"
}

fw_backup() {
    local cmd f
    FW_BACKUP_DIR="${FW_BACKUP_ROOT}/$(date +%Y%m%d-%H%M%S)-$$"
    mkdir -p "$FW_BACKUP_DIR" && chmod 700 "$FW_BACKUP_ROOT" "$FW_BACKUP_DIR" || return 1
    for cmd in $(fw_ipt_cmds); do
        "${cmd}-save" > "$FW_BACKUP_DIR/${cmd}.rules" 2>/dev/null \
            || "$(echo "$cmd" | sed -E 's/^(ip6?tables)-(nft|legacy)$/\1-\2-save/')" > "$FW_BACKUP_DIR/${cmd}.rules" 2>/dev/null || return 1
    done
    if command -v nft >/dev/null 2>&1; then nft list ruleset > "$FW_BACKUP_DIR/nftables.rules" 2>/dev/null || return 1; fi
    for f in $(fw_saved_iptables_files) $(fw_saved_nft_files); do
        cp -p --parents "$f" "$FW_BACKUP_DIR/" || return 1
    done
    fw_log "rules backed up in $FW_BACKUP_DIR"
}

# fw_remove_blocks — removes what detect_firewalls found, live and saved. Call it only after
# SSH is allowed in ufw and fw_backup succeeded.
fw_remove_blocks() {
    local cmd n rule kind fam tbl chain handle f tmp rc=0
    # Highest rule number first: numbers shift after each delete.
    while IFS=$'\t' read -r cmd n rule; do
        [ -n "$cmd" ] || continue
        if [ "$n" = policy ]; then "$cmd" -P INPUT ACCEPT; else "$cmd" -D INPUT "$n"; fi \
            && echo "Removed blocking rule from ${cmd}: ${rule}" || { echo "Could not remove from ${cmd}: ${rule}"; rc=1; }
    done < <(echo "$FW_IPT" | sort -t$'\t' -k1,1 -k2,2nr)
    while read -r kind fam tbl chain handle; do
        case "$kind" in
            policy) nft "chain $fam $tbl $chain { policy accept ; }" ;;
            rule) nft delete rule "$fam" "$tbl" "$chain" handle "$handle" ;;
            *) continue ;;
        esac && echo "Removed general block (${kind}) from nftables: ${fam} ${tbl} ${chain}" \
            || { echo "Could not change nftables chain ${fam} ${tbl} ${chain}"; rc=1; }
    done <<< "$FW_NFT"
    for f in $FW_FILES; do
        tmp=$(mktemp)
        case "$f" in
            /etc/iptables/*) fw_clean_iptables_file "$f" > "$tmp" ;;
            *) fw_clean_nft_file "$f" > "$tmp" ;;
        esac
        if [ -s "$tmp" ] && cat "$tmp" > "$f"; then
            if [[ "$f" == /etc/nftables* ]] && ! nft -c -f "$f" >/dev/null 2>&1 && nft -c -f "$FW_BACKUP_DIR$f" >/dev/null 2>&1; then
                cat "$FW_BACKUP_DIR$f" > "$f"; echo "Could not edit $f safely; it still blocks after a reboot"; rc=1
            else
                echo "Removed blocking rule from saved file: $f"
            fi
        else
            echo "Could not edit $f"; rc=1
        fi
        rm -f "$tmp"
    done
    return $rc
}

# fw_boot_order — netfilter-persistent and nftables load whole tables at boot and would wipe
# ufw's chains if they ran after it.
fw_boot_order() {
    local u changed=0
    for u in netfilter-persistent nftables; do
        [ -f "/lib/systemd/system/$u.service" ] || [ -f "/usr/lib/systemd/system/$u.service" ] || continue
        [ -f "/etc/systemd/system/$u.service.d/akpanel-ufw.conf" ] && continue
        mkdir -p "/etc/systemd/system/$u.service.d"
        printf '# AKpanel: ufw must load after the other saved rules\n[Unit]\nBefore=ufw.service\n' > "/etc/systemd/system/$u.service.d/akpanel-ufw.conf"
        changed=1
    done
    [ $changed = 1 ] && systemctl daemon-reload >/dev/null 2>&1
    return 0
}

# fw_stop_firewalld — two managers would undo each other's rules. Its open ports move to ufw.
fw_stop_firewalld() {
    local p ports services
    ports=$(firewall-cmd --list-ports 2>/dev/null); services=$(firewall-cmd --list-services 2>/dev/null)
    for p in $ports; do ufw allow "${p/-/:}" comment "from firewalld" >> "${LOG_FILE:-/dev/null}" 2>&1; done
    systemctl disable --now firewalld >> "${LOG_FILE:-/dev/null}" 2>&1
    if firewall-cmd --state >/dev/null 2>&1; then
        echo "firewalld is running next to ufw and could not be stopped"; return 1
    fi
    echo "Stopped firewalld: ufw is the only firewall now. Ports moved: ${ports:-none}. Services that were open in firewalld (add their ports in ufw if you need them): ${services:-none}"
}

# fw_prepare — makes ufw able to do its job. Safe to run again; changes nothing when no
# block is found. ufw itself is not enabled here. Status 2: SSH could not be allowed, so
# ufw must not be turned on.
fw_prepare() {
    local p rc=0
    if ! command -v ufw >/dev/null 2>&1; then
        echo "ufw is not installed"; return 2
    fi
    detect_firewalls
    # SSH first, on its real port, so nothing below can cut the session.
    for p in $(fw_ssh_ports); do
        ufw allow "$p/tcp" comment "SSH Remote Access" >> "${LOG_FILE:-/dev/null}" 2>&1 \
            || { echo "Could not allow SSH port $p in ufw; firewall left unchanged"; return 2; }
    done
    if [ "$FW_FIREWALLD" = running ]; then
        fw_stop_firewalld || rc=1
        detect_firewalls
    fi
    if [ -n "$FW_IPT$FW_NFT$FW_FILES" ]; then
        fw_backup || { echo "Could not back up the firewall rules; blocking rules left in place"; return 1; }
        echo "Firewall rules backed up in $FW_BACKUP_DIR"
        fw_remove_blocks || rc=1
    fi
    if [ -s /proc/net/if_inet6 ] && grep -qiE '^IPV6=no' /etc/default/ufw 2>/dev/null; then
        sed -i -E 's/^IPV6=.*/IPV6=yes/' /etc/default/ufw
    fi
    fw_boot_order
    return $rc
}

# fw_enable — deny incoming by default, then turn ufw on (or reload it when it already is).
fw_enable() {
    local out
    ufw default deny incoming >> "${LOG_FILE:-/dev/null}" 2>&1 || { echo "ufw could not set deny incoming"; return 1; }
    ufw default allow outgoing >> "${LOG_FILE:-/dev/null}" 2>&1
    if LC_ALL=C ufw status 2>/dev/null | grep -q '^Status: active'; then
        out=$(ufw reload 2>&1)
    else
        out=$(ufw --force enable 2>&1)
    fi || { echo "ufw could not start: $(echo "$out" | tail -1)"; return 1; }
    return 0
}

# fw_verify PORT... — prints "PORT|REASON|FIX" for each problem that keeps a TCP port closed
# from outside; no output and status 0 when there is none. Reads only.
fw_verify() {
    local all p cmd line rule sub n seen status listen problems=""
    all=$(echo "$*" | tr ' ' ',')
    add() { problems="${problems}$1|$2|$3"$'\n'; }
    status=$(LC_ALL=C ufw status 2>/dev/null)
    if ! echo "$status" | grep -q '^Status: active'; then
        add "$all" "ufw is not active" "ufw --force enable"
    else
        for p in "$@"; do
            line=$(echo "$status" | grep -E "^$p(/tcp)? " | grep -E 'Anywhere$|Anywhere +#' | head -1)
            case "$line" in
                *ALLOW*|*LIMIT*) ;;
                "") add "$p" "ufw has no rule that allows it" "ufw allow $p/tcp" ;;
                *) add "$p" "a ufw rule denies it" "ufw delete deny $p/tcp; ufw allow $p/tcp" ;;
            esac
        done
        for cmd in iptables ip6tables; do
            [ $cmd = ip6tables ] && ! grep -qiE '^IPV6=yes' /etc/default/ufw 2>/dev/null && continue
            $cmd -S INPUT 2>/dev/null | grep -qE -- '-j ufw6?-before-input' || add "$all" "ufw is active but its chains are missing from $cmd" "ufw reload"
        done
    fi
    command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1 \
        && add "$all" "firewalld is running next to ufw" "systemctl disable --now firewalld"
    local FW_IFACES; FW_IFACES=$(fw_public_ifaces)
    for cmd in $(fw_ipt_cmds); do
        while IFS= read -r line; do
            case "$line" in
                "-P INPUT DROP") fw_ufw_backend "$cmd" || add "$all" "$cmd drops everything by policy" "$cmd -P INPUT ACCEPT" ;;
                *"-j ufw"*) fw_ufw_backend "$cmd" && break ;;
                "-A INPUT -j "*)
                    if fw_is_blanket "$line"; then
                        add "$all" "$cmd blocks before ufw: $line" "$cmd -D ${line#-A }"
                    else
                        # A chain every packet enters, with its own general block inside.
                        sub=${line#-A INPUT -j }; sub=${sub%% *}
                        while IFS= read -r rule; do
                            fw_is_blanket "-A INPUT ${rule#-A $sub }" && add "$all" "$cmd chain $sub blocks before ufw: $rule" "$cmd -D ${rule#-A }"
                        done < <("$cmd" -S "$sub" 2>/dev/null | grep -- "^-A ")
                    fi ;;
                "-A INPUT "*) fw_is_blanket "$line" && add "$all" "$cmd blocks before ufw: $line" "$cmd -D ${line#-A }" ;;
            esac
        done < <("$cmd" -S INPUT 2>/dev/null)
    done
    while read -r line; do
        set -- $line
        case "${1:-}" in
            policy) add "$all" "nftables chain $2 $3 $4 drops by policy" "nft 'chain $2 $3 $4 { policy accept ; }'" ;;
            rule) add "$all" "nftables chain $2 $3 $4 has a general drop/reject" "nft delete rule $2 $3 $4 handle $5" ;;
        esac
    done < <(fw_nft_blocks)
    for line in $(fw_dirty_files); do
        add "$all" "$line brings a general block back after a reboot" "edit $line and delete the general DROP/REJECT for input"
    done
    listen=$(ss -H -tln 2>/dev/null | awk '{print $4}')
    for p in $(echo "$all" | tr ',' ' '); do
        echo "$listen" | grep -E ":$p\$" | grep -qvE '^(127\.|\[::1\])' || add "$p" "nothing is listening on it" "systemctl restart akpanel; journalctl -u akpanel -n 50"
    done
    printf '%s' "$problems"
    [ -z "$problems" ]
}
# <<< akpanel-firewall ---------------------------------------------------------
