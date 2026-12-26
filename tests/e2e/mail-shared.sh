#!/usr/bin/env bash
# One mail domain shared with another provider: who gets which mail, no open
# relay, no loop. The provider is a small SMTP server in its own network
# namespace; it has only bob@ and carol@. Needs the mail server (mail.sh).
set -u
B=https://127.0.0.1:8888
H=(-H X-XPanel:1 -H Content-Type:application/json)
FAIL=0; D1=split.example.com; T=/tmp/xp-shared
c() { local jar=$1 m=$2 p=$3 d=${4:-}
  curl -sk -b /tmp/$jar -c /tmp/$jar -o /tmp/out -w '%{http_code}' "${H[@]}" -X "$m" "$B/api$p" ${d:+--data-binary "$d"}; }
ok()  { echo "PASS $*"; }
bad() { echo "FAIL $*"; FAIL=1; }
expect() { [ "$1" = "$2" ] && ok "$3 ($1)" || { bad "$3: got $1, want $2"; head -c 400 /tmp/out; echo; }; }
until_ok() { local n=$1; shift; for _ in $(seq "$n"); do "$@" && return 0; sleep 1; done; return 1; }
check() { local n=$1 what=$2; shift 2; until_ok "$n" "$@" && ok "$what" || bad "$what"; }
c admin POST /auth/login '{"username":"admin","password":"Admin@123!"}' >/dev/null
. "$(dirname "$0")/lib.sh"
command -v postqueue >/dev/null || { echo "SKIP mail-shared: no mail server on this machine"; exit 0; }

NS=xpprov; NET=203.0.113
clean() {
  [ -f $T/pid ] && kill "$(cat $T/pid)" 2>/dev/null
  ip netns del $NS 2>/dev/null; ip link del xpprov0 2>/dev/null
  sed -i '/provider.example.net/d' /etc/hosts
  postqueue -j 2>/dev/null | jq -r 'select(.sender|test("outside.test|split.example.com")).queue_id' | postsuper -d - 2>/dev/null
  # Addresses an earlier run found valid would be accepted without asking.
  postconf -X smtp_host_lookup; systemctl stop postfix; rm -f /var/lib/postfix/verify_cache.*; systemctl start postfix
}
clean; rm -rf $T; mkdir -p $T
trap 'xp_cleanup "splitcust splitother"; clean' EXIT
xp_cleanup "splitcust splitother"
ip netns add $NS && ip link add xpprov0 type veth peer name xpprov1 netns $NS
ip addr add $NET.1/24 dev xpprov0 && ip link set xpprov0 up
ip -n $NS link set lo up; ip -n $NS addr add $NET.9/24 dev xpprov1; ip -n $NS addr add $NET.20/24 dev xpprov1; ip -n $NS link set xpprov1 up
echo "$NET.9 provider.example.net" >> /etc/hosts
postconf -e smtp_host_lookup=native; systemctl restart postfix

cat > $T/provider.py <<'P'
# usage: provider.py DIR — "relay" in DIR/mode passes unknown addresses on to X-Panel, as an internal relay domain does
import re,smtplib,socketserver,sys,threading,time
d=sys.argv[1]; have={"bob@split.example.com","carol@split.example.com"}; lock=threading.Lock()
def back(frm,to,msg):
    try:
        s=smtplib.SMTP("203.0.113.1",25,timeout=30,source_address=("203.0.113.9",0),local_hostname="provider.example.net")
        s.sendmail(frm,[to],msg);r="250"
    except smtplib.SMTPRecipientsRefused as e:r=str(e.recipients)
    except Exception as e:r=repr(e)
    open(d+"/back","a").write(to+" "+r+"\n")
class H(socketserver.StreamRequestHandler):
    def say(self,x):self.wfile.write((x+"\r\n").encode())
    def handle(self):
        self.say("220 provider.example.net ESMTP");frm="";to=[]
        while True:
            l=self.rfile.readline().decode(errors="replace").strip()
            if not l:return
            u=l.upper()
            if u.startswith(("EHLO","HELO")):self.say("250 provider.example.net")
            elif u.startswith("MAIL"):frm=re.search("<(.*?)>",l).group(1);to=[];self.say("250 ok")
            elif u.startswith("RCPT"):
                a=re.search("<(.*?)>",l).group(1).lower()
                if a in have or open(d+"/mode").read().strip()=="relay":to.append(a);self.say("250 ok")
                else:self.say("550 5.1.10 recipient not found")
            elif u.startswith("DATA"):
                self.say("354 go");m=b""
                while True:
                    x=self.rfile.readline()
                    if x in(b".\r\n",b""):break
                    m+=x[1:] if x.startswith(b"..") else x
                with lock:
                    for a in to:open(d+"/got","ab").write(("RCPT "+a+"\n").encode()+m)
                self.say("250 queued")
                for a in to:
                    if a not in have:threading.Thread(target=back,args=(frm,a,m)).start()
            elif u.startswith("QUIT"):self.say("221 bye");return
            else:self.say("250 ok")
socketserver.ThreadingTCPServer.allow_reuse_address=True
socketserver.ThreadingTCPServer(("203.0.113.9",25),H).serve_forever()
P
provider() { : > $T/got; ip netns exec $NS python3 $T/provider.py $T >$T/log 2>&1 & echo $! > $T/pid; sleep 1; }
echo strict > $T/mode; touch $T/back; provider
got() { tr -d '\r' < $T/got | grep -axq "Subject: $1"; }   # subject reached the provider
times() { tr -d '\r' < $T/got | grep -axc "Subject: $1"; }
msg() { printf 'From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s@t>\r\n\r\nx\r\n' "$1" "$2" "$3" "$3" > $T/$3.eml; }
inside() { msg info@$D1 "$1" "$2"; curl -sS --max-time 30 --url smtp://127.0.0.1:587 --ssl-reqd -k --mail-from info@$D1 --mail-rcpt "$1" --user info@$D1:MailPass12345 -T $T/$2.eml 2>&1; }
outside() { msg x@outside.test "$1" "$2"; ip netns exec $NS curl -sS --max-time 40 --interface $NET.20 --url smtp://$NET.1:25 --mail-from x@outside.test --mail-rcpt "$1" -T $T/$2.eml 2>&1; }
inbox() { grep -raqs "^Subject: $1" /var/mail/vhosts/$D1/info/Maildir; }
taken() { [ -z "$1" ] && ok "$2" || bad "$2: $1"; }
refused() { grep -qE "454|55[04]" <<<"$1" && ok "$2" || bad "$2: ${1:-accepted}"; }

echo "### settings"
c admin POST /users '{"username":"splitcust","password":"Client12345","role":"user"}' >/dev/null
c admin POST /users '{"username":"splitother","password":"Client12345","role":"user"}' >/dev/null
c cust POST /auth/login '{"username":"splitcust","password":"Client12345"}' >/dev/null
c other POST /auth/login '{"username":"splitother","password":"Client12345"}' >/dev/null
c cust POST /sites "{\"domain\":\"$D1\",\"aliases\":[],\"app_type\":\"html\",\"doc_root\":\"\"}" >/dev/null
expect "$(c cust POST /mail/domains "{\"domain\":\"$D1\"}")" 201 "mail domain"; D=$(jq .id /tmp/out)
expect "$(c cust POST /mail/domains "{\"domain\":\"sub.$D1\"}")" 201 "normal mail domain below it"; DS=$(jq .id /tmp/out)
c cust POST /mail/domains/$D/mailboxes '{"local_part":"info","password":"MailPass12345","quota_mb":50}' >/dev/null
c cust POST /mail/domains/$DS/mailboxes '{"local_part":"deep","password":"MailPass12345","quota_mb":50}' >/dev/null
c cust POST /mail/domains/$D/aliases "{\"local_part\":\"sales\",\"destinations\":[\"info@$D1\"]}" >/dev/null
refused "$(inside bob@$D1 s0)" "without sharing an address that is not here is refused"
dns() { c cust GET /mail/domains/$D >/dev/null; jq -r --arg t "$1" --arg n "$2" '.dns[]|select(.type==$t and .name==$n)|.value' /tmp/out; }
expect "$(c cust PUT /mail/domains/$D/shared '{"shared":"other","shared_host":"provider.example.net","mx_here":false}')" 403 "a customer cannot name any mail server"
expect "$(c cust PUT /mail/domains/$D/shared '{"shared":"m365","shared_host":"provider.example.net","mx_here":false}')" 400 "Microsoft 365 needs a Microsoft server"
expect "$(c other PUT /mail/domains/$D/shared '{"shared":"google","mx_here":false}')" 404 "another account cannot change the domain"
expect "$(c cust PUT /mail/domains/$D/shared '{"shared":"m365","shared_host":"split-example-com.mail.protection.outlook.com","mx_here":false}')" 200 "a customer shares with Microsoft 365"
expect "$(dns MX $D1)" split-example-com.mail.protection.outlook.com "MX points to Microsoft"
dns TXT $D1 | grep -q "include:spf.protection.outlook.com -all" && ok "SPF includes Microsoft" || bad "SPF: $(dns TXT $D1)"
expect "$(c cust PUT /mail/domains/$D/shared '{"shared":"google","mx_here":false}')" 200 "a customer shares with Google"
expect "$(dns MX $D1)" smtp.google.com "MX points to Google"

echo "### the provider receives first"
expect "$(c admin PUT /mail/domains/$D/shared '{"shared":"other","shared_host":"provider.example.net","mx_here":false}')" 200 "shared with another server"
taken "$(inside bob@$D1 a1)" "mailbox here writes to bob@"; check 20 "it reaches the provider" got a1
taken "$(inside info@$D1 a2)" "mailbox here writes to a mailbox here"; check 15 "it stays here" inbox a2; got a2 && bad "sent to the provider as well" || ok "not sent to the provider"
taken "$(outside info@$D1 a3)" "outside mail for a mailbox here accepted"; check 15 "delivered" inbox a3
taken "$(outside sales@$D1 a4)" "outside mail for a forwarder here accepted"; check 15 "delivered through the forwarder" inbox a4
taken "$(outside deep@sub.$D1 a5)" "a normal subdomain still receives mail"
refused "$(outside bob@$D1 a6)" "outside mail for bob@ is not sent back to the provider"
refused "$(outside x@gmail.com a7)" "no open relay"
refused "$(outside x@any.$D1 a8)" "no relay for subdomains"
msg x@outside.test bob@$D1 a9
refused "$(runuser -u splitother -- curl -sS --max-time 20 --url smtp://127.0.0.1:25 --mail-from x@outside.test --mail-rcpt bob@$D1 -T - 2>&1 < $T/a9.eml)" "programs here must log in to reach the provider"
echo relay > $T/mode
taken "$(inside ghost@$D1 a10)" "mail to an address that exists nowhere"
check 30 "the provider's attempt to pass it back is refused" grep -q "ghost@.*550" $T/back
sleep 3; expect "$(times a10)" 1 "no loop"

echo "### this server receives first"
echo strict > $T/mode
expect "$(c admin PUT /mail/domains/$D/shared '{"shared":"other","shared_host":"provider.example.net","mx_here":true}')" 200 "MX moved here"
taken "$(outside bob@$D1 b1)" "outside mail for bob@ accepted"; check 20 "it reaches the provider" got b1
taken "$(outside info@$D1 b2)" "outside mail for a mailbox here accepted"; check 15 "delivered" inbox b2
refused "$(outside nobody@$D1 b3)" "an address the provider does not know is refused at once"
refused "$(outside x@any.$D1 b4)" "no relay for subdomains"
taken "$(outside deep@sub.$D1 b5)" "a normal subdomain still receives mail"
echo relay > $T/mode; : > $T/back
taken "$(outside phantom@$D1 b6)" "a provider that accepts everything"
check 30 "the message that comes back is refused" grep -q "phantom@.*5.4.6" $T/back
sleep 3; expect "$(times b6)" 1 "no loop"
taken "$(inside phantom2@$D1 b7)" "the same from a mailbox here"
check 40 "it ends too" grep -q "phantom2@.*550" $T/back # DMARC may refuse it first
sleep 3; [ "$(times b7)" -le 2 ] && ok "no loop" || bad "loop: $(times b7) times"
kill "$(cat $T/pid)"; sleep 1
postconf -e address_verify_negative_refresh_time=1s; postfix reload 2>/dev/null; sleep 1 # do not wait 2 minutes
out=$(outside carol@$D1 b8); grep -q 45[0-9] <<<"$out" && ok "provider down: the sender is told to try again" || bad "provider down: ${out:-accepted}"
echo strict > $T/mode; provider
again() { [ -z "$(outside carol@$D1 b8)" ]; }; check 10 "accepted when it is back" again; check 20 "it reaches the provider" got b8
postconf -e address_verify_negative_refresh_time=2m

echo "### back to one server"
expect "$(c cust PUT /mail/domains/$D/shared '{"shared":""}')" 200 "sharing ended"
refused "$(inside bob@$D1 c1)" "unknown addresses are refused again"
taken "$(outside info@$D1 c2)" "mailboxes here still receive"; check 15 "delivered" inbox c2
expect "$(dns MX $D1 | grep -c provider)" 0 "MX back here"
[ "$FAIL" = 0 ] && echo "PASS mail-shared" || { echo "FAIL mail-shared"; exit 1; }
