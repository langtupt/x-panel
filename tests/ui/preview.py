"""Local UI fixture server. No connection to VPS; all mutations are simulated."""
from http.server import ThreadingHTTPServer, SimpleHTTPRequestHandler
from pathlib import Path
import json,time,math,sys
ROOT=Path(__file__).resolve().parents[2]/"apps/web/out"
ROLE=sys.argv[1] if len(sys.argv)>1 else "admin"
started=time.time();task=None;reboot_at=0
names=[("php","PHP","runtime",["8.5","8.4","8.3"],["8.3"]),("composer","Composer","runtime",["2.10.3"],["2.10.3"]),("nodejs","Node.js","runtime",["26","24","22"],["24"]),("go","Go","runtime",["1.27.2"],[]),("mariadb","MariaDB","database",[],["10.11.14"]),("postgresql","PostgreSQL","database",["19","18"],["18"]),("phpmyadmin","phpMyAdmin","tool",["5.2.3"],["5.2.3"]),("adminer","Adminer","tool",["6.1.2"],["6.1.2"]),("redis","Redis","cache",["7.0.15"],[]),("memcached","Memcached","cache",["1.6.24"],[])]
apps=[dict(id=i,name=n,category=c,available=v,installed=s,builtin=i=="mariadb",description={"php":"PHP-FPM chạy song song nhiều phiên bản. Chọn dòng PHP phù hợp cho website.","redis":"Cache dùng chung trên localhost, cài từ kho hệ điều hành."}.get(i,"Runtime, cơ sở dữ liệu và công cụ quản trị cho website."),source="Nguồn phát hành chính thức",checked_at="2026-10-19T09:00:00Z",version_labels={"8.5":"8.5 → 8.5.11"} if i=="php" else {},kept={"17":2362232012} if i=="postgresql" else {}) for i,n,c,v,s in names]
def guard(path):
 t="2026-12-23T03:10:00Z"
 rep=dict(type="Website bị cài mã đào coin",verdict="compromise",severity="high",confidence=.92,summary="Tài khoản shop bị tải lên một webshell và chạy chương trình đào coin. Tiến trình đã dừng, file đã cách ly.",entry_point="Plugin form liên hệ cho tải file PHP lên thư mục uploads",timeline=["03:02 tải lên wp-content/uploads/a.php","03:05 chạy /tmp/kworker"],recommendations=["Cập nhật hoặc gỡ plugin form liên hệ","Đổi mật khẩu quản trị WordPress và database"])
 act=lambda i,k,target,status,by,strong,**kw:dict(dict(id=i,incident_id=2,kind=k,strong=strong,target=target,decided_by=by,status=status,reason="chương trình đào coin",result="",created_at=t,done_at=t,expires_at="2026-12-23T09:10:00Z",undoable=status=="done" and k!="kill_process"),**kw)
 acts=[act(1,"kill_process",dict(pid=4211,user="shop"),"done","reflex",False,result="đã dừng 2 tiến trình: ./kworker -o pool.example.test:3333"),act(2,"block_egress",dict(user="shop"),"done","ai",True),act(3,"lock_account",dict(user="shop"),"proposed","ai",True)]
 inc=[dict(id=2,subject="user:shop",kind="miner",severity="high",status="open",title="chương trình đào coin: ./kworker (tiến trình 4211 của shop)",events=2,report=rep,ai_state="done",ai_at=t,opened_at=t,updated_at=t,closed_at=None,pending=1),
  dict(id=1,subject="ip:203.0.113.77",kind="web_scan",severity="low",status="closed",title="dò lỗ hổng website example.test (9 lần thử)",events=1,report=None,ai_state="",ai_at=None,opened_at=t,updated_at=t,closed_at=t,pending=0)]
 if "/incidents/" in path:return dict(inc[0],actions=acts,event_list=[dict(seq=1,time=t,kind="miner",severity="high",key="k",detail=inc[0]["title"],evidence=dict(exe="/tmp/kworker (deleted)",cmd="./kworker -o pool.example.test:3333",parents="990 php-fpm: pool shop"))])
 return dict(settings=dict(enabled=True,mode="approve",trusted=["203.0.113.10"],ai_enabled=True,provider="claude",model="claude-opus-5-6",daily_limit=30,keys_set=dict(claude=True,openai=False),models=dict(claude=["claude-opus-5-6","claude-sonnet-5-6","claude-haiku-5-5"],openai=["gpt-5","gpt-5-mini"])),status=dict(off=False,paused=False,baseline_at=t,last_check=t,sensor_errors=[]),incidents=inc,active=[acts[1]],proposed=[acts[2]],calls_today=3)
class Handler(SimpleHTTPRequestHandler):
 def __init__(self,*args,**kw):super().__init__(*args,directory=str(ROOT),**kw)
 def log_message(self,*args):pass
 def send(self,data,status=200):
  self.send_response(status);self.send_header("Content-Type","application/json");self.end_headers();self.wfile.write(json.dumps(data).encode())
 def do_GET(self):
  global task
  path=self.path.split("?")[0]
  if not path.startswith("/api/"):return super().do_GET()
  if path=="/api/me":return self.send(dict(id=1,username="demo" if ROLE=="user" else "admin",role=ROLE.split("-")[0],email="admin@example.test",impersonator=None,status="active",totp_enabled=False))
  if path=="/api/apps":return self.send(dict(apps=apps))
  if path=="/api/mail/status":return self.send(dict(installed=True,webmail=True,hostname="panel.example.test"))
  if path.startswith("/api/mail/domains"):
   md=dict(id=1,user_id=1,username="admin",domain="congty.example",mailboxes=1,aliases=0,shared="",shared_host="",mx_here=True)
   if path=="/api/mail/domains":return self.send([md])
   return self.send(dict(md,mailbox_list=[dict(id=1,address="info@congty.example",local_part="info",quota_mb=500,used_mb=12,created_at="2026-12-01T00:00:00Z")],alias_list=[],mail_free_mb=None,dns=[dict(type="MX",name="congty.example",value="panel.example.test",priority=10)]))
  if path=="/api/system/info":return self.send(dict(ip_addresses=["203.0.113.10","2001:db8::10"],hostname="xpanel-server",os_name="Ubuntu 24.04 LTS",kernel="6.8.0-147-generic",cpu_count=4,cpu_percent=12+math.sin(time.time())*3,cpu_model="Intel Xeon Processor",architecture="amd64",boot_id="new" if reboot_at and time.time()-reboot_at>8 else "preview",uptime_sec=92342,load=[.12,.18,.09],mem_total_mb=4096,mem_used_mb=1536,swap_total_mb=2048,swap_used_mb=80,disk_total_mb=80000,disk_used_mb=19000,disk_available_mb=57000,network_rx_bytes=2134119823+int((time.time()-started)*120000),network_tx_bytes=5134119823+int((time.time()-started)*45000),quota_enabled=True,quota_mount="/"))
  if path.startswith("/api/tasks"):
   if task:
    elapsed=time.time()-task["start"]
    task["status"]="done" if elapsed>9 else "running"
    task["log"]="Đang kiểm tra kho gói…\nĐã xác minh checksum.\nĐang cài đặt runtime…"+("\nHoàn tất thành công." if elapsed>9 else "")
   return self.send((task or {}) if path!="/api/tasks" else ([task] if task else []))
  if path=="/api/databases":return self.send([dict(id=i,engine=e,user_id=2,username="shop",name=n,db_user=n,size_bytes=52428800*i,conns=c,conn_limit=l,created_at="2026-10-19T09:00:00Z") for i,e,n,c,l in [(1,"postgresql","shop_web",9,71),(2,"postgresql","shop_api",60,66),(3,"mariadb","shop_blog",0,14)]])
  if path=="/api/packages":return self.send(dict(packages=[],php_versions=["8.5","8.4","8.3"]))
  if path=="/api/sites":return self.send([dict(id=1,user_id=2,username="demo",domain="example.test",aliases=[],php_version="8.3",app_type="php",runtime="",env={},doc_root="",ssl_status="none",ssl_expires_at=None,created_at="2026-10-20T00:00:00Z")])
  if path=="/api/sites/1/php":return self.send(dict(config=dict(settings={},workers=0,request_timeout=0,slow_timeout=0),defaults=[dict(name="memory_limit",value="128M",kind="size"),dict(name="display_errors",value="0",kind="bool")]))
  if path.endswith("/logs"):return self.send(dict(log="PHP-FPM ready to handle connections.\n--- PHP slow log ---\nexample.test/probe.php"))
  if path=="/api/php/8.3/manage":return self.send(dict(modules=[dict(name="php8.3-"+n,version="8.3.35" if installed else "",installed=installed,removable=installed,enabled=installed,loaded=installed,builtin=False,modules=[n],candidate="8.3.36" if installed else "",upgradable=installed) for n,installed in [("bcmath",True),("bz2",False),("curl",True),("gd",True),("intl",False),("mbstring",True),("mysql",True),("redis",False),("zip",True)]],settings=[dict(name=n,value=v,kind=k,custom=False) for n,v,k in [("allow_url_fopen","1","bool"),("display_errors","0","bool"),("max_execution_time","30","int"),("memory_limit","128M","size"),("post_max_size","8M","size"),("upload_max_filesize","2M","size")]]))
  if path=="/api/php":return self.send(dict(installed=["8.3"],supported=["8.5","8.4","8.3"]))
  if path=="/api/users":return self.send(dict(users=[],quota_enabled=True))
  if path=="/api/phpmyadmin":return self.send(dict(installed=True,php_version="8.3"))
  if path=="/api/files":return self.send(dict(entries=[],cwd="/"))
  if path=="/api/me/alerts":return self.send(dict(telegram=dict(enabled=True,token_set=True,chat_id="123456789"),zalo=dict(enabled=False,token_set=False,chat_id=""),events=["site","disk","ssl","backup","malware","security","expiry"]))
  if path=="/api/tunnel":
   if ROLE=="admin-off":return self.send(dict(configured=False,account="",name="",agent=dict(on=False,version="",active=False,connections=0,log=""),hosts=[]))
   h=lambda n,**kw:dict(dict(hostname=n,username="demo",panel=False,on=False,zone="example.test",pending=False,deep=False,dns_wrong=False),**kw)
   return self.send(dict(configured=True,account="Demo account",name="xpanel-1a2b3c",agent=dict(on=True,version="2026.12.2",active=True,connections=4,log=""),hosts=[h("panel.example.test",panel=True,on=True,username=""),h("example.test",on=True),h("www.example.test"),h("a.b.example.test",deep=True),h("old.example.test",on=True,dns_wrong=True),h("khac.test",zone="")]))
  if path=="/api/me/cloudflare":return self.send(dict(connected=True,zones=["example.test"]))
  if path.endswith("/dns"):return self.send([dict(type="A",name="example.test",value="203.0.113.10",action="conflict",current=["A 198.51.100.7"]),dict(type="A",name="www.example.test",value="203.0.113.10",action="create"),dict(type="A",name="shop.other.test",value="203.0.113.10",action="no_zone")])
  if path.startswith("/api/guard"):return self.send(guard(path))
  if path=="/api/me/overview":return self.send(dict(package=None,quota_enabled=True,disk_used_mb=0))
  return self.send([])
 def do_PUT(self):
  self.rfile.read(int(self.headers.get("Content-Length",0)));return self.send({})
 def do_POST(self):
  global task,reboot_at
  data=json.loads(self.rfile.read(int(self.headers.get("Content-Length",0))) or b"{}")
  if self.path=="/api/system/reboot":
   if data.get("confirmation")!="REBOOT":return self.send(dict(error="confirmation required"),400)
   reboot_at=time.time();return self.send(dict(scheduled=True,delay_seconds=10),202)
  if self.path=="/api/tunnel/hosts":return self.send(dict(conflicts=[] if data.get("replace") else [dict(hostname=n,current=["A 198.51.100.7"]) for n in data.get("hosts",[])]))
  if self.path.endswith("/manage"):
   task=dict(id=102,user_id=1,type="php.manage",target="PHP 8.3",status="pending",log="Applying PHP changes…",created_at="2026-10-20T05:00:00Z",started_at=None,finished_at=None,start=time.time())
   return self.send(task,202)
  if "/install" in self.path:
   task=dict(id=101,user_id=1,type="app.install",target=self.path.split("/")[3]+" "+data["version"],status="pending",log="Yêu cầu đã được tiếp nhận.",created_at="2026-10-19T09:00:00Z",started_at=None,finished_at=None,start=time.time())
   return self.send(task,202)
  return self.send({})
print("UI fixture at http://127.0.0.1:3010",flush=True)
ThreadingHTTPServer(("127.0.0.1",3010),Handler).serve_forever()
