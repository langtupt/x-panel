#!/usr/bin/env bash
# Connections of the database servers are divided among the databases by use.
set -u
B=https://127.0.0.1:8888 PW='Cust@Pass123' F=0
export DBPW='Db-Pass_12345!'
ok() { echo "PASS $*"; }; bad() { echo "FAIL $*"; F=1; }
eq() { [ "$1" = "$2" ] && ok "$3 ($1)" || bad "$3: got $1, want $2"; }
is() { [ "$1" "$2" "$3" ] && ok "$4 ($1 $2 $3)" || bad "$4: not $1 $2 $3"; }
c() { local j=$1 m=$2 p=$3 d=${4:-}; curl -sk -o /tmp/out -w '%{http_code}' -b /tmp/$j -c /tmp/$j -H X-XPanel:1 -H Content-Type:application/json -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
login() { c "$1" POST /auth/login "{\"username\":\"$1\",\"password\":\"$2\"}" >/dev/null; }
pg() { (cd /tmp && runuser -u postgres -- psql -p 5433 -d postgres -AtXqc "$1"); }
lim() { if [ "$E" = postgresql ]; then pg "SELECT rolconnlimit FROM pg_roles WHERE rolname='$1'"; else mariadb -BNe "SELECT max_user_connections FROM mysql.user WHERE User='$1' AND Host='localhost'"; fi; }
limited() { for _ in $(seq 20); do [ "$(lim "$1")" -gt 0 ] && break; sleep .5; done; lim "$1"; }
shown() { c admin GET /databases >/dev/null; jq -c --arg n "$1" '.. | objects | select(.name? == $n) | [.conns, .conn_limit]' /tmp/out | head -1; }
# sql <user> <statement>: as the application, over TCP.
sql() { if [ "$E" = postgresql ]; then PGPASSWORD=$DBPW psql -h 127.0.0.1 -p 5433 -U "$1" -d "$1" -AtXqc "$2"; else MYSQL_PWD=$DBPW mariadb -h 127.0.0.1 -u "$1" -BNe "$2" "$1"; fi; }
# hold <user> <count> <seconds>: opens them all at once, prints how many stay.
hold() {
  local d=/tmp/hold.$1 n=0 pids=(); rm -rf "$d"; mkdir "$d"
  local s; [ "$E" = postgresql ] && s="SELECT pg_sleep($3)" || s="SELECT SLEEP($3)"
  for i in $(seq "$2"); do sql "$1" "$s" >/dev/null 2>"$d/$i" & pids+=($!); done
  sleep 5; for i in "${pids[@]}"; do kill -0 "$i" 2>/dev/null && n=$((n + 1)); done; echo "$n"
  cat "$d"/* | sort | uniq -c >&2; wait "${pids[@]}"
}
login admin "${XP_ADMIN_PW:-Admin@123!}"
. "$(dirname "$0")/lib.sh"
xp_cleanup_on_exit "pca pcb"
mk() { c admin POST /users "{\"username\":\"$1\",\"password\":\"$PW\",\"role\":\"user\"}" >/dev/null; jq .id /tmp/out; login "$1" "$PW"; }
db() { c "$1" POST /databases "{\"name\":\"$2\",\"password\":\"$DBPW\",\"engine\":\"$E\"}"; }
A=$(mk pca); mk pcb >/dev/null

engines=mariadb; compgen -G "/etc/postgresql/*/customers" >/dev/null && engines="mariadb postgresql"
for E in $engines; do
  if [ $E = postgresql ]; then T=$(pg 'SHOW max_connections'); U=$((T - 5)); else T=$(mariadb -BNe 'SELECT @@max_connections'); U=$((T - 3)); fi
  p=${E:0:1}
  echo "### $E, max_connections $T"
  eq "$(db pca ${p}1)" 201 "create database"; La=$(limited pca_${p}1)
  is "$La" -le "$U" "first database"
  eq "$(db pcb ${p}1)" 201 "another customer"; is "$(limited pcb_${p}1)" -ge 10 "its limit"
  sleep 2; L=$(lim pca_${p}1); is "$L" -lt "$La" "room is kept for the other customer"

  if [ $E = mariadb ]; then # clients in the middle of logging in are nobody's connections
    HALF=(); for _ in $(seq 20); do (exec 3<>/dev/tcp/127.0.0.1/3306; exec sleep 9) & HALF+=($!); done; sleep 1
    is "$(mariadb -BNe "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER='unauthenticated user'")" -ge 15 "clients logging in"
    systemctl restart xpanel-api; for _ in $(seq 30); do [ "$(curl -sk -o /dev/null -w '%{http_code}' $B/api/health)" = 200 ] && break; sleep .2; done; sleep 2
    eq "$(lim pca_${p}1)" "$L" "they do not cut the limits"; wait "${HALF[@]}"
  fi

  echo "# one application takes all it can"
  hold pca_${p}1 $((T + 10)) 50 >/tmp/held 2>/tmp/held.err & H=$!
  sleep 8; N=$(cat /tmp/held); is "$N" -le "$L" "connections it got"; is "$N" -ge $((L - 2)) "and not fewer than allowed"
  grep -qE "too many connections for role|max_user_connections" /tmp/held.err && ok "refused by its own limit" || bad "$(head -5 /tmp/held.err)"
  M=$(hold pcb_${p}1 8 9 2>/tmp/held2.err); eq "$M" 8 "8 connections of the other customer at the same time"
  is "$(shown pca_${p}1 | jq '.[0]')" -ge $((N - 1)) "panel shows the use: $(shown pca_${p}1)"
  eq "$(db pca ${p}2)" 201 "second database of the busy customer"; is "$(limited pca_${p}2)" -ge 10 "gets the minimum"
  eq "$(sql pca_${p}2 'SELECT 1' 2>&1)" 1 "and connects"
  sleep 28; is "$(lim pcb_${p}1)" -ge 10 "other customer while the server is busy"
  is "$(lim pca_${p}1)" -lt $((N + 3)) "the busy one gets no more"
  wait $H

  echo "# after the rush"
  sleep 1; systemctl restart xpanel-api; for _ in $(seq 30); do is_up=$(curl -sk -o /dev/null -w '%{http_code}' $B/api/health); [ "$is_up" = 200 ] && break; sleep .5; done; sleep 3
  is "$(lim pcb_${p}1)" -gt 10 "free connections are given out again"
  eq "$(sql pca_${p}1 'SELECT 1' 2>&1)" 1 "password still works"
  if [ $E = postgresql ]; then q="ALTER ROLE pca_${p}1 CONNECTION LIMIT -1"; else q="ALTER USER CURRENT_USER() WITH MAX_USER_CONNECTIONS 0"; fi
  sql pca_${p}1 "$q" >/dev/null 2>&1 && bad "a customer changed the limit" || ok "customers cannot change the limit"
  [ $E = postgresql ] && pg "ALTER ROLE pca_${p}1 CONNECTION LIMIT -1" || mariadb -e "ALTER USER 'pca_${p}1'@'localhost' WITH MAX_USER_CONNECTIONS 0"
  c admin PATCH /users/$A/status '{"status":"suspended"}' >/dev/null; c pcb DELETE "/databases/$(c pcb GET /databases >/dev/null; jq ".. | objects | select(.name? == \"pcb_${p}1\") | .id" /tmp/out | head -1)" >/dev/null
  is "$(limited pca_${p}1)" -ge 10 "limit set while suspended"
  sql pca_${p}1 'SELECT 1' >/dev/null 2>&1 && bad "suspended account logs in" || ok "suspended account stays locked"
  c admin PATCH /users/$A/status '{"status":"active"}' >/dev/null; login pca "$PW"
  eq "$(sql pca_${p}1 'SELECT 1' 2>&1)" 1 "works again after unsuspending"
done
exit $F
