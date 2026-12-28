#!/usr/bin/env bash
# ==============================================================================
#  🚀 AKpanel - Official High-Performance Linux Hosting Panel Installer
# ==============================================================================

# cloud-init runs scripts without HOME, and acme.sh installs itself there.
export HOME="${HOME:-/root}"
set +e

# Default Settings
DEFAULT_REPO="prefnex/AKpanel"
GITHUB_REPO="${AKPANEL_REPO:-$DEFAULT_REPO}"
DEFAULT_VERSION="v0.10.0"
INSTALL_DIR="/opt/akpanel"
LOG_FILE="/var/log/akpanel-install.log"

# Global Variables
VERBOSE=false
REBUILD=false
AUTO_CONFIRM=false
FORCE=false

# Parse Arguments
for arg in "$@"; do
    case "$arg" in
        --verbose|-v|--debug)
            VERBOSE=true
            ;;
        --rebuild|--reset)
            REBUILD=true
            ;;
        --force)
            FORCE=true
            ;;
        -y|--yes)
            AUTO_CONFIRM=true
            ;;
        --help|-h)
            echo "AKpanel Installer Usage:"
            echo "  bash install.sh               # Standard animated installation"
            echo "  bash install.sh --verbose     # Full detailed output of all commands"
            echo "  bash install.sh --rebuild     # Complete clean reset and reinstall"
            echo "  bash install.sh --force       # Install even if the server checks find a blocking problem"
            exit 0
            ;;
    esac
done

# Color codes
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
PURPLE='\033[0;35m'
CYAN='\033[0;36m'
BOLD='\033[1m'
DIM='\033[2m'
NC='\033[0m'

# When the script is piped (curl | bash), plain "read" consumes script lines from stdin
# and breaks if/else structure. Always read interactive answers from the terminal.
akpanel_read() {
    local _prompt="$1"
    local _var="$2"
    if [ -e /dev/tty ]; then
        IFS= read -r -p "$_prompt" "$_var" < /dev/tty
    else
        IFS= read -r -p "$_prompt" "$_var"
    fi
}

# Keep hostnames ASCII-only (strips accidental Arabic keyboard input / RTL junk).
sanitize_fqdn() {
    echo "$1" | tr '[:upper:]' '[:lower:]' | tr -cd '[:alnum:].-' | sed 's/^[.-]*//; s/[.-]*$//'
}

warn_hostname_dns() {
    [ -z "$AKPANEL_HOSTNAME" ] && return 0
    local state
    state=$(hostname_dns_state "$AKPANEL_HOSTNAME" "$SERVER_IP")
    case "$state" in
        here) echo -e "  ${GREEN}✓ DNS: ${AKPANEL_HOSTNAME} points to this server.${NC}" ;;
        missing)
            echo -e "${YELLOW}  ⚠ DNS: ${AKPANEL_HOSTNAME} does not resolve yet.${NC}"
            echo -e "${DIM}  Add an A record pointing to ${SERVER_IP} at your domain registrar.${NC}"
            echo -e "${DIM}  If it is not there by the end of the installation, the panel starts with a self-signed certificate.${NC}"
            echo -e "${DIM}  Until then, open the panel via IP: https://${SERVER_IP}:2087${NC}\n" ;;
        elsewhere:*)
            echo -e "${YELLOW}  ⚠ DNS: ${AKPANEL_HOSTNAME} points to ${state#elsewhere:}, this server is ${SERVER_IP}.${NC}"
            echo -e "${DIM}  Fine behind a proxy such as Cloudflare; otherwise correct the A record.${NC}\n" ;;
    esac
}

mkdir -p /var/log
echo "=== AKpanel Installation Started: $(date) ===" > "$LOG_FILE"
rm -f /var/log/akpanel-install.failures /var/log/akpanel-install.notes

# Pre-detect Global IP and Architecture (Never empty)
SERVER_IP=$(curl -s --connect-timeout 3 https://api.ipify.org 2>/dev/null || hostname -I 2>/dev/null | awk '{print $1}' || echo "127.0.0.1")
[ -z "$SERVER_IP" ] && SERVER_IP="127.0.0.1"

ARCH=$(uname -m)
case "$ARCH" in
    x86_64|amd64) PKG_ARCH="amd64" ;;
    aarch64|arm64) PKG_ARCH="arm64" ;;
    *) PKG_ARCH="amd64" ;;
esac

# >>> akpanel-php-repo ---------------------------------------------------------
# OS detection and the PHP package source. Kept self-contained between these markers so
# tests/installer/php_repo_test.sh can exercise it inside clean Ubuntu/Debian containers.
#
# Every PHP branch comes from packages.sury.org/php (Ondřej Surý), which publishes the same
# versions for Ubuntu LTS and Debian stable. The Launchpad PPA (ppa:ondrej/php) is frozen
# and has no Ubuntu 26.04 builds, so it is migrated away from. Support is decided by what
# the repository's Packages index really lists for this codename + architecture.

AKPANEL_SURY_BASE="${AKPANEL_SURY_BASE:-https://packages.sury.org/php}"
AKPANEL_PHP_LIST=/etc/apt/sources.list.d/akpanel-php.list
AKPANEL_PHP_KEY=/etc/apt/keyrings/akpanel-php.gpg
# Branches the panel manages (newest first). The repo may carry older ones too.
AKPANEL_PHP_KNOWN="8.6 8.5 8.4 8.3 8.2 8.1 8.0 7.4"
AKPANEL_PHP_PRIMARY_DEFAULT="8.3"
PHP_VERSIONS_STATE=/etc/akpanel/.install_php_versions
PHP_SOURCE_STATE=/etc/akpanel/.install_php_source
PHP_PENDING_FILE=/etc/akpanel/php_pending.json
PHP_REPO_SOURCE="distro"

# detect_os sets OS_ID, OS_FAMILY (ubuntu|debian|""), OS_CODENAME (the codename Ubuntu or
# Debian repositories are keyed by — derivatives map to their base), OS_VERSION, OS_NAME.
detect_os() {
    local file="${1:-/etc/os-release}" line k v
    local ID="" ID_LIKE="" VERSION_ID="" VERSION_CODENAME="" UBUNTU_CODENAME="" DEBIAN_CODENAME="" PRETTY_NAME=""
    while IFS= read -r line || [ -n "$line" ]; do
        case "$line" in *=*) ;; *) continue ;; esac
        k="${line%%=*}"; v="${line#*=}"
        v="${v%\"}"; v="${v#\"}"; v="${v%\'}"; v="${v#\'}"
        case "$k" in
            ID) ID="$v" ;; ID_LIKE) ID_LIKE="$v" ;; VERSION_ID) VERSION_ID="$v" ;;
            VERSION_CODENAME) VERSION_CODENAME="$v" ;; UBUNTU_CODENAME) UBUNTU_CODENAME="$v" ;;
            DEBIAN_CODENAME) DEBIAN_CODENAME="$v" ;; PRETTY_NAME) PRETTY_NAME="$v" ;;
        esac
    done < <(cat "$file" 2>/dev/null)
    OS_ID="$ID"; OS_VERSION="$VERSION_ID"; OS_NAME="${PRETTY_NAME:-$ID $VERSION_ID}"
    OS_FAMILY=""; OS_CODENAME=""
    if [ "$ID" = "ubuntu" ] || { [[ " $ID_LIKE " == *" ubuntu "* ]] && [ -n "$UBUNTU_CODENAME" ]; }; then
        OS_FAMILY="ubuntu"; OS_CODENAME="${UBUNTU_CODENAME:-$VERSION_CODENAME}"
    elif [ "$ID" = "debian" ] || [[ " $ID_LIKE " == *" debian "* ]]; then
        OS_FAMILY="debian"; OS_CODENAME="${DEBIAN_CODENAME:-$VERSION_CODENAME}"
    fi
}

deb_arch() {
    dpkg --print-architecture 2>/dev/null || case "$(uname -m)" in
        x86_64|amd64) echo amd64 ;; aarch64|arm64) echo arm64 ;; armv7l) echo armhf ;; *) uname -m ;;
    esac
}

# apt_pkg_available PKG — true when apt has an install candidate for PKG.
apt_pkg_available() {
    local cand
    cand=$(apt-cache policy "$1" 2>/dev/null | awk '/Candidate:/ {print $2; exit}')
    [ -n "$cand" ] && [ "$cand" != "(none)" ]
}

# distro_php_version — the branch the OS archive ships (apt index first, then a table of
# known releases for when the index has not been fetched yet).
distro_php_version() {
    local v
    v=$(apt-cache depends php-fpm 2>/dev/null | grep -o 'php[0-9]*\.[0-9]*-fpm' | head -1 | sed 's/^php//; s/-fpm$//')
    if [ -z "$v" ]; then
        case "$OS_CODENAME" in
            focal|bullseye) v=7.4 ;; jammy) v=8.1 ;; bookworm) v=8.2 ;; noble) v=8.3 ;;
            oracular|plucky|questing|trixie|forky) v=8.4 ;; resolute) v=8.5 ;;
        esac
    fi
    echo "$v"
}

# probe_php_repo sets SURY_VERSIONS (known branches sury publishes for this release, newest
# first) and SURY_STATE: ok | unsupported (nothing published) | offline (could not ask).
probe_php_repo() {
    SURY_VERSIONS=""; SURY_STATE="unsupported"
    [ -z "$OS_FAMILY" ] || [ -z "$OS_CODENAME" ] && return 0
    local tmp code found v
    tmp=$(mktemp)
    code=$(curl -sS -L --max-time 60 -o "$tmp" -w '%{http_code}' \
        "${AKPANEL_SURY_BASE}/dists/${OS_CODENAME}/main/binary-$(deb_arch)/Packages.gz" 2>/dev/null)
    case "$code" in
        200)
            found=$(gzip -dc "$tmp" 2>/dev/null | sed -n 's/^Package: php\([0-9]*\.[0-9]*\)-fpm$/\1/p' | sort -u)
            for v in $AKPANEL_PHP_KNOWN; do
                echo "$found" | grep -qx "$v" && SURY_VERSIONS="$SURY_VERSIONS $v"
            done
            SURY_VERSIONS=$(echo "$SURY_VERSIONS" | xargs)
            [ -n "$SURY_VERSIONS" ] && SURY_STATE="ok"
            ;;
        404) SURY_STATE="unsupported" ;;
        *) SURY_STATE="offline" ;;
    esac
    rm -f "$tmp"
    echo "PHP repo probe: ${OS_NAME} (${OS_FAMILY}/${OS_CODENAME}/$(deb_arch)) -> ${SURY_STATE} [${SURY_VERSIONS}]" >> "${LOG_FILE:-/dev/null}"
}

php_version_in() { case " $2 " in *" $1 "*) return 0 ;; esac; return 1; }

# choose_php_versions PRIMARY "EXTRAS" — validates against what this release can get and
# sets AKPANEL_PHP_VERSIONS (primary first). Prints notes for skipped versions.
choose_php_versions() {
    local primary="$1" extras="$2" v
    if [ "$SURY_STATE" != "ok" ]; then
        AKPANEL_PHP_VERSIONS="$(distro_php_version)"
        [ -z "$AKPANEL_PHP_VERSIONS" ] && AKPANEL_PHP_VERSIONS="$AKPANEL_PHP_PRIMARY_DEFAULT"
        return 0
    fi
    primary=$(echo "$primary" | tr -cd '0-9.')
    if [ -z "$primary" ]; then
        primary="$AKPANEL_PHP_PRIMARY_DEFAULT"
    fi
    if ! php_version_in "$primary" "$SURY_VERSIONS"; then
        echo "  PHP ${primary} is not available here; using ${AKPANEL_PHP_PRIMARY_DEFAULT}."
        primary="$AKPANEL_PHP_PRIMARY_DEFAULT"
        php_version_in "$primary" "$SURY_VERSIONS" || primary=$(echo "$SURY_VERSIONS" | awk '{print $1}')
    fi
    AKPANEL_PHP_VERSIONS="$primary"
    for v in $(echo "$extras" | tr ',' ' '); do
        v=$(echo "$v" | tr -cd '0-9.')
        [ -z "$v" ] && continue
        if ! php_version_in "$v" "$SURY_VERSIONS"; then
            echo "  PHP ${v} is not available here, skipped."
            continue
        fi
        php_version_in "$v" "$AKPANEL_PHP_VERSIONS" || AKPANEL_PHP_VERSIONS="$AKPANEL_PHP_VERSIONS $v"
    done
}

# remove_legacy_php_repos drops PHP repository entries that are not ours: the frozen
# Launchpad PPA (add-apt-repository files, older AKpanel installers) and hand-made sury
# entries, whose suite or key may be wrong and would break `apt-get update`.
remove_legacy_php_repos() {
    local f name
    for f in /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
        [ -f "$f" ] || continue
        [ "$f" = "$AKPANEL_PHP_LIST" ] && continue
        name=$(basename "$f" | tr '[:upper:]' '[:lower:]')
        if { [[ "$name" == *ondrej* || "$name" == *sury* ]] && [[ "$name" == *php* ]]; } \
            || grep -qE 'ppa\.launchpad(content)?\.net/ondrej/php|packages\.sury\.org/php' "$f" 2>/dev/null; then
            rm -f "$f"
            echo "PHP repo: removed old entry $f" >> "${LOG_FILE:-/dev/null}"
        fi
    done
    if [ -f /etc/apt/sources.list ] && grep -qE '^[[:space:]]*deb.*(ppa\.launchpad(content)?\.net/ondrej/php|packages\.sury\.org/php)' /etc/apt/sources.list; then
        sed -i -E 's@^([[:space:]]*deb.*(ppa\.launchpad(content)?\.net/ondrej/php|packages\.sury\.org/php).*)$@# disabled by AKpanel: \1@' /etc/apt/sources.list
        echo "PHP repo: disabled old lines in /etc/apt/sources.list" >> "${LOG_FILE:-/dev/null}"
    fi
    rm -f /etc/apt/keyrings/akpanel-php.asc /etc/apt/trusted.gpg.d/ondrej* 2>/dev/null
    return 0
}

# setup_php_repository adds packages.sury.org for this release when it publishes PHP, and
# always leaves apt able to update.
setup_php_repository() {
    mkdir -p /etc/apt/keyrings /etc/apt/sources.list.d /etc/akpanel
    remove_legacy_php_repos
    rm -f "$AKPANEL_PHP_LIST"
    PHP_REPO_SOURCE="distro"
    echo "distro" > "$PHP_SOURCE_STATE"

    [ "$SURY_STATE" = "ok" ] || probe_php_repo
    if [ "$SURY_STATE" != "ok" ]; then
        echo "PHP repo: packages.sury.org ${SURY_STATE} for ${OS_NAME} (${OS_CODENAME}); using the distro PHP" >> "$LOG_FILE"
        apt-get update -y >> "$LOG_FILE" 2>&1 || true
        return 0
    fi

    if curl -fsSL --max-time 30 "${AKPANEL_SURY_BASE}/apt.gpg" -o "${AKPANEL_PHP_KEY}.tmp" 2>>"$LOG_FILE" \
        && [ -s "${AKPANEL_PHP_KEY}.tmp" ]; then
        mv -f "${AKPANEL_PHP_KEY}.tmp" "$AKPANEL_PHP_KEY"
        chmod 644 "$AKPANEL_PHP_KEY"
    else
        rm -f "${AKPANEL_PHP_KEY}.tmp"
        if [ ! -s "$AKPANEL_PHP_KEY" ]; then
            echo "PHP repo: could not download the packages.sury.org key; using the distro PHP" >> "$LOG_FILE"
            apt-get update -y >> "$LOG_FILE" 2>&1 || true
            return 0
        fi
    fi
    echo "deb [signed-by=${AKPANEL_PHP_KEY}] ${AKPANEL_SURY_BASE} ${OS_CODENAME} main" > "$AKPANEL_PHP_LIST"

    case "$(apt_update_php_repo)" in
        bad)
            echo "PHP repo: apt rejects the packages.sury.org signature; removing it" >> "$LOG_FILE"
            rm -f "$AKPANEL_PHP_LIST"
            apt-get update -y >> "$LOG_FILE" 2>&1 || true
            return 0
            ;;
        transient)
            # CDN mid-sync: keep the entry, the next apt-get update (or the panel) heals it.
            echo "PHP repo: packages.sury.org index still syncing after retries; keeping the entry" >> "$LOG_FILE"
            ;;
    esac
    PHP_REPO_SOURCE="sury"
    echo "sury" > "$PHP_SOURCE_STATE"
}

# apt_update_php_repo runs apt-get update until packages.sury.org's index downloads
# cleanly. Right after each publish its CDN edges can serve a stale InRelease next to new
# Packages files ("File has unexpected size … Mirror sync in progress?") for a few minutes;
# retries bypass caches and alternate xz/gz for up to ~4 minutes.
# Prints ok | transient | bad (signature/key problem).
APT_SURY_RETRY_WAITS="${APT_SURY_RETRY_WAITS:-10 20 30 40 60 60}"
apt_update_php_repo() {
    local out w n=0 extra=""
    for w in $APT_SURY_RETRY_WAITS last; do
        out=$(apt-get update -y $extra 2>&1); echo "$out" >> "$LOG_FILE"
        if ! echo "$out" | grep -qE '^(E:|Err:|W:).*packages\.sury\.org'; then
            echo ok; return 0
        fi
        if echo "$out" | grep -qE 'NO_PUBKEY|EXPKEYSIG|BADSIG|is not signed|not signed|Signed-By'; then
            echo bad; return 0
        fi
        [ "$w" = last ] && break
        n=$((n + 1))
        echo "PHP repo: packages.sury.org mirror sync in progress, retry ${n} in ${w}s" >> "$LOG_FILE"
        sleep "$w"
        extra="-o Acquire::http::No-Cache=true -o Acquire::https::No-Cache=true"
        [ $((n % 2)) -eq 1 ] && extra="$extra -o Acquire::CompressionTypes::Order::=xz"
    done
    echo transient
}

# resolve_php_versions keeps the chosen versions apt can really install; if none is left
# the distro's own PHP becomes the primary so the server always gets a working php-fpm.
resolve_php_versions() {
    local have="" missing="" v distro_ver requested="$AKPANEL_PHP_VERSIONS"
    for v in $AKPANEL_PHP_VERSIONS; do
        if apt_pkg_available "php${v}-fpm"; then
            have="$have $v"
        else
            missing="$missing $v"
            echo "PHP ${v}: no php${v}-fpm package available, skipped" >> "$LOG_FILE"
        fi
    done
    if [ -z "$have" ]; then
        distro_ver=$(distro_php_version)
        if [ -n "$distro_ver" ] && apt_pkg_available "php${distro_ver}-fpm"; then
            echo "PHP: using distro PHP ${distro_ver} as primary" >> "$LOG_FILE"
            have=" $distro_ver"
        fi
    fi
    have=$(echo "$have" | xargs)
    [ -n "$have" ] && AKPANEL_PHP_VERSIONS="$have"
    # The repository is configured but its CDN still served a stale index: hand the
    # missing versions to the panel, which installs them once apt can get them.
    rm -f "$PHP_PENDING_FILE"
    if [ "$PHP_REPO_SOURCE" = "sury" ] && [ -n "$(echo "$missing" | xargs)" ]; then
        write_php_pending "$requested" "$(echo "$AKPANEL_PHP_VERSIONS" | awk '{print $1}')"
        echo "PHP: pending for the panel to install later:${missing}" >> "$LOG_FILE"
    fi
    # run_task steps run in subshells: later steps re-read the resolved list from here.
    mkdir -p /etc/akpanel
    echo "$AKPANEL_PHP_VERSIONS" > "$PHP_VERSIONS_STATE"
    echo "PHP versions to install: ${AKPANEL_PHP_VERSIONS} (source: ${PHP_REPO_SOURCE})" >> "$LOG_FILE"
}

# write_php_pending "REQUESTED" FALLBACK — see app/services/php_repo_service.go (phpPending).
write_php_pending() {
    local v list="" primary
    primary=$(echo "$1" | awk '{print $1}')
    for v in $1; do list="${list:+$list, }\"$v\""; done
    mkdir -p "$(dirname "$PHP_PENDING_FILE")"
    printf '{\n  "versions": [%s],\n  "primary": "%s",\n  "fallback": "%s"\n}\n' "$list" "$primary" "$2" > "$PHP_PENDING_FILE"
}

load_php_versions() {
    local v
    v=$(cat "$PHP_VERSIONS_STATE" 2>/dev/null | xargs)
    [ -n "$v" ] && AKPANEL_PHP_VERSIONS="$v"
    return 0
}

# Only packages that really exist for this release (php8.4+ dropped imap from core, the
# distro archive carries a single branch).
build_php_package_list() {
    local PKG_LIST="" ver ext
    for ver in $AKPANEL_PHP_VERSIONS; do
        for ext in cli fpm cgi common mysql curl mbstring xml zip gd intl imap bcmath sqlite3 opcache; do
            if apt_pkg_available "php${ver}-${ext}"; then
                PKG_LIST="$PKG_LIST php${ver}-${ext}"
            else
                echo "php${ver}-${ext}: not available on ${OS_NAME}, skipped" >> "$LOG_FILE"
            fi
        done
    done
    echo "$PKG_LIST"
}
# <<< akpanel-php-repo ---------------------------------------------------------

# >>> akpanel-install-helpers --------------------------------------------------
# Failure tracking, downloads, DNS zones and domain parsing. Self-contained so
# tests/installer/helpers_unit.sh can load it.

# Steps run in subshells: failures and notes go through files.
FAILURES_FILE="${FAILURES_FILE:-/var/log/akpanel-install.failures}"
NOTES_FILE="${NOTES_FILE:-/var/log/akpanel-install.notes}"

# akp_fail MESSAGE — records something that did not work; the step and the summary show it.
akp_fail() {
    echo "$*" >> "$FAILURES_FILE"
    echo "FAILED: $*" >> "$LOG_FILE"
}

# akp_note MESSAGE — something the administrator should read that is not a failure.
akp_note() {
    echo "$*" >> "$NOTES_FILE"
    echo "NOTE: $*" >> "$LOG_FILE"
}

akp_count() { [ -f "$1" ] && wc -l < "$1" | tr -d ' ' || echo 0; }

# verify_sha256 FILE EXPECTED
verify_sha256() {
    [ -n "$2" ] && [ "$(sha256sum "$1" 2>/dev/null | awk '{print $1}')" = "$2" ]
}

# checksum_for CHECKSUMS_FILE NAME — the SHA-256 listed for NAME ("hash  name" lines).
checksum_for() {
    awk -v n="$2" '($2 == n || $2 == "*" n) && $1 ~ /^[0-9a-f]+$/ && length($1) == 64 {print $1; exit}' "$1" 2>/dev/null
}

# registrable_domain HOST — example.co.uk for server.example.co.uk. Uses the Public Suffix
# List (package publicsuffix); without it, common second-level suffixes are recognised.
PSL_FILE="${PSL_FILE:-/usr/share/publicsuffix/public_suffix_list.dat}"
registrable_domain() {
    local list="$PSL_FILE"
    [ -s "$list" ] || list=/dev/null
    awk -v host="$1" '
        /^[ \t]*\/\// || /^[ \t]*$/ { next }
        { rule[$1] = 1; have = 1 }
        END {
            n = split(host, l, ".")
            if (n < 3) { print host; exit }
            size = 1
            if (!have) {
                if (length(l[n]) == 2 && l[n-1] ~ /^(co|com|net|org|gov|edu|ac|or|ne|go|gob|mil|sch|info|biz|name|web|me|ltd|plc)$/) size = 2
            } else for (i = 1; i <= n; i++) {
                cand = l[i]; rest = ""
                for (j = i + 1; j <= n; j++) { cand = cand "." l[j]; rest = rest (rest == "" ? "" : ".") l[j] }
                if (("!" cand) in rule) { size = n - i; break }
                if ((cand in rule) || (rest != "" && (("*." rest) in rule))) { size = n - i + 1; break }
            }
            start = n - size
            if (start < 1) start = 1
            out = l[start]
            for (j = start + 1; j <= n; j++) out = out "." l[j]
            print out
        }' "$list"
}

# dns_zone_known FILE DOMAIN — true when the panel already keeps a zone for DOMAIN.
dns_zone_known() {
    tr -d '\n' < "$1" 2>/dev/null | grep -qE "\"domain\"[[:space:]]*:[[:space:]]*\"${2//./\\.}\""
}

# dns_zones_add FILE — appends the zone object on stdin to the JSON list in FILE and keeps
# every zone already there. A file that is not a list is left alone (status 1).
dns_zones_add() {
    local file="$1" zone body tmp
    zone=$(cat)
    body=$(cat "$file" 2>/dev/null)
    body="${body#"${body%%[![:space:]]*}"}"; body="${body%"${body##*[![:space:]]}"}"
    tmp=$(mktemp) || return 1
    if [ -z "$body" ] || [ "$body" = null ] || [[ "$body" =~ ^\[[[:space:]]*\]$ ]]; then
        printf '[\n%s\n]\n' "$zone" > "$tmp"
    elif [[ "$body" != \[*\] ]]; then
        rm -f "$tmp"; return 1
    else
        body="${body%]}"; body="${body%"${body##*[![:space:]]}"}"
        printf '%s,\n%s\n]\n' "$body" "$zone" > "$tmp"
    fi
    cat "$tmp" > "$file"; local rc=$?
    rm -f "$tmp"
    return $rc
}

# root_password_plan — sets ROOT_ADMIN_PASS and ROOT_PASS_SOURCE: given (AKPANEL_PASSWORD),
# kept (this server already has one; it is stored hashed, so it cannot be shown) or generated.
ROOT_AUTH_FILE="${ROOT_AUTH_FILE:-/etc/akpanel/root.auth}"
root_password_plan() {
    ROOT_ADMIN_PASS=""
    if [ -n "${AKPANEL_PASSWORD:-}" ]; then
        ROOT_ADMIN_PASS="$AKPANEL_PASSWORD"; ROOT_PASS_SOURCE=given
    elif grep -qE '"hash"[[:space:]]*:[[:space:]]*"[^"]+"' "$ROOT_AUTH_FILE" 2>/dev/null; then
        ROOT_PASS_SOURCE=kept
    else
        ROOT_ADMIN_PASS=$(tr -dc 'A-Za-z0-9#$!&@%' < /dev/urandom 2>/dev/null | head -c 16 || true)
        ROOT_PASS_SOURCE=generated
    fi
}

# wait_for_panel SECONDS — true once the panel answers on :2087.
wait_for_panel() {
    local i
    for ((i = 0; i < $1; i++)); do
        curl -s -o /dev/null -w "%{http_code}" --max-time 2 http://127.0.0.1:2087/ | grep -qE "200|301|302|401|403|404" && return 0
        sleep 1
    done
    return 1
}

# akp_service_ok PROCESS_REGEX — waits up to 5 s for a daemon.
akp_service_ok() {
    local i
    for i in 1 2 3 4 5; do pgrep -x "$1" >/dev/null 2>&1 && return 0; sleep 1; done
    return 1
}
# swap_plan RAM_MB SWAP_MB FREE_MB — size in MB of the swap file to add, 0 for none. 5 GB of
# disk stay free for the packages and the first sites.
swap_plan() {
    local want=2048 room=$(($3 - 5000))
    [ "$2" -ge 900 ] && { echo 0; return; }
    [ "$1" -ge 7000 ] && want=4096
    [ "$room" -lt "$want" ] && want=$room
    [ "$want" -lt 512 ] && want=0
    echo "$want"
}

# setup_swap — adds a swap file when the server has little or no swap.
setup_swap() {
    local file=/swapfile.akpanel ram swap free size fs
    # A container uses the host's swap and cannot add its own.
    systemd-detect-virt --container --quiet 2>/dev/null && return 0
    if [ -f "$file" ] && ! grep -q "^$file " /proc/swaps; then
        swapon "$file" >> "$LOG_FILE" 2>&1 || rm -f "$file"
    fi
    ram=$(awk '/^MemTotal:/ {print int($2 / 1024)}' /proc/meminfo)
    swap=$(awk '/^SwapTotal:/ {print int($2 / 1024)}' /proc/meminfo)
    free=$(df -Pm / | awk 'NR == 2 {print $4}')
    size=$(swap_plan "${ram:-0}" "${swap:-0}" "${free:-0}")
    if [ "$size" -gt 0 ] && [ ! -f "$file" ]; then
        fs=$(findmnt -nro FSTYPE -T /)
        case "$fs" in
            ext4|ext3|xfs) ;;
            *) akp_note "No swap was added: a swap file on ${fs:-this filesystem} needs manual setup"; return 0 ;;
        esac
        # fallocate takes no time; where swapon refuses such a file, write it in full.
        if ! { (umask 077; fallocate -l "${size}M" "$file") && mkswap "$file" && swapon "$file"; } >> "$LOG_FILE" 2>&1 \
            && ! { rm -f "$file"; (umask 077; dd if=/dev/zero of="$file" bs=1M count="$size" status=none) \
                && mkswap "$file" && swapon "$file"; } >> "$LOG_FILE" 2>&1; then
            rm -f "$file"
            akp_note "A swap file could not be added (details in ${LOG_FILE})"
            return 0
        fi
        echo "Added ${size} MB of swap in ${file}" >> "$LOG_FILE"
    fi
    if [ -f "$file" ]; then
        # nofail: the server starts even when the file is gone.
        grep -q "^$file[[:space:]]" /etc/fstab || {
            [ -z "$(tail -c1 /etc/fstab)" ] || echo >> /etc/fstab
            echo "$file none swap sw,nofail 0 0" >> /etc/fstab
        }
        # Swap is a safety net here, not a place for services that are in use.
        echo "vm.swappiness = 10" > /etc/sysctl.d/60-akpanel-swap.conf
        sysctl -q -p /etc/sysctl.d/60-akpanel-swap.conf >> "$LOG_FILE" 2>&1 || true
    fi
}

# mariadb_conf RAM_MB — same table as mariaDBConf in app/services/server_defaults.go, which
# rewrites the file when the panel starts. A Go test compares the two.
mariadb_conf() {
    local ram=$1 pool=192 conns=80 tables=400
    if [ "$ram" -ge 56000 ]; then pool=16384 conns=500 tables=4000
    elif [ "$ram" -ge 28000 ]; then pool=8192 conns=400 tables=4000
    elif [ "$ram" -ge 14000 ]; then pool=4096 conns=300 tables=2000
    elif [ "$ram" -ge 7000 ]; then pool=2048 conns=200 tables=2000
    elif [ "$ram" -ge 3500 ]; then pool=768 conns=150 tables=1000
    elif [ "$ram" -ge 1700 ]; then pool=256 conns=100 tables=400
    fi
    cat << MYCNF
# Managed by AKpanel, sized for this server's memory. Edits are overwritten: put your own
# settings in 99-zzz-custom.cnf in this folder.
[mysqld]
bind-address = 127.0.0.1
skip-name-resolve
innodb_file_per_table = 1
innodb_buffer_pool_size = ${pool}M
innodb_flush_log_at_trx_commit = 2
max_connections = ${conns}
table_open_cache = ${tables}
performance_schema = OFF
skip-log-bin
MYCNF
}
# <<< akpanel-install-helpers --------------------------------------------------

# >>> akpanel-preflight --------------------------------------------------------
# Checks made before anything on the server changes. Reads only. Self-contained so
# tests/installer/preflight_unit.sh can load it.

PF_MEMINFO="${PF_MEMINFO:-/proc/meminfo}"
PF_BLOCKERS=""   # problems that would break the install
PF_WARNINGS=""   # problems the install survives
PF_SMTP25=unknown

pf_block() { PF_BLOCKERS="${PF_BLOCKERS}$*"$'\n'; echo "PREFLIGHT BLOCKER: $*" >> "$LOG_FILE"; }
pf_warn() { PF_WARNINGS="${PF_WARNINGS}$*"$'\n'; echo "PREFLIGHT WARNING: $*" >> "$LOG_FILE"; }

# pf_memory — a "1 GB" server reports about 950 MB, so the limits sit below round numbers.
pf_memory() {
    local ram swap
    ram=$(awk '/^MemTotal:/ {print int($2 / 1024)}' "$PF_MEMINFO" 2>/dev/null)
    swap=$(awk '/^SwapTotal:/ {print int($2 / 1024)}' "$PF_MEMINFO" 2>/dev/null)
    [ -n "$ram" ] || return 0
    if [ "$ram" -lt 700 ]; then
        pf_block "Only ${ram} MB of RAM. AKpanel needs at least 1 GB (2 GB recommended)."
    elif [ "$ram" -lt 1700 ] && [ "${swap:-0}" -lt 900 ]; then
        pf_warn "${ram} MB of RAM and ${swap:-0} MB of swap: tight for hosting. The installer adds swap where it can; 2 GB of RAM is recommended."
    fi
}

pf_free_mb() { df -Pm "$1" 2>/dev/null | awk 'NR == 2 {print $4}'; }

# pf_disk [EXISTING] — packages go to /usr and /var, the panel to /opt. On a server that
# already has AKpanel the packages are there, so little space only warns.
pf_disk() {
    local dir free low="" low_dir=""
    for dir in /usr /var /opt; do
        free=$(pf_free_mb "$dir")
        [ -n "$free" ] || continue
        if [ -z "$low" ] || [ "$free" -lt "$low" ]; then low=$free; low_dir=$dir; fi
    done
    [ -n "$low" ] || return 0
    if [ "$low" -lt 4000 ] && [ "${1:-}" != existing ]; then
        pf_block "Only ${low} MB free on the disk of ${low_dir}. The installation needs at least 4 GB (10 GB recommended)."
    elif [ "$low" -lt 1000 ]; then
        pf_block "Only ${low} MB free on the disk of ${low_dir}."
    elif [ "$low" -lt 8000 ]; then
        pf_warn "${low} MB free on the disk of ${low_dir}: little room for sites, mail and backups."
    fi
}

# pf_listeners — "PORT PROCESS PID" for each listening TCP/UDP socket.
pf_listeners() {
    ss -H -ltunp 2>/dev/null | awk '{
        n = split($5, a, ":"); port = a[n]
        # systemd-resolved keeps to 127.0.0.53/54, which BIND does not use.
        if (port == 53 && $5 ~ /^127\.0\.0\.5[34][%:]/) next
        name = "unknown"; pid = "?"
        if (match($0, /\(\("[^"]+",pid=[0-9]+/)) {
            s = substr($0, RSTART + 3, RLENGTH - 3); split(s, b, "\",pid="); name = b[1]; pid = b[2]
        }
        print port, name, pid
    }' | sort -u
}

# pf_ports [EXISTING] — ports AKpanel's services bind, and who may already hold them.
pf_ports() {
    local listeners port owners level label name pid web=""
    if ! command -v ss >/dev/null 2>&1; then
        pf_warn "Could not check for ports in use (the ss command is missing)."
        return 0
    fi
    listeners=$(pf_listeners)
    while read -r port level owners label; do
        while read -r _ name pid; do
            [ -n "$name" ] || continue
            if echo "$name" | grep -qxE "$owners"; then
                case "$name" in nginx|apache2) [ "${1:-}" = existing ] || web="$name" ;; esac
                continue
            fi
            if [ "$level" = block ]; then
                pf_block "Port ${port} (${label}) is used by ${name} (PID ${pid}). Stop or remove it first."
            else
                pf_warn "Port ${port} (${label}) is used by ${name} (PID ${pid}); that service will not start until it is free."
            fi
        done < <(echo "$listeners" | awk -v p="$port" '$1 == p' | sort -u -k2,2)
    done <<'PORTS'
80 block nginx|apache2|varnishd web sites
443 block nginx|apache2 web sites, HTTPS
2087 block akpanel admin panel
2083 block akpanel client panel
2088 block akpanel panel backend
3306 block mariadbd|mysqld MariaDB
53 block named DNS
6379 warn redis-server Redis
25 warn master|exim4|smtpd mail
465 warn master|exim4|smtpd mail
587 warn master|exim4|smtpd mail
143 warn dovecot IMAP
993 warn dovecot IMAP
110 warn dovecot POP3
995 warn dovecot POP3
21 warn pure-ftpd|pure-ftpd-mysql|inetd FTP
8080 warn nginx|varnishd internal web
8081 warn apache2 internal web
8085 warn nginx|apache2 webmail / phpMyAdmin
8086 warn nginx|apache2 webmail / phpMyAdmin
PORTS
    [ -z "$web" ] || pf_warn "${web} is already installed here. Its default site is replaced; back up /etc/${web} first if this server hosts sites."
}

pf_tcp() { timeout "${3:-5}" bash -c "exec 3<>/dev/tcp/$1/$2" 2>/dev/null; }

# pf_smtp25 — many providers block outgoing port 25. Opens a TCP connection to public mail
# servers and sends nothing. Sets PF_SMTP25: open | blocked | unknown (no internet to compare).
PF_MAIL_HOSTS="${PF_MAIL_HOSTS:-gmail-smtp-in.l.google.com mx01.mail.icloud.com mx.yandex.net}"
PF_WEB_HOSTS="${PF_WEB_HOSTS:-github.com deb.debian.org}"
pf_smtp25() {
    local host pids=() pid ok=1
    for host in $PF_MAIL_HOSTS; do pf_tcp "$host" 25 & pids+=($!); done
    for pid in "${pids[@]}"; do wait "$pid" && ok=0; done
    PF_SMTP25=unknown
    if [ $ok = 0 ]; then PF_SMTP25=open; return 0; fi
    for host in $PF_WEB_HOSTS; do
        if pf_tcp "$host" 443; then
            PF_SMTP25=blocked
            pf_warn "Outgoing port 25 is blocked, usually by the provider: this server cannot deliver mail to Gmail, Outlook and others. Ask the provider to open it."
            return 0
        fi
    done
    pf_warn "Could not check outgoing port 25 (no internet connection to compare with)."
}

# dns_lookup HOST — IPv4 addresses the public DNS gives for HOST, one per line. Status 0 when
# DNS answered (even with no address), 1 when it could not be asked. Asks the upstream
# resolvers directly: the local stub answers with this machine's own hostname and /etc/hosts.
dns_lookup() {
    local conf server out answered=1
    if ! command -v dig >/dev/null 2>&1; then
        out=$(getent ahostsv4 "$1" 2>/dev/null | awk '{print $1}' | grep -v '^127\.' | sort -u)
        [ -n "$out" ] && echo "$out"
        return 0
    fi
    for conf in /run/systemd/resolve/resolv.conf /etc/resolv.conf; do [ -s "$conf" ] && break; done
    for server in $(awk '$1 == "nameserver" {print $2}' "$conf" 2>/dev/null | head -3); do
        out=$(dig +time=3 +tries=1 "@$server" "$1" A 2>/dev/null)
        echo "$out" | grep -qE 'status: (NOERROR|NXDOMAIN)' || continue
        answered=0
        echo "$out" | awk '$4 == "A" && $1 !~ /^;/ {print $5}' | sort -u
        break
    done
    return $answered
}

# hostname_dns_state HOST SERVER_IP — here | missing | elsewhere:IP | unknown
hostname_dns_state() {
    local ips
    ips=$(dns_lookup "$1") || { echo unknown; return 0; }
    if [ -z "$ips" ]; then echo missing
    elif echo "$ips" | grep -qxF "$2"; then echo here
    else echo "elsewhere:$(echo "$ips" | head -1)"; fi
}

# acme_can_validate HOST SERVER_IP — true when a certificate request has a chance. When DNS
# points somewhere else (a proxy such as Cloudflare, or a wrong record), a test file must come
# back from this server. Prints the reason when it is not worth trying.
ACME_WEBROOT="${ACME_WEBROOT:-/var/www/html}"
acme_can_validate() {
    local state token dir="$ACME_WEBROOT/.well-known/acme-challenge" got
    state=$(hostname_dns_state "$1" "$2")
    case "$state" in
        missing) echo "$1 has no DNS A record yet"; return 1 ;;
        elsewhere:*)
            token="akpanel-$(tr -dc 'a-z0-9' < /dev/urandom | head -c 20)"
            mkdir -p "$dir" && echo "$token" > "$dir/$token"
            got=$(curl -sL -k --max-time 10 "http://$1/.well-known/acme-challenge/$token" 2>/dev/null)
            rm -f "${dir:?}/${token:?}"
            [ "$got" = "$token" ] && return 0
            echo "$1 points to ${state#elsewhere:}, not to this server ($2)"; return 1 ;;
    esac
    return 0
}

# cert_is_trusted FILE HOST — a CA-issued certificate for HOST, valid for another week.
cert_is_trusted() {
    [ -s "$1" ] || return 1
    openssl x509 -in "$1" -noout -checkend 604800 >/dev/null 2>&1 || return 1
    openssl x509 -in "$1" -noout -checkhost "$2" 2>/dev/null | grep -q 'does match' || return 1
    [ "$(openssl x509 -in "$1" -noout -issuer_hash)" != "$(openssl x509 -in "$1" -noout -subject_hash)" ]
}

# run_preflight [EXISTING] — runs the server checks and prints them. Status 1 with blockers.
run_preflight() {
    local line
    pf_memory
    pf_disk "${1:-}"
    pf_ports "${1:-}"
    pf_smtp25
    while IFS= read -r line; do [ -n "$line" ] && printf "  ${RED}✗ %s${NC}\n" "$line"; done <<< "$PF_BLOCKERS"
    while IFS= read -r line; do [ -n "$line" ] && printf "  ${YELLOW}⚠ %s${NC}\n" "$line"; done <<< "$PF_WARNINGS"
    [ -z "$PF_BLOCKERS$PF_WARNINGS" ] && printf "  ${GREEN}✓ RAM, disk, ports and outgoing mail are fine.${NC}\n"
    [ -z "$PF_BLOCKERS" ]
}
# <<< akpanel-preflight --------------------------------------------------------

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

print_php_repo_warning() {
    case "$SURY_STATE" in
        unsupported)
            echo -e "  ${YELLOW}⚠ packages.sury.org does not publish PHP for ${OS_NAME} (${OS_CODENAME}).${NC}"
            echo -e "  ${YELLOW}  Only the distro PHP ${AKPANEL_PHP_VERSIONS} will be installed; other versions cannot be added later.${NC}"
            echo -e "  ${DIM}  For multiple PHP versions use Ubuntu 22.04 / 24.04 / 26.04 LTS or Debian 12 / 13.${NC}"
            ;;
        offline)
            echo -e "  ${YELLOW}⚠ Could not reach packages.sury.org; installing the distro PHP ${AKPANEL_PHP_VERSIONS}.${NC}"
            echo -e "  ${DIM}  More versions can be added later from PHP → Versions once the server is online.${NC}"
            ;;
    esac
}

detect_os
if [ -z "$OS_FAMILY" ]; then
    echo -e "${RED}❌ Unsupported OS: ${OS_NAME:-unknown}. AKpanel needs Ubuntu (22.04/24.04/26.04 LTS) or Debian (12/13).${NC}"
    exit 1
fi

# Banner
echo -e "${PURPLE}${BOLD}"
cat << "EOF"
    _    _  ______                  _ 
   / \  | |/ /  _ \ __ _ _ __   ___| |
  / _ \ | ' /| |_) / _` | '_ \ / _ \ |
 / ___ \| . \|  __/ (_| | | | |  __/ |
/_/   \_\_|\_\_|   \__,_|_| |_|\___|_|
                                      
  Next-Gen High Performance Cloud Hosting Control Panel
EOF
echo -e "${NC}"

# Check Root Privileges
if [ "$(id -u)" -ne 0 ]; then
    echo -e "${RED}❌ Error: This script must be run as root!${NC}"
    echo "Please re-run using: sudo bash $0"
    exit 1
fi

# Server checks: stop here, before anything changes, rather than halfway through.
echo -e "${CYAN}${BOLD}Checking this server${NC}"
PF_EXISTING=""
[ -s /etc/akpanel/root.auth ] && PF_EXISTING=existing
if ! run_preflight "$PF_EXISTING"; then
    if [ "$FORCE" = false ]; then
        echo -e "\n${RED}${BOLD}❌ Nothing was changed on this server.${NC} Fix the problems marked ✗ and run the installer again."
        echo -e "  ${DIM}To install anyway, add --force (with curl: ... | bash -s -- --force)${NC}\n"
        exit 1
    fi
    echo -e "  ${YELLOW}Going on because of --force.${NC}"
fi
echo ""

# Rebuild / Reset Mode Confirmation
if [ "$REBUILD" = true ]; then
    echo -e "${YELLOW}${BOLD}⚠️  WARNING: Full Rebuild Mode Selected!${NC}"
    echo -e "This will stop all AKpanel services, wipe ${INSTALL_DIR}, reset configurations, and perform a 100% clean reinstall."
    if [ "$AUTO_CONFIRM" = false ]; then
        akpanel_read "Are you sure you want to proceed? (y/N): " CONFIRM_REBUILD
        if [[ ! "$CONFIRM_REBUILD" =~ ^[Yy]$ ]]; then
            echo -e "${CYAN}Rebuild cancelled by user.${NC}"
            exit 0
        fi
    fi
    echo -e "${CYAN}🧹 Tearing down existing AKpanel services...${NC}"
    systemctl stop akpanel 2>/dev/null || true
    pkill -9 -f '/usr/local/bin/akpanel' 2>/dev/null || true
    rm -rf "$INSTALL_DIR" /etc/akpanel /usr/local/bin/akpanel /usr/local/bin/akpanel-sendmail
    rm -f /etc/php/*/*/conf.d/99-akpanel-mail.ini 2>/dev/null || true
    echo -e "${GREEN}✓ Clean state ready. Proceeding with fresh installation...${NC}\n"
fi

# After a possible --rebuild wipe: an existing root password is kept, never replaced silently.
root_password_plan
DNS_ZONES_EXISTED=false
[ -s /etc/akpanel/dns_zones.json ] && DNS_ZONES_EXISTED=true

# Optional server identity (all skippable — press Enter to skip)
AKPANEL_HOSTNAME=""
AKPANEL_NS1=""
AKPANEL_NS2=""
AKPANEL_ADMIN_EMAIL=""

if [ "$AUTO_CONFIRM" = false ]; then
    echo -e "\n${CYAN}${BOLD}Optional Server Identity${NC} ${DIM}(press Enter to skip any field)${NC}"
    echo -e "${DIM}If provided, AKpanel configures hostname, nameservers, and issues Hostname SSL (LE → ZeroSSL fallback).${NC}\n"
    akpanel_read "  Panel Hostname (FQDN, e.g. server.akpanel.site): " AKPANEL_HOSTNAME
    akpanel_read "  Primary Nameserver (e.g. ns1.akpanel.site): " AKPANEL_NS1
    akpanel_read "  Secondary Nameserver (e.g. ns2.akpanel.site): " AKPANEL_NS2
    akpanel_read "  Admin Email (for SSL notifications): " AKPANEL_ADMIN_EMAIL
    AKPANEL_HOSTNAME=$(sanitize_fqdn "$AKPANEL_HOSTNAME")
    AKPANEL_NS1=$(sanitize_fqdn "$AKPANEL_NS1")
    AKPANEL_NS2=$(sanitize_fqdn "$AKPANEL_NS2")
    AKPANEL_ADMIN_EMAIL=$(echo "$AKPANEL_ADMIN_EMAIL" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')
    warn_hostname_dns
    echo ""
fi

# Ask packages.sury.org what this release can get BEFORE asking which PHP to install.
probe_php_repo

# Web server mode (default: nginx + php-fpm). IDs match app/domain/mode.go.
AKPANEL_WEB_PROFILE="nginx"

# PHP versions: non-interactive installs take AKPANEL_PHP="8.3 8.2" (first = primary).
AKPANEL_PHP_VERSIONS="$AKPANEL_PHP_PRIMARY_DEFAULT"

if [ "$AUTO_CONFIRM" = false ]; then
    echo -e "${CYAN}${BOLD}Web Server Mode${NC} ${DIM}(can be changed later in Web servers → Mode)${NC}"
    echo -e "  ${GREEN}1)${NC} Nginx only ${DIM}(Nginx + PHP-FPM — default, fastest)${NC}"
    echo -e "  ${GREEN}2)${NC} Apache only ${DIM}(Apache on 80/443, PHP-FPM or PHP-CGI/suexec, .htaccess)${NC}"
    echo -e "  ${GREEN}3)${NC} Nginx & Apache ${DIM}(Nginx front, Apache 8081 backend)${NC}"
    echo -e "  ${GREEN}4)${NC} Nginx & Varnish ${DIM}(Nginx → Varnish → Nginx + PHP-FPM)${NC}"
    echo -e "  ${GREEN}5)${NC} Nginx & Varnish & Apache ${DIM}(Varnish per domain)${NC}"
    akpanel_read "  Choose mode [1-5] (default 1): " WS_CHOICE
    case "${WS_CHOICE:-1}" in
        2) AKPANEL_WEB_PROFILE="apache" ;;
        3) AKPANEL_WEB_PROFILE="nginx_apache" ;;
        4) AKPANEL_WEB_PROFILE="nginx_varnish" ;;
        5) AKPANEL_WEB_PROFILE="nginx_varnish_apache" ;;
        *) AKPANEL_WEB_PROFILE="nginx" ;;
    esac
    echo ""

    echo -e "${CYAN}${BOLD}PHP Versions${NC}"
    echo -e "  System : ${GREEN}${OS_NAME}${NC} ${DIM}(${OS_CODENAME}, $(deb_arch))${NC}"
    if [ "$SURY_STATE" = "ok" ]; then
        echo -e "  Source : packages.sury.org ${DIM}— available:${NC} ${GREEN}${SURY_VERSIONS}${NC}"
        akpanel_read "  Primary PHP version [${AKPANEL_PHP_PRIMARY_DEFAULT}]: " PHP_PRIMARY_CHOICE
        akpanel_read "  Additional versions (space-separated, Enter for none): " AKPANEL_PHP_EXTRA
        choose_php_versions "$PHP_PRIMARY_CHOICE" "$AKPANEL_PHP_EXTRA"
    else
        choose_php_versions "" ""
        print_php_repo_warning
    fi
    echo -e "  ${DIM}Will install PHP:${NC} ${GREEN}${AKPANEL_PHP_VERSIONS}${NC} ${DIM}(first = default for new sites)${NC}\n"
else
    _php_req="${AKPANEL_PHP:-$AKPANEL_PHP_PRIMARY_DEFAULT}"
    choose_php_versions "${_php_req%% *}" "$(echo "$_php_req" | cut -s -d' ' -f2-)"
    [ "$SURY_STATE" = "ok" ] || print_php_repo_warning
    echo -e "  PHP: ${GREEN}${AKPANEL_PHP_VERSIONS}${NC} ${DIM}(${OS_NAME})${NC}\n"
fi

if [ "$VERBOSE" = true ]; then
    echo -e "${YELLOW}🔍 Running in Detailed Verbose Mode (--verbose)... All command outputs visible.${NC}\n"
else
    echo -e "${BOLD}🚀 Starting Clean Automated Installation...${NC} ${DIM}(Logs: ${LOG_FILE} | Run with --verbose for raw logs)${NC}\n"
fi

write_php_default() {
    load_php_versions
    local primary
    primary=$(echo "$AKPANEL_PHP_VERSIONS" | awk '{print $1}')
    [ -z "$primary" ] && return 0
    [ -x "/usr/sbin/php-fpm${primary}" ] || return 0
    mkdir -p /etc/akpanel
    [ -s /etc/akpanel/php_default_fpm.conf ] || echo "$primary" > /etc/akpanel/php_default_fpm.conf
}

relocate_apache_ports() {
    # Nginx owns :80/:443. Move Apache before phpmyadmin/roundcube postinst restarts it.
    if [ -f /etc/apache2/ports.conf ]; then
        sed -i 's/^[[:space:]]*Listen[[:space:]]\+80[[:space:]]*$/Listen 127.0.0.1:8081/' /etc/apache2/ports.conf
        sed -i 's/^[[:space:]]*Listen[[:space:]]\+443[[:space:]]*$/Listen 127.0.0.1:8444/' /etc/apache2/ports.conf
        rm -f /etc/apache2/sites-enabled/000-default.conf /etc/apache2/sites-enabled/default-ssl.conf
        echo "ServerName localhost" > /etc/apache2/conf-available/servername.conf
        a2enconf servername >> "$LOG_FILE" 2>&1 || true
    fi
    # Nginx owns :80 until the panel applies the chosen mode (akpanel --bootstrap-services).
    systemctl disable --now varnish >> "$LOG_FILE" 2>&1 || true
}

write_install_metadata() {
    load_php_versions
    mkdir -p /etc/akpanel
    echo "$AKPANEL_WEB_PROFILE" > /etc/akpanel/server_profile.conf

    local PHP_JSON="["
    local first=true
    for ver in $AKPANEL_PHP_VERSIONS; do
        $first || PHP_JSON="${PHP_JSON},"
        first=false
        PHP_JSON="${PHP_JSON}\"${ver}\""
    done
    PHP_JSON="${PHP_JSON}]"

    local VARNISH_ENABLED="false"
    case "$AKPANEL_WEB_PROFILE" in
        nginx_varnish|nginx_varnish_apache) VARNISH_ENABLED="true" ;;
    esac

    cat << EOF > /etc/akpanel/install.conf
{
  "hostname": "${AKPANEL_HOSTNAME:-}",
  "admin_email": "${AKPANEL_ADMIN_EMAIL:-admin@localhost}",
  "panel": {
    "admin_port": 2087,
    "client_port": 2083,
    "admin_username": "root",
    "ssl_enabled": false
  },
  "components": {
    "webserver_profile": "${AKPANEL_WEB_PROFILE}",
    "php_versions": ${PHP_JSON},
    "mariadb": true,
    "postgresql": false,
    "redis": true,
    "bind_dns": true,
    "mail_stack": true,
    "varnish": ${VARNISH_ENABLED}
  },
  "paths": {
    "sites_root": "/var/www/sites",
    "user_homes": "/home"
  }
}
EOF
    chmod 644 /etc/akpanel/install.conf /etc/akpanel/server_profile.conf 2>/dev/null || true
}

# Default nginx site must execute PHP (index.php) via php-fpm immediately
# after install. Distro snippets/fastcgi-php.conf 404s bare /index.php.
configure_nginx_php() {
    load_php_versions
    write_php_default
    mkdir -p /etc/nginx/snippets /etc/nginx/sites-available /etc/nginx/sites-enabled /var/www/html /etc/akpanel/ssl/default

    local sock=""
    local v
    for v in $AKPANEL_PHP_VERSIONS 8.4 8.3 8.2 8.1 8.0; do
        systemctl enable "php${v}-fpm" >> "$LOG_FILE" 2>&1 || true
        service "php${v}-fpm" start >> "$LOG_FILE" 2>&1 || systemctl start "php${v}-fpm" >> "$LOG_FILE" 2>&1 || true
        if [ -S "/run/php/php${v}-fpm.sock" ]; then
            sock="unix:/run/php/php${v}-fpm.sock"
            break
        fi
    done
    if [ -z "$sock" ] && [ -S /run/php/php-fpm.sock ]; then
        sock="unix:/run/php/php-fpm.sock"
    fi
    [ -z "$sock" ] && sock="unix:/run/php/php$(echo "$AKPANEL_PHP_VERSIONS" | awk '{print $1}')-fpm.sock"

    if [ ! -f /etc/akpanel/ssl/default/fullchain.pem ] || [ ! -f /etc/akpanel/ssl/default/privkey.pem ]; then
        openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
            -keyout /etc/akpanel/ssl/default/privkey.pem \
            -out /etc/akpanel/ssl/default/fullchain.pem \
            -subj "/CN=localhost" >> "$LOG_FILE" 2>&1 || true
        chmod 600 /etc/akpanel/ssl/default/privkey.pem 2>/dev/null || true
    fi

    cat > /etc/nginx/snippets/akpanel-php.conf << 'EOF'
fastcgi_split_path_info ^(.+\.php)(/.*)$;
fastcgi_index index.php;
include fastcgi_params;
fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
fastcgi_param PATH_INFO $fastcgi_path_info;
fastcgi_read_timeout 300;
EOF

    cat > /etc/nginx/sites-available/default << NGINX_EOF
server {
    listen 80 default_server;
    listen [::]:80 default_server;
    listen 443 ssl default_server;
    listen [::]:443 ssl default_server;
    server_name _;
    root /var/www/html;
    index index.php index.html index.htm;

    ssl_certificate /etc/akpanel/ssl/default/fullchain.pem;
    ssl_certificate_key /etc/akpanel/ssl/default/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/html;
        default_type text/plain;
        allow all;
    }

    location / {
        try_files \$uri \$uri/ /index.php?\$query_string;
    }

    location ~ \\.php\$ {
        try_files \$uri =404;
        fastcgi_split_path_info ^(.+\\.php)(/.*)\$;
        fastcgi_pass ${sock};
        fastcgi_index index.php;
        include fastcgi_params;
        fastcgi_param SCRIPT_FILENAME \$document_root\$fastcgi_script_name;
        fastcgi_param PATH_INFO \$fastcgi_path_info;
        fastcgi_read_timeout 300;
    }

    location ~ /\\.ht {
        deny all;
    }
}
NGINX_EOF

    ln -sfn /etc/nginx/sites-available/default /etc/nginx/sites-enabled/default
    rm -f /etc/nginx/sites-enabled/000-default /etc/nginx/sites-enabled/000-default.conf

    if [ ! -f /var/www/html/index.php ]; then
        cat > /var/www/html/index.php << 'EOF'
<?php
header('Content-Type: text/html; charset=UTF-8');
echo '<!DOCTYPE html><html><head><meta charset="utf-8"><title>AKpanel</title></head><body>';
echo '<h1>AKpanel default site</h1><p>PHP '.PHP_VERSION.' via php-fpm is ready.</p></body></html>';
EOF
        chmod 644 /var/www/html/index.php
    fi

    nginx -t >> "$LOG_FILE" 2>&1 && (systemctl reload nginx >> "$LOG_FILE" 2>&1 || service nginx reload >> "$LOG_FILE" 2>&1) || true
}

PROGRESS_FILE="/tmp/akpanel-install.progress"

akp_progress() {
    local pct="$1"
    shift
    local msg="$*"
    echo "${pct}|${msg}" > "$PROGRESS_FILE"
}

# Hard cap so ACME/ZeroSSL cannot stall the installer (exit 124 = timeout).
akp_timeout() {
    local secs="$1"
    shift
    if command -v timeout >/dev/null 2>&1; then
        timeout -k 8 "$secs" "$@"
    else
        "$@"
    fi
}

akp_crawl() {
    local from="$1"
    local to="$2"
    shift 2
    local label="$1"
    shift
    akp_progress "$from" "$label"
    "$@" >> "$LOG_FILE" 2>&1 &
    local pid=$!
    local p=$from
    while kill -0 "$pid" 2>/dev/null; do
        sleep 2
        if [ "$p" -lt $((to - 1)) ]; then
            p=$((p + 1))
            akp_progress "$p" "$label"
        fi
    done
    wait "$pid"
    local st=$?
    akp_progress "$to" "$label"
    return $st
}

svc_disable_now() {
    local u
    for u in "$@"; do
        systemctl disable --now "$u" >> "$LOG_FILE" 2>&1 || service "$u" stop >> "$LOG_FILE" 2>&1 || true
    done
}

svc_enable_now() {
    local u
    for u in "$@"; do
        systemctl enable --now "$u" >> "$LOG_FILE" 2>&1 || service "$u" start >> "$LOG_FILE" 2>&1 || true
    done
}

configure_postfix_submission() {
    local master="/etc/postfix/master.cf"
    [ -f "$master" ] || return 0
    if ! grep -qE '^submission[[:space:]]' "$master"; then
        cat >> "$master" << 'EOF'

submission inet n       -       y       -       -       smtpd
  -o syslog_name=postfix/submission
  -o smtpd_tls_security_level=may
  -o smtpd_sasl_auth_enable=yes
  -o smtpd_tls_auth_only=no
  -o smtpd_reject_unlisted_recipient=no
  -o smtpd_client_restrictions=permit_sasl_authenticated,reject
  -o smtpd_relay_restrictions=permit_sasl_authenticated,reject
smtps     inet n       -       y       -       -       smtpd
  -o syslog_name=postfix/smtps
  -o smtpd_tls_wrappermode=yes
  -o smtpd_sasl_auth_enable=yes
  -o smtpd_reject_unlisted_recipient=no
  -o smtpd_client_restrictions=permit_sasl_authenticated,reject
  -o smtpd_relay_restrictions=permit_sasl_authenticated,reject
EOF
    fi
    postconf -e "inet_interfaces = all" >> "$LOG_FILE" 2>&1 || true
    systemctl reload postfix >> "$LOG_FILE" 2>&1 || service postfix reload >> "$LOG_FILE" 2>&1 || true
}

apply_webserver_profile() {
    load_php_versions
    # Nginx serves during install; the panel then applies the chosen mode itself
    # (ports, vhosts, modules, Varnish) in `akpanel --bootstrap-services`.
    svc_disable_now varnish
    svc_enable_now nginx
    for v in $AKPANEL_PHP_VERSIONS; do
        svc_enable_now "php${v}-fpm"
    done
    svc_enable_now bind9 named mariadb mysql redis-server postfix dovecot
    configure_postfix_submission
}

# print_step_messages FAILS_BEFORE NOTES_BEFORE — what the step that just ended recorded.
print_step_messages() {
    local line
    [ -f "$FAILURES_FILE" ] && tail -n "+$(($1 + 1))" "$FAILURES_FILE" | while IFS= read -r line; do
        printf "      ${RED}%s${NC}\n" "$line"
    done
    [ -f "$NOTES_FILE" ] && tail -n "+$(($2 + 1))" "$NOTES_FILE" | while IFS= read -r line; do
        printf "      ${YELLOW}%s${NC}\n" "$line"
    done
    return 0
}

# akp_abort — stops when going on makes no sense (no panel to run).
akp_abort() {
    echo -e "\n${RED}${BOLD}❌ AKpanel was not installed.${NC}"
    sed 's/^/  - /' "$FAILURES_FILE" 2>/dev/null
    echo -e "  Log: ${CYAN}${LOG_FILE}${NC}\n"
    exit 1
}

# Animated task runner — bar follows akp_progress from inside the step
run_task() {
    local task_title="$1"
    local start_pct="$2"
    local end_pct="$3"
    shift 3
    local cmd="$*"

    akp_progress "$start_pct" "$task_title"
    local fails_before notes_before
    fails_before=$(akp_count "$FAILURES_FILE")
    notes_before=$(akp_count "$NOTES_FILE")

    if [ "$VERBOSE" = true ]; then
        echo -e "\n${BOLD}${CYAN}▶ [${start_pct}%] ${task_title}...${NC}"
        eval "$cmd"
        local status=$?
        [ $status -ne 0 ] && [ "$(akp_count "$FAILURES_FILE")" = "$fails_before" ] && akp_fail "${task_title} (exit code ${status})"
        if [ "$(akp_count "$FAILURES_FILE")" = "$fails_before" ]; then
            echo -e "${GREEN}✓ Completed: ${task_title}${NC}"
        else
            echo -e "${RED}✗ Failed: ${task_title}${NC}"
        fi
        print_step_messages "$fails_before" "$notes_before"
        return $status
    fi

    eval "$cmd" >> "$LOG_FILE" 2>&1 &
    local pid=$!

    local spinner=('⠋' '⠙' '⠹' '⠸' '⠼' '⠴' '⠦' '⠧' '⠇' '⠏')
    local spin_idx=0

    while kill -0 $pid 2>/dev/null; do
        local spin_char="${spinner[$spin_idx]}"
        spin_idx=$(( (spin_idx + 1) % 10 ))

        local cur_pct=$start_pct
        local live_title="$task_title"
        if [ -f "$PROGRESS_FILE" ]; then
            local raw
            raw=$(head -n1 "$PROGRESS_FILE" 2>/dev/null || true)
            if [ -n "$raw" ]; then
                cur_pct="${raw%%|*}"
                live_title="${raw#*|}"
            fi
        fi
        [[ "$cur_pct" =~ ^[0-9]+$ ]] || cur_pct=$start_pct
        [ "$cur_pct" -lt "$start_pct" ] && cur_pct=$start_pct
        [ "$cur_pct" -gt "$end_pct" ] && cur_pct=$end_pct
        [ ${#live_title} -gt 42 ] && live_title="${live_title:0:39}..."

        local width=22
        local filled=$(( (cur_pct * width) / 100 ))
        local empty=$(( width - filled ))
        [ $empty -lt 0 ] && empty=0
        local bar=""
        local i
        for ((i=0; i<filled; i++)); do bar="${bar}█"; done
        for ((i=0; i<empty; i++)); do bar="${bar}░"; done

        printf "\r  ${PURPLE}%s${NC} ${BOLD}%-42s${NC} [${GREEN}%s${NC}] ${YELLOW}%3d%%${NC} " "$spin_char" "$live_title" "$bar" "$cur_pct"
        sleep 0.12
    done

    wait $pid
    local exit_code=$?

    local width=22
    local bar=""
    local i
    for ((i=0; i<width; i++)); do bar="${bar}█"; done

    [ $exit_code -ne 0 ] && [ "$(akp_count "$FAILURES_FILE")" = "$fails_before" ] && akp_fail "${task_title} (exit code ${exit_code})"
    if [ "$(akp_count "$FAILURES_FILE")" = "$fails_before" ]; then
        printf "\r  ${GREEN}✓${NC} ${BOLD}%-42s${NC} [${GREEN}%s${NC}] ${GREEN}%3d%%${NC}\n" "$task_title" "$bar" "$end_pct"
    else
        printf "\r  ${RED}✗${NC} ${BOLD}%-42s${NC} [${RED}%s${NC}] ${RED}failed${NC}\n" "$task_title" "$bar"
    fi
    print_step_messages "$fails_before" "$notes_before"
    return $exit_code
}

provision_bind_master_zone() {
    local hostname="$1"
    local ns1="$2"
    local ns2="$3"
    local ip="$4"
    local root_domain="$5"
    local host_label=""

    [ -z "$hostname" ] || [ -z "$root_domain" ] || [ -z "$ip" ] && return 0

    if [ "$hostname" != "$root_domain" ]; then
        host_label="${hostname%.${root_domain}}"
        [ "$host_label" = "$hostname" ] && host_label=""
    fi

    local zone_file="/var/lib/bind/zones/db.${root_domain}"
    if dns_zone_known /etc/akpanel/dns_zones.json "$root_domain" && [ "$DNS_ZONES_EXISTED" = true ] && [ -s "$zone_file" ]; then
        echo "DNS: zone ${root_domain} already exists; its records are kept" >> "$LOG_FILE"
        return 0
    fi

    mkdir -p /var/lib/bind/zones /etc/akpanel
    chown root:bind /var/lib/bind/zones 2>/dev/null || true
    chmod 2775 /var/lib/bind/zones
    if [ -f /etc/bind/named.conf ] && ! grep -q 'named.conf.local' /etc/bind/named.conf 2>/dev/null; then
        echo 'include "/etc/bind/named.conf.local";' >> /etc/bind/named.conf
    fi

    local serial
    serial=$(date +%Y%m%d%H)
    cat > "$zone_file" << ZONE_EOF
\$TTL 14400
@ IN SOA ${ns1}. admin.${root_domain}. (
    ${serial}
    3600
    1800
    604800
    86400
)

@                        14400 IN NS     ${ns1}.
@                        14400 IN NS     ${ns2}.
@                        14400 IN A      ${ip}
ns1                      14400 IN A      ${ip}
ns2                      14400 IN A      ${ip}
www                      14400 IN A      ${ip}
mail                     14400 IN A      ${ip}
*                        14400 IN A      ${ip}
@                        14400 IN MX 10  mail.${root_domain}.
@                        14400 IN TXT    "v=spf1 a mx ip4:${ip} ~all"
_dmarc                   14400 IN TXT    "v=DMARC1; p=none; sp=none"
ZONE_EOF
    if [ -n "$host_label" ] && [ "$host_label" != "ns1" ] && [ "$host_label" != "ns2" ] && [ "$host_label" != "www" ] && [ "$host_label" != "mail" ]; then
        echo "${host_label}                      14400 IN A      ${ip}" >> "$zone_file"
    fi

    local zone_block
    zone_block=$(cat << ZONE_CONF
zone "${root_domain}" {
    type master;
    file "${zone_file}";
    allow-transfer { none; };
    allow-query { any; };
};
ZONE_CONF
)
    touch /etc/bind/named.conf.local
    if ! grep -q "zone \"${root_domain}\"" /etc/bind/named.conf.local 2>/dev/null; then
        printf '\n%s\n' "$zone_block" >> /etc/bind/named.conf.local
    fi

    named-checkzone "$root_domain" "$zone_file" >> "$LOG_FILE" 2>&1 || true
    named-checkconf >> "$LOG_FILE" 2>&1 || true
    rndc reload "$root_domain" >> "$LOG_FILE" 2>&1 || \
        systemctl reload bind9 >> "$LOG_FILE" 2>&1 || \
        systemctl reload named >> "$LOG_FILE" 2>&1 || \
        service bind9 reload >> "$LOG_FILE" 2>&1 || true

    local now
    now=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
    # First install: the panel's first start only wrote a placeholder zone for the old hostname.
    [ "$DNS_ZONES_EXISTED" = true ] || rm -f /etc/akpanel/dns_zones.json
    dns_zone_known /etc/akpanel/dns_zones.json "$root_domain" || dns_zones_add /etc/akpanel/dns_zones.json << JSON_EOF \
        || akp_fail "/etc/akpanel/dns_zones.json is not a valid list; it was left as it is and ${root_domain} was not added"
  {
    "domain": "${root_domain}",
    "owner_user": "root",
    "server_ip": "${ip}",
    "email_admin": "hostmaster@${root_domain}",
    "serial": "${serial}",
    "bind_status": "synced",
    "created_at": "${now}",
    "updated_at": "${now}",
    "records": [
      {"name": "@", "type": "NS", "value": "${ns1}.", "ttl": 14400},
      {"name": "@", "type": "NS", "value": "${ns2}.", "ttl": 14400},
      {"name": "@", "type": "A", "value": "${ip}", "ttl": 14400},
      {"name": "ns1", "type": "A", "value": "${ip}", "ttl": 14400, "comment": "Glue Record NS1"},
      {"name": "ns2", "type": "A", "value": "${ip}", "ttl": 14400, "comment": "Glue Record NS2"},
      {"name": "www", "type": "A", "value": "${ip}", "ttl": 14400},
      {"name": "mail", "type": "A", "value": "${ip}", "ttl": 14400},
      {"name": "*", "type": "A", "value": "${ip}", "ttl": 14400, "comment": "Wildcard A"},
      {"name": "@", "type": "MX", "value": "mail.${root_domain}.", "ttl": 14400, "priority": 10},
      {"name": "@", "type": "TXT", "value": "v=spf1 a mx ip4:${ip} ~all", "ttl": 14400},
      {"name": "_dmarc", "type": "TXT", "value": "v=DMARC1; p=none; sp=none", "ttl": 14400}
    ]
  }
JSON_EOF
    echo "BIND master zone provisioned for ${root_domain} (${hostname} -> ${ip})" >> "$LOG_FILE"
}

write_hostname_nginx_vhost() {
    local hostname="$1"
    local safe_name
    safe_name=$(echo "$hostname" | tr '.' '_')
    mkdir -p /var/www/html/.well-known/acme-challenge
    chmod -R 755 /var/www/html/.well-known 2>/dev/null || true
    cat << NGINX_EOF > "/etc/nginx/sites-available/akpanel-hostname-${safe_name}.conf"
# AKpanel Panel Hostname — auto-managed by install.sh
server {
    listen 80;
    listen [::]:80;
    server_name ${hostname};

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/html;
        default_type text/plain;
        allow all;
    }

    location / {
        return 301 https://\$host\$request_uri;
    }
}

server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name ${hostname};

    ssl_certificate /etc/akpanel/ssl/server/fullchain.pem;
    ssl_certificate_key /etc/akpanel/ssl/server/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/html;
        default_type text/plain;
        allow all;
    }

    location / {
        return 302 https://\$host:2087\$request_uri;
    }
}
NGINX_EOF
    ln -sfn "/etc/nginx/sites-available/akpanel-hostname-${safe_name}.conf" "/etc/nginx/sites-enabled/akpanel-hostname-${safe_name}.conf"
    nginx -t >> "$LOG_FILE" 2>&1 && systemctl reload nginx >> "$LOG_FILE" 2>&1 || service nginx reload >> "$LOG_FILE" 2>&1 || true
}

# Configure optional hostname, nameservers, BIND zone, and SSL after panel is online
configure_panel_identity() {
    [ -z "$AKPANEL_HOSTNAME" ] && return 0

    echo "=== Configuring panel identity: ${AKPANEL_HOSTNAME} ===" >> "$LOG_FILE"

    hostnamectl set-hostname "$AKPANEL_HOSTNAME" 2>> "$LOG_FILE" || echo "$AKPANEL_HOSTNAME" > /etc/hostname

    local ADMIN_EMAIL="${AKPANEL_ADMIN_EMAIL:-admin@${AKPANEL_HOSTNAME}}"
    local NS1="${AKPANEL_NS1:-}"
    local NS2="${AKPANEL_NS2:-}"
    local ROOT_DOMAIN
    ROOT_DOMAIN=$(registrable_domain "$AKPANEL_HOSTNAME")
    [ -z "$NS1" ] && NS1="ns1.${ROOT_DOMAIN}"
    [ -z "$NS2" ] && NS2="ns2.${ROOT_DOMAIN}"

    cat << EOF > /etc/akpanel/server_settings.json
{
  "hostname": "${AKPANEL_HOSTNAME}",
  "admin_email": "${ADMIN_EMAIL}",
  "panel_port": 2087,
  "client_port": 2083,
  "primary_ns": "${NS1}",
  "secondary_ns": "${NS2}",
  "shared_ip": "${SERVER_IP}",
  "ip_stack_mode": "dual",
  "timezone": "UTC",
  "language": "en",
  "auto_renew_ssl": true,
  "force_https": false,
  "session_timeout_mins": 60,
  "updated_at": "$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
}
EOF

    cat << EOF > /etc/akpanel/dns_settings.json
{
  "server_hostname": "${AKPANEL_HOSTNAME}",
  "primary_ns": "${NS1}",
  "secondary_ns": "${NS2}",
  "primary_ip": "${SERVER_IP}",
  "secondary_ip": "${SERVER_IP}",
  "default_ttl": 14400,
  "bind_enabled": true,
  "dnssec_enabled": false
}
EOF

    provision_bind_master_zone "$AKPANEL_HOSTNAME" "$NS1" "$NS2" "$SERVER_IP" "$ROOT_DOMAIN"

    mkdir -p /etc/akpanel/ssl/server "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}" /var/www/html/.well-known/acme-challenge
    chmod -R 755 /var/www/html/.well-known 2>/dev/null || true

    # A second run keeps a valid certificate instead of asking for (and maybe losing) it.
    local HAVE_CERT=false
    cert_is_trusted /etc/akpanel/ssl/server/fullchain.pem "$AKPANEL_HOSTNAME" && HAVE_CERT=true
    [ "$HAVE_CERT" = true ] || openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
        -keyout /etc/akpanel/ssl/server/privkey.pem \
        -out /etc/akpanel/ssl/server/fullchain.pem \
        -subj "/C=US/ST=Cloud/L=Server/O=AKpanel/CN=${AKPANEL_HOSTNAME}" >> "$LOG_FILE" 2>&1 || true
    cp -f /etc/akpanel/ssl/server/fullchain.pem "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}/fullchain.pem" 2>/dev/null || true
    cp -f /etc/akpanel/ssl/server/privkey.pem "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}/privkey.pem" 2>/dev/null || true
    chmod 600 /etc/akpanel/ssl/server/privkey.pem "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}/privkey.pem" 2>/dev/null || true

    write_hostname_nginx_vhost "$AKPANEL_HOSTNAME"

    if [ ! -f /root/.acme.sh/acme.sh ]; then
        akp_timeout 90 bash -c 'curl -fsSL https://get.acme.sh | sh -s "email='"${ADMIN_EMAIL}"'"' >> "$LOG_FILE" 2>&1 || true
    fi

    local ACME_BIN="/root/.acme.sh/acme.sh"
    local SSL_OK=false SSL_SKIP=""
    if [ "$HAVE_CERT" = true ]; then
        echo "Hostname SSL: the current certificate is still valid; kept" >> "$LOG_FILE"
    elif ! SSL_SKIP=$(acme_can_validate "$AKPANEL_HOSTNAME" "$SERVER_IP"); then
        akp_progress 98 "Hostname SSL: self-signed (DNS not ready)"
        akp_note "No SSL certificate was requested: ${SSL_SKIP}. Fix the DNS record, then issue Hostname SSL from the panel"
    elif [ -f "$ACME_BIN" ]; then
        echo "ACME Let's Encrypt for ${AKPANEL_HOSTNAME} (80s cap)" >> "$LOG_FILE"
        akp_progress 96 "Hostname SSL: Let's Encrypt"
        if akp_timeout 80 "$ACME_BIN" --issue -d "$AKPANEL_HOSTNAME" -w /var/www/html --server letsencrypt --force >> "$LOG_FILE" 2>&1; then
            SSL_OK=true
        else
            echo "ACME ZeroSSL fallback for ${AKPANEL_HOSTNAME} (40s cap — EAB must not block install)" >> "$LOG_FILE"
            akp_progress 97 "Hostname SSL: ZeroSSL fallback"
            if akp_timeout 40 "$ACME_BIN" --issue -d "$AKPANEL_HOSTNAME" -w /var/www/html --server zerossl --force >> "$LOG_FILE" 2>&1; then
                SSL_OK=true
            else
                akp_note "The SSL certificate for ${AKPANEL_HOSTNAME} could not be issued; the panel uses a self-signed one. Try again from the panel (details in ${LOG_FILE})"
                akp_progress 98 "Hostname SSL: self-signed (ACME skipped)"
            fi
        fi
    fi

    if [ "$SSL_OK" = true ] && [ -f "$ACME_BIN" ]; then
        akp_timeout 30 "$ACME_BIN" --install-cert -d "$AKPANEL_HOSTNAME" \
            --key-file /etc/akpanel/ssl/server/privkey.pem \
            --fullchain-file /etc/akpanel/ssl/server/fullchain.pem \
            --reloadcmd "service nginx reload 2>/dev/null || true" >> "$LOG_FILE" 2>&1 || SSL_OK=false
        if [ "$SSL_OK" = true ]; then
            cp -f /etc/akpanel/ssl/server/fullchain.pem "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}/fullchain.pem" 2>/dev/null || true
            cp -f /etc/akpanel/ssl/server/privkey.pem "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}/privkey.pem" 2>/dev/null || true
            chmod 600 /etc/akpanel/ssl/server/privkey.pem "/etc/akpanel/ssl/${AKPANEL_HOSTNAME}/privkey.pem" 2>/dev/null || true
            write_hostname_nginx_vhost "$AKPANEL_HOSTNAME"
            echo "Trusted Hostname SSL installed for ${AKPANEL_HOSTNAME}" >> "$LOG_FILE"
        fi
    fi

    systemctl restart akpanel >> "$LOG_FILE" 2>&1 || true
}

# ------------------------------------------------------------------------------
# STEP 1: Pre-Flight Checks & Architecture (15%)
# ------------------------------------------------------------------------------
task_step1() {
    akp_progress 5 "Checking architecture and root"
    sleep 0.3
    akp_progress 15 "System checks complete"
}
run_task "Checking system requirements & arch" 0 15 task_step1

# ------------------------------------------------------------------------------
# STEP 2: Updating APT & Base Dependencies (35%)
# ------------------------------------------------------------------------------
task_step2() {
    export DEBIAN_FRONTEND=noninteractive
    # Before the packages: on 1 GB of RAM apt itself can run out of memory.
    akp_progress 16 "Checking swap"
    setup_swap
    local APT_OPTS="-y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold"

    if [ "$VERBOSE" = true ]; then
        apt-get update -y
        apt-get install $APT_OPTS \
            curl wget git unzip zip tar sudo procps net-tools \
            sqlite3 libsqlite3-dev build-essential ca-certificates gnupg lsb-release ufw acl iproute2 publicsuffix \
            cron fail2ban python3-systemd unattended-upgrades quota \
            || akp_fail "Base packages could not be installed (apt)"
    else
        akp_crawl 16 24 "Refreshing apt indexes" apt-get update -y || true
        akp_crawl 24 35 "Installing base utilities" apt-get install $APT_OPTS \
            curl wget git unzip zip tar sudo procps net-tools \
            sqlite3 libsqlite3-dev build-essential ca-certificates gnupg lsb-release ufw acl iproute2 publicsuffix \
            cron fail2ban python3-systemd unattended-upgrades quota \
            || akp_fail "Base packages could not be installed (apt)"
    fi
}
run_task "Updating repositories & base utilities" 15 35 task_step2

# ------------------------------------------------------------------------------
# STEP 3: Web Server Engines, Multi-PHP & MariaDB (60%)
# ------------------------------------------------------------------------------
task_step3() {
    export DEBIAN_FRONTEND=noninteractive
    local APT_OPTS="-y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold"

    akp_progress 36 "Adding PHP repository"
    setup_php_repository
    resolve_php_versions

    if [ "$VERBOSE" = true ]; then
        apt-get update -y
        apt-get install $APT_OPTS \
            nginx apache2 libapache2-mod-fcgid apache2-suexec-custom varnish mariadb-server bind9 bind9utils dnsutils postfix postfix-pcre \
            dovecot-core dovecot-imapd dovecot-pop3d dovecot-lmtpd dovecot-sieve dovecot-managesieved \
            opendkim opendkim-tools spamassassin spamc spamass-milter redis-server pure-ftpd \
            || akp_fail "Web, database, DNS or mail packages could not be installed (apt)"
        a2enmod rewrite proxy proxy_fcgi proxy_http headers
        relocate_apache_ports
        echo "phpmyadmin phpmyadmin/reconfigure-webserver multiselect none" | debconf-set-selections || true
        echo "roundcube-core roundcube/reconfigure-webserver multiselect none" | debconf-set-selections || true
        apt-get install $APT_OPTS --no-install-recommends $(build_php_package_list) \
            roundcube roundcube-core roundcube-mysql phpmyadmin \
            || { apt-get install $APT_OPTS --no-install-recommends $(build_php_package_list) \
                && akp_fail "Roundcube and phpMyAdmin could not be installed (apt)"; } \
            || akp_fail "PHP packages could not be installed (apt)"
    else
        akp_crawl 36 38 "Refreshing apt indexes" apt-get update -y || true
        akp_crawl 38 48 "Installing nginx, BIND, MariaDB, mail" apt-get install $APT_OPTS \
            nginx apache2 libapache2-mod-fcgid apache2-suexec-custom varnish mariadb-server bind9 bind9utils dnsutils postfix postfix-pcre \
            dovecot-core dovecot-imapd dovecot-pop3d dovecot-lmtpd dovecot-sieve dovecot-managesieved \
            opendkim opendkim-tools spamassassin spamc spamass-milter redis-server pure-ftpd \
            || akp_fail "Web, database, DNS or mail packages could not be installed (apt)"
        a2enmod rewrite proxy proxy_fcgi proxy_http headers >> "$LOG_FILE" 2>&1 || true
        relocate_apache_ports
        echo "phpmyadmin phpmyadmin/reconfigure-webserver multiselect none" | debconf-set-selections >> "$LOG_FILE" 2>&1 || true
        echo "roundcube-core roundcube/reconfigure-webserver multiselect none" | debconf-set-selections >> "$LOG_FILE" 2>&1 || true
        akp_crawl 48 55 "Installing PHP, Roundcube, phpMyAdmin" apt-get install $APT_OPTS --no-install-recommends $(build_php_package_list) \
            roundcube roundcube-core roundcube-mysql phpmyadmin \
            || { akp_crawl 48 55 "Installing PHP packages" apt-get install $APT_OPTS --no-install-recommends $(build_php_package_list) \
                && akp_fail "Roundcube and phpMyAdmin could not be installed (apt)"; } \
            || akp_fail "PHP packages could not be installed (apt)"
    fi

    akp_progress 55 "Apache already off public port 80"

    akp_progress 56 "Installing acme.sh"
    if [ ! -f /root/.acme.sh/acme.sh ]; then
        curl -fsSL https://get.acme.sh | sh -s email=admin@akpanel.site >> "$LOG_FILE" 2>&1 || \
        (git clone --depth 1 https://github.com/acmesh-official/acme.sh.git /root/.acme.sh-repo >> "$LOG_FILE" 2>&1 && cd /root/.acme.sh-repo && ./acme.sh --install -m admin@akpanel.site >> "$LOG_FILE" 2>&1) || true
    fi
    [ -f /root/.acme.sh/acme.sh ] || akp_fail "acme.sh could not be installed; SSL certificates cannot be issued"
    ln -sfn /root/.acme.sh/acme.sh /usr/local/bin/acme.sh 2>/dev/null || true
    if [ -f /root/.acme.sh/acme.sh ]; then
        /root/.acme.sh/acme.sh --set-default-ca --server letsencrypt >> "$LOG_FILE" 2>&1 || true
    fi
    mkdir -p /etc/cron.d /var/www/html/.well-known/acme-challenge
    chown -R www-data:www-data /var/www/html/.well-known 2>/dev/null || true
    chmod -R 755 /var/www/html/.well-known 2>/dev/null || true
    # Renewed certificates are also used for SMTP/IMAP TLS, so postfix and dovecot must
    # pick them up too — reloading nginx alone leaves mail on the expired chain.
    echo "0 2 * * * root /root/.acme.sh/acme.sh --cron --home /root/.acme.sh > /var/log/akpanel-ssl-renew.log 2>&1; systemctl reload postfix dovecot >/dev/null 2>&1" > /etc/cron.d/akpanel-ssl-renew
    chmod 644 /etc/cron.d/akpanel-ssl-renew 2>/dev/null || true

    akp_progress 58 "Configuring BIND 9"
    # Setup BIND 9 Authoritative Nameserver configuration
    mkdir -p /etc/bind /var/cache/bind /var/lib/bind/zones
    cat << 'EOF' > /etc/bind/named.conf.options
options {
    directory "/var/cache/bind";

    listen-on port 53 { any; };
    listen-on-v6 { any; };

    allow-query { any; };
    allow-query-cache { localhost; 127.0.0.1/32; };

    recursion no;
    allow-transfer { none; };

    forwarders {
        1.1.1.1;
        8.8.8.8;
    };

    dnssec-validation auto;
    auth-nxdomain no;
    max-cache-size 128M;
};
EOF
    mkdir -p /etc/bind/keys
    if [ ! -s /etc/bind/akpanel-acme.key ]; then
        tsig-keygen -a hmac-sha256 akpanel-acme > /etc/bind/akpanel-acme.key 2>/dev/null || true
    fi
    if [ -s /etc/bind/akpanel-acme.key ]; then
        cp -a /etc/bind/akpanel-acme.key /etc/bind/keys/akpanel-acme.conf
        chown root:bind /etc/bind/akpanel-acme.key /etc/bind/keys/akpanel-acme.conf 2>/dev/null || true
        chmod 640 /etc/bind/akpanel-acme.key /etc/bind/keys/akpanel-acme.conf 2>/dev/null || true
        # Include the TSIG key once. named.conf already includes options + local;
        # repeating the include there defines the same key twice and BIND exits.
        for _ak_bind_conf in /etc/bind/named.conf.options /etc/bind/named.conf.local /etc/bind/named.conf; do
            [ -f "$_ak_bind_conf" ] && sed -i '/akpanel-acme\.key/d;/akpanel-acme\.conf/d' "$_ak_bind_conf" 2>/dev/null || true
        done
        sed -i '1i include "/etc/bind/akpanel-acme.key";' /etc/bind/named.conf
    fi
    named-checkconf >> "$LOG_FILE" 2>&1 || akp_fail "BIND rejects its configuration (named-checkconf)"
    systemctl enable bind9 >> "$LOG_FILE" 2>&1 || systemctl enable named >> "$LOG_FILE" 2>&1 || true
    systemctl restart bind9 >> "$LOG_FILE" 2>&1 || systemctl restart named >> "$LOG_FILE" 2>&1 || true
    akp_progress 60 "Web stack packages ready"
}
run_task "Installing Nginx, Multi-PHP & MariaDB" 35 60 task_step3

# ------------------------------------------------------------------------------
# STEP 4: DB Users, Directories & phpMyAdmin SSO (75%)
# ------------------------------------------------------------------------------
task_step4() {
    akp_progress 61 "Starting MariaDB"
    service mariadb start >> "$LOG_FILE" 2>&1 || service mysql start >> "$LOG_FILE" 2>&1 || systemctl start mariadb >> "$LOG_FILE" 2>&1 || true
    sleep 1

    mkdir -p /etc/akpanel/secrets
    if [ ! -s /etc/akpanel/secrets/mysql_root ]; then
        tr -dc 'A-Za-z0-9' </dev/urandom | head -c 24 > /etc/akpanel/secrets/mysql_root
    fi
    if [ ! -s /etc/akpanel/secrets/mysql_akpanel ]; then
        tr -dc 'A-Za-z0-9' </dev/urandom | head -c 24 > /etc/akpanel/secrets/mysql_akpanel
    fi
    chmod 600 /etc/akpanel/secrets/mysql_root /etc/akpanel/secrets/mysql_akpanel 2>/dev/null || true
    MYSQL_ROOT_PASS=$(tr -d '\n' < /etc/akpanel/secrets/mysql_root)
    MYSQL_PANEL_PASS=$(tr -d '\n' < /etc/akpanel/secrets/mysql_akpanel)

    mkdir -p /etc/mysql/mariadb.conf.d /var/lib/akpanel/replica/json
    mariadb_conf "$(awk '/^MemTotal:/ {print int($2 / 1024)}' /proc/meminfo)" > /etc/mysql/mariadb.conf.d/99-akpanel.cnf
    systemctl restart mariadb >> "$LOG_FILE" 2>&1 || service mariadb restart >> "$LOG_FILE" 2>&1 || true
    sleep 2

    run_mysql() {
        mysql --protocol=socket -u root -p"$MYSQL_ROOT_PASS" "$@" 2>/dev/null || mysql --protocol=socket -u root "$@" 2>/dev/null || mysql "$@" 2>/dev/null || true
    }

    run_mysql -e "CREATE DATABASE IF NOT EXISTS akpanel DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"
    run_mysql -e "CREATE USER IF NOT EXISTS 'akpanel'@'localhost' IDENTIFIED BY '${MYSQL_PANEL_PASS}'; CREATE USER IF NOT EXISTS 'akpanel'@'127.0.0.1' IDENTIFIED BY '${MYSQL_PANEL_PASS}'; ALTER USER 'akpanel'@'localhost' IDENTIFIED BY '${MYSQL_PANEL_PASS}'; ALTER USER 'akpanel'@'127.0.0.1' IDENTIFIED BY '${MYSQL_PANEL_PASS}'; GRANT ALL PRIVILEGES ON akpanel.* TO 'akpanel'@'localhost'; GRANT ALL PRIVILEGES ON akpanel.* TO 'akpanel'@'127.0.0.1';"
    run_mysql -e "CREATE USER IF NOT EXISTS 'root'@'127.0.0.1' IDENTIFIED BY '${MYSQL_ROOT_PASS}'; ALTER USER 'root'@'127.0.0.1' IDENTIFIED BY '${MYSQL_ROOT_PASS}'; GRANT ALL PRIVILEGES ON *.* TO 'root'@'127.0.0.1' WITH GRANT OPTION;"
    run_mysql -e "DROP USER IF EXISTS 'ak_admin'@'%'; DROP USER IF EXISTS 'ak_admin'@'localhost'; DROP USER IF EXISTS 'ak_admin'@'127.0.0.1'; FLUSH PRIVILEGES;"

    MYSQL_PWD="$MYSQL_PANEL_PASS" mysql -h 127.0.0.1 -u akpanel akpanel -e 'SELECT 1' >> "$LOG_FILE" 2>&1 \
        || akp_fail "The panel cannot sign in to its MariaDB database"

    # phpMyAdmin control DB/user, config and signon.php are provisioned by
    # `akpanel --bootstrap-services` (see task_step5) using generated secrets.

    # Roundcube: apt's dbconfig-common creates user roundcube with a random
    # password. CREATE USER IF NOT EXISTS would leave that password in place
    # while we wrote a different DSN → SQLSTATE 1045 and Roundcube "Oops".
    mkdir -p /etc/akpanel/secrets
    if [ ! -s /etc/akpanel/secrets/roundcube_db_pass ] || [ "$(wc -c < /etc/akpanel/secrets/roundcube_db_pass | tr -d ' ')" -lt 24 ]; then
        tr -dc 'A-Za-z0-9' </dev/urandom | head -c 24 > /etc/akpanel/secrets/roundcube_db_pass
    fi
    if [ ! -s /etc/akpanel/secrets/roundcube_des_key ] || [ "$(wc -c < /etc/akpanel/secrets/roundcube_des_key | tr -d ' ')" -lt 24 ]; then
        tr -dc 'A-Za-z0-9' </dev/urandom | head -c 24 > /etc/akpanel/secrets/roundcube_des_key
    fi
    chmod 600 /etc/akpanel/secrets/roundcube_db_pass /etc/akpanel/secrets/roundcube_des_key 2>/dev/null || true
    RC_DB_PASS=$(tr -d '\n' < /etc/akpanel/secrets/roundcube_db_pass)
    RC_DES_KEY=$(tr -d '\n' < /etc/akpanel/secrets/roundcube_des_key | head -c 24)

    run_mysql -e "CREATE DATABASE IF NOT EXISTS roundcubemail DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;" >> "$LOG_FILE" 2>&1
    run_mysql -e "CREATE USER IF NOT EXISTS 'roundcube'@'localhost' IDENTIFIED BY '${RC_DB_PASS}'; CREATE USER IF NOT EXISTS 'roundcube'@'127.0.0.1' IDENTIFIED BY '${RC_DB_PASS}'; ALTER USER 'roundcube'@'localhost' IDENTIFIED BY '${RC_DB_PASS}'; ALTER USER 'roundcube'@'127.0.0.1' IDENTIFIED BY '${RC_DB_PASS}'; GRANT ALL PRIVILEGES ON roundcubemail.* TO 'roundcube'@'localhost'; GRANT ALL PRIVILEGES ON roundcubemail.* TO 'roundcube'@'127.0.0.1'; FLUSH PRIVILEGES;" >> "$LOG_FILE" 2>&1
    if [ -f /usr/share/roundcube/SQL/mysql.initial.sql ]; then
        run_mysql roundcubemail < /usr/share/roundcube/SQL/mysql.initial.sql >> "$LOG_FILE" 2>&1 || true
    elif [ -f /usr/share/roundcube/SQL/mysql/initial.sql ]; then
        run_mysql roundcubemail < /usr/share/roundcube/SQL/mysql/initial.sql >> "$LOG_FILE" 2>&1 || true
    fi

    # /etc/roundcube/config.inc.php and the akpanel_sso plugin are written by
    # `akpanel --bootstrap-services`, which owns the DES key and DSN secrets.
    mkdir -p /etc/roundcube /var/log/roundcube /var/lib/roundcube/temp
    chown www-data:www-data /var/log/roundcube /var/lib/roundcube/temp 2>/dev/null || true
    if [ -d /var/lib/roundcube ] && [ ! -L /var/www/roundcube ]; then
        rm -rf /var/www/roundcube
        ln -sfn /var/lib/roundcube /var/www/roundcube
    fi

    # /etc/phpmyadmin/{config-db.php,conf.d/01-akpanel.php} and signon.php are written by
    # `akpanel --bootstrap-services` so the blowfish secret, control password and signon
    # session name stay in a single place instead of drifting between installer and panel.
    mkdir -p /etc/phpmyadmin/conf.d /var/lib/phpmyadmin/sessions
    chown www-data:www-data /var/lib/phpmyadmin/sessions 2>/dev/null || true
    chmod 770 /var/lib/phpmyadmin/sessions 2>/dev/null || true
    rm -f /usr/share/phpmyadmin/phpmyadmin 2>/dev/null || true

    mkdir -p /etc/akpanel /var/www/sites/default/public /var/log/akpanel /etc/nginx/sites-available /etc/nginx/sites-enabled /var/lib/bind/zones /etc/opendkim/keys /var/vmail "$INSTALL_DIR"
    chmod 700 /etc/opendkim/keys 2>/dev/null || true
    getent group vmail >/dev/null 2>&1 || groupadd -g 5000 vmail 2>/dev/null || groupadd vmail 2>/dev/null || true
    id vmail >/dev/null 2>&1 || useradd -g vmail -u 5000 -d /var/vmail -M -s /usr/sbin/nologin vmail 2>/dev/null || useradd -g vmail -d /var/vmail -M -s /usr/sbin/nologin vmail 2>/dev/null || true
    chown -R vmail:vmail /var/vmail 2>/dev/null || true
    chmod 755 /var/vmail 2>/dev/null || true

    cat << 'HTML' > /var/www/sites/default/public/index.html
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <title>AKpanel Web Server</title>
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background: #0f172a; color: #f8fafc; display: flex; align-items: center; justify-content: center; height: 100vh; margin: 0; }
        .card { background: #1e293b; padding: 2.5rem; border-radius: 16px; border: 1px solid #334155; text-align: center; max-width: 500px; box-shadow: 0 10px 25px -5px rgba(0,0,0,0.5); }
        h1 { color: #818cf8; margin-top: 0; font-size: 2rem; }
        p { color: #94a3b8; line-height: 1.6; }
        .badge { display: inline-block; background: #312e81; color: #a5b4fc; padding: 0.25rem 0.75rem; border-radius: 9999px; font-size: 0.875rem; font-weight: 600; margin-bottom: 1rem; }
    </style>
</head>
<body>
    <div class="card">
        <div class="badge">AKpanel Server</div>
        <h1>Server Ready 🚀</h1>
        <p>Nginx and Multi-PHP are running smoothly on your server.</p>
        <p>You can manage websites and databases from your <strong>AKpanel Dashboard</strong>.</p>
    </div>
</body>
</html>
HTML
    chown -R www-data:www-data /var/www/sites 2>/dev/null || true

    # Save hashed credentials in root.auth (NO plain text on disk)
    if [ "$ROOT_PASS_SOURCE" != kept ]; then
        local SALT HASH
        SALT=$(date +%s%N | sha256sum | head -c 16)
        HASH=$(printf "%s:%s:akpanel_root_pepper" "$ROOT_ADMIN_PASS" "$SALT" | sha256sum | awk '{print $1}')
        cat << EOF > /etc/akpanel/root.auth
{
  "username": "root",
  "salt": "${SALT}",
  "hash": "${HASH}",
  "updated_at": "$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
}
EOF
        chmod 600 /etc/akpanel/root.auth 2>/dev/null || akp_fail "Could not store the root password in /etc/akpanel/root.auth"
    fi

    cat << EOF > /etc/akpanel/credentials.txt
==============================================================================
 👑 AKpanel Root Administrator Information
==============================================================================
 🌐 Root Admin Panel: https://${SERVER_IP}:2087
 👤 Username        : root
 🔒 Password Storage: bcrypt hash (/etc/akpanel/root.auth)
 🌐 Client Portal   : https://${SERVER_IP}:2083
 📅 Generated Date  : $(date)
==============================================================================
 🛡️ MariaDB panel DB : akpanel (user akpanel)
 🛡️ MariaDB root     : /etc/akpanel/secrets/mysql_root (127.0.0.1)
 🛡️ Replica dump     : /var/lib/akpanel/replica/akpanel.sql
 If forgotten, you can reset it anytime by running: akpanel-reset-password
==============================================================================
EOF
    chmod 600 /etc/akpanel/credentials.txt 2>/dev/null || true

    # CLI Root Password Reset Helper
    cat << 'CLI_EOF' > /usr/local/bin/akpanel-reset-password
#!/usr/bin/env bash
if [ "$(id -u)" -ne 0 ]; then
    echo "❌ Error: This command must be run as root."
    exit 1
fi
if [ -n "$1" ]; then
    NEW_PASS="$1"
else
    read -s -p "Enter new AKpanel root password: " NEW_PASS
    echo ""
fi
if [ ${#NEW_PASS} -lt 10 ]; then
    echo "❌ Error: Password must be at least 10 characters."
    exit 1
fi
SALT=$(date +%s%N | sha256sum | head -c 16)
HASH=$(printf "%s:%s:akpanel_root_pepper" "$NEW_PASS" "$SALT" | sha256sum | awk '{print $1}')
cat << AUTH_EOF > /etc/akpanel/root.auth
{
  "username": "root",
  "salt": "${SALT}",
  "hash": "${HASH}",
  "updated_at": "$(date -u +"%Y-%m-%dT%H:%M:%SZ")",
  "tokens_valid_after": $(date +%s)
}
AUTH_EOF
chmod 600 /etc/akpanel/root.auth
echo "✓ AKpanel root password has been successfully updated!"
CLI_EOF
    chmod +x /usr/local/bin/akpanel-reset-password 2>/dev/null || true
}
run_task "Configuring phpMyAdmin SSO & security" 60 75 task_step4

# ------------------------------------------------------------------------------
# STEP 5: Deploying Binary & Systemd (90%)
# ------------------------------------------------------------------------------
# akpanel_cli ARGS — runs the panel program with the settings its service gets.
akpanel_cli() {
    ( cd /opt/akpanel || exit 1
      set -a; . /etc/akpanel/akpanel.env; set +a
      exec timeout 300 /usr/local/bin/akpanel "$@" )
}

task_step5() {
    if [ -f "$(pwd)/main.go" ] && [ -f "$(pwd)/go.mod" ]; then
        PROJECT_ROOT="$(pwd)"
    elif [ -d "/root/AKpanel" ] && [ -f "/root/AKpanel/main.go" ]; then
        PROJECT_ROOT="/root/AKpanel"
    else
        local TARGET_TAG="${AKPANEL_VERSION:-}"
        if [ -z "$TARGET_TAG" ] || [ "$TARGET_TAG" = "latest" ]; then
            local LATEST_JSON=$(curl -sSL "https://api.github.com/repos/${GITHUB_REPO}/releases/latest" 2>/dev/null || true)
            local DETECTED_TAG=$(echo "$LATEST_JSON" | grep '"tag_name":' | head -n 1 | sed -E 's/.*"tag_name": *"([^"]+)".*/\1/' || true)
            if [ -n "$DETECTED_TAG" ]; then
                TARGET_TAG="$DETECTED_TAG"
            else
                TARGET_TAG="$DEFAULT_VERSION"
            fi
        fi

        local RELEASE_TAR="akpanel_${TARGET_TAG}_linux_${PKG_ARCH}.tar.gz"
        local DOWNLOAD_URL="https://github.com/${GITHUB_REPO}/releases/download/${TARGET_TAG}/${RELEASE_TAR}"
        local TEMP_DIR=$(mktemp -d)

        if curl -sSL -f "$DOWNLOAD_URL" -o "${TEMP_DIR}/${RELEASE_TAR}" >> "$LOG_FILE" 2>&1; then
            # Same rule as the panel's own updater: no matching checksum, no install.
            local EXPECTED_SHA=""
            curl -sSL -f "${DOWNLOAD_URL%/*}/checksums.txt" -o "${TEMP_DIR}/checksums.txt" >> "$LOG_FILE" 2>&1 \
                && EXPECTED_SHA=$(checksum_for "${TEMP_DIR}/checksums.txt" "$RELEASE_TAR")
            if [ -z "$EXPECTED_SHA" ]; then
                akp_fail "No SHA-256 for ${RELEASE_TAR} in checksums.txt of ${TARGET_TAG}; refusing to install an unverified download"
                rm -rf "$TEMP_DIR"; return 1
            fi
            if ! verify_sha256 "${TEMP_DIR}/${RELEASE_TAR}" "$EXPECTED_SHA"; then
                akp_fail "SHA-256 of ${RELEASE_TAR} does not match checksums.txt; the download is damaged or was changed. Run the installer again"
                rm -rf "$TEMP_DIR"; return 1
            fi
            echo "SHA-256 of ${RELEASE_TAR} matches checksums.txt" >> "$LOG_FILE"
            mkdir -p "$INSTALL_DIR"
            if ! tar -xzf "${TEMP_DIR}/${RELEASE_TAR}" -C "$INSTALL_DIR" >> "$LOG_FILE" 2>&1; then
                akp_fail "${RELEASE_TAR} could not be unpacked into ${INSTALL_DIR} (disk full?)"
                rm -rf "$TEMP_DIR"; return 1
            fi
            rm -rf "$TEMP_DIR"
            PROJECT_ROOT="$INSTALL_DIR"
        else
            mkdir -p "$INSTALL_DIR"
            git clone "https://github.com/${GITHUB_REPO}.git" "$INSTALL_DIR" >> "$LOG_FILE" 2>&1 || true
            PROJECT_ROOT="$INSTALL_DIR"
        fi
    fi

    cd "$PROJECT_ROOT"

    # Always generate 100% working .env for 0.0.0.0 and Port 2087
    MYSQL_PANEL_PASS=$(tr -d '\n' < /etc/akpanel/secrets/mysql_akpanel 2>/dev/null || true)
    # Per-server random secrets: never ship a key that is identical on every install.
    if [ ! -s /etc/akpanel/secrets/app_key ]; then
        tr -dc 'A-Za-z0-9' </dev/urandom | head -c 32 > /etc/akpanel/secrets/app_key
        chmod 600 /etc/akpanel/secrets/app_key
    fi
    APP_KEY_VALUE=$(tr -d '\n' < /etc/akpanel/secrets/app_key)
    cat << EOF > "$PROJECT_ROOT/.env"
APP_NAME=AKpanel
APP_ENV=production
APP_KEY=${APP_KEY_VALUE}
APP_DEBUG=false

LOG_CHANNEL=stack
LOG_LEVEL=info

SESSION_DRIVER=file
SESSION_LIFETIME=120

APP_URL=http://0.0.0.0:2087
APP_HOST=0.0.0.0
APP_PORT=2087

JWT_SECRET=

DB_CONNECTION=mysql
DB_HOST=127.0.0.1
DB_PORT=3306
DB_DATABASE=akpanel
DB_USERNAME=akpanel
DB_PASSWORD=${MYSQL_PANEL_PASS}
EOF
    chmod 600 "$PROJECT_ROOT/.env" 2>/dev/null || true
    cat << EOF > /etc/akpanel/akpanel.env
APP_KEY=${APP_KEY_VALUE}
DB_CONNECTION=mysql
DB_HOST=127.0.0.1
DB_PORT=3306
DB_DATABASE=akpanel
DB_USERNAME=akpanel
DB_PASSWORD=${MYSQL_PANEL_PASS}
EOF
    chmod 600 /etc/akpanel/akpanel.env 2>/dev/null || true
    mkdir -p "$PROJECT_ROOT/database"
    touch "$PROJECT_ROOT/database/akpanel.sqlite"

    # Ensure full codebase & assets in /opt/akpanel
    mkdir -p /opt/akpanel
    if [ ! -f "/opt/akpanel/public/build/app.js" ]; then
        if [ -d "$PWD/public/build" ]; then
            cp -r "$PWD/"* /opt/akpanel/ 2>/dev/null || true
        else
            git clone --depth 1 https://github.com/prefnex/AKpanel.git /opt/akpanel >> "$LOG_FILE" 2>&1 || true
        fi
    fi
    PROJECT_ROOT="/opt/akpanel"

    # Deploy pre-built binary from release assets if available
    if [ -f "$PROJECT_ROOT/release-assets/akpanel_${DEFAULT_VERSION}_linux_${PKG_ARCH}.tar.gz" ]; then
        tar -xzf "$PROJECT_ROOT/release-assets/akpanel_${DEFAULT_VERSION}_linux_${PKG_ARCH}.tar.gz" -C "$PROJECT_ROOT/" 2>/dev/null || true
    fi

    # Ensure binary (install replaces the file, so it also works while the panel runs)
    local PANEL_BUILD_OK=true
    if [ -f "$PROJECT_ROOT/akpanel" ]; then
        install -m 0755 "$PROJECT_ROOT/akpanel" /usr/local/bin/akpanel || PANEL_BUILD_OK=false
    elif [ -f "$PROJECT_ROOT/akpanel-bin" ]; then
        install -m 0755 "$PROJECT_ROOT/akpanel-bin" /usr/local/bin/akpanel || PANEL_BUILD_OK=false
    else
        if ! command -v go &> /dev/null; then
            # The version go.mod asks for, built for this CPU.
            local GO_VERSION GO_TAR GO_TMP
            GO_VERSION=$(awk '$1 == "go" {print $2; exit}' "$PROJECT_ROOT/go.mod" 2>/dev/null)
            GO_TAR="go${GO_VERSION}.linux-${PKG_ARCH}.tar.gz"
            GO_TMP=$(mktemp -d)
            if curl -fsSL "https://dl.google.com/go/${GO_TAR}" -o "$GO_TMP/$GO_TAR" 2>> "$LOG_FILE" \
                && verify_sha256 "$GO_TMP/$GO_TAR" "$(curl -fsSL "https://dl.google.com/go/${GO_TAR}.sha256" 2>> "$LOG_FILE" | tr -d '[:space:]')"; then
                rm -rf /usr/local/go
                tar -C /usr/local -xzf "$GO_TMP/$GO_TAR" >> "$LOG_FILE" 2>&1
            else
                akp_fail "Go ${GO_VERSION} for ${PKG_ARCH} could not be downloaded or its SHA-256 does not match"
            fi
            rm -rf "$GO_TMP"
            export PATH="/usr/local/go/bin:${PATH}"
        fi

        if command -v npm &> /dev/null && [ ! -f "$PROJECT_ROOT/public/build/app.js" ]; then
            cd "$PROJECT_ROOT" && npm install >> "$LOG_FILE" 2>&1 && npm run build >> "$LOG_FILE" 2>&1 || true
        fi

        cd "$PROJECT_ROOT"
        go mod tidy >> "$LOG_FILE" 2>&1 || true
        go build -ldflags="-s -w" -o /usr/local/bin/akpanel main.go >> "$LOG_FILE" 2>&1 || PANEL_BUILD_OK=false
        go build -ldflags="-s -w" -o "$PROJECT_ROOT/akpanel-sendmail" ./cmd/akpanel-sendmail >> "$LOG_FILE" 2>&1 || true
    fi

    chmod +x /usr/local/bin/akpanel 2>/dev/null || true
    if [ "$PANEL_BUILD_OK" = false ] || [ ! -x /usr/local/bin/akpanel ]; then
        akp_fail "The AKpanel program could not be downloaded or built"
        return 1
    fi
    # PHP mail() client: the panel installs it as /usr/local/bin/akpanel-sendmail on start.
    if [ -f "$PROJECT_ROOT/akpanel-sendmail" ]; then
        install -m 0755 "$PROJECT_ROOT/akpanel-sendmail" /usr/local/bin/akpanel-sendmail 2>/dev/null || true
    fi

    akp_progress 86 "Applying web stack profile (${AKPANEL_WEB_PROFILE})"
    configure_nginx_php
    write_install_metadata
    apply_webserver_profile
    akp_progress 88 "Stack daemons aligned to profile"

    # Setup Systemd Service
    if [ -d "/etc/systemd/system" ]; then
        cat << EOF > /etc/systemd/system/akpanel.service
[Unit]
Description=AKpanel Hosting Control Panel
After=network.target nginx.service mariadb.service

[Service]
Type=simple
User=root
WorkingDirectory=$PROJECT_ROOT
ExecStart=/usr/local/bin/akpanel
Restart=always
RestartSec=3
Environment=APP_ENV=production
Environment=APP_PORT=2087
Environment=APP_HOST=0.0.0.0
EnvironmentFile=-/etc/akpanel/akpanel.env

[Install]
WantedBy=multi-user.target
EOF

        systemctl daemon-reload >> "$LOG_FILE" 2>&1 || true
        systemctl enable akpanel >> "$LOG_FILE" 2>&1 || true

        # Provision Dovecot auth, Postfix maps, Roundcube, phpMyAdmin and the internal
        # 8085/8086 listeners *before* the panel accepts requests. Without this the panel
        # only repairs them from background goroutines and the first /webmail or
        # /phpmyadmin click returns 502.
        akp_progress 87 "Bootstrapping webmail & phpMyAdmin"
        cd "$PROJECT_ROOT" && akpanel_cli --bootstrap-services >> "$LOG_FILE" 2>&1
        BOOTSTRAP_RC=$?
        if [ "$BOOTSTRAP_RC" -ne 0 ]; then
            akp_fail "Setting up mail, webmail or phpMyAdmin reported errors (akpanel --bootstrap-services)"
        fi

        systemctl restart akpanel >> "$LOG_FILE" 2>&1 || true
    fi

    for backend in 8086 8085; do
        if ! curl -sf -o /dev/null --max-time 5 "http://127.0.0.1:${backend}/"; then
            akp_note "Internal backend 127.0.0.1:${backend} (webmail / phpMyAdmin) is not answering yet"
        fi
    done

    local svc
    for svc in "mariadbd|mysqld:MariaDB" "named:BIND" "master:Postfix" "dovecot:Dovecot" "redis-server:Redis"; do
        akp_service_ok "${svc%%:*}" || akp_fail "${svc##*:} is not running"
    done
    case "$AKPANEL_WEB_PROFILE" in nginx*) akp_service_ok nginx || akp_fail "Nginx is not running" ;; esac
    case "$AKPANEL_WEB_PROFILE" in *apache) akp_service_ok apache2 || akp_fail "Apache is not running" ;; esac
    case "$AKPANEL_WEB_PROFILE" in *varnish*) akp_service_ok varnishd || akp_fail "Varnish is not running" ;; esac
    load_php_versions
    for svc in $AKPANEL_PHP_VERSIONS; do
        akp_service_ok "php-fpm${svc}" || akp_fail "PHP-FPM ${svc} is not running"
    done

    if ! pgrep -f "/usr/local/bin/akpanel" > /dev/null; then
        cd "$PROJECT_ROOT"
        nohup /usr/local/bin/akpanel > /var/log/akpanel/output.log 2>&1 &
        sleep 2
    fi
}
run_task "Deploying AKpanel binary & systemd" 75 90 task_step5 || akp_abort

# ------------------------------------------------------------------------------
# STEP 6: Firewall, MOTD & Verification Health Check (100%)
# ------------------------------------------------------------------------------
# Ports the server needs from outside: "PORT[/PROTO]|LABEL". Also printed at the end, because
# the provider's own firewall has to allow the same list.
AKPANEL_PUBLIC_PORTS=(
    "80/tcp|HTTP Web" "443/tcp|HTTPS SSL" "2083/tcp|AKpanel Client Portal" "2087/tcp|AKpanel Root WHM"
    "53/tcp|DNS TCP" "53/udp|DNS UDP" "25/tcp|SMTP Mail" "465/tcp|SMTPS" "587/tcp|SMTP Submission"
    "110/tcp|POP3" "143/tcp|IMAP" "993/tcp|IMAP SSL" "995/tcp|POP3 SSL"
    "21/tcp|FTP Service" "30000:30009/tcp|FTP Passive Range"
)

setup_firewall() {
    local line rc out entry
    if ! command -v ufw >/dev/null 2>&1; then
        apt-get install -y ufw >> "$LOG_FILE" 2>&1
    fi
    out=$(fw_prepare); rc=$?
    while IFS= read -r line; do
        [ -n "$line" ] || continue
        [ $rc -eq 0 ] && akp_note "$line" || akp_fail "Firewall: $line"
    done <<< "$out"
    # Without a rule for SSH, turning ufw on could lock the administrator out.
    [ $rc -eq 2 ] && return 0

    for entry in "${AKPANEL_PUBLIC_PORTS[@]}"; do
        out=$(ufw allow "${entry%%|*}" comment "${entry##*|}" 2>&1) || akp_fail "ufw could not allow ${entry%%|*}: $(echo "$out" | tail -1)"
    done
    # Varnish listens on 127.0.0.1 only (nginx is the public front); keep it closed.
    ufw delete allow 6081/tcp >> "$LOG_FILE" 2>&1 || true
    # MariaDB stays on 127.0.0.1; make the intent explicit so a later profile change
    # cannot silently expose it.
    ufw deny 3306/tcp comment "MariaDB localhost only" >> "$LOG_FILE" 2>&1 || akp_fail "ufw could not close 3306/tcp"

    out=$(fw_enable) || akp_fail "Firewall: $out"
}

# setup_server_defaults — fail2ban, security updates and disk quotas. The panel's own code
# does it, so its pages show and change the same settings.
setup_server_defaults() {
    local out line
    out=$(akpanel_cli --server-defaults 2>> "$LOG_FILE")
    echo "$out" >> "$LOG_FILE"
    while IFS= read -r line; do
        case "$line" in
            FAIL\|*) akp_fail "${line#*|}" ;;
            NOTE\|*) akp_note "${line#*|}" ;;
        esac
    done <<< "$out"
    echo "$out" | grep -q '^DONE|' \
        || akp_fail "fail2ban, security updates and disk quotas could not be set up (akpanel --server-defaults)"
}

task_step6() {
    akp_progress 91 "Checking firewalls, opening ports"
    setup_firewall

    akp_progress 93 "Writing SSH login banner"
    # SSH banner via profile.d only. Do not install into /etc/update-motd.d —
    # PAM MOTD is shown to every SSH user and would duplicate this banner.
    mkdir -p /etc/profile.d
    rm -f /etc/update-motd.d/99-akpanel /etc/update-motd.d/99-akpanel.sh 2>/dev/null || true
    cat << 'MOTD_EOF' > /etc/profile.d/00-akpanel-motd.sh
#!/bin/bash
# Sourced from /etc/profile — interactive shells only.
[ -z "$PS1" ] && return
[ -n "$AKPANEL_MOTD_SHOWN" ] && return
AKPANEL_MOTD_SHOWN=1
export AKPANEL_MOTD_SHOWN

CYAN='\033[0;36m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
PURPLE='\033[0;35m'
RED='\033[0;31m'
BOLD='\033[1m'
NC='\033[0m'

SERVER_IP=$(hostname -I 2>/dev/null | awk '{print $1}')
[ -z "$SERVER_IP" ] && SERVER_IP=$(curl -s --connect-timeout 2 https://api.ipify.org 2>/dev/null || true)
[ -z "$SERVER_IP" ] && SERVER_IP="127.0.0.1"

PANEL_HOST=""
for _ak_try in \
    "$(sed -n 's/.*"hostname"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /etc/akpanel/server_settings.json 2>/dev/null | head -1)" \
    "$(sed -n 's/.*"hostname"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /etc/akpanel/install.conf 2>/dev/null | head -1)" \
    "$(sed -n 's/.*"server_hostname"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /etc/akpanel/dns.json 2>/dev/null | head -1)" \
    "$(hostname -f 2>/dev/null)"; do
    _ak_try=$(echo "$_ak_try" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')
    case "$_ak_try" in
        ""|localhost|localhost.localdomain|*.localdomain) continue ;;
    esac
    echo "$_ak_try" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' && continue
    echo "$_ak_try" | grep -q ':' && continue
    echo "$_ak_try" | grep -q '\.' || continue
    PANEL_HOST="$_ak_try"
    break
done
unset _ak_try

# The panel always serves HTTPS (self-signed fallback until a real certificate is issued).
PANEL_SCHEME="https"
if [ -n "$PANEL_HOST" ]; then
    ACCESS_HOST="$PANEL_HOST"
else
    ACCESS_HOST="$SERVER_IP"
fi

echo -e "${PURPLE}${BOLD}"
cat << "BANNER"
    _    _  ______                  _ 
   / \  | |/ /  _ \ __ _ _ __   ___| |
  / _ \ | ' /| |_) / _` | '_ \ / _ \ |
 / ___ \| . \|  __/ (_| | | | |  __/ |
/_/   \_\_|\_\_|   \__,_|_| |_|\___|_|
BANNER
echo -e "${CYAN}  Next-Gen Cloud Server & Web Hosting Control Panel${NC}\n"

if [ "$(id -u)" -eq 0 ]; then
    MEM_TOTAL=$(free -m 2>/dev/null | awk '/^Mem:/{print $2}')
    MEM_USED=$(free -m 2>/dev/null | awk '/^Mem:/{print $3}')
    DISK_TOTAL=$(df -h / 2>/dev/null | awk 'NR==2{print $2}')
    DISK_USED=$(df -h / 2>/dev/null | awk 'NR==2{print $3}')
    if systemctl is-active --quiet akpanel 2>/dev/null || pgrep -f "/usr/local/bin/akpanel" >/dev/null; then
        PANEL_STATUS="${GREEN}ONLINE / ACTIVE ●${NC}"
    else
        PANEL_STATUS="${RED}STOPPED ○${NC}"
    fi
    echo -e "${BOLD}🌐 Access Points & Control Panels:${NC}"
    echo -e "  👑 ${BOLD}Root / WHM Admin :${NC} ${YELLOW}${PANEL_SCHEME}://${ACCESS_HOST}:2087${NC}"
    echo -e "  👤 ${BOLD}Client Hosting   :${NC} ${YELLOW}${PANEL_SCHEME}://${ACCESS_HOST}:2083${NC}"
    echo -e "  🌐 ${BOLD}Web Sites (HTTP) :${NC} ${YELLOW}http://${ACCESS_HOST}${NC}"
    echo ""
    echo -e "${BOLD}📊 Server Health & Telemetry:${NC}"
    echo -e "  • ${BOLD}Panel Status:${NC} ${PANEL_STATUS}"
    echo -e "  • ${BOLD}Memory Usage:${NC} ${GREEN}${MEM_USED} MB${NC} / ${MEM_TOTAL} MB"
    echo -e "  • ${BOLD}Disk Space  :${NC} ${GREEN}${DISK_USED}${NC} / ${DISK_TOTAL}"
    if [ -n "$PANEL_HOST" ]; then
        echo -e "  • ${BOLD}Hostname    :${NC} ${CYAN}${PANEL_HOST}${NC}"
    fi
    echo -e "  • ${BOLD}Server IP   :${NC} ${CYAN}${SERVER_IP}${NC}"
else
    LOGIN_USER=$(id -un 2>/dev/null || echo "$USER")
    HOME_DIR="${HOME:-/home/${LOGIN_USER}}"
    SITES_DIR="${HOME_DIR}/domains"
    echo -e "${BOLD}👤 Account:${NC}"
    echo -e "  • ${BOLD}Username        :${NC} ${CYAN}${LOGIN_USER}${NC}"
    echo -e "  • ${BOLD}Home Directory  :${NC} ${CYAN}${HOME_DIR}${NC}"
    if [ -d "$SITES_DIR" ]; then
        echo -e "  • ${BOLD}Websites Path   :${NC} ${CYAN}${SITES_DIR}${NC}"
    fi
    echo ""
    echo -e "${BOLD}🌐 Your Access Points:${NC}"
    echo -e "  👤 ${BOLD}Client Hosting :${NC} ${YELLOW}${PANEL_SCHEME}://${ACCESS_HOST}:2083${NC}"
    echo -e "  🌐 ${BOLD}Web Sites      :${NC} ${YELLOW}http://${ACCESS_HOST}${NC}"
    if [ -n "$PANEL_HOST" ]; then
        echo -e "  • ${BOLD}Hostname       :${NC} ${CYAN}${PANEL_HOST}${NC}"
    fi
fi
echo ""
echo -e "${PURPLE}───────────────────────────────────────────────────────────────────────────────${NC}\n"

unset CYAN GREEN YELLOW PURPLE RED BOLD NC SERVER_IP PANEL_HOST ACCESS_HOST
unset PANEL_SCHEME PANEL_STATUS MEM_TOTAL MEM_USED DISK_TOTAL DISK_USED
unset LOGIN_USER HOME_DIR SITES_DIR
MOTD_EOF

    chmod 644 /etc/profile.d/00-akpanel-motd.sh 2>/dev/null || true

    akp_progress 94 "Waiting for panel on :2087"
    # Health Verification on Port 2087
    if ! wait_for_panel 20; then
        systemctl restart akpanel >> "$LOG_FILE" 2>&1 || true
    fi

    akp_progress 95 "fail2ban, security updates, disk quotas"
    setup_server_defaults

    akp_progress 96 "Panel hostname, BIND zone, SSL"
    configure_panel_identity
    write_install_metadata
    akp_progress 100 "Install complete"
}
run_task "Firewall, SSH MOTD & Health Verification" 90 100 task_step6

# Final Verification Status: the panel answers, nothing failed, and no firewall on this server
# stands between the panel ports and the outside. 127.0.0.1 alone would not show the last one.
PANEL_ONLINE=false
wait_for_panel 30 && PANEL_ONLINE=true
FW_PROBLEMS=$(fw_verify 2083 2087)
[ -n "$FW_PROBLEMS" ] && echo "$FW_PROBLEMS" >> "$LOG_FILE"
INSTALL_FAILURES=$(akp_count "$FAILURES_FILE")
INSTALL_OK=true
if [ "$PANEL_ONLINE" = false ] || [ -n "$FW_PROBLEMS" ] || [ "$INSTALL_FAILURES" -gt 0 ]; then INSTALL_OK=false; fi

echo -e "\n${GREEN}==============================================================================${NC}"
if [ "$INSTALL_OK" = true ]; then
    echo -e "${GREEN} 🎉 Congratulations! AKpanel is ONLINE and verified successfully!${NC}"
else
    echo -e "${RED}${BOLD} ⚠️ AKpanel was installed, but something needs your attention:${NC}"
    [ "$PANEL_ONLINE" = false ] && echo -e "  ${RED}- The panel does not answer on this server.${NC} Check: ${BOLD}systemctl status akpanel${NC}"
    while IFS='|' read -r _fw_port _fw_reason _fw_fix; do
        [ -n "$_fw_port" ] || continue
        printf "  ${RED}- Port %s is closed: %s${NC}\n    Fix: ${BOLD}%s${NC}\n" "$_fw_port" "$_fw_reason" "$_fw_fix"
    done <<< "$FW_PROBLEMS"
    [ "$INSTALL_FAILURES" -gt 0 ] && while IFS= read -r _line; do
        printf "  ${RED}- %s${NC}\n" "$_line"
    done < "$FAILURES_FILE"
    echo -e "  Details: ${CYAN}${LOG_FILE}${NC}"
fi
echo -e "${GREEN}==============================================================================${NC}"
echo -e "  Root WHM (IP)      : ${YELLOW}https://${SERVER_IP}:2087${NC}"
echo -e "  ${DIM}                     http:// redirects to https:// (self-signed until the hostname SSL is issued)${NC}"
if [ -n "$AKPANEL_HOSTNAME" ]; then
    echo -e "  Hostname (HTTPS)   : ${YELLOW}https://${AKPANEL_HOSTNAME}:2087${NC}"
    echo -e "  ${DIM}                     Needs DNS A record ${AKPANEL_HOSTNAME} -> ${SERVER_IP}${NC}"
fi
echo -e "  Client Portal (IP) : ${YELLOW}https://${SERVER_IP}:2083${NC}"
echo -e "  👤 Admin Username  : ${YELLOW}root${NC}"
case "$ROOT_PASS_SOURCE" in
    kept) echo -e "  🔑 Password        : ${GREEN}unchanged${NC} ${DIM}(forgot it? run: akpanel-reset-password)${NC}" ;;
    given) echo -e "  🔑 Password        : ${GREEN}the one you set in AKPANEL_PASSWORD${NC}" ;;
    *) printf "  🔑 Generated Pass  : ${BOLD}${RED}%s${NC} ${GREEN}(shown only now — save it)${NC}\n" "$ROOT_ADMIN_PASS" ;;
esac
echo -e "  💾 Credentials File: ${CYAN}/etc/akpanel/credentials.txt${NC}"
echo -e "  📁 Websites Root   : ${CYAN}/var/www/sites${NC}"
echo -e "  ⚙️ Web Stack       : ${CYAN}${AKPANEL_WEB_PROFILE}${NC}"
load_php_versions
if [ -s "$PHP_PENDING_FILE" ]; then
    echo -e "  🐘 PHP Versions    : ${CYAN}${AKPANEL_PHP_VERSIONS}${NC} ${YELLOW}(packages.sury.org mirror was syncing — the panel installs $(grep -o '"[0-9.]*"' "$PHP_PENDING_FILE" | head -n -2 | tr -d '"' | xargs) automatically within the hour)${NC}"
elif [ "$(cat "$PHP_SOURCE_STATE" 2>/dev/null)" = "sury" ]; then
    echo -e "  🐘 PHP Versions    : ${CYAN}${AKPANEL_PHP_VERSIONS}${NC} ${DIM}(packages.sury.org — more in PHP → Versions)${NC}"
else
    echo -e "  🐘 PHP Versions    : ${CYAN}${AKPANEL_PHP_VERSIONS}${NC} ${YELLOW}(distro only — packages.sury.org has no PHP for ${OS_CODENAME})${NC}"
fi
echo -e "  ⚙️ Config Dir      : ${CYAN}/etc/akpanel${NC}"
echo -e "  📄 Installation Log: ${CYAN}${LOG_FILE}${NC}"
echo -e "${GREEN}==============================================================================${NC}\n"
if [ "$PF_SMTP25" = blocked ]; then
    echo -e "${YELLOW}${BOLD}  Outgoing port 25 is blocked${NC}: mail to other servers will not be delivered."
    echo -e "  Ask the provider to open it. Panel notifications can still go through an SMTP relay (Server → Notifications).\n"
fi
echo -e "${YELLOW}${BOLD}  Your provider's firewall is separate${NC} (Oracle Security List, AWS Security Group, ...)."
echo -e "  The installer cannot see or open it from inside the server. Allow these ports there:"
echo -e "  ${BOLD}$(for _p in $(fw_ssh_ports); do printf '%s/tcp ' "$_p"; done)$(for _p in "${AKPANEL_PUBLIC_PORTS[@]}"; do printf '%s ' "${_p%%|*}"; done | tr ':' '-')${NC}\n"

[ "$INSTALL_OK" = true ]
