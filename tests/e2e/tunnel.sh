#!/usr/bin/env bash
# Cloudflare Tunnel: off by default without a trace, on, publishing names,
# and off again. Cloudflare is the fake in fakedrive; cloudflared is installed
# for real, but it cannot connect with a made-up tunnel, so a stand-in answers
# its status port and visitors are simulated on nginx's tunnel socket.
set -u
B=https://127.0.0.1:8888
H=(-H X-XPanel:1 -H Content-Type:application/json)
F=http://127.0.0.1:9999
FAIL=0
c() { local jar=$1 m=$2 p=$3 d=${4:-}
  curl -sk -b /tmp/$jar -c /tmp/$jar -o /tmp/out -w '%{http_code}' "${H[@]}" -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAIL=1; }
expect() { [ "$1" = "$2" ] && ok "$3 ($1)" || { bad "$3: got $1, want $2"; head -c 400 /tmp/out; echo; }; }
yes() { if "${@:2}" >/dev/null 2>&1; then ok "$1"; else bad "$1"; fi; }
no()  { if "${@:2}" >/dev/null 2>&1; then bad "$1"; else ok "$1"; fi; }
sql() { (cd /tmp && runuser -u postgres -- psql -d xpanel -tAc "$1"); }
api_up() { for _ in $(seq 1 30); do [ "$(curl -sk -o /dev/null -w '%{http_code}' $B/api/health)" = 200 ] && return; sleep 1; done; }
task() { local t; t=$(jq '.task.id // .id' /tmp/out)
  [ "$t" = null ] && { echo "no task"; return; }
  for _ in $(seq 1 ${1:-240}); do c admin GET /tasks/$t >/dev/null; case $(jq -r .status /tmp/out) in done|failed) break;; esac; sleep 1; done; jq -r .status /tmp/out; }
SOCK=/run/xpanel-tunnel/nginx.sock
# visit <host> <path> [curl options]: a visitor whose request came through the tunnel
visit() { local h=$1 p=$2; shift 2
  curl -s --unix-socket $SOCK -H "Host: $h" -H 'CF-Connecting-IP: 203.0.113.77' -H 'X-Forwarded-For: 203.0.113.77' -H "X-Forwarded-Proto: ${PROTO:-https}" "$@" "http://localhost$p"; }
code() { visit "$@" -o /dev/null -w '%{http_code}'; }
dns() { curl -s $F/debug/dns | jq -r "[.records[]|select(.name==\"$1\")|.type+\" \"+.content]|sort|join(\",\")"; }
rules() { curl -s $F/debug/tunnels | jq -r '[.[]|.config.ingress[]?|(.hostname//"-")+"="+.service]|join(" ")'; }
row() { c admin GET /tunnel >/dev/null; jq -r ".hosts[]|select(.hostname==\"$1\")|$2" /tmp/out; }
fingerprint() { (cd /etc && find nginx systemd/system tmpfiles.d apt/sources.list.d xpanel -type f ! -name '*.env' -print0 | sort -z | xargs -0 sha256sum; ls -A /run | grep -c tunnel; getent passwd xpanel-tunnel) | sha256sum; }
SVC=unix:$SOCK
TOK=cf-test-token-0123456789

HERE="$(cd "$(dirname "$0")" && pwd)"
pkill -f fakedrive 2>/dev/null
cp "$HERE/fakedrive/fakedrive" /usr/local/lib/xpt-fakedrive && chmod 755 /usr/local/lib/xpt-fakedrive
nohup /usr/local/lib/xpt-fakedrive -listen 127.0.0.1:9999 >/tmp/fakedrive.log 2>&1 &
ENVF=/etc/xpanel/xpanel.env
printf 'XPANEL_CLOUDFLARE_ENDPOINT=%s/cf\nXPANEL_TUNNEL_INTERVAL=2s\n' $F >> $ENVF
systemctl restart xpanel-api; api_up
c admin POST /auth/login '{"username":"admin","password":"Admin@123!"}' >/dev/null
. "$HERE/lib.sh"; xp_cleanup "tuncust"
DROP=/etc/systemd/system/xpanel-tunnel.service.d
restore() {
  curl -s -X POST "$F/debug/cfdown?on=0"
  c admin GET /tunnel >/dev/null
  [ "$(jq -r .configured /tmp/out)" = true ] && { c admin DELETE /tunnel >/dev/null; task >/dev/null; }
  rm -rf $DROP; systemctl daemon-reload
  xp_cleanup "tuncust"
  sed -i '/XPANEL_CLOUDFLARE_ENDPOINT\|XPANEL_TUNNEL_INTERVAL/d' $ENVF
  systemctl restart xpanel-api; api_up
  pkill -f fakedrive; rm -f /usr/local/lib/xpt-fakedrive
}
# left on by an interrupted run
off_now() { c admin GET /tunnel >/dev/null; [ "$(jq -r .configured /tmp/out)" = true ] && { c admin DELETE /tunnel >/dev/null; echo "cleaned up: $(task)"; }; rm -rf $DROP; systemctl daemon-reload; }
off_now
trap restore EXIT
c admin POST /users '{"username":"tuncust","password":"Client12345","role":"user"}' >/dev/null
c cust POST /auth/login '{"username":"tuncust","password":"Client12345"}' >/dev/null
c admin GET /php >/dev/null; PHPV=$(jq -r '.installed[0]//empty' /tmp/out)
[ -n "$PHPV" ] || { PHPV=8.3; c admin POST /php/8.3 >/dev/null; expect "$(task 300)" done "PHP installed"; }
site() { c cust POST /sites "{\"domain\":\"$1\",\"aliases\":[${3:-}],\"app_type\":\"$2\",\"php_version\":\"$([ "$2" = php ] && echo "$PHPV")\",\"doc_root\":\"\"}" >/dev/null; jq .id /tmp/out; }
S=$(site shop.example.com php '"www.shop.example.com"'); T=$(site ssl.example.com php); N=$(site node.example.com html); O=$(site far.other.org html)
for d in shop ssl; do rm -f /home/tuncust/www/$d.example.com/index.html
  cat > /home/tuncust/www/$d.example.com/index.php <<'P'
<?php echo $_SERVER['REMOTE_ADDR'],' ',$_SERVER['HTTPS']??'off',' ',$_SERVER['SERVER_PORT'],' ',$_SERVER['REQUEST_SCHEME'],' ',$_SERVER['HTTP_HOST'],' ',$_SERVER['SERVER_ADDR'];
P
done
c cust POST /sites/$T/ssl/selfsigned >/dev/null

echo "### off by default"
expect "$(c admin GET /tunnel)" 200 "read the state"
expect "$(jq -c '[.configured,.agent.on,(.hosts|length)]' /tmp/out)" '[false,false,0]' "off, nothing listed"
expect "$(c cust GET /tunnel)" 403 "customers cannot see it"
expect "$(c cust POST /tunnel "{\"token\":\"$TOK\"}")" 403 "customers cannot turn it on"
expect "$(c cust POST /tunnel/hosts '{"hosts":["shop.example.com"]}')" 403 "customers cannot publish"
no "no trace in nginx" grep -rqi "tunnel\|real_ip" /etc/nginx/conf.d
no "no socket directory" test -e /run/xpanel-tunnel
no "no service" systemctl cat xpanel-tunnel.service
no "no user" id xpanel-tunnel
BEFORE=$(fingerprint)
HAD=$(command -v cloudflared)
expect "$(c admin POST /tunnel/hosts '{"hosts":["shop.example.com"]}')" 409 "publishing while off refused"
expect "$(c admin DELETE /tunnel)" 409 "turning off while off refused"

echo "### token"
expect "$(c admin POST /tunnel '{}')" 400 "a token is needed"
expect "$(c admin POST /tunnel '{"token":"x y"}')" 400 "malformed token refused"
expect "$(c admin POST /tunnel '{"token":"wrong-token-wrong-token-1"}')" 400 "wrong token refused"
expect "$(c admin POST /tunnel '{"token":"cf-test-token-dns-only-01"}')" 400 "token without tunnel permission refused"
grep -q "Cloudflare Tunnel" /tmp/out && ok "the missing permission is named" || bad "message: $(cat /tmp/out)"
expect "$(c admin POST /tunnel '{"token":"cf-test-token-two-accts-1"}')" 200 "token of two accounts"
expect "$(jq -c '[.accounts[].id]' /tmp/out)" '["acct1","acct2"]' "asks which account"
[ "$(fingerprint)" = "$BEFORE" ] && ok "still nothing changed on the server" || bad "refused tokens changed the server"

echo "### on"
mkdir -p $DROP
printf '[Service]\nExecStart=\nExecStart=/usr/local/lib/xpt-fakedrive -listen 127.0.0.1:8895\n' > $DROP/test.conf
expect "$(c admin POST /tunnel "{\"token\":\"$TOK\"}")" 202 "turn on"
cp /tmp/out /tmp/out1; expect "$(c admin POST /tunnel '{}')" 409 "a second start waits"; cp /tmp/out1 /tmp/out
expect "$(task 400)" done "connected"
[ "$(jq -r .status /tmp/out)" = done ] || jq -r .log /tmp/out
yes "cloudflared installed" /usr/bin/cloudflared --version
c admin GET /tunnel >/dev/null
expect "$(jq -c '[.configured,.agent.on,.agent.active,.agent.connections]' /tmp/out)" '[true,true,true,4]' "state"
grep -q "$TOK" /tmp/out && bad "the API token is returned" || ok "the API token is not returned"
expect "$(sql "SELECT count(*) FROM tunnel WHERE token LIKE '%$TOK%'")" 0 "the API token is sealed"
expect "$(stat -c '%a %U' /etc/xpanel/tunnel.env)" "600 root" "connector token readable by root only"
expect "$(stat -c '%a %G' /run/xpanel-tunnel)" "750 xpanel-tunnel" "socket directory"
expect "$(row far.other.org .zone)" "" "a domain of another Cloudflare account is marked"
expect "$(row www.shop.example.com .deep)" true "a name beyond the free certificate is marked"
expect "$(rules)" "-=http_status:404" "nothing published yet"

echo "### isolation"
no "a customer cannot open the socket" runuser -u tuncust -- curl -s -m 5 --unix-socket $SOCK http://x/
no "a customer cannot reach cloudflared's status port" runuser -u tuncust -- curl -s -m 5 http://127.0.0.1:8895/ready
yes "root can" curl -sf -m 5 http://127.0.0.1:8895/ready
expect "$(curl -s -H 'Host: shop.example.com' -H 'CF-Connecting-IP: 203.0.113.99' http://127.0.0.1/ | cut -d' ' -f1)" 127.0.0.1 "a forged visitor address outside the tunnel is ignored"
no "no TCP port was opened for it" sh -c "ss -ltnH | grep -v 127.0.0.1 | grep -q cloudflared"

echo "### visitors"
expect "$(visit shop.example.com /)" "203.0.113.77 on 443 https shop.example.com 127.0.0.1" "website without its own certificate"
expect "$(visit ssl.example.com /)" "203.0.113.77 on 443 https ssl.example.com 127.0.0.1" "website with a certificate: no redirect loop"
expect "$(PROTO=http visit shop.example.com / -o /dev/null -w '%{http_code} %{redirect_url}' | sed 's/:80//')" "301 https://shop.example.com/" "plain HTTP goes to HTTPS" 
expect "$(code unknown.example.com /)" 404 "unknown name"
expect "$(curl -s -H 'Host: shop.example.com' http://127.0.0.1/)" "127.0.0.1 off 80 http shop.example.com 127.0.0.1" "direct HTTP is as before"
expect "$(curl -sk --resolve ssl.example.com:443:127.0.0.1 https://ssl.example.com/)" "127.0.0.1 on 443 https ssl.example.com 127.0.0.1" "direct HTTPS is as before"
mkdir -p /var/lib/xpanel/acme/.well-known/acme-challenge; echo proof > /var/lib/xpanel/acme/.well-known/acme-challenge/xpt
expect "$(visit ssl.example.com /.well-known/acme-challenge/xpt)" proof "Let's Encrypt challenge through the tunnel"
rm -f /var/lib/xpanel/acme/.well-known/acme-challenge/xpt
sleep 1; tail -5 /var/log/nginx/xpanel/shop.example.com.access.log | grep -q '^203.0.113.77 ' && ok "the log has the visitor's address" || bad "log: $(tail -1 /var/log/nginx/xpanel/shop.example.com.access.log)"
expect "$(seq 700 | xargs -P 60 -I{} sh -c 'curl -s -o /dev/null -w "%{http_code}\n" --unix-socket '$SOCK' -H "Host: node.example.com" -H "CF-Connecting-IP: 198.51.100.$(({} % 200))" http://localhost/' | grep -c 429)" 0 "many visitors do not share one request limit"

echo "### publish"
addrec() { curl -s -X POST $F/debug/dns -d "{\"type\":\"$2\",\"name\":\"$1\",\"content\":\"$3\",\"ttl\":1}"; }
addrec shop.example.com A 198.51.100.7; addrec shop.example.com TXT 'v=spf1 -all'; addrec shop.example.com MX mx.example.com
expect "$(c admin POST /tunnel/hosts '{"hosts":["nosite.example.com"]}')" 400 "a name without a website refused"
expect "$(c admin POST /tunnel/hosts "{\"hosts\":$(seq 51 | jq -c -s 'map("h\(.).example.com")')}")" 400 "more than 50 names at once refused"
expect "$(c admin POST /tunnel/hosts '{"hosts":["far.other.org"]}')" 400 "a name outside the account refused"
expect "$(c admin POST /tunnel/hosts '{"hosts":["shop.example.com","node.example.com"]}')" 200 "publish two"
expect "$(jq -c .conflicts /tmp/out)" '[{"hostname":"shop.example.com","current":["A 198.51.100.7"]}]' "asks about the record in the way"
expect "$(dns node.example.com)$(rules)" "-=http_status:404" "and has changed nothing"
expect "$(c admin POST /tunnel/hosts '{"hosts":["shop.example.com","node.example.com"],"replace":["shop.example.com"]}')" 200 "confirmed"
expect "$(rules)" "shop.example.com=$SVC node.example.com=$SVC -=http_status:404" "tunnel rules"
TGT=$(curl -s $F/debug/tunnels | jq -r '.[0].id').cfargotunnel.com
expect "$(dns shop.example.com)" "CNAME $TGT,MX mx.example.com,TXT v=spf1 -all" "DNS points to the tunnel, mail records stay"
expect "$(curl -s $F/debug/dns | jq -r '.records[]|select(.name=="node.example.com")|.proxied')" true "proxied"
expect "$(row shop.example.com '[.on,.dns_wrong]|tostring')" '[true,false]' "listed as on"
expect "$(c admin POST /tunnel/hosts '{"hosts":["shop.example.com"]}')" 200 "publishing again is harmless"
expect "$(jq -c .conflicts /tmp/out)" '[]' "without questions"

echo "### the panel"
expect "$(c admin POST /tunnel/hosts '{"panel":"shop.example.com"}')" 409 "a website's name refused"
expect "$(c admin POST /tunnel/hosts '{"panel":"bad name;"}')" 400 "malformed name refused"
expect "$(code panel.example.com /)" 404 "the panel is not reachable unless asked for"
expect "$(c admin POST /tunnel/hosts '{"panel":"panel.example.com"}')" 200 "publish the panel"
expect "$(code panel.example.com /api/health)" 200 "the panel answers"
expect "$(visit panel.example.com /api/auth/login -X POST -H X-XPanel:1 -H Content-Type:application/json -d '{"username":"tuncust","password":"wrong-pass-1"}' -o /dev/null -w '%{http_code}')" 401 "a login attempt"
expect "$(sql "SELECT count(*)>0 FROM audit_logs WHERE ip='203.0.113.77'")" t "recorded with the visitor's address"
expect "$(c cust POST /sites '{"domain":"panel.example.com","aliases":[],"app_type":"html","doc_root":""}')" 409 "customers cannot take the panel's name"
expect "$(c admin POST /tunnel/hosts '{"panel":"admin.example.com"}')" 409 "a second panel name refused"
expect "$(c admin POST /tunnel/hosts/remove '{"hosts":["panel.example.com"]}')" 204 "unpublish the panel"
expect "$(code panel.example.com /api/health)" 404 "the panel is closed again"

echo "### Cloudflare failing"
curl -s -X POST "$F/debug/cfdown?on=1"
expect "$(c admin POST /tunnel/hosts '{"hosts":["ssl.example.com"]}')" 400 "publishing reports it"
expect "$(c admin GET /tunnel)" 200 "the page still opens"
expect "$(jq -r '(.error|length>0) and ([.hosts[]|select(.on)]|length==2)' /tmp/out)" true "with the error and the names"
curl -s -X POST "$F/debug/cfdown?on=0"

echo "### interrupted while DNS changes"
addrec ssl.example.com A 198.51.100.8
for how in slow lost; do
  curl -s -X POST "$F/debug/cflose?how=$how"
  curl -sk -m $([ $how = slow ] && echo 2 || echo 20) -b /tmp/admin -o /tmp/out "${H[@]}" $B/api/tunnel/hosts -d '{"hosts":["ssl.example.com"],"replace":["ssl.example.com"]}'
  for _ in $(seq 12); do [ "$(c admin POST /tunnel/hosts '{"hosts":["ssl.example.com"]}')" = 200 ] && break; sleep 1; done
  expect "$(dns ssl.example.com)" "CNAME $TGT" "$how: DNS points to the tunnel"
  expect "$(rules | grep -c "ssl.example.com=$SVC")" 1 "$how: the tunnel serves it"
  expect "$(sql "SELECT replaced->0->>'content' FROM tunnel_hosts WHERE hostname='ssl.example.com'")" 198.51.100.8 "$how: the old record is remembered"
  expect "$(c admin POST /tunnel/hosts/remove '{"hosts":["ssl.example.com"]}')" 204 "$how: unpublish"
  expect "$(dns ssl.example.com)" "A 198.51.100.8" "$how: the old record is back"
done
R=$(curl -s $F/debug/dns | jq -r '.records[]|select(.name=="ssl.example.com")|.id')
curl -s -X DELETE -H "Authorization: Bearer $TOK" $F/cf/zones/z1/dns_records/$R >/dev/null

echo "### rules made by hand, deleted websites"
ID=${TGT%%.*}
curl -s -X PUT -H "Authorization: Bearer $TOK" $F/cf/accounts/acct1/cfd_tunnel/$ID/configurations -d "{\"config\":{\"warp-routing\":{\"enabled\":true},\"ingress\":[{\"hostname\":\"ssh.example.com\",\"service\":\"ssh://localhost:22\"},{\"hostname\":\"node.example.com\",\"service\":\"$SVC\"},{\"hostname\":\"shop.example.com\",\"service\":\"$SVC\"},{\"service\":\"http_status:404\"}]}}" >/dev/null
c cust DELETE /sites/$N >/dev/null
for _ in $(seq 20); do [ -z "$(dns node.example.com)" ] && [ "$(sql "SELECT count(*) FROM tunnel_hosts WHERE hostname='node.example.com'")" = 0 ] && break; sleep 1; done
expect "$(dns node.example.com)" "" "DNS of a deleted website removed"
expect "$(rules)" "ssh.example.com=ssh://localhost:22 shop.example.com=$SVC -=http_status:404" "its rule removed, the administrator's kept"
expect "$(curl -s $F/debug/tunnels | jq '.[0].config["warp-routing"].enabled')" true "other settings kept"

echo "### nginx"
kill -9 $(pgrep -f 'nginx: ') 2>/dev/null; sleep 1; systemctl start nginx
yes "nginx starts after being killed" systemctl is-active nginx
expect "$(code shop.example.com /)" 200 "and serves the tunnel"
systemctl restart nginx; expect "$(code shop.example.com /)" 200 "restart"
nginx -t 2>/dev/null; expect "$(code shop.example.com /)" 200 "a configuration test leaves the socket alone"

echo "### repair"
curl -s -X POST $F/debug/forget-tunnels
c admin POST /tunnel '{}' >/dev/null; expect "$(task)" done "tunnel deleted at Cloudflare: made again"
NEW=$(curl -s $F/debug/tunnels | jq -r '.[0].id').cfargotunnel.com
[ "$NEW" != "$TGT" ] && ok "a new tunnel" || bad "same tunnel"
expect "$(dns shop.example.com)" "CNAME $NEW,MX mx.example.com,TXT v=spf1 -all" "DNS follows"

echo "### a real cloudflared with a made-up tunnel"
rm -rf $DROP; systemctl daemon-reload; systemctl restart xpanel-tunnel; sleep 8
expect "$(systemctl show -p User --value xpanel-tunnel)" xpanel-tunnel "runs as its own user"
P=$(systemctl show -p MainPID --value xpanel-tunnel)
[ "$P" != 0 ] && grep -qa cloudflared /proc/$P/cmdline && ok "runs" || bad "not running: $(journalctl -u xpanel-tunnel -n 5 --no-pager -o cat)"
grep -qa TUNNEL_TOKEN /proc/$P/cmdline && bad "the token is on the command line" || ok "the token is not on the command line"
c admin GET /tunnel >/dev/null
expect "$(jq -r '.agent.connections==0 and (.agent.log|length>0)' /tmp/out)" true "not connected is shown with the reason"
grep -q "$(sed 's/TUNNEL_TOKEN=//' /etc/xpanel/tunnel.env)" /tmp/out && bad "token in the log" || ok "no token in the log"

echo "### off"
c admin POST /tunnel/hosts '{"hosts":["ssl.example.com"]}' >/dev/null
expect "$(c admin DELETE /tunnel)" 202 "turn off"
expect "$(task)" done "turned off"
[ "$(jq -r .status /tmp/out)" = done ] || jq -r .log /tmp/out
expect "$(dns shop.example.com)" "A 198.51.100.7,MX mx.example.com,TXT v=spf1 -all" "the old DNS record is back"
expect "$(dns ssl.example.com)" "" "a name that had none has none"
expect "$(curl -s $F/debug/tunnels)" "[]" "tunnel deleted at Cloudflare"
no "service gone" systemctl cat xpanel-tunnel.service
no "user gone" id xpanel-tunnel
[ -z "$HAD" ] && no "cloudflared removed" command -v cloudflared
site node.example.com html >/dev/null
AFTER=$(fingerprint)
[ "$AFTER" = "$BEFORE" ] && ok "the server is exactly as before turning it on" || { bad "something was left"; grep -rli tunnel /etc/nginx /etc/systemd /etc/tmpfiles.d /etc/xpanel /etc/apt 2>/dev/null; }
expect "$(curl -s -H 'Host: shop.example.com' http://127.0.0.1/)" "127.0.0.1 off 80 http shop.example.com 127.0.0.1" "websites work"

echo "### off without Cloudflare's help"
mkdir -p $DROP; printf '[Service]\nExecStart=\nExecStart=/usr/local/lib/xpt-fakedrive -listen 127.0.0.1:8895\n' > $DROP/test.conf
c admin POST /tunnel "{\"token\":\"$TOK\"}" >/dev/null; expect "$(task)" done "on again"
c admin POST /tunnel/hosts '{"hosts":["ssl.example.com"]}' >/dev/null
curl -s -X POST "$F/debug/cfdown?on=1"
c admin DELETE /tunnel >/dev/null; expect "$(task)" done "off although the token no longer works"
grep -q "ssl.example.com" /tmp/out && ok "and says what to delete by hand" || bad "log: $(cat /tmp/out)"
rm -rf $DROP; systemctl daemon-reload
no "nothing left in nginx" grep -rqi "tunnel\|real_ip" /etc/nginx/conf.d

echo "FAILURES=$FAIL"
exit $FAIL
