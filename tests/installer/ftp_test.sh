#!/usr/bin/env bash
# Configures pure-ftpd with the panel's Go code inside clean containers, then checks real
# FTP logins: primary + sub-account upload, sub-account quota, wrong password, TLS, chroot.
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
BIN=$(mktemp -d)/services.test
(cd "$ROOT" && CGO_ENABLED=0 go test -c -o "$BIN" ./app/services/) || exit 2
fail=0
for image in ubuntu:24.04 ubuntu:26.04 debian:13; do
  out=$(docker run --rm --privileged -v "$BIN:/t:ro" -e AKPANEL_CONTAINER_TESTS=1 "$image" bash -c '
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq >/dev/null && apt-get install -y -qq pure-ftpd lftp openssl procps >/dev/null 2>&1
    useradd -m -d /home/alice -s /bin/bash alice
    mkdir -p /home/alice/domains/a.com/public_html && chown -R alice:alice /home/alice/domains
    /t -test.run TestFTPContainer -test.v 2>&1 | tail -5
    /usr/sbin/pure-ftpd-wrapper >/tmp/w.log 2>&1 &
    sleep 2
    pgrep -x pure-ftpd >/dev/null && echo "CHECK daemon=running" || { echo "CHECK daemon=down"; cat /tmp/w.log; }
    f(){ timeout 25 lftp -c "set ssl:verify-certificate no; set net:max-retries 1; $1" >/tmp/o 2>&1; echo $?; }
    head -c 6 /dev/urandom > /tmp/small; head -c 3000000 /dev/urandom > /tmp/big
    echo "CHECK primary_upload=$(f "set ftp:ssl-allow no; open -u alice,Pass1234! 127.0.0.1; cd domains/a.com/public_html; put /tmp/small -o up.txt")"
    echo "CHECK primary_tls=$(f "set ftp:ssl-force yes; open -u alice,Pass1234! 127.0.0.1; ls")"
    echo "CHECK wrong_password=$(f "set ftp:ssl-allow no; open -u alice,nope 127.0.0.1; ls")"
    echo "CHECK sub_upload=$(f "set ftp:ssl-allow no; open -u alice_dev,Sub12345! 127.0.0.1; put /tmp/small -o s.txt")"
    echo "CHECK sub_quota_big=$(f "set ftp:ssl-allow no; open -u alice_dev,Sub12345! 127.0.0.1; put /tmp/big -o big.bin")"
    f "set ftp:ssl-allow no; open -u alice_dev,Sub12345! 127.0.0.1; cd ..; cls -1" >/dev/null; echo "CHECK sub_chroot_listing=$(tr "\n" " " </tmp/o)"
    echo "CHECK owner_up=$(stat -c %U /home/alice/domains/a.com/public_html/up.txt 2>/dev/null) owner_sub=$(stat -c %U /home/alice/uploads-new/s.txt 2>/dev/null) big=$(stat -c %s /home/alice/uploads-new/big.bin 2>/dev/null || echo none)"
  ' 2>&1)
  ok=1
  echo "$out" | grep -q -- "--- PASS: TestFTPContainer" || ok=0
  for want in "daemon=running" "primary_upload=0" "primary_tls=0" "wrong_password=1" "sub_upload=0" "owner_up=alice owner_sub=alice"; do
    echo "$out" | grep -q "CHECK .*$want" || ok=0
  done
  echo "$out" | grep -q "sub_quota_big=0" && ok=0
  echo "$out" | grep -q "sub_chroot_listing=.*domains" && ok=0
  if [ $ok = 1 ]; then echo "PASS  $image"; else fail=$((fail+1)); echo "FAIL  $image"; fi
  echo "$out" | grep -E "CHECK|---|ftp_container_test" | sed 's/^/      /'
done
exit $fail
