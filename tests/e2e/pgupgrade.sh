#!/usr/bin/env bash
# Moving the customers' databases to a newer PostgreSQL version: what must
# survive, and the way back when it fails or is cut off.
# Needs a customer cluster below the newest version; it ends upgraded.
set -u
B=https://127.0.0.1:8888 PW='Cust@Pass123' F=0 DBPW='Db-Pass_12345!'
MARK=/etc/xpanel/pg-upgrade.json HOOK=/etc/postgresql-common/pg_upgradecluster.d/xpanel
ok() { echo "PASS $*"; }; bad() { echo "FAIL $*"; F=1; }
eq() { [ "$1" = "$2" ] && ok "$3 (${1:0:80})" || bad "$3: got $1, want $2"; }
c() { local j=$1 m=$2 p=$3 d=${4:-}; curl -sk -o /tmp/out -w '%{http_code}' -b /tmp/$j -c /tmp/$j -H X-XPanel:1 -H Content-Type:application/json -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
login() { c "$1" POST /auth/login "{\"username\":\"$1\",\"password\":\"$2\"}" >/dev/null; }
pg() { (cd /tmp && runuser -u postgres -- psql -p 5433 -d "${2:-postgres}" -AtXqc "$1"); }
sql() { PGPASSWORD=$DBPW psql -h 127.0.0.1 -p 5433 -U "$1" -d "$1" -AtXqc "$2" 2>&1; }
task() { local s; for _ in $(seq 600); do c admin GET "/tasks/$1" >/dev/null; s=$(jq -r .status /tmp/out); case $s in done|failed) break ;; esac; sleep 1; done; echo "$s"; }
up() { c admin POST /apps/postgresql/install "{\"version\":\"$NEW\",\"upgrade\":true}" >/dev/null; jq -r '.id // .error' /tmp/out; }
major() { pg 'SHOW server_version_num' | sed 's/....$//'; }
clusters() { pg_lsclusters -h | awk '$2=="customers"{print $1,$3,$4}' | xargs; }
# Everything of the customers that must come out the same.
state() {
  sql pgu_big "SELECT count(*), sum(hashtext(t)::bigint), max(id) FROM r; SELECT nextval('r_id_seq') > 0; SELECT f(20), (SELECT count(*) FROM v), hs->'a' FROM h; SELECT string_agg(indexname, ',' ORDER BY 1) FROM pg_indexes WHERE schemaname='public'"
  sql pgu_two "SELECT x FROM only_here"
  pg "SELECT extname, r.rolname, (SELECT count(*) FROM pg_shdepend WHERE classid='pg_extension'::regclass AND objid=e.oid AND refobjid=extowner) FROM pg_extension e JOIN pg_roles r ON r.oid=extowner ORDER BY 1" pgu_big
  pg "SELECT rolname, rolcanlogin, rolpassword FROM pg_authid WHERE rolname LIKE 'pgu%' OR rolname LIKE 'pgv%' ORDER BY 1"
  pg "SELECT datname, datacl, datcollate, pg_encoding_to_char(encoding) FROM pg_database WHERE datname LIKE 'pg%' ORDER BY 1"
  pg "SHOW max_connections"; cat "/etc/postgresql/$(major)/customers/pg_hba.conf"
}
same() { state >/tmp/state.now; diff /tmp/state.want /tmp/state.now >/tmp/state.diff && ok "$1: data, users, passwords and settings are the same" || { bad "$1:"; head -8 /tmp/state.diff; }; }
back() { # after a failed upgrade
  eq "$(clusters)" "$OLD 5433 online" "$1: only the old cluster, in service"
  same "$1"
  eq "$(ls -d $MARK $HOOK /var/lib/postgresql/"$NEW"/customers /etc/postgresql/"$NEW"/customers 2>/dev/null | xargs)" "" "$1: nothing left behind"
  eq "$(systemctl is-enabled "postgresql@$OLD-customers") $(grep -v '^#' "/etc/postgresql/$OLD/customers/start.conf" | xargs)" "enabled auto" "$1: starts at boot"
}

login admin "${XP_ADMIN_PW:-Admin@123!}"
. "$(dirname "$0")/lib.sh"
xp_cleanup_on_exit "pgu pgv"
OLD=$(major)
c admin GET '/apps?refresh=1' >/dev/null
NEW=$(jq -r '.apps[] | select(.id=="postgresql") | .available[0]' /tmp/out)
[ "$NEW" -gt "$OLD" ] || { echo "FAIL needs a customer cluster below PostgreSQL $NEW"; exit 1; }
eq "$(jq -r --arg o "$OLD" '.apps[] | select(.id=="postgresql") | [.available[] | select(tonumber < ($o|tonumber))] | length' /tmp/out)" 0 "older versions are not offered"

mk() { c admin POST /users "{\"username\":\"$1\",\"password\":\"$PW\",\"role\":\"user\"}" >/dev/null; jq .id /tmp/out; login "$1" "$PW"; }
db() { c "$1" POST /databases "{\"name\":\"$2\",\"password\":\"$DBPW\",\"engine\":\"postgresql\"}"; }
mk pgu >/dev/null; V=$(mk pgv)
db pgu big >/dev/null; BIG=$(jq .id /tmp/out); db pgu two >/dev/null; db pgv a >/dev/null
eq "$(c admin PATCH "/users/$V/status" '{"status":"suspended"}')" 200 "a suspended customer"
CONF=/etc/postgresql/$OLD/customers/conf.d/90-xpanel-performance.conf
sql pgu_big "CREATE EXTENSION hstore; CREATE TABLE h(hs hstore); INSERT INTO h VALUES ('a=>7'); CREATE EXTENSION \"uuid-ossp\"; CREATE TABLE r(id bigserial PRIMARY KEY, t text); INSERT INTO r(t) SELECT repeat(md5(i::text), 12) FROM generate_series(1, ${ROWS:-700000}) i; CREATE INDEX r_t ON r(md5(t)); CREATE VIEW v AS SELECT * FROM r WHERE id < 100; CREATE FUNCTION f(int) RETURNS int LANGUAGE sql AS 'SELECT \$1 * 2'"
sql pgu_two "CREATE TABLE only_here(x text); INSERT INTO only_here VALUES ('Tiếng Việt')"
state >/tmp/state.want; [ "$(wc -l </tmp/state.want)" -ge 12 ] || { bad "test data"; cat /tmp/state.want; }

echo "# refused before anything happens"
eq "$(c admin POST /apps/postgresql/install "{\"version\":\"$NEW\"}")" 409 "installing over it without asking for an upgrade"
eq "$(c admin POST /apps/postgresql/install "{\"version\":\"$((OLD - 1))\",\"upgrade\":true}")" 400 "downgrade"
eq "$(c pgu POST /apps/postgresql/install "{\"version\":\"$NEW\",\"upgrade\":true}")" 403 "customers cannot upgrade"
eq "$(c admin POST /apps/postgresql/remove "{\"version\":\"$OLD\"}")" 409 "the version in use cannot be removed"
free=$(df --output=avail -B1 /var/lib/postgresql | tail -1)
fallocate -l $((free - 900000000)) /var/lib/postgresql/fill; eq "$(task "$(up)")" failed "no room for a copy"; rm -f /var/lib/postgresql/fill
jq -r .log /tmp/out | grep -q 'không đủ dung lượng' && ok "and says so" || bad "$(jq -r .log /tmp/out)"
back "no room"

echo "# the new version cannot take the data"
cp "/usr/lib/postgresql/$OLD/lib/hstore.so" /var/lib/postgresql/xp-gone.so # a library that is no longer there
pg "CREATE FUNCTION broken(internal) RETURNS internal LANGUAGE c AS '/var/lib/postgresql/xp-gone.so', 'hstore_in'" pgu_two; rm /var/lib/postgresql/xp-gone.so
eq "$(task "$(up)")" failed "upgrade fails"
grep -q 'đã quay về PostgreSQL' <<<"$(jq -r .log /tmp/out)" && ok "log says it went back" || bad "$(jq -r .log /tmp/out | tail -5)"
pg "DROP FUNCTION broken(internal)" pgu_two; back "failed upgrade"

echo "# the agent dies in the middle"
T=$(up); for _ in $(seq 1200); do [ -e "/var/lib/postgresql/$NEW/customers/pg_upgrade_output.d" ] && break; sleep .1; done; sleep 2
[ -e $MARK ] && ok "killed while copying" || bad "too late"; systemctl kill -s KILL --kill-whom=all xpanel-agent
for _ in $(seq 90); do [ ! -e $MARK ] && [ "$(systemctl is-active xpanel-agent)" = active ] && break; sleep 1; done
eq "$(task "$T")" failed "task"; back "agent killed"

echo "# upgrade while databases are in use"
PANEL=$(head -1 /var/lib/postgresql/*/main/postmaster.pid)
: >/tmp/probe; (while [ ! -e /tmp/probe.stop ]; do [ "$(PGCONNECT_TIMEOUT=2 sql pgu_two 'SELECT 1')" = 1 ] && echo up || echo down; sleep 1; done >/tmp/probe) & P=$!
c pgu POST "/databases/$BIG/backups" >/dev/null; D1=$(jq .id /tmp/out)
T=$(up); for _ in $(seq 1200); do [ -e $MARK ] && break; sleep .1; done; sleep 1
c pgu POST "/databases/$BIG/backups" >/dev/null; D2=$(jq .id /tmp/out)
[ "$(db pgu during)" -ge 400 ] && ok "a new database is refused meanwhile: $(jq -r .error /tmp/out | cut -c1-90)" || bad "database created during the upgrade"
eq "$(c admin POST /system/reboot '{"confirmation":"REBOOT"}' | cut -c1)" 4 "no reboot meanwhile"; jq -r .error /tmp/out | cut -c1-120
S=$(task "$T"); jq -r .log /tmp/out >/tmp/pgupgrade.log; eq "$S" done "upgrade $OLD to $NEW"; [ "$S" = done ] || tail -20 /tmp/pgupgrade.log
touch /tmp/probe.stop; wait $P; rm -f /tmp/probe.stop; echo "websites had no database for about $(grep -c down /tmp/probe) s"
eq "$(task "$D1") $(task "$D2")" "done done" "backups before and during it are complete"
eq "$(clusters)" "$OLD 5434 down $NEW 5433 online" "new one on the same port, old one stopped"
same "upgraded"
eq "$(head -1 /var/lib/postgresql/*/main/postmaster.pid)" "$PANEL" "the panel's own database was not restarted"
eq "$(systemctl is-enabled "postgresql@$OLD-customers") $(systemctl is-enabled "postgresql@$NEW-customers")" "disabled enabled" "only the new one starts at boot"
eq "$(ls -d $MARK $HOOK 2>/dev/null | wc -l)" 0 "no upgrade files left"
sql pgu_two 'SELECT 1' >/dev/null; PGPASSWORD=$DBPW psql -h 127.0.0.1 -p 5433 -U pgu_two -d pgu_big -c 'SELECT 1' >/dev/null 2>&1 && bad "opens another database" || ok "databases stay separated"
sql pgv_a 'SELECT 1' | grep -q 'not permitted to log in' && ok "suspended customer still locked" || bad "suspended customer: $(sql pgv_a 'SELECT 1')"
c admin PATCH "/users/$V/status" '{"status":"active"}' >/dev/null; eq "$(sql pgv_a 'SELECT 1')" 1 "and unlocked again by the panel"
eq "$(db pgu after)" 201 "new database"; eq "$(sql pgu_after 'SELECT 1')" 1 "and it answers"
sql pgu_two 'DROP TABLE only_here' >/dev/null
c pgu GET "/databases/$BIG/backups" >/dev/null; FILE=$(jq -r '[.. | objects | .name? // empty | select(endswith(".gz"))][0]' /tmp/out)
sql pgu_big 'DROP TABLE r CASCADE' >/dev/null; c pgu POST "/databases/$BIG/restore" "{\"file\":\"$FILE\"}" >/dev/null
R=$(task "$(jq .id /tmp/out)"); [ "$R" = done ] || jq -r .log /tmp/out; eq "$R" done "a dump of the old version is restored"; eq "$(sql pgu_big 'SELECT count(*) FROM r')" "${ROWS:-700000}" "all rows"

echo "# a restore that fails says so"
printf 'SELECT nothing_here;\n' >/tmp/bad.sql; seq -f 'SELECT %g;' 300000 >>/tmp/bad.sql; gzip -c /tmp/bad.sql | runuser -u pgu -- sh -c 'cat > ~/backups/databases/pgu_big-20200101-000000.sql.gz'
c pgu POST "/databases/$BIG/restore" '{"file":"pgu_big-20200101-000000.sql.gz"}' >/dev/null; eq "$(timeout 60 bash -c "$(declare -f task c); B=$B; task $(jq .id /tmp/out)")" failed "and does not hang"

echo "# cut off after the move: finished, not undone"
printf '{"from":"%s","to":"%s","databases":["postgres","pgu_big"]}' "$OLD" "$NEW" >$MARK
systemctl enable -q "postgresql@$OLD-customers"; systemctl start "postgresql@$OLD-customers"; systemctl stop "postgresql@$NEW-customers"; systemctl restart xpanel-agent
for _ in $(seq 60); do [ ! -e $MARK ] && break; sleep 1; done
eq "$(clusters)" "$OLD 5434 down $NEW 5433 online" "new one kept and started"; eq "$(systemctl is-enabled "postgresql@$OLD-customers")" disabled "old one stays off"

echo "# the old data"
c admin GET /apps >/dev/null; eq "$(jq -r '.apps[] | select(.id=="postgresql") | .installed[0], (.kept | keys[0]), (.kept[] > 1000000)' /tmp/out | xargs)" "$NEW $OLD true" "catalog shows it"
eq "$(c admin POST /apps/postgresql/remove "{\"version\":\"$NEW\"}")" 409 "the running one is protected"
[ -n "${KEEP_OLD:-}" ] || { c admin POST /apps/postgresql/remove "{\"version\":\"$OLD\"}" >/dev/null; eq "$(task "$(jq .id /tmp/out)")" done "old data deleted"
eq "$(clusters) $(ls -d /etc/postgresql/$OLD/customers /var/lib/postgresql/$OLD/customers 2>/dev/null | wc -l)" "$NEW 5433 online 0" "only the new cluster"; eq "$(sql pgu_big 'SELECT count(*) FROM r')" "${ROWS:-700000}" "databases still there"; }
[ $F = 0 ] && echo "ALL PASS" || echo "SOME FAILED"; exit $F
