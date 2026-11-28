#!/usr/bin/env bash
# Fast checks of install.sh's PHP repository block (no docker, no network, no root).
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
BLOCK=$(mktemp); TMP=$(mktemp -d)
sed -n '/^# >>> akpanel-php-repo/,/^# <<< akpanel-php-repo/p' "$ROOT/install.sh" > "$BLOCK"
LOG_FILE=/dev/null
. "$BLOCK"
fail=0
apt-cache() { :; }   # no host apt index: distro_php_version must use its release table
check() { if [ "$2" = "$3" ]; then echo "ok    $1"; else echo "FAIL  $1: got '$2' want '$3'"; fail=$((fail+1)); fi; }

osr() { printf '%b' "$1" > "$TMP/os"; detect_os "$TMP/os"; echo "$OS_FAMILY/$OS_CODENAME"; }
check "ubuntu 26.04"   "$(osr 'PRETTY_NAME="Ubuntu 26.04.1 LTS"\nID=ubuntu\nID_LIKE=debian\nVERSION_CODENAME=resolute\nUBUNTU_CODENAME=resolute\n')" "ubuntu/resolute"
check "mint 22"        "$(osr 'ID=linuxmint\nID_LIKE="ubuntu debian"\nVERSION_CODENAME=wilma\nUBUNTU_CODENAME=noble\n')" "ubuntu/noble"
check "lmde 7"         "$(osr 'ID=linuxmint\nID_LIKE=debian\nVERSION_CODENAME=gigi\nDEBIAN_CODENAME=trixie\n')" "debian/trixie"
check "debian 13"      "$(osr 'ID=debian\nVERSION_ID="13"\nVERSION_CODENAME=trixie\n')" "debian/trixie"
check "quoted values"  "$(osr "ID='ubuntu'\nVERSION_CODENAME='jammy'\n")" "ubuntu/jammy"
check "no newline end" "$(osr 'ID=debian\nVERSION_CODENAME=bookworm')" "debian/bookworm"
check "fedora"         "$(osr 'ID=fedora\nVERSION_ID=41\n')" "/"
check "missing file"   "$(detect_os "$TMP/nope"; echo "$OS_FAMILY/$OS_CODENAME")" "/"

SURY_STATE=ok; SURY_VERSIONS="8.6 8.5 8.4 8.3 8.2 8.1 8.0 7.4"
pick() { choose_php_versions "$1" "$2" >/dev/null; echo "$AKPANEL_PHP_VERSIONS"; }
check "default primary"      "$(pick '' '')" "8.3"
check "primary + extras"     "$(pick '8.4' '8.1 7.4')" "8.4 8.1 7.4"
check "commas & junk"        "$(pick 'php8.2' '8.1,8.0, x')" "8.2 8.1 8.0"
check "duplicates dropped"   "$(pick '8.3' '8.3 8.2 8.2')" "8.3 8.2"
check "unknown primary"      "$(pick '9.9' '')" "8.3"
check "unknown extra"        "$(pick '8.3' '5.6 8.4')" "8.3 8.4"
SURY_VERSIONS="8.5 8.4"
check "8.3 missing -> newest" "$(pick '' '')" "8.5"
SURY_STATE=unsupported; OS_CODENAME=questing
check "unsupported -> distro" "$(pick '8.3' '8.2')" "8.4"
OS_CODENAME=resolute
check "offline -> distro"     "$(SURY_STATE=offline; pick '8.3' '')" "8.5"

PHP_PENDING_FILE="$TMP/p.json"; write_php_pending "8.3 8.4" 8.5
check "pending json" "$(python3 -c "import json;d=json.load(open('$TMP/p.json'));print(d['versions'],d['primary'],d['fallback'])")" "['8.3', '8.4'] 8.3 8.5"

rm -rf "$BLOCK" "$TMP"
echo "failures: $fail"; exit $fail
