#!/usr/bin/env bash
# Telegram/Zalo alerts, Cloudflare DNS and wildcard certificates, against
# the fake services in fakedrive.
set -u
B=https://127.0.0.1:8888
H=(-H X-XPanel:1 -H Content-Type:application/json)
F=http://127.0.0.1:9999
FAIL=0
c() { local jar=$1 m=$2 p=$3 d=${4:-}
  curl -sk -b /tmp/$jar -c /tmp/$jar -o /tmp/out -w '%{http_code}' "${H[@]}" -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAIL=1; }
expect() { [ "$1" = "$2" ] && ok "$3 ($1)" || { bad "$3: got $1, want $2"; head -c 300 /tmp/out; echo; }; }
sql() { (cd /tmp && runuser -u postgres -- psql -d xpanel -tAc "$1"); }
api_up() { for _ in $(seq 1 30); do [ "$(curl -sk -o /dev/null -w '%{http_code}' $B/api/health)" = 200 ] && return; sleep 1; done; }
# told <jq filter on a message> : wait up to 40 s for it
told() { for _ in $(seq 1 40); do curl -s $F/debug/messages | jq -e "[.[]?|select($1)]|length>0" >/dev/null && return 0; sleep 1; done; return 1; }
count() { curl -s $F/debug/messages | jq "[.[]?|select($1)]|length"; }
task() { local t; t=$(jq .id /tmp/out)
  for _ in $(seq 1 ${2:-90}); do c $1 GET /tasks/$t >/dev/null; case $(jq -r .status /tmp/out) in done|failed) break;; esac; sleep 1; done; jq -r .status /tmp/out; }

HERE="$(cd "$(dirname "$0")" && pwd)"
pkill -f fakedrive 2>/dev/null
cp "$HERE/fakedrive/fakedrive" /tmp/fakedrive && chmod +x /tmp/fakedrive
nohup /tmp/fakedrive -listen 127.0.0.1:9999 >/tmp/fakedrive.log 2>&1 &
ENVF=/etc/xpanel/xpanel.env
AENV=/etc/xpanel/agent.env
printf 'XPANEL_TELEGRAM_ENDPOINT=%s/tg\nXPANEL_ZALO_ENDPOINT=%s/zalo\nXPANEL_CLOUDFLARE_ENDPOINT=%s/cf\nXPANEL_ALERT_INTERVAL=2s\nXPANEL_GDRIVE_ENDPOINT=%s\n' $F $F $F $F >> $ENVF
printf 'XPANEL_CLOUDFLARE_ENDPOINT=%s/cf\nXPANEL_GDRIVE_ENDPOINT=%s\n' $F $F >> $AENV
systemctl restart xpanel-agent xpanel-api; api_up

c admin POST /auth/login '{"username":"admin","password":"Admin@123!"}' >/dev/null
. "$HERE/lib.sh"; xp_cleanup "alcust alother" "Alert pkg"
restore() {
  sed -i '/XPANEL_TELEGRAM_ENDPOINT\|XPANEL_ZALO_ENDPOINT\|XPANEL_CLOUDFLARE_ENDPOINT\|XPANEL_ALERT_INTERVAL\|XPANEL_GDRIVE_ENDPOINT/d' $ENVF $AENV
  systemctl restart xpanel-agent xpanel-api; api_up
  xp_cleanup "alcust alother" "Alert pkg"
  sql "DELETE FROM alert_channels" >/dev/null
  pkill -f fakedrive
  ip link del xpt0 2>/dev/null
}
trap restore EXIT
c admin POST /users '{"username":"alcust","password":"Client12345","role":"user"}' >/dev/null; U=$(jq .id /tmp/out)
c admin POST /users '{"username":"alother","password":"Client12345","role":"user"}' >/dev/null
c cust POST /auth/login '{"username":"alcust","password":"Client12345"}' >/dev/null
c other POST /auth/login '{"username":"alother","password":"Client12345"}' >/dev/null
c cust POST /sites '{"domain":"shop.example.com","aliases":["www.shop.example.com"],"app_type":"html","doc_root":""}' >/dev/null; S=$(jq .id /tmp/out)
c admin GET /php >/dev/null; PHPV=$(jq -r '.installed[0]//empty' /tmp/out)
[ -n "$PHPV" ] || { PHPV=8.3; c admin POST /php/8.3 >/dev/null; expect "$(task admin 300)" done "PHP installed"; }
c cust POST /sites "{\"domain\":\"down.example.com\",\"aliases\":[],\"app_type\":\"php\",\"php_version\":\"$PHPV\",\"doc_root\":\"\"}" >/dev/null; D=$(jq .id /tmp/out)
echo '<?php echo "up";' > /home/alcust/www/down.example.com/index.php; rm -f /home/alcust/www/down.example.com/index.html

echo "### channels"
TG=123456789:good_token_good_token_good
ZA=987654321:good_token_good_token_good
ALL='["site","disk","ssl","backup","malware","security","expiry"]'
expect "$(c cust GET /me/alerts)" 200 "read alert settings"
expect "$(c cust PUT /me/alerts "{\"telegram\":{\"enabled\":true,\"token\":\"x/../y\",\"chat_id\":\"1\"},\"zalo\":{\"enabled\":false,\"chat_id\":\"\"},\"events\":[]}")" 400 "malformed token refused"
expect "$(c cust PUT /me/alerts "{\"telegram\":{\"enabled\":true,\"chat_id\":\"1\"},\"zalo\":{\"enabled\":false,\"chat_id\":\"\"},\"events\":[]}")" 400 "enabling without a token refused"
expect "$(c cust POST /me/alerts/test '{"channel":"telegram","token":"123456789:wrong_wrong_wrong_wrong_1","chat_id":"1"}')" 400 "wrong token reported"
grep -q wrong_wrong /tmp/out && bad "error shows the token" || ok "error does not show the token"
expect "$(c cust POST /me/alerts/chats "{\"channel\":\"telegram\",\"token\":\"$TG\"}")" 200 "find Telegram chat"
expect "$(jq -r '.[0].id' /tmp/out)" 777 "chat ID found"
expect "$(c cust POST /me/alerts/chats "{\"channel\":\"zalo\",\"token\":\"$ZA\"}")" 200 "find Zalo chat"
expect "$(jq -r '.[0].id' /tmp/out)" 6ede9afa66b8 "chat ID found"
expect "$(c cust PUT /me/alerts "{\"telegram\":{\"enabled\":true,\"token\":\"$TG\",\"chat_id\":\"777\"},\"zalo\":{\"enabled\":true,\"token\":\"$ZA\",\"chat_id\":\"6ede9afa66b8\"},\"events\":$ALL}")" 200 "both channels saved"
grep -q good_token /tmp/out && bad "token returned" || ok "tokens never returned"
sql "SELECT telegram_token||zalo_token FROM alert_channels" | grep -q good_token && bad "token stored in clear" || ok "tokens stored encrypted"
expect "$(c cust POST /me/alerts/test '{"channel":"zalo","chat_id":"6ede9afa66b8"}')" 204 "test with the saved token"
told '.channel=="zalo" and (.text|contains("Tin nhắn thử"))' && ok "test message arrived" || bad "no test message"
c admin PUT /me/alerts "{\"telegram\":{\"enabled\":true,\"token\":\"$TG\",\"chat_id\":\"888\"},\"zalo\":{\"enabled\":false,\"chat_id\":\"\"},\"events\":[\"site\",\"backup\"]}" >/dev/null

echo "### impersonating"
c admin POST /auth/impersonate "{\"user_id\":$U}" >/dev/null
expect "$(c admin PUT /me/alerts '{"telegram":{"enabled":false,"chat_id":""},"zalo":{"enabled":false,"chat_id":""},"events":[]}')" 403 "channels cannot be changed while impersonating"
expect "$(c admin PUT /me/cloudflare '{"token":"cf-test-token-0123456789"}')" 403 "nor can Cloudflare"
c admin POST /auth/unimpersonate >/dev/null

echo "### website down and back"
sleep 8
expect "$(count '.text|contains("không truy cập")')" 0 "healthy websites are silent"
echo '<?php http_response_code(500);' > /home/alcust/www/down.example.com/index.php
told '.channel=="telegram" and .chat=="777" and (.text|contains("không truy cập được") and contains("down.example.com: lỗi HTTP 500"))' && ok "Telegram told" || bad "Telegram not told"
told '.channel=="zalo" and (.text|contains("down.example.com: lỗi HTTP 500"))' && ok "Zalo told" || bad "Zalo not told"
told '.chat=="888" and (.text|contains("down.example.com"))' && ok "the account that created it is told too" || bad "parent not told"
sleep 8
expect "$(count '.chat=="777" and (.text|contains("HTTP 500"))')" 1 "told only once"
echo '<?php echo "up";' > /home/alcust/www/down.example.com/index.php
told '.chat=="777" and (.text|contains("hoạt động trở lại") and contains("down.example.com"))' && ok "recovery told" || bad "recovery not told"

echo "### bot server down"
pkill -f fakedrive; sleep 1
echo '<?php http_response_code(503);' > /home/alcust/www/down.example.com/index.php
sleep 7
T0=$(date +%s%N); c cust GET /me/alerts >/dev/null; [ $(( ($(date +%s%N)-T0)/1000000 )) -lt 2000 ] && ok "the panel does not wait for it" || bad "panel slowed down"
nohup /tmp/fakedrive -listen 127.0.0.1:9999 >/tmp/fakedrive.log 2>&1 &
told '.chat=="777" and (.text|contains("down.example.com: lỗi HTTP 503"))' && ok "message delivered on a later try" || bad "message lost"
echo '<?php echo "up";' > /home/alcust/www/down.example.com/index.php
told '.chat=="777" and (.text|contains("hoạt động trở lại"))' && ok "recovery told" || bad "recovery not told"

echo "### account disk space"
c admin POST /packages '{"name":"Alert pkg","kind":"user","disk_mb":300,"max_sites":5,"max_mailboxes":5}' >/dev/null; P=$(jq .id /tmp/out)
expect "$(c admin PATCH /users/$U/package "{\"package_id\":$P}")" 200 "300 MB package"
c admin GET /system/info >/dev/null
if [ "$(jq .quota_enabled /tmp/out)" = true ]; then
  runuser -u alcust -- dd if=/dev/zero of=/home/alcust/tmp/big bs=1M count=280 status=none; sync
  told '.chat=="777" and (.text|contains("sắp hết dung lượng") and contains("alcust: "))' && ok "account nearly full told" || bad "full account not told"
  rm -f /home/alcust/tmp/big; sync
  told '.chat=="777" and (.text|contains("đã đủ dung lượng"))' && ok "freed space told" || bad "freed space not told"
else echo "SKIP disk (quota off)"; fi

echo "### certificate about to expire"
sql "UPDATE sites SET ssl_status='active', ssl_type='custom', ssl_expires_at=now()+interval '10 days' WHERE id=$S" >/dev/null
told '.chat=="777" and (.text|contains("sắp hết hạn") and contains("shop.example.com: còn"))' && ok "expiry told" || bad "expiry not told"
sleep 6; expect "$(count '.chat=="777" and (.text|contains("shop.example.com: còn"))')" 1 "told only once"
sql "UPDATE sites SET ssl_status='none', ssl_type='', ssl_expires_at=NULL WHERE id=$S" >/dev/null

expect "$(count '.chat=="888" and (.text|contains("sắp hết hạn"))')" 0 "alert types that are off stay silent"

echo "### backup failure"
sql "INSERT INTO tasks (user_id, type, target, payload) VALUES ($U,'backup.create','alcust','{\"user_id\":$U,\"kind\":\"manual\"}')" >/dev/null
systemctl restart xpanel-api; api_up
told '.chat=="777" and (.text|contains("Sao lưu thất bại"))' && ok "backup failure told" || bad "backup failure not told"
c cust POST /backups/drive '{"client_id":"123-test.apps.googleusercontent.com","client_secret":"secret"}' >/dev/null
for _ in $(seq 1 20); do c cust GET /backups/settings >/dev/null; [ "$(jq -r .connected /tmp/out)" = true ] && break; sleep 1; done
c cust PUT /backups/settings '{"schedule":"off","hour":3,"keep":2,"passphrase":"correct horse battery staple"}' >/dev/null
c cust POST /backups "{\"user_id\":$U}" >/dev/null; expect "$(task cust)" done "backup now works"
told '.chat=="777" and (.text|contains("Sao lưu đã hoạt động trở lại"))' && ok "backup recovery told" || bad "backup recovery not told"

echo "### Cloudflare"
CF=cf-test-token-0123456789
expect "$(c cust PUT /me/cloudflare '{"token":"wrong-token-0123456789012"}')" 400 "wrong Cloudflare token refused"
expect "$(c admin GET /me/cloudflare)" 403 "only hosting accounts connect Cloudflare"
expect "$(c cust PUT /me/cloudflare "{\"token\":\"$CF\"}")" 200 "Cloudflare connected"
expect "$(jq -c .zones /tmp/out)" '["example.com"]' "zones listed"
sql "SELECT token FROM cloudflare_accounts" | grep -q "$CF" && bad "Cloudflare token stored in clear" || ok "Cloudflare token stored encrypted"
expect "$(c other GET /sites/$S/dns)" 404 "another account cannot read the plan"
expect "$(c other POST /sites/$S/dns '{"replace":[]}')" 404 "another account cannot change DNS"
case $(ip -4 -o addr show scope global | awk '{print $4}' | head -1) in 10.*|192.168.*|172.1[6-9].*|172.2?.*|172.3[01].*)
  expect "$(c cust GET /sites/$S/dns)" 409 "private server address is never published"
  ip link add xpt0 type dummy && ip addr add 203.0.113.50/32 dev xpt0 && ip link set xpt0 up ;;
esac
curl -s -X POST $F/debug/dns -d '{"type":"A","name":"shop.example.com","content":"198.51.100.9","proxied":true}'
expect "$(c cust POST /sites/$S/dns '{"replace":[]}')" 200 "DNS applied"
expect "$(jq -c '[.[].action]' /tmp/out)" '["conflict","ok"]' "existing record kept, missing one created"
expect "$(c cust POST /sites/$S/dns '{"replace":["A shop.example.com"]}')" 200 "replacement confirmed"
expect "$(jq -c '[.[].action]' /tmp/out)" '["ok","ok"]' "record replaced"
jq -n --argjson d "$(curl -s $F/debug/dns)" -e '[$d.records[]|select(.name=="shop.example.com")]|length==1 and .[0].proxied' >/dev/null && ok "stays behind the Cloudflare proxy" || bad "proxy state lost"
c admin GET /mail/status >/dev/null
if [ "$(c cust POST /mail/domains '{"domain":"shop.example.com"}')" = 201 ]; then
  M=$(jq .id /tmp/out)
  curl -s -X POST $F/debug/dns -d '{"type":"TXT","name":"shop.example.com","content":"\"google-site-verification=keep\""}'
  curl -s -X POST $F/debug/dns -d '{"type":"MX","name":"shop.example.com","content":"mx.old.example","priority":5}'
  expect "$(c cust POST /mail/domains/$M/dns '{"replace":[]}')" 200 "mail records applied"
  curl -s $F/debug/dns > /tmp/dns
  jq -e '[.records[]|select(.type=="MX")]|length==1 and .[0].content=="mx.old.example"' /tmp/dns >/dev/null && ok "existing MX kept" || bad "MX changed without asking"
  jq -e '[.records[]|select(.content|test("v=spf1|v=DMARC1|v=DKIM1"))]|length==3' /tmp/dns >/dev/null && ok "SPF, DKIM and DMARC created" || { bad "mail records missing"; cat /tmp/dns; }
  c cust POST /mail/domains/$M/dns '{"replace":["MX shop.example.com"]}' >/dev/null
  curl -s $F/debug/dns > /tmp/dns
  jq -e '[.records[]|select(.type=="MX")]|length==1 and .[0].content!="mx.old.example"' /tmp/dns >/dev/null && ok "MX replaced when confirmed" || bad "MX not replaced"
  jq -e '[.records[]|select(.content|contains("google-site-verification"))]|length==1' /tmp/dns >/dev/null && ok "unrelated TXT kept" || bad "unrelated TXT lost"
  expect "$(c cust POST /mail/domains/$M/dns '{"replace":[]}')" 200 "applying again"
  expect "$(curl -s $F/debug/dns | jq '.records|length')" "$(jq '.records|length' /tmp/dns)" "applying twice adds nothing"
else
  echo "SKIP mail records (mail not installed)"
fi

if grep -q pebble $AENV; then
  echo "### wildcard certificate (Pebble)"
  expect "$(c other POST "/sites/$S/ssl?wildcard=1")" 404 "another account cannot request it"
  expect "$(c cust POST "/sites/$S/ssl?wildcard=1")" 202 "wildcard queued"
  expect "$(task cust)" done "wildcard issued"
  c cust GET /sites >/dev/null; expect "$(jq ".[]|select(.id==$S)|.ssl_wildcard" /tmp/out)" true "marked as wildcard"
  echo | openssl s_client -connect 127.0.0.1:443 -servername any.shop.example.com 2>/dev/null | openssl x509 -noout -ext subjectAltName | grep -q 'DNS:\*.shop.example.com' && ok "served for any subdomain" || bad "wildcard certificate not served"
  expect "$(curl -sk -o /dev/null -w '%{http_code}' --resolve any.shop.example.com:443:127.0.0.1 https://any.shop.example.com/)" 200 "subdomain opens the website"
  curl -s $F/debug/dns | jq -e '.acme>=1 and ([.records[]|select(.name|startswith("_acme"))]|length==0)' >/dev/null && ok "challenge records removed" || { bad "challenge records"; curl -s $F/debug/dns; }
  sql "UPDATE sites SET ssl_expires_at=now()+interval '5 days' WHERE id=$S" >/dev/null
  Q="SELECT count(*) FROM tasks WHERE type='ssl.issue' AND status='done' AND user_id IS NULL AND target='shop.example.com'"
  N=$(sql "$Q"); systemctl restart xpanel-api; api_up
  for _ in $(seq 1 60); do [ "$(sql "$Q")" -gt "$N" ] && break; sleep 1; done
  expect "$(( $(sql "$Q") - N ))" 1 "wildcard renewed on its own"
  expect "$(sql "SELECT ssl_wildcard FROM sites WHERE id=$S")" t "still a wildcard after renewal"
  journalctl -u xpanel-agent -u xpanel-api --since -10min | grep -q "$CF\|good_token" && bad "a token is in the logs" || ok "no token in the logs"
  expect "$(c cust DELETE /sites/$S/ssl)" 200 "HTTPS off"
  grep -q '\*\.shop' /etc/nginx/conf.d/xpanel/alcust/shop.example.com.conf 2>/dev/null && bad "wildcard name left behind" || ok "wildcard name removed"
fi
expect "$(c cust DELETE /me/cloudflare)" 204 "Cloudflare disconnected"
expect "$(c cust GET /sites/$S/dns)" 400 "DNS without a connection refused"
expect "$(c cust POST "/sites/$S/ssl?wildcard=1")" 400 "wildcard without Cloudflare refused"

[ "$FAIL" = 0 ] && echo "PASS alerts" || { echo "FAIL alerts"; exit 1; }
