#!/usr/bin/env bash
# Runs the panel's EnsurePHPRepository (Go) as root inside clean containers, with old
# PPA / sury entries planted, and checks the migration and the saved status.
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
BIN=$(mktemp -d)/services.test
(cd "$ROOT" && CGO_ENABLED=0 go test -c -o "$BIN" ./app/services/) || exit 2
CASES=("ubuntu:24.04|sury" "ubuntu:26.04|sury" "debian:13|sury" "ubuntu:25.10|distro")
fail=0
for c in "${CASES[@]}"; do
  IFS='|' read -r image expect <<< "$c"
  out=$(docker run --rm -v "$BIN:/t:ro" -e AKPANEL_CONTAINER_TESTS=1 -e EXPECT="$expect" -e LEGACY=1 "$image" bash -c '
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq >/dev/null && apt-get install -y -qq ca-certificates >/dev/null 2>&1
    mkdir -p /etc/apt/keyrings /etc/akpanel
    echo "deb [signed-by=/etc/apt/keyrings/akpanel-php.asc] https://ppa.launchpadcontent.net/ondrej/php/ubuntu noble main" > /etc/apt/sources.list.d/akpanel-php.list
    printf "Types: deb\nURIs: https://ppa.launchpadcontent.net/ondrej/php/ubuntu/\nSuites: noble\nComponents: main\n" > /etc/apt/sources.list.d/ondrej-ubuntu-php-noble.sources
    echo "deb [trusted=yes] https://packages.sury.org/php/ bogus main" > /etc/apt/sources.list.d/php.list
    touch /etc/apt/keyrings/akpanel-php.asc
    /t -test.run TestEnsurePHPRepositoryContainer -test.v -test.timeout 15m 2>&1' 2>&1)
  if echo "$out" | grep -q '^--- PASS'; then
    echo "PASS  $image  $(echo "$out" | grep -o 'status: source=[a-z]* supported=[a-z]* migrated=[a-z]*')"
  else
    fail=$((fail+1)); echo "FAIL  $image"; echo "$out" | tail -25 | sed 's/^/      /'
  fi
done
exit $fail
