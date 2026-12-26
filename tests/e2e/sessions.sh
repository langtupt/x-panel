#!/usr/bin/env bash
# Sessions end when they must, concurrent refreshes, password limits, and one
# broken application or uploaded certificate never affecting other changes.
set -u
B=https://127.0.0.1:8888
H=(-H X-XPanel:1 -H Content-Type:application/json)
FAIL=0
c() { local jar=$1 m=$2 p=$3 d=${4:-}
  curl -sk -b /tmp/$jar -c /tmp/$jar -o /tmp/out -w '%{http_code}' "${H[@]}" -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAIL=1; }
expect() { [ "$1" = "$2" ] && ok "$3 ($1)" || { bad "$3: got $1, want $2"; head -c 300 /tmp/out; echo; }; }
sql() { runuser -u postgres -- psql -d xpanel -tAqc "$1"; }
login() { c "$1" POST /auth/login "{\"username\":\"$2\",\"password\":\"$3\"}"; }
wait_task() { local st; for _ in $(seq 1 300); do c admin GET "/tasks/$1" >/dev/null; st=$(jq -r .status /tmp/out)
  case $st in done) return 0;; failed) return 1;; esac; sleep 1; done; return 1; }

login admin admin 'Admin@123!' >/dev/null
. "$(dirname "$0")/lib.sh"; xp_cleanup_on_exit "sessu sessr" "SessRes" "SessUser"
c admin POST /packages '{"name":"SessRes","kind":"reseller","disk_mb":0}' >/dev/null; RP=$(jq .id /tmp/out)
c admin POST /users "{\"username\":\"sessr\",\"password\":\"Client12345\",\"role\":\"reseller\",\"package_id\":$RP}" >/dev/null; R=$(jq .id /tmp/out)
login sessr sessr Client12345 >/dev/null
c sessr POST /packages '{"name":"SessUser","kind":"user","disk_mb":500}' >/dev/null; UP=$(jq .id /tmp/out)
expect "$(c sessr POST /users "{\"username\":\"sessu\",\"password\":\"Client12345\",\"role\":\"user\",\"package_id\":$UP}")" 201 "customer of a reseller"; U=$(jq .id /tmp/out)

echo "### a password change ends other sessions at once"
login sessu sessu Client12345 >/dev/null; login sessu2 sessu Client12345 >/dev/null
expect "$(c sessu2 GET /me)" 200 "second session works"
expect "$(c sessu POST /me/password '{"current":"Client12345","new":"Changed12345"}')" 204 "own password changed"
expect "$(c sessu GET /me)" 200 "this session goes on"
expect "$(c sessu2 GET /me)" 401 "the other access token is dead"
expect "$(c sessu2 POST /auth/refresh)" 401 "the other refresh token too"
expect "$(c sessu GET /me)" 200 "a stale token is not taken for theft"
expect "$(c admin PATCH /users/$U/password '{"password":"Again123456"}')" 204 "password reset by the admin"
expect "$(c sessu GET /me)" 401 "session of the customer ended"

echo "### log in as: ends with the session of who opened it"
login sessr2 sessr Client12345 >/dev/null
expect "$(c sessr2 POST /auth/impersonate "{\"user_id\":$U}")" 200 "reseller acts as the customer"
expect "$(c sessr2 GET /me)" 200 "acting as the customer"
login sessu sessu Again123456 >/dev/null
c admin PATCH /users/$R/password '{"password":"Reseller99999"}' >/dev/null
expect "$(c sessr2 GET /me)" 401 "ended by the reseller's password reset"
expect "$(c sessr2 POST /auth/refresh)" 401 "and cannot be renewed"
expect "$(c sessu GET /me)" 200 "the customer's own session stays"
login sessr2 sessr Reseller99999 >/dev/null
c sessr2 POST /auth/impersonate "{\"user_id\":$U}" >/dev/null
sql "UPDATE users SET parent_id=1 WHERE id=$U"
expect "$(c sessr2 GET /me)" 401 "customer moved away from the reseller"
sql "UPDATE users SET parent_id=$R WHERE id=$U"

echo "### two tabs refreshing with the same token"
login sessu sessu Again123456 >/dev/null; cp /tmp/sessu /tmp/sessu_tab
for j in sessu sessu_tab; do curl -sk -b /tmp/$j -c /tmp/$j -o /dev/null -w '%{http_code}\n' "${H[@]}" -X POST $B/api/auth/refresh >/tmp/refresh-$j & done; wait
expect "$(sort /tmp/refresh-sessu /tmp/refresh-sessu_tab | tr '\n' ' ')" "200 409 " "one renews, the other is told so"
W=sessu; L=sessu_tab; grep -q 200 /tmp/refresh-sessu || { W=sessu_tab; L=sessu; }
expect "$(c $W POST /auth/refresh)" 200 "the session survived"
sql "UPDATE sessions SET revoked_at=now()-interval '5 minutes' WHERE user_id=$U AND revoked_at IS NOT NULL"
expect "$(c $L POST /auth/refresh)" 401 "a token used long ago is theft"
expect "$(c $W GET /me)" 401 "which ends every session"

echo "### password and email limits"
P72=$(printf 'a%.0s' $(seq 72))
expect "$(c admin PATCH /users/$U/password "{\"password\":\"${P72}a\"}")" 400 "73 bytes refused"
expect "$(c admin PATCH /users/$U/password "{\"password\":\"$P72\"}")" 204 "72 bytes accepted"
expect "$(login sessu sessu "$P72")" 200 "and can sign in"
expect "$(c admin POST /users '{"username":"sessbad","password":"Client12345","role":"user","email":"A <a@b.vn>"}')" 400 "email with a display name refused"

echo "### uploaded certificate survives an alias change"
site() { c sessu POST /sites "{\"domain\":\"$1\",\"aliases\":[],\"app_type\":\"$2\",\"doc_root\":\"\"${3:-}}"; }
expect "$(site one.sess-example.com html)" 201 "website"; S=$(jq .id /tmp/out)
expect "$(c sessu POST /sites/$S/ssl/selfsigned)" 200 "self-signed certificate"
SUM=$(sha256sum </etc/xpanel/ssl/sites/one.sess-example.com/fullchain.pem)
expect "$(c sessu PUT /sites/$S '{"aliases":["www.one.sess-example.com"],"app_type":"html","doc_root":""}')" 200 "alias added"
jq -e '(.task == null) and (.warnings|length > 0)' /tmp/out >/dev/null && ok "no Let's Encrypt request, a warning instead" || { bad "unexpected answer"; cat /tmp/out; }
[ "$SUM" = "$(sha256sum </etc/xpanel/ssl/sites/one.sess-example.com/fullchain.pem)" ] && ok "certificate kept" || bad "certificate replaced"

echo "### a broken application does not block the account"
c admin GET /apps >/dev/null
NODE=$(jq -r '.apps[]|select(.id=="nodejs")|.installed[0] // empty' /tmp/out)
if [ -z "$NODE" ]; then
  V=$(jq -r '.apps[]|select(.id=="nodejs")|.available[0]' /tmp/out)
  c admin POST /apps/nodejs/install "{\"version\":\"$V\"}" >/dev/null; wait_task "$(jq .id /tmp/out)" && NODE=$V || bad "install Node.js $V"
fi
expect "$(site app.sess-example.com nodejs ",\"runtime\":\"$NODE\"")" 201 "Node.js website"; A=$(jq '.id // .site.id' /tmp/out)
W=/home/sessu/www/app.sess-example.com
echo '{"private":true,"scripts":{"start":"exit 1"}}' >$W/package.json; chown sessu:sessu $W/package.json
expect "$(c sessu POST /sites/$A/build)" 202 "build"; wait_task "$(jq .id /tmp/out)" && bad "a broken app reported as started" || ok "build reports the failed start"
expect "$(c sessu PUT /sites/$S '{"aliases":[],"app_type":"html","doc_root":""}')" 200 "another website can still change"
jq -r '.warnings[]?' /tmp/out | grep -q app.sess-example.com && ok "the broken app is named in a warning" || { bad "no warning"; cat /tmp/out; }
expect "$(site two.sess-example.com html)" 201 "a new website too"
expect "$(c admin PATCH /users/$U/status '{"status":"suspended"}')" 200 "suspend"
expect "$(c sessu GET /me)" 401 "suspended account is signed out at once"
expect "$(c admin PATCH /users/$U/status '{"status":"active"}')" 200 "resume with the broken app"

echo "### new file never empties an existing one"
login sessu sessu "$P72" >/dev/null
op() { c sessu POST /files/op "{\"request\":$1}"; }
expect "$(op '{"op":"create","path":"/www/new.txt"}')" 200 "create"
op '{"op":"write","path":"/www/new.txt","content":"keep"}' >/dev/null
[ "$(op '{"op":"create","path":"/www/new.txt"}')" != 200 ] && ok "second create refused" || bad "second create accepted"
[ "$(cat /home/sessu/www/new.txt)" = keep ] && ok "content kept" || bad "content lost"

[ $FAIL = 0 ] && echo "SESSIONS OK" || { echo "SESSIONS FAILED"; exit 1; }
