#!/bin/bash
# Backup system checks on a fresh VPS: local + S3 + SFTP storage, restore, retention, client
# permissions, panel job, scheduler. Usage: S3IP=<seaweedfs/minio ip> bash e2e_backups.sh
S3IP=${S3IP:?set S3IP to the S3 server address}
A=https://127.0.0.1:2087; C=https://127.0.0.1:2083
TOK=$(curl -sk -X POST $A/api/auth/login -H "Content-Type: application/json" -d "{\"username\":\"root\",\"password\":\"$(cat /root/.rootpw)\"}" | sed -E 's/.*"token":"([^"]+)".*/\1/')
api(){ curl -sk -H "Authorization: Bearer $TOK" -H "Content-Type: application/json" "$@"; }
CT=$(curl -sk -X POST $C/api/client/auth/login -H "Content-Type: application/json" -d '{"username":"demo","password":"DemoPass#2026x"}' | sed -E 's/.*"token":"([^"]+)".*/\1/')
capi(){ curl -sk -H "Authorization: Bearer $CT" -H "Content-Type: application/json" "$@"; }
jq_(){ python3 -c "import json,sys; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
wait_run(){ # $1 run id, $2 api fn (api|capi), $3 path
  for i in $(seq 1 120); do st=$($2 "$3?id=$1" | jq_ 'd["data"]["status"]'); case $st in success|failed|partial) break;; esac; sleep 2; done
  echo "$st"
}
MAIN=/home/demo/domains/demo.akp.test/public_html
# data
mysql -e "CREATE DATABASE IF NOT EXISTS demo_shop; CREATE TABLE IF NOT EXISTS demo_shop.orders(id int primary key, item varchar(50)); REPLACE INTO demo_shop.orders VALUES (1,'laptop'),(2,'phone'),(3,'كتاب عربي');"
su -s /bin/sh demo -c "echo 'precious data' > $MAIN/important.txt; mkdir -p $MAIN/wp-content/cache; head -c 2000000 /dev/urandom > $MAIN/wp-content/cache/junk.bin"
# destinations
echo "S3 $(api -X POST $A/api/backups/destinations -d "{\"name\":\"Test S3\",\"type\":\"s3\",\"enabled\":true,\"endpoint\":\"$S3IP:8333\",\"region\":\"us-east-1\",\"bucket\":\"akp-backups\",\"prefix\":\"server1\",\"access_key\":\"akpbackup\",\"insecure\":true,\"secret\":\"akpbackupsecret123\"}" | head -c 160)"
echo "SFTP $(api -X POST $A/api/backups/destinations -d '{"name":"Test SFTP","type":"sftp","enabled":true,"host":"127.0.0.1","port":22,"username":"bkp","auth_type":"password","remote_path":"akpanel-backups","secret":"SftpPass#2026"}' | head -c 160)"
DESTS=$(api $A/api/backups/destinations)
S3ID=$(echo "$DESTS" | jq_ '[x["id"] for x in d["data"] if x["type"]=="s3"][0]'); SFID=$(echo "$DESTS" | jq_ '[x["id"] for x in d["data"] if x["type"]=="sftp"][0]')
echo "CHECK dest_test_local=$(api -X POST $A/api/backups/destinations/test -d '{"id":"local"}' | jq_ 'd["status"]')"
echo "CHECK dest_test_s3=$(api -X POST $A/api/backups/destinations/test -d "{\"id\":\"$S3ID\"}" | jq_ 'd.get("status")+" "+d.get("message","")')"
echo "CHECK dest_test_sftp=$(api -X POST $A/api/backups/destinations/test -d "{\"id\":\"$SFID\"}" | jq_ 'd.get("status")+" "+d.get("message","")')"
echo "CHECK sftp_hostkey_pinned=$(api $A/api/backups/destinations | jq_ '[bool(x.get("host_key")) for x in d["data"] if x["type"]=="sftp"][0]')"
echo "CHECK secrets_not_in_json=$(grep -c 'akpbackupsecret123\|SftpPass' /etc/akpanel/backups/destinations.json)"
# job
J=$(api -X POST $A/api/backups/jobs -d "{\"name\":\"Nightly demo\",\"kind\":\"accounts\",\"accounts\":[\"demo\"],\"enabled\":true,\"retention\":2,\"compression\":\"fast\",\"destinations\":[\"local\",\"$S3ID\",\"$SFID\"],\"schedule\":{\"frequency\":\"daily\",\"hour\":3,\"minute\":0},\"contents\":{\"files\":true,\"databases\":true,\"email\":true,\"config\":true,\"skip_caches\":true}}")
JID=$(echo "$J" | jq_ 'd["data"]["id"]'); echo "JOB $JID next=$(echo "$J" | jq_ 'd["data"]["next_run_at"]')"
T0=$(date +%s); R=$(api -X POST $A/api/backups/jobs/run -d "{\"id\":\"$JID\"}" | jq_ 'd["run_id"]')
echo "CHECK run1=$(wait_run $R api $A/api/backups/run) in $(( $(date +%s)-T0 ))s"
api "$A/api/backups/run?id=$R" | jq_ '"\n".join(d["data"]["log"])' | sed 's/^/    /'
F=$(ls -t /var/backups/akpanel/demo/*.tar.zst | head -1); echo "ARCHIVE $F $(stat -c %s $F) bytes"
LIST=$(tar --zstd -tf $F)
echo "CHECK has_manifest=$(echo "$LIST" | grep -c '^manifest.json$') has_sql=$(echo "$LIST" | grep -c '^databases/demo_shop.sql$') has_file=$(echo "$LIST" | grep -c 'files/domains/demo.akp.test/public_html/important.txt') has_mail=$(echo "$LIST" | grep -c '^email/demo.akp.test/info/') cache_skipped=$(echo "$LIST" | grep -c 'wp-content/cache/junk') has_config=$(echo "$LIST" | grep -c '^config/account.json')"
echo "CHECK sftp_copy=$(ls /home/bkp/akpanel-backups/demo/ | wc -l) s3_copies=$(api "$A/api/backups/archives?account=demo" | jq_ 'len(d["data"][0]["destinations"])')"
echo "CHECK archive_perms=$(stat -c %a $F)"
# damage, then restore
rm -f $MAIN/important.txt; echo hacked > $MAIN/index.php; mysql -e "DELETE FROM demo_shop.orders"
AID=$(api "$A/api/backups/archives?account=demo" | jq_ 'd["data"][0]["id"]')
R=$(api -X POST $A/api/backups/restore -d "{\"archive_id\":\"$AID\",\"files\":true,\"overwrite\":true,\"databases\":[\"demo_shop\"],\"email\":true}" | jq_ 'd.get("run_id") or d')
echo "CHECK restore=$(wait_run $R api $A/api/backups/run)"
api "$A/api/backups/run?id=$R" | jq_ '"\n".join(d["data"]["log"][-4:])' | sed 's/^/    /'
echo "CHECK restored_file=$(cat $MAIN/important.txt 2>/dev/null) owner=$(stat -c %U $MAIN/important.txt 2>/dev/null) index_restored=$(grep -c hacked $MAIN/index.php) rows=$(mysql -N -e 'select count(*) from demo_shop.orders') arabic=$(mysql -N -e 'select item from demo_shop.orders where id=3')"
# restore from remote copy only (local file removed)
rm -f $F; rm -f $MAIN/important.txt
R=$(api -X POST $A/api/backups/restore -d "{\"archive_id\":\"$AID\",\"files\":true,\"files_path\":\"domains/demo.akp.test/public_html/important.txt\",\"overwrite\":false}" | jq_ 'd.get("run_id")')
echo "CHECK restore_from_remote=$(wait_run $R api $A/api/backups/run) file=$(cat $MAIN/important.txt 2>/dev/null)"
# retention: two more runs -> 2 kept everywhere
for n in 2 3; do R=$(api -X POST $A/api/backups/jobs/run -d "{\"id\":\"$JID\"}" | jq_ 'd["run_id"]'); echo "run$n=$(wait_run $R api $A/api/backups/run)"; sleep 1; done
echo "CHECK retention_index=$(api "$A/api/backups/archives?account=demo" | jq_ 'len([a for a in d["data"] if a["job_id"]=="'$JID'"])') local_files=$(ls /var/backups/akpanel/demo/ | grep -c "$JID") sftp_files=$(ls /home/bkp/akpanel-backups/demo/ | grep -c "$JID")"
# client side (package standard: access + own jobs)
echo "CHECK client_perm=$(capi $C/api/client/backups | jq_ 'd["permissions"]')"
echo "CHECK client_sees=$(capi $C/api/client/backups | jq_ 'str(len(d["archives"]))+" archives, dests="+",".join(x["id"] for x in d["destinations"])')"
echo "CHECK client_job_on_s3=$(capi -X POST $C/api/client/backups/jobs -d "{\"name\":\"mine\",\"enabled\":true,\"destinations\":[\"$S3ID\"],\"schedule\":{\"frequency\":\"daily\"},\"contents\":{\"files\":true}}" | jq_ 'd["message"]')"
echo "CHECK client_job_foreign_db=$(capi -X POST $C/api/client/backups/jobs -d '{"name":"mine","enabled":true,"destinations":["local"],"schedule":{"frequency":"daily"},"contents":{"databases":true,"database_names":["akpanel"]}}' | jq_ 'd["message"]')"
echo "CHECK client_job_hourly=$(capi -X POST $C/api/client/backups/jobs -d '{"name":"mine","enabled":true,"destinations":["local"],"schedule":{"frequency":"hourly"},"contents":{"files":true}}' | jq_ 'd["message"]')"
CJ=$(capi -X POST $C/api/client/backups/jobs -d '{"name":"Only DB","enabled":true,"retention":50,"destinations":["local"],"schedule":{"frequency":"weekly","weekday":5,"hour":2},"contents":{"databases":true,"database_names":["demo_shop"]}}')
echo "CHECK client_job_saved=$(echo "$CJ" | jq_ 'd["data"]["name"]+" retention="+str(d["data"]["retention"])+" owner="+d["data"]["owner"]')"
CJID=$(echo "$CJ" | jq_ 'd["data"]["id"]')
R=$(capi -X POST $C/api/client/backups/jobs/run -d "{\"id\":\"$CJID\"}" | jq_ 'd["run_id"]')
echo "CHECK client_run=$(wait_run $R capi $C/api/client/backups/run)"
CAID=$(capi $C/api/client/backups | jq_ '[a["id"] for a in d["archives"] if a["job_id"]=="'$CJID'"][0]')
SZ=$(capi -o /tmp/dl.tar.zst -w '%{size_download}' "$C/api/client/backups/download?id=$CAID"); echo "CHECK client_download=$SZ bytes $(tar --zstd -tf /tmp/dl.tar.zst | tr '\n' ' ')"
echo "CHECK client_cannot_run_root_job=$(capi -X POST $C/api/client/backups/jobs/run -d "{\"id\":\"$JID\"}" | jq_ 'd["message"]')"
echo "CHECK client_cannot_delete_root_archive=$(capi -X POST $C/api/client/backups/archives/delete -d "{\"id\":\"$AID\"}" | jq_ 'd["message"]')"
echo "CHECK root_sees_other=$(api -o /dev/null -w '%{http_code}' $A/api/backups/jobs) client_root_api=$(capi -o /dev/null -w '%{http_code}' $C/api/backups/jobs)"
# panel job
PJ=$(api -X POST $A/api/backups/jobs -d '{"name":"Panel config","kind":"panel","enabled":true,"destinations":["local"],"schedule":{"frequency":"weekly"},"retention":3}' | jq_ 'd["data"]["id"]')
R=$(api -X POST $A/api/backups/jobs/run -d "{\"id\":\"$PJ\"}" | jq_ 'd["run_id"]'); echo "CHECK panel_run=$(wait_run $R api $A/api/backups/run) has_etc=$(tar --zstd -tf $(ls -t /var/backups/akpanel/_panel/*.tar.zst | head -1) | grep -c '^panel/etc/akpanel/')"
# scheduler: hourly at next minute
M=$(( ($(date +%-M) + 1) % 60 ))
SJ=$(api -X POST $A/api/backups/jobs -d "{\"name\":\"Sched test\",\"kind\":\"accounts\",\"accounts\":[\"demo\"],\"enabled\":true,\"destinations\":[\"local\"],\"schedule\":{\"frequency\":\"hourly\",\"every_hours\":1,\"minute\":$M},\"contents\":{\"config\":true}}" | jq_ 'd["data"]["id"]')
for i in $(seq 1 60); do n=$(api "$A/api/backups/runs" | jq_ 'len([r for r in d["data"] if r["job_id"]=="'$SJ'" and r["trigger"]=="schedule" and r["status"]=="success"])'); [ "$n" -ge 1 ] && break; sleep 5; done
echo "CHECK scheduler_fired=$n next=$(api $A/api/backups/jobs | jq_ '[j["next_run_at"] for j in d["data"] if j["id"]=="'$SJ'"][0]')"
# plan without own jobs: starter = access only
python3 -c "
import json; p='/etc/akpanel/packages.json'; l=json.load(open(p))
for x in l:
    x.setdefault('backup_access', True); x.setdefault('backup_self', True)
    if x['id']=='starter': x['backup_access']=True; x['backup_self']=False
json.dump(l,open(p,'w'),indent=2)"
api -X POST $A/api/users/change-package -d '{"username":"demo","package_id":"starter"}' | head -c 100; echo
echo "CHECK starter_perm=$(capi $C/api/client/backups | jq_ 'd["permissions"]') save=$(capi -X POST $C/api/client/backups/jobs -d '{"name":"x","enabled":true,"destinations":["local"],"contents":{"files":true}}' | jq_ 'd["message"]') quick=$(capi -X POST $C/api/client/backups/generate -d '{}' | jq_ 'd["message"]')"
api -X POST $A/api/users/change-package -d '{"username":"demo","package_id":"standard"}' >/dev/null
