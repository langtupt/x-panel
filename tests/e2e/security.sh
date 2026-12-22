#!/usr/bin/env bash
# Attacks on the fixes of docs/security-review-2026-12-22.md, plus a sweep of
# the API: no session, no CSRF header, admin-only routes, other accounts' ids.
set -u
B=https://127.0.0.1:8888
H=(-H X-XPanel:1 -H Content-Type:application/json)
FAIL=0
c() { local jar=$1 m=$2 p=$3 d=${4:-}
  curl -sk -b /tmp/$jar -c /tmp/$jar -o /tmp/out -w '%{http_code}' "${H[@]}" -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAIL=1; }
expect() { [ "$1" = "$2" ] && ok "$3 ($1)" || { bad "$3: got $1, want $2"; head -c 300 /tmp/out; echo; }; }
op() { c "$1" POST /files/op "{\"request\":$2}"; }
helpers() { pgrep -f "xpanel-agent fshelper /home/$1 " | tr '\n' ' '; }
hold() { # user count: freeze that user's file helpers as soon as they start
  for _ in $(seq 1 400); do
    [ "$(helpers "$1" | wc -w)" -ge "$2" ] && { kill -STOP $(helpers "$1"); return 0; }
    sleep 0.01
  done; return 1; }
resume() { kill -CONT $(helpers "$1") 2>/dev/null; }
wait_task() { local st; for _ in $(seq 1 120); do st=$(curl -sk -b /tmp/admin "${H[@]}" "$B/api/tasks/$1" | jq -r .status)
  [ "$st" = done ] && return 0; [ "$st" = failed ] && return 1; sleep 1; done; return 1; }

c admin POST /auth/login '{"username":"admin","password":"Admin@123!"}' >/dev/null
. "$(dirname "$0")/lib.sh"; xp_cleanup_on_exit "seca secb secr1 secr2 secres" "SecSmall" "SecRes"
mk() { c "$1" POST /users "$2" >/dev/null; jq .id /tmp/out; }
login() { c "$1" POST /auth/login "{\"username\":\"$1\",\"password\":\"Client12345\"}" >/dev/null; }
A=$(mk admin '{"username":"seca","password":"Client12345","role":"user"}')
O=$(mk admin '{"username":"secb","password":"Client12345","role":"user"}')
RES=$(mk admin '{"username":"secres","password":"Client12345","role":"reseller"}')
for u in seca secb secres; do login $u; done

echo "### domain claims"
site() { c "$1" POST /sites "{\"domain\":\"$2\",\"aliases\":[${3:-}],\"app_type\":\"html\",\"doc_root\":\"\"${4:-}}"; }
expect "$(site seca shop.sec-example.com)" 201 "A hosts shop.sec-example.com"; SA=$(jq .id /tmp/out)
expect "$(site secb gmail.com)" 400 "website gmail.com refused"
expect "$(site secb mail.google.com)" 400 "subdomain of a public provider refused"
expect "$(site secb b.sec-example.net '"gmail.com"')" 400 "gmail.com as an alias refused"
expect "$(site secb evil.shop.sec-example.com)" 409 "subdomain of A's domain refused"
expect "$(site secb sec-example.net)" 201 "B hosts its own domain"; SB=$(jq .id /tmp/out)
expect "$(c secb PUT /sites/$SB '{"aliases":["GMAIL.com"],"app_type":"html","doc_root":""}')" 400 "adding gmail.com later refused"
expect "$(c secb PUT /sites/$SB '{"aliases":["x.shop.sec-example.com"],"app_type":"html","doc_root":""}')" 409 "adding A's subdomain later refused"
expect "$(c secb PUT /sites/$SB '{"aliases":["www.sec-example.net"],"app_type":"html","doc_root":""}')" 200 "own subdomain still fine"
expect "$(site seca blog.shop.sec-example.com)" 201 "A's own subdomain as a second site"
c secres POST /packages '{"name":"SecRes","kind":"user","disk_mb":100,"max_sites":5}' >/dev/null; RP=$(jq .id /tmp/out)
R1=$(mk secres "{\"username\":\"secr1\",\"password\":\"Client12345\",\"role\":\"user\",\"package_id\":$RP}")
R2=$(mk secres "{\"username\":\"secr2\",\"password\":\"Client12345\",\"role\":\"user\",\"package_id\":$RP}")
expect "$(site secres agency.sec-example.org "" ",\"user_id\":$R1")" 201 "reseller: domain for one customer"
expect "$(site secres c2.agency.sec-example.org "" ",\"user_id\":$R2")" 201 "reseller: its subdomain for another customer"
expect "$(site secres x.shop.sec-example.com "" ",\"user_id\":$R2")" 409 "reseller: subdomain of a foreign customer refused"

echo "### FTP backup destination"
python3 - <<'PY' &
import socket
s = socket.socket(socket.AF_INET6); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0); s.bind(('::', 2121)); s.listen(); s.settimeout(40)
try:
    while True:
        c, a = s.accept(); open('/tmp/ssrf-hit', 'a').write(a[0] + '\n'); c.close()
except OSError: pass
PY
LISTENER=$!; rm -f /tmp/ssrf-hit; sleep 1
sed -i '/xp-sec-test/d' /etc/hosts; echo "127.0.0.1 loop.sec-example.com # xp-sec-test" >> /etc/hosts; sleep 6 # Go caches this file for 5 s
dest() { c seca PUT /backups/destination "{\"destination\":\"ftp\",\"host\":\"$1\",\"port\":$2,\"user\":\"$3\",\"password\":\"$4\",\"dir\":\"\",\"tls\":$5,\"insecure\":$5}"; }
for h in 127.0.0.1 localhost '[::1]' 0.0.0.0 127.1 2130706433 0x7f000001 '[::ffff:127.0.0.1]' loop.sec-example.com 169.254.169.254; do
  expect "$(dest "$h" 2121 u p false)" 400 "destination $h refused"
done
c seca PUT /backups/destination '{"destination":"ftp","host":"loop.sec-example.com","port":2121,"user":"u","password":"p","dir":"","tls":false,"insecure":false}' >/dev/null
grep -q "không phân giải" /tmp/out && bad "test host name did not resolve" || ok "the name was resolved and refused by address"
[ ! -e /tmp/ssrf-hit ] && ok "no connection reached the local port" || bad "SSRF reached the local port: $(sort -u /tmp/ssrf-hit)"
kill $LISTENER 2>/dev/null
LAN=$(hostname -I | awk '{print $1}')
echo "$LAN ftp.sec-example.com # xp-sec-test" >> /etc/hosts; sleep 6
c seca POST /ftp '{"name":"bk","dir":"tmp","password":"FtpPass12345"}' >/dev/null
expect "$(dest ftp.sec-example.com 21 seca_bk FtpPass12345 true)" 200 "a real FTPS destination by name still works"
expect "$(dest "$LAN" 21 seca_bk FtpPass12345 true)" 200 "… and by address"
expect "$(dest ftp.sec-example.com 21 seca_bk WrongPass12345 true)" 400 "wrong FTP password reported"
sed -i '/xp-sec-test/d' /etc/hosts

echo "### long operations"
cd /tmp && rm -rf sl && mkdir -p sl/d && echo hello > sl/d/f.txt && head -c 90000000 /dev/urandom > sl/d/big && (cd sl && tar -czf /tmp/long.tgz d)
curl -sk -b /tmp/seca -H X-XPanel:1 --data-binary @/tmp/long.tgz "$B/api/files/upload?path=/www/long.tgz" -o /dev/null
(timeout 3 curl -sk -b /tmp/seca "${H[@]}" -d '{"request":{"op":"extract","path":"/www/long.tgz","to":"/www/gone"}}' "$B/api/files/op" -o /dev/null) &
hold seca 1 || bad "helper not seen"
sleep 4; resume seca; sleep 3
[ "$(cat /home/seca/www/gone/d/f.txt 2>/dev/null)" = hello ] && ok "extraction survives a closed browser" || bad "extraction died with the client"
curl -sk -b /tmp/seca "${H[@]}" -d '{"request":{"op":"extract","path":"/www/long.tgz","to":"/www/slow"}}' "$B/api/files/op" -o /tmp/slow.out -w '%{http_code}' > /tmp/slow.code & W=$!
hold seca 1 || bad "helper not seen"
sleep "${XP_LONG:-130}"; resume seca; wait $W
expect "$(cat /tmp/slow.code)" 200 "extraction may take longer than the former 120 s"
[ -f /home/seca/www/slow/d/big ] && ok "slow extraction complete" || bad "slow extraction incomplete"
for i in 1 2 3; do curl -sk -b /tmp/seca "${H[@]}" -d "{\"request\":{\"op\":\"extract\",\"path\":\"/www/long.tgz\",\"to\":\"/www/p$i\"}}" "$B/api/files/op" -o /dev/null & P[$i]=$!
  hold seca $i || bad "helper $i not seen"; done
expect "$(op seca '{"op":"extract","path":"/www/long.tgz","to":"/www/p4"}')" 400 "a fourth long operation is refused"
expect "$(op seca '{"op":"list","path":"/www"}')" 200 "browsing still works meanwhile"
resume seca; wait "${P[@]}"
expect "$(op seca '{"op":"extract","path":"/www/long.tgz","to":"/www/p4"}')" 200 "slots are released"
(curl -sk -b /tmp/seca "${H[@]}" -d '{"request":{"op":"extract","path":"/www/long.tgz","to":"/www/term"}}' "$B/api/files/op" -o /dev/null) & W=$!
hold seca 1; kill -TERM $(helpers seca); resume seca; wait $W
if [ -e /home/seca/www/term ] && [ ! -f /home/seca/www/term/d/big ]; then bad "stopped extraction left part of the tree"; else ok "a stopped extraction leaves all or nothing"; fi

echo "### quota"
c admin POST /packages '{"name":"SecSmall","kind":"user","disk_mb":150,"max_sites":5}' >/dev/null; PK=$(jq .id /tmp/out)
expect "$(c admin PATCH /users/$O/package "{\"package_id\":$PK}")" 200 "150 MB package"
python3 -c "import zipfile;z=zipfile.ZipFile('/tmp/fat.zip','w',zipfile.ZIP_DEFLATED);z.writestr('a/small.txt','x');z.writestr('a/fat.bin',b'0'*200000000);z.close()"
curl -sk -b /tmp/secb -H X-XPanel:1 --data-binary @/tmp/fat.zip "$B/api/files/upload?path=/www/fat.zip" -o /dev/null
expect "$(op secb '{"op":"extract","path":"/www/fat.zip","to":"/www/fat"}')" 400 "archive larger than the quota refused"
grep -q "dung lượng" /tmp/out && ok "says the disk is full" || { bad "unclear message"; cat /tmp/out; }
[ ! -e /home/secb/www/fat ] && [ -z "$(find /home/secb -name '.xpanel-*')" ] && ok "nothing left behind" || bad "leftovers after a full quota"
head -c 200000000 /dev/zero > /tmp/fat.bin
expect "$(curl -sk -b /tmp/secb -H X-XPanel:1 --data-binary @/tmp/fat.bin "$B/api/files/upload?path=/www/fat.bin" -o /tmp/out -w '%{http_code}')" 400 "upload over the quota refused"
[ ! -e /home/secb/www/fat.bin ] && ok "no truncated upload" || bad "truncated upload"

echo "### symlink swap while the agent works as root"
rm -rf /var/tmp/victim; mkdir -m 755 /var/tmp/victim
cat > /var/tmp/swap.sh <<'SH'
cd /home/seca/www || exit
while :; do mv shop.sec-example.com hid; ln -s /var/tmp/victim shop.sec-example.com; rm shop.sec-example.com; mv hid shop.sec-example.com; done 2>/dev/null
SH
runuser -u seca -- timeout 25 bash /var/tmp/swap.sh &
SW=$!; for i in $(seq 1 25); do c seca PUT /sites/$SA "{\"aliases\":[],\"app_type\":\"html\",\"doc_root\":\"r$i\"}" >/dev/null; done
kill $SW 2>/dev/null; pkill -u seca -f swap.sh; sleep 1
[ -z "$(ls -A /var/tmp/victim)" ] && [ "$(stat -c %U /var/tmp/victim)" = root ] && ok "nothing created or chowned outside the home" || bad "escaped: $(ls -la /var/tmp/victim)"
rm -rf /var/tmp/victim /var/tmp/swap.sh

if grep -q pebble /etc/xpanel/agent.env 2>/dev/null && pgrep -x pebble-linux >/dev/null; then
  echo "### suspended while a certificate is being issued"
  web() { curl -s -o /tmp/body -w '%{http_code}' -H "Host: sec-example.net" http://127.0.0.1/; }
  pkill -STOP -x pebble-linux
  c secb POST /sites/$SB/ssl >/dev/null; T=$(jq .id /tmp/out); sleep 3
  expect "$(c admin PATCH /users/$O/status '{"status":"suspended"}')" 200 "suspend during the request"
  before=$(web); pkill -CONT -x pebble-linux; wait_task "$T" && ok "certificate issued" || bad "certificate task failed"
  after=$(curl -sk --resolve sec-example.net:443:127.0.0.1 -o /tmp/body -w '%{http_code}' https://sec-example.net/)
  [ "$after" = "$before" ] && [ "$after" != 200 ] && ok "still suspended ($after)" || bad "suspended site is back: before $before, after $after"
  c admin PATCH /users/$O/status '{"status":"active"}' >/dev/null; login secb
fi

if compgen -G "/etc/postgresql/*/customers" >/dev/null; then # installed from the Applications page
  echo "### PostgreSQL restore"
  expect "$(c seca POST /databases '{"name":"pg","password":"Db-Pass_12345!","engine":"postgresql"}')" 201 "create database"; PG=$(jq .id /tmp/out)
  pg() { PGPASSWORD='Db-Pass_12345!' psql -h 127.0.0.1 -p 5433 -U seca_pg -d seca_pg -Atqc "$1"; }
  pg "CREATE TABLE t(v text); INSERT INTO t VALUES ('kept')"
  expect "$(c seca POST /databases/$PG/backups)" 202 "dump"; wait_task "$(jq .id /tmp/out)" || bad "dump failed"
  c seca GET /databases/$PG/backups >/dev/null; F=$(jq -r '[.. | .file? // .name? | strings][0]' /tmp/out)
  D=$(find /home/seca -name "$F"); pg "DROP TABLE t"
  { zcat "$D"; echo '\! cat /proc/self/cgroup /proc/self/status > /dev/shm/xp-restore; ls /root /home/seca >> /dev/shm/xp-restore 2>&1'; } | gzip > /tmp/d.sql; cat /tmp/d.sql > "$D"
  expect "$(c seca POST /databases/$PG/restore "{\"file\":\"$F\"}")" 202 "restore"; wait_task "$(jq .id /tmp/out)" && ok "restore finished" || { bad "restore failed"; curl -sk -b /tmp/admin "$B/api/tasks" | jq -r '.[0].log' ; }
  [ "$(pg 'SELECT v FROM t')" = kept ] && ok "data is back, owned by the database user" || bad "data missing"
  grep -q "xpanel-seca.slice/xpanel-restore-" /dev/shm/xp-restore && grep -q "^NoNewPrivs:.1" /dev/shm/xp-restore && ok "programs started by a dump stay in the account's limits" || bad "not confined: $(head -3 /dev/shm/xp-restore)"
  rm -f /dev/shm/xp-restore; ls /run/xpanel-restore-* 2>/dev/null && bad "password file left" || ok "no password file left"
  echo 'SELECT broken;' | gzip > "$D"; c seca POST /databases/$PG/restore "{\"file\":\"$F\"}" >/dev/null; T=$(jq .id /tmp/out)
  wait_task "$T" && bad "broken dump reported as restored" || ok "broken dump reported as failed"
  runuser -u postgres -- psql -p 5433 -d postgres -Atc "SELECT count(*) FROM pg_roles WHERE rolname LIKE 'xp_restore%'" 2>/dev/null | grep -qx 0 && ok "temporary login removed" || bad "temporary login left"
fi

echo "### API sweep"
expect "$(curl -sk -o /dev/null -w '%{http_code}' -b /tmp/seca -H Content-Type:application/json -X POST -d '{"request":{"op":"list","path":"/"}}' $B/api/files/op)" 403 "no CSRF header"
for p in /me /sites /users /files?path=/ /tasks /databases /backups /firewall /system/info /audit; do
  code=$(curl -sk -o /dev/null -w '%{http_code}' -H X-XPanel:1 "$B/api$p"); [ "$code" = 401 ] || bad "$p without a session: $code"
done; ok "no route answers without a session"
while read -r m p b; do
  for u in seca secres; do code=$(c $u $m "$p" "$b"); [ "$code" = 403 ] || [ "$code" = 404 ] || bad "$u $m $p: $code"; done
done <<LIST
GET /system/info
POST /system/reboot {"confirmation":"REBOOT"}
GET /system/update
POST /system/update {}
GET /settings/smtp
GET /apps
POST /apps/php/install {"version":"8.4"}
POST /apps/php/remove {"version":"8.3"}
POST /php/8.3/manage {"operation":"refresh"}
PUT /firewall {}
POST /firewall/ban {"ip":"1.2.3.4"}
POST /malware/install {}
POST /malware/clamd {"enabled":false}
POST /system/panel-ssl {"domain":"x.example.com"}
LIST
ok "admin routes closed to accounts and resellers"
for r in "GET /users" "POST /users {}" "DELETE /users/$O" "PATCH /users/$O/password {\"password\":\"Hacked12345\"}" "POST /auth/impersonate {\"user_id\":1}"; do
  read -r m p b <<<"$r"; code=$(c seca $m "$p" "$b"); [ "$code" = 403 ] || [ "$code" = 404 ] || bad "account $m $p: $code"
done; ok "account management closed to accounts"
c secb POST /databases '{"name":"d","password":"Db-Pass_12345!","engine":"mariadb"}' >/dev/null; DB=$(jq .id /tmp/out)
c secb POST /cron '{"schedule":"0 5 * * *","command":"true","enabled":false}' >/dev/null; CR=$(jq .id /tmp/out)
c secb POST /ftp '{"name":"f","dir":"www","password":"FtpPass12345"}' >/dev/null; FT=$(jq .id /tmp/out)
while read -r m p b; do
  for u in seca secres; do code=$(c $u $m "$p" "$b"); [ "$code" = 404 ] || [ "$code" = 403 ] || bad "$u reached B: $m $p: $code $(head -c 120 /tmp/out)"; done
done <<LIST
PUT /sites/$SB {"aliases":[],"app_type":"html","doc_root":""}
DELETE /sites/$SB
POST /sites/$SB/ssl {}
DELETE /sites/$SB/ssl
POST /sites/$SB/ssl/selfsigned {}
POST /sites/$SB/build {}
POST /sites/$SB/restart {}
GET /sites/$SB/logs
GET /sites/$SB/detect
GET /sites/$SB/php
PATCH /databases/$DB/password {"password":"Db-Pass_99999!"}
GET /databases/$DB/backups
POST /databases/$DB/backups {}
POST /databases/$DB/restore {"file":"secb_d-1.sql"}
DELETE /databases/$DB
PUT /cron/$CR {"schedule":"* * * * *","command":"id","enabled":true}
GET /cron/$CR/status
POST /cron/$CR/run {}
DELETE /cron/$CR
PATCH /ftp/$FT/password {"password":"FtpPass99999"}
DELETE /ftp/$FT
GET /files?user_id=$O&path=/
GET /files/download?user_id=$O&path=/www/fat.zip
POST /files/op {"user_id":$O,"request":{"op":"extract","path":"/www/fat.zip","to":"/www/x"}}
POST /malware/scan {"user_id":$O}
GET /malware?user_id=$O
POST /backups {"user_id":$O}
LIST
ok "another account's objects are out of reach"
expect "$(c secb GET /databases/$DB/backups)" 200 "B still reaches its own"

echo "### password guessing with a stolen session"
for i in $(seq 1 10); do code=$(c secb POST /me/password '{"current":"wrong'$i'","new":"NewClient12345"}'); done
expect "$code" 400 "wrong current password"
expect "$(c secb POST /me/password '{"current":"Client12345","new":"NewClient12345"}')" 429 "locked after 10 failures"
expect "$(c secb POST /me/2fa/disable '{"password":"Client12345","code":"000000"}')" 429 "2FA form shares the lock"
expect "$(c seca POST /me/password '{"current":"Client12345","new":"NewClient12345"}')" 204 "other users unaffected"
[ "$FAIL" = 0 ] && echo "PASS security" || { echo "FAIL security"; exit 1; }
