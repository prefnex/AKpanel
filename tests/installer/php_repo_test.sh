#!/usr/bin/env bash
# Exercises install.sh's PHP repository block (between the akpanel-php-repo markers)
# inside clean Ubuntu/Debian containers: OS detection, the packages.sury.org probe,
# version choice, migration off the frozen ondrej PPA, and a real php-fpm install.
#
#   tests/installer/php_repo_test.sh                 # all images
#   tests/installer/php_repo_test.sh ubuntu:26.04    # one image
#
# Needs docker and network access. Each case prints PASS/FAIL; exit code = failures.
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
BLOCK=$(mktemp)
sed -n '/^# >>> akpanel-php-repo/,/^# <<< akpanel-php-repo/p' "$ROOT/install.sh" > "$BLOCK"
[ -s "$BLOCK" ] || { echo "php repo block not found in install.sh"; exit 2; }

# Debian 11 is EOL (Aug 2026) and its mirrors moved to archive.debian.org, so it is not tested.
# image | expected state | PHP versions to request | legacy setup to plant | sury base override
# The last case reaches the same repository through a different CDN cache key, which proves
# the packages install even while the main URL's edge still serves a stale InRelease.
CASES=(
  "ubuntu:22.04|ok|8.3 8.1|"
  "ubuntu:24.04|ok|8.3 7.4|legacy"
  "ubuntu:26.04|ok|8.3 8.4|legacy"
  "ubuntu:25.10|unsupported|8.3|"
  "debian:12|ok|8.3 8.2|legacy"
  "debian:13|ok|8.3 8.5|"
  "debian:testing|unsupported|8.3|"
  "ubuntu:26.04|ok|8.3 8.4||https://packages.sury.org//php"
)
[ $# -gt 0 ] && CASES=($(for c in "${CASES[@]}"; do for want in "$@"; do [[ "$c" == "$want|"* ]] && echo "$c"; done; done))

INNER='
set -u
export DEBIAN_FRONTEND=noninteractive LOG_FILE=/tmp/install.log
apt-get update -qq >/dev/null && apt-get install -y -qq curl ca-certificates gzip >/dev/null 2>&1 || { echo "FAIL bootstrap apt"; exit 1; }
if [ "$LEGACY" = legacy ]; then
  # What older installers / add-apt-repository left behind: wrong suite, stale key.
  mkdir -p /etc/apt/keyrings
  echo "deb [signed-by=/etc/apt/keyrings/akpanel-php.asc] https://ppa.launchpadcontent.net/ondrej/php/ubuntu noble main" > /etc/apt/sources.list.d/akpanel-php.list
  printf "Types: deb\nURIs: https://ppa.launchpadcontent.net/ondrej/php/ubuntu/\nSuites: noble\nComponents: main\n" > /etc/apt/sources.list.d/ondrej-ubuntu-php-noble.sources
  echo "deb [trusted=yes] https://packages.sury.org/php/ bogus main" > /etc/apt/sources.list.d/php.list
  echo "# deb https://packages.sury.org/nginx/ noble main" > /etc/apt/sources.list.d/sury-nginx.list
  echo "deb http://ppa.launchpad.net/ondrej/php/ubuntu focal main" >> /etc/apt/sources.list
  touch /etc/apt/keyrings/akpanel-php.asc
fi
. /block.sh
detect_os
echo "os: $OS_NAME family=$OS_FAMILY codename=$OS_CODENAME arch=$(deb_arch)"
probe_php_repo
echo "probe: $SURY_STATE [$SURY_VERSIONS]"
[ "$SURY_STATE" = "$EXPECT" ] || { echo "FAIL expected state $EXPECT, got $SURY_STATE"; exit 1; }
choose_php_versions "${WANT%% *}" "$(echo "$WANT" | cut -s -d" " -f2-)"
echo "chosen: $AKPANEL_PHP_VERSIONS"
setup_php_repository
echo "source: $PHP_REPO_SOURCE"
ls /etc/apt/sources.list.d/
if ls /etc/apt/sources.list.d/ | grep -qiE "ondrej|^php.list$"; then echo "FAIL legacy entry left"; exit 1; fi
if grep -qE "^deb .*ondrej" /etc/apt/sources.list 2>/dev/null; then echo "FAIL legacy line left in sources.list"; exit 1; fi
[ -f /etc/apt/sources.list.d/sury-nginx.list ] || [ "$LEGACY" != legacy ] || { echo "FAIL removed unrelated sury nginx entry"; exit 1; }
SYNCING=no
if apt-get update 2>&1 | grep -E "^(E:|W:)" > /tmp/upd.err; then
  if grep -q "Mirror sync in progress" /tmp/upd.err && ! grep -qvE "sury|Some index files" /tmp/upd.err; then
    SYNCING=yes; echo "sury CDN mid-sync (stale InRelease) — checking the pending path"
  else
    cat /tmp/upd.err; echo "FAIL apt-get update not clean"; exit 1
  fi
fi
resolve_php_versions
echo "resolved: $AKPANEL_PHP_VERSIONS"
if [ "$SYNCING" = yes ]; then
  [ -f /etc/apt/sources.list.d/akpanel-php.list ] || { echo "FAIL repo entry dropped during mirror sync"; exit 1; }
  [ -s /etc/akpanel/php_pending.json ] || { echo "FAIL no pending file"; exit 1; }
  cat /etc/akpanel/php_pending.json
  [ "$AKPANEL_PHP_VERSIONS" = "$(distro_php_version)" ] || { echo "FAIL fallback should be distro PHP"; exit 1; }
elif [ "$EXPECT" = ok ]; then
  [ ! -f /etc/akpanel/php_pending.json ] || { echo "FAIL pending file written although everything installed"; exit 1; }
  [ "$PHP_REPO_SOURCE" = sury ] || { echo "FAIL source should be sury"; exit 1; }
  [ "$AKPANEL_PHP_VERSIONS" = "$WANT" ] || { echo "FAIL resolved \"$AKPANEL_PHP_VERSIONS\" != requested \"$WANT\""; exit 1; }
else
  [ "$PHP_REPO_SOURCE" = distro ] || { echo "FAIL source should be distro"; exit 1; }
  [ ! -f /etc/apt/sources.list.d/akpanel-php.list ] || { echo "FAIL repo list left on unsupported release"; exit 1; }
fi
PKGS=$(build_php_package_list)
echo "packages: $(echo $PKGS | wc -w)"
apt-get install -y -qq --no-install-recommends $PKGS >/tmp/apt.out 2>&1 || { tail -15 /tmp/apt.out; echo "FAIL apt-get install"; exit 1; }
for v in $AKPANEL_PHP_VERSIONS; do
  out=$(php$v -r "echo PHP_VERSION;" 2>&1) || { echo "FAIL php$v does not run: $out"; exit 1; }
  case "$out" in "$v".*) ;; *) echo "FAIL php$v reports $out"; exit 1 ;; esac
  [ -x /usr/sbin/php-fpm$v ] || { echo "FAIL php-fpm$v missing"; exit 1; }
  php-fpm$v -t >/dev/null 2>&1 || { echo "FAIL php-fpm$v -t"; exit 1; }
  echo "php$v ok: $out ($(apt-cache policy php$v-fpm | awk "/Installed/{print \$2}"))"
done
[ "$SYNCING" = yes ] && echo "PASS (mirror-sync path)" && exit 0
echo PASS
'

LOGDIR=$(mktemp -d)
pids=()
for c in "${CASES[@]}"; do
  IFS='|' read -r image expect want legacy base <<< "$c"
  log="$LOGDIR/$(echo "$image$base" | tr ':/' '__').log"
  ( docker run --rm -v "$BLOCK:/block.sh:ro" -e EXPECT="$expect" -e WANT="$want" -e LEGACY="$legacy" \
      ${base:+-e AKPANEL_SURY_BASE="$base"} -e APT_SURY_RETRY_WAITS="${APT_SURY_RETRY_WAITS:-5 10}" \
      "$image" bash -c "$INNER" > "$log" 2>&1 ) &
  pids+=("$!|$image${base:+ (alt CDN path)}|$log")
done
fail=0
for entry in "${pids[@]}"; do
  IFS='|' read -r pid image log <<< "$entry"
  wait "$pid"
  if tail -1 "$log" | grep -q '^PASS'; then
    printf '%-28s %s  %s\n' "$(tail -1 "$log")" "$image" "$(grep -E '^(probe|resolved|php[0-9.]+ ok):' "$log" | tr '\n' ' ')"
  else
    fail=$((fail+1)); printf 'FAIL  %s\n' "$image"; sed 's/^/      /' "$log" | tail -25
  fi
done
echo "logs: $LOGDIR"
rm -f "$BLOCK"
exit $fail
