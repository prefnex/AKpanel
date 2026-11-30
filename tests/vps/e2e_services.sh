#!/bin/bash
# Fresh-VPS checks for webmail, phpMyAdmin, FTP, per-site PHP and .user.ini (run inside the
# container after install.sh; expects the installer root password in /root/.rootpw).
# Problem #2 checks on the clean VPS. Prints CHECK lines.
A=https://127.0.0.1:2087; C=https://127.0.0.1:2083
TOK=$(curl -sk -X POST $A/api/auth/login -H "Content-Type: application/json" -d "{\"username\":\"root\",\"password\":\"$(cat /root/.rootpw)\"}" | sed -E 's/.*"token":"([^"]+)".*/\1/')
api(){ curl -sk -H "Authorization: Bearer $TOK" -H "Content-Type: application/json" "$@"; }
if ! id demo >/dev/null 2>&1; then
  api -X POST $A/api/users/provision -d '{"username":"demo","password":"DemoPass#2026x","email":"demo@demo.akp.test","main_domain":"demo.akp.test","package_id":"standard","create_mysql":true}' | head -c 300; echo
  for i in $(seq 1 90); do id demo >/dev/null 2>&1 && [ -f /etc/nginx/sites-available/demo.akp.test.conf ] && break; sleep 2; done
  sleep 15
fi
echo "CHECK account=$(id -u demo 2>/dev/null)"
# client login
CT=$(curl -sk -X POST $C/api/client/auth/login -H "Content-Type: application/json" -d '{"username":"demo","password":"DemoPass#2026x"}' | sed -E 's/.*"token":"([^"]+)".*/\1/')
capi(){ curl -sk -H "Authorization: Bearer $CT" -H "Content-Type: application/json" "$@"; }
echo "CHECK client_login=$( [ ${#CT} -gt 40 ] && echo ok || echo fail)"
# 1. Roundcube via panel proxy (both ports)
echo "CHECK roundcube_2087=$(curl -sk -o /tmp/rc.html -w '%{http_code}' $A/roundcube/) body=$(grep -c 'rcmloginuser\|Roundcube' /tmp/rc.html)"
echo "CHECK roundcube_2083=$(curl -sk -o /dev/null -w '%{http_code}' $C/roundcube/)"
echo "CHECK roundcube_loopback_php=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8086/)"
# webmail SSO: create mailbox then sso
capi -X POST $C/api/client/emails -d '{"email":"info@demo.akp.test","password":"MailPass#2026x","quota_mb":100}' | head -c 120; echo
SSO=$(capi "$C/api/client/emails/webmail-sso?email=info@demo.akp.test")
echo "SSO-RESP ${SSO:0:200}"
U=$(echo "$SSO" | grep -o '"url":"[^"]*"\|"redirect_url":"[^"]*"' | head -1 | cut -d'"' -f4 | sed 's/\\u0026/\&/g')
if [ -n "$U" ]; then
  case "$U" in http*) URL="$U";; *) URL="$C$U";; esac
  curl -sk -c /tmp/rcj -b /tmp/rcj -L -o /tmp/sso.html -w 'CHECK sso_final=%{http_code} %{url_effective}\n' "$URL"
  echo "CHECK sso_logged_in=$(grep -c 'rcmail.set_env\|_task=mail\|messagelist' /tmp/sso.html)"
fi
tail -3 /var/log/roundcube/akpanel-sso.log 2>/dev/null
ls -d /var/lib/roundcube/plugins/akpanel_sso && echo "CHECK sso_plugin_installed=yes"
# 2. phpMyAdmin
PMA=$(capi "$C/api/client/phpmyadmin/sso"); echo "PMA-RESP ${PMA:0:160}"
PU=$(echo "$PMA" | grep -o '/phpmyadmin/signon.php?token=[A-Za-z0-9]*' | head -1)
if [ -n "$PU" ]; then
  curl -sk -c /tmp/pj -b /tmp/pj -L -o /tmp/pma.html -w 'CHECK pma_final=%{http_code}\n' "$C$PU"
  echo "CHECK pma_controluser_errors=$(grep -c "Access denied for user 'pma'\|controluser" /tmp/pma.html)"
  echo "CHECK pma_title=$(grep -o '<title>[^<]*' /tmp/pma.html | head -1)"
fi
mysql -N -e "select concat(user,'@',host) from mysql.user where user='pma'" 2>/dev/null | tr '\n' ' '; echo
# 3. FTP
apt-get install -y -qq lftp >/dev/null 2>&1
echo hi > /tmp/f.txt
echo "CHECK ftp_primary=$(timeout 20 lftp -c 'set ssl:verify-certificate no; open -u demo,DemoPass#2026x 127.0.0.1; put /tmp/f.txt -o f.txt' >/dev/null 2>&1; echo $?)"
ls -l /home/demo/f.txt 2>/dev/null
capi -X POST $C/api/client/ftp/create -d '{"ftp_user":"dev","password":"FtpPass#2026x","sub_dir":"devdir","quota_mb":50}' | head -c 150; echo
echo "CHECK ftp_sub=$(timeout 20 lftp -c 'set ssl:verify-certificate no; open -u demo_dev,FtpPass#2026x 127.0.0.1; put /tmp/f.txt -o g.txt' >/dev/null 2>&1; echo $?) owner=$(stat -c %U /home/demo/devdir 2>/dev/null)"
# 4. Per-site PHP
capi -X POST $C/api/client/websites -d '{"domain":"shop.demo.akp.test"}' | head -c 150; echo
sleep 3
capi $C/api/client/websites | grep -o '"domain":"[^"]*","document_root":"[^"]*","php_version":"[^"]*","php_override":"[^"]*"'
R=$(capi -X POST $C/api/client/websites/php -d '{"domain":"shop.demo.akp.test","version":"8.4"}'); echo "PHPSET $R"
sleep 2
echo "CHECK shop_vhost_sock=$(grep -o 'php8\.[0-9]-fpm-demo.sock' /etc/nginx/sites-available/shop.demo.akp.test.conf | head -1) main_vhost_sock=$(grep -o 'php8\.[0-9]-fpm-demo.sock' /etc/nginx/sites-available/demo.akp.test.conf | head -1)"
echo "CHECK pools=$(systemctl list-units 'akpanel-php*-demo.service' --no-legend --plain | awk '{print $1"="$4}' | tr '\n' ' ')"
SHOPROOT=$(grep -o '^\s*root [^;]*' /etc/nginx/sites-available/shop.demo.akp.test.conf | tail -1 | awk '{print $2}'); MAINROOT=$(grep -o '^\s*root [^;]*' /etc/nginx/sites-available/demo.akp.test.conf | tail -1 | awk '{print $2}'); echo "roots $SHOPROOT $MAINROOT"
echo '<?php echo PHP_VERSION;' > $SHOPROOT/v.php; echo '<?php echo PHP_VERSION;' > $MAINROOT/v.php; chown demo:demo $SHOPROOT/v.php $MAINROOT/v.php
echo "CHECK shop_runs=$(curl -sk -H 'Host: shop.demo.akp.test' https://127.0.0.1/v.php?x=$RANDOM) main_runs=$(curl -sk -H 'Host: demo.akp.test' https://127.0.0.1/v.php?x=$RANDOM)"
# switch back to account version
capi -X POST $C/api/client/websites/php -d '{"domain":"shop.demo.akp.test","version":""}' | head -c 150; echo
sleep 2
echo "CHECK shop_after_reset=$(curl -sk -H 'Host: shop.demo.akp.test' https://127.0.0.1/v.php?x=$RANDOM) pools_after=$(systemctl list-units 'akpanel-php*-demo.service' --no-legend --plain | awk '{print $1"="$4}' | tr '\n' ' ')"
# account-wide switch
capi -X POST $C/api/client/php/config -d '{"version":"8.4"}' | head -c 150; echo
sleep 2
echo "CHECK account_84_main=$(curl -sk -H 'Host: demo.akp.test' https://127.0.0.1/v.php?x=$RANDOM) pools=$(systemctl list-units 'akpanel-php*-demo.service' --no-legend --plain | awk '{print $1"="$4}' | tr '\n' ' ')"
# 5. .user.ini symlink attack via PHP settings
echo secret > /root/target.txt; chmod 600 /root/target.txt
rm -f $MAINROOT/.user.ini; su -s /bin/sh demo -c "ln -s /root/target.txt $MAINROOT/.user.ini"
R=$(capi -X POST $C/api/client/php/config -d '{"memory_limit":128}'); echo "INI ${R:0:160}"
echo "CHECK root_file_intact=$(cat /root/target.txt) owner=$(stat -c %U /root/target.txt)"
# 6. cpanel subdomain cert
echo "CHECK cpanel_cert=$(grep -m1 ssl_certificate /etc/nginx/sites-available/cpanel.demo.akp.test.conf 2>/dev/null | awk '{print $2}')"
echo "CHECK tools_version=$(cat /etc/akpanel/php_tools.conf)"

# account limits: cgroup slice follows overrides, quota suspends and lifts
api -X POST $A/api/users/update -d '{"username":"demo","overrides":{"memory_mb":256,"cpu_percent":50}}' >/dev/null
cg=/sys/fs/cgroup$(systemctl show -P ControlGroup akpuser-demo.slice)
echo "CHECK slice_memory=$(cat $cg/memory.max) cpu=$(cat $cg/cpu.max | tr ' ' '/')"
api -X POST $A/api/users/update -d '{"username":"demo","overrides":{"disk_quota_mb":1}}' >/dev/null
echo "CHECK over_quota_status=$(python3 -c 'import json;u=[x for x in json.load(open("/etc/akpanel/users.json")) if x["username"]=="demo"][0];print(u["status"],u.get("suspend_kind"))') site=$(curl -sk -o /dev/null -w '%{http_code}' -H 'Host: demo.akp.test' https://127.0.0.1/)"
echo "CHECK upload_blocked=$(echo x > /tmp/x.txt; curl -sk -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $CT" -F file=@/tmp/x.txt -F dest_dir=/home/demo $C/api/client/files/upload)"
api -X POST $A/api/users/update -d '{"username":"demo","overrides":{}}' >/dev/null
echo "CHECK lifted=$(python3 -c 'import json;u=[x for x in json.load(open("/etc/akpanel/users.json")) if x["username"]=="demo"][0];print(u["status"])') site=$(curl -sk -o /dev/null -w '%{http_code}' -H 'Host: demo.akp.test' https://127.0.0.1/)"

# database users: a user with SELECT only cannot create tables
capi -X POST $C/api/client/databases -d '{"database_name":"e2e"}' >/dev/null
capi -X POST $C/api/client/databases/users -d '{"user":"e2er","password":"E2eReader#2026"}' >/dev/null
capi -X POST $C/api/client/databases/grant -d '{"user":"demo_e2er","database":"demo_e2e","privileges":["SELECT"]}' >/dev/null
echo "CHECK db_readonly_create=$(MYSQL_PWD='E2eReader#2026' mysql -h127.0.0.1 -u demo_e2er -e 'CREATE TABLE demo_e2e.t(a int)' 2>&1 | grep -c 'command denied')"
capi -X POST $C/api/client/databases/users/delete -d '{"user":"demo_e2er"}' >/dev/null
capi -X POST $C/api/client/databases/delete -d '{"database_name":"demo_e2e"}' >/dev/null

# DNS: zones are dynamic (DNS-01 for wildcard certificates) and panel edits still load
Z=demo.akp.test; K=/etc/bind/keys/akpanel-acme.conf; [ -f $K ] || K=/etc/bind/akpanel-acme.key
echo "CHECK zone_file=$(grep -A2 "zone \"$Z\"" /etc/bind/named.conf.local | grep -o '/var/lib/bind/zones/[^"]*')"
printf "server 127.0.0.1\nupdate add _acme-challenge.$Z. 60 IN TXT \"e2e\"\nsend\n" | nsupdate -k $K
echo "CHECK dns01_txt=$(dig +short @127.0.0.1 TXT _acme-challenge.$Z)"
s0=$(dig +short @127.0.0.1 SOA $Z | cut -d' ' -f3)
api -X POST $A/api/dns/record -d "{\"domain\":\"$Z\",\"name\":\"e2eprobe\",\"type\":\"A\",\"value\":\"10.20.30.40\",\"ttl\":300}" >/dev/null
echo "CHECK dns_edit_live=$(dig +short @127.0.0.1 A e2eprobe.$Z) serial_up=$([ "$(dig +short @127.0.0.1 SOA $Z | cut -d' ' -f3)" -gt "$s0" ] && echo yes || echo no)"
printf "server 127.0.0.1\nupdate delete _acme-challenge.$Z. TXT\nsend\n" | nsupdate -k $K
