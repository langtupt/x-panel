"use client";
import { t as translate } from "@/lib/i18n";

import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  CheckCircle2,
  CircleAlert,
  Cloud,
  ExternalLink,
  Loader2,
  Power,
  Search,
  Wrench,
} from "lucide-react";
import { api, errMsg, isOpen, type Task } from "@/lib/api";
import { useTask } from "@/lib/useTask";
import { ErrorBox, Modal } from "@/components/ui";
import { TaskCard } from "@/components/task";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";

type Host = {
  hostname: string;
  username?: string;
  panel: boolean;
  on: boolean;
  zone: string;
  pending: boolean;
  deep: boolean;
  dns_wrong: boolean;
};
type State = {
  configured: boolean;
  account: string;
  name: string;
  agent: {
    on: boolean;
    version: string;
    active: boolean;
    connections: number;
    log: string;
  };
  hosts: Host[];
  error?: string;
};
type Account = { id: string; name: string };
type Start = { task?: Task; accounts?: Account[] };
type Conflict = { hostname: string; current: string[] };
type Publish = { hosts?: string[]; panel?: string };

const TOKEN_URL = "https://dash.cloudflare.com/profile/api-tokens";

function TokenForm({
  onStart,
  changing,
}: {
  onStart: (t: Task) => void;
  changing?: boolean;
}) {
  const [token, setToken] = useState("");
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [account, setAccount] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const r = await api<Start>("/tunnel", {
        method: "POST",
        body: { token, account_id: account },
      });
      if (r.accounts) {
        setAccounts(r.accounts);
        setAccount(r.accounts[0].id);
      } else if (r.task) onStart(r.task);
    } catch (err) {
      setError(errMsg(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit} className="space-y-4">
      <ol className="list-decimal space-y-1.5 pl-5 text-sm leading-6 text-muted-foreground">
        <li>
          {translate(
            "Tên miền phải được thêm vào Cloudflare và dùng nameserver của Cloudflare.",
          )}
        </li>
        <li>
          {translate("Tạo API token (Create Custom Token) tại")}{" "}
          <a
            className="inline-flex items-center gap-1 underline"
            href={TOKEN_URL}
            target="_blank"
            rel="noreferrer"
          >
            Cloudflare → API Tokens
            <ExternalLink className="size-3" />
          </a>{" "}
          {translate("với ba quyền:")}
          <ul className="mt-1 space-y-0.5 font-mono text-xs text-foreground">
            <li>Account → Cloudflare Tunnel → Edit</li>
            <li>Zone → Zone → Read</li>
            <li>Zone → DNS → Edit</li>
          </ul>
        </li>
        <li>{translate("Dán token vào ô dưới. Token được mã hóa khi lưu.")}</li>
      </ol>
      <div>
        <label className="label" htmlFor="tunnel-token">
          API token
        </label>
        <input
          id="tunnel-token"
          className="input font-mono"
          type="password"
          autoComplete="off"
          required
          value={token}
          onChange={(e) => {
            setToken(e.target.value.trim());
            setAccounts([]);
            setAccount("");
          }}
        />
      </div>
      {accounts.length > 0 && (
        <div>
          <label className="label" htmlFor="tunnel-account">
            {translate(
              "Token dùng được với nhiều tài khoản Cloudflare, hãy chọn một:",
            )}
          </label>
          <select
            id="tunnel-account"
            className="input"
            value={account}
            onChange={(e) => setAccount(e.target.value)}
          >
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </select>
        </div>
      )}
      <ErrorBox msg={error} />
      <Button type="submit" disabled={busy || !token}>
        {busy ? <Loader2 className="animate-spin" /> : <Power />}
        {translate(
          busy ? "Đang kiểm tra…" : changing ? "Đổi token" : "Bật Tunnel",
        )}
      </Button>
    </form>
  );
}

function Badge({
  tone,
  children,
}: {
  tone: "ok" | "warn" | "off";
  children: React.ReactNode;
}) {
  const cls = {
    ok: "bg-emerald-50 text-emerald-700",
    warn: "bg-amber-50 text-amber-800",
    off: "bg-slate-100 text-slate-600",
  }[tone];
  return (
    <span className={`rounded-full px-2 py-0.5 text-xs font-medium ${cls}`}>
      {children}
    </span>
  );
}

export default function TunnelPage() {
  const [st, setSt] = useState<State | null>(null);
  const [error, setError] = useState("");
  const [started, setStarted] = useState<Task | null>(null);
  const [dialog, setDialog] = useState<"off" | "token" | "">("");
  const [picked, setPicked] = useState<string[]>([]);
  const [query, setQuery] = useState("");
  const [panel, setPanel] = useState("");
  const [busy, setBusy] = useState(false);
  const [ask, setAsk] = useState<{
    want: Publish;
    conflicts: Conflict[];
  } | null>(null);

  const load = useCallback(async () => {
    try {
      setSt(await api<State>("/tunnel"));
      setError("");
    } catch (e) {
      setError(errMsg(e));
    }
  }, []);
  useEffect(() => {
    load();
  }, [load]);
  const task = useTask(started, load);
  const running = !!task && isOpen(task);

  // While it is not connected yet, keep looking.
  const waiting = !!st?.configured && !running && !st.agent.connections;
  useEffect(() => {
    if (!waiting) return;
    const id = setInterval(load, 10000);
    return () => clearInterval(id);
  }, [waiting, load]);

  const start = (t: Task) => {
    setDialog("");
    setStarted(t);
  };
  async function run(fn: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy(false);
    }
  }
  const repair = () =>
    run(async () => {
      const r = await api<Start>("/tunnel", { method: "POST", body: {} });
      if (r.task) start(r.task);
    });
  const turnOff = () =>
    run(async () => {
      setDialog("");
      const r = await api<Start>("/tunnel", { method: "DELETE" });
      if (r.task) start(r.task);
    });
  const publish = (want: Publish, replace: string[] = []) =>
    run(async () => {
      setAsk(null);
      const r = await api<{ conflicts: Conflict[] }>("/tunnel/hosts", {
        method: "POST",
        body: { ...want, replace },
      });
      if (r.conflicts.length) {
        setAsk({ want, conflicts: r.conflicts });
        return;
      }
      setPicked([]);
      setPanel("");
      await load();
    });
  const remove = (hosts: string[]) =>
    run(async () => {
      await api("/tunnel/hosts/remove", { method: "POST", body: { hosts } });
      setPicked([]);
      await load();
    });

  const sites = useMemo(
    () =>
      (st?.hosts ?? []).filter(
        (h) =>
          !h.panel &&
          `${h.hostname} ${h.username ?? ""}`.includes(query.toLowerCase()),
      ),
    [st, query],
  );
  const panelHost = st?.hosts.find((h) => h.panel);
  const canPick = (h: Host) => h.on || !!h.zone;
  const chosen = (st?.hosts ?? []).filter((h) => picked.includes(h.hostname));
  const toOn = chosen.filter((h) => !h.on || h.dns_wrong);
  const toOff = chosen.filter((h) => h.on);
  const locked = busy || running;

  const header = (
    <div>
      <div className="mb-2 flex items-center gap-2 text-xs text-muted-foreground">
        <Cloud className="size-3.5" />
        {translate("Tùy chọn, mặc định tắt")}
      </div>
      <h1>Cloudflare Tunnel</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        {translate(
          "Đưa website ra internet khi máy chủ đặt ở nhà hoặc công ty: không cần IP tĩnh, không cần mở port (NAT) trên router.",
        )}
      </p>
    </div>
  );
  if (!st)
    return (
      <div className="space-y-6">
        {header}
        <ErrorBox msg={error} />
        {!error && <Skeleton className="h-48 rounded-xl" />}
      </div>
    );

  const connected = st.agent.connections > 0;
  return (
    <div className="space-y-6">
      {header}
      <ErrorBox msg={error} />
      {task && (running || task.status === "failed") && (
        <TaskCard task={task} defaultOpen />
      )}

      {!st.configured && !running && (
        <section className="card grid gap-6 p-6 lg:grid-cols-2">
          <div>
            <h2 className="mb-3 text-sm font-semibold">
              {translate("Bật Cloudflare Tunnel")}
            </h2>
            <TokenForm onStart={start} />
          </div>
          <div className="h-fit space-y-2 rounded-lg bg-muted/50 p-4 text-sm leading-6 text-muted-foreground">
            <p className="font-medium text-foreground">
              {translate("Thuê VPS có IP công khai thì không cần bật.")}
            </p>
            <p>
              {translate(
                "Khi tắt, panel không cài thêm gì và website hoạt động như bình thường.",
              )}
            </p>
            <p>
              {translate(
                "Tunnel chỉ dùng cho website và trang quản trị. Email, FTP và SSH vẫn cần IP công khai và mở port.",
              )}
            </p>
            <p>
              {translate(
                "Gói miễn phí của Cloudflare giới hạn mỗi lần tải lên 100 MB.",
              )}
            </p>
          </div>
        </section>
      )}

      {st.configured && (
        <>
          <section className="card overflow-hidden">
            <div className="flex flex-wrap items-center gap-x-8 gap-y-4 p-6">
              <div className="flex items-center gap-3">
                {connected ? (
                  <CheckCircle2 className="size-6 text-emerald-600" />
                ) : (
                  <CircleAlert className="size-6 text-amber-600" />
                )}
                <div>
                  <p className="font-semibold">
                    {translate(connected ? "Đã kết nối" : "Chưa kết nối")}
                  </p>
                  <p className="text-xs text-muted-foreground">
                    {translate("{0} kết nối tới Cloudflare", [
                      st.agent.connections,
                    ])}
                  </p>
                </div>
              </div>
              <dl className="flex flex-wrap gap-x-8 gap-y-2 text-sm">
                {[
                  [translate("Tài khoản"), st.account],
                  ["Tunnel", st.name],
                  ["cloudflared", st.agent.version || "—"],
                ].map(([k, v]) => (
                  <div key={k}>
                    <dt className="text-xs text-muted-foreground">{k}</dt>
                    <dd>{v}</dd>
                  </div>
                ))}
              </dl>
              <div className="ml-auto flex flex-wrap gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={locked}
                  onClick={repair}
                  title={translate(
                    "Cập nhật cloudflared, ghi lại cấu hình và khởi động lại",
                  )}
                >
                  <Wrench />
                  {translate("Sửa chữa / cập nhật")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={locked}
                  onClick={() => setDialog("token")}
                >
                  {translate("Đổi token")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  className="text-red-600"
                  disabled={locked}
                  onClick={() => setDialog("off")}
                >
                  <Power />
                  {translate("Tắt Tunnel")}
                </Button>
              </div>
            </div>
            {(st.error || (!connected && st.agent.log)) && (
              <div className="space-y-2 border-t p-4">
                <ErrorBox msg={st.error ?? ""} />
                {!connected && st.agent.log && (
                  <>
                    <p className="text-xs text-muted-foreground">
                      {translate(
                        "Nếu không kết nối được, kiểm tra mạng và cho phép kết nối đi ra cổng 7844 (TCP và UDP).",
                      )}
                    </p>
                    <pre className="max-h-48 overflow-auto rounded-lg bg-slate-950 px-3 py-2 text-xs text-slate-200">
                      {st.agent.log}
                    </pre>
                  </>
                )}
              </div>
            )}
          </section>

          <section className="card overflow-hidden">
            <div className="flex flex-wrap items-center gap-3 border-b px-5 py-3">
              <h2 className="text-sm font-semibold">
                {translate("Tên miền website")}
              </h2>
              <label className="relative ml-auto">
                <Search className="absolute top-2.5 left-2.5 size-4 text-muted-foreground" />
                <input
                  className="input w-56 pl-8"
                  aria-label={translate("Tìm tên miền")}
                  placeholder={translate("Tìm tên miền")}
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </label>
              <Button
                size="sm"
                disabled={locked || !toOn.length}
                onClick={() => publish({ hosts: toOn.map((h) => h.hostname) })}
              >
                {translate("Đưa ra internet")}
                {toOn.length > 0 && ` (${toOn.length})`}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={locked || !toOff.length}
                onClick={() => remove(toOff.map((h) => h.hostname))}
              >
                {translate("Gỡ khỏi Tunnel")}
                {toOff.length > 0 && ` (${toOff.length})`}
              </Button>
            </div>
            <ul className="divide-y">
              {sites.map((h) => (
                <li key={h.hostname}>
                  <label
                    className={`flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-sm ${canPick(h) ? "cursor-pointer hover:bg-muted/40" : "opacity-70"}`}
                  >
                    <input
                      type="checkbox"
                      disabled={locked || !canPick(h)}
                      checked={picked.includes(h.hostname)}
                      onChange={(e) =>
                        setPicked(
                          e.target.checked
                            ? [...picked, h.hostname]
                            : picked.filter((x) => x !== h.hostname),
                        )
                      }
                    />
                    <span className="min-w-0 font-medium break-all">
                      {h.hostname}
                    </span>
                    <span className="text-xs text-muted-foreground">
                      {h.username}
                    </span>
                    <span className="ml-auto flex flex-wrap justify-end gap-1.5">
                      {h.deep && (
                        <Badge tone="warn">
                          {translate("Cần chứng chỉ nâng cao của Cloudflare")}
                        </Badge>
                      )}
                      {h.pending && (
                        <Badge tone="warn">
                          {translate("Chưa kích hoạt trên Cloudflare")}
                        </Badge>
                      )}
                      {h.dns_wrong ? (
                        <Badge tone="warn">
                          {translate("DNS không còn trỏ về Tunnel")}
                        </Badge>
                      ) : h.on ? (
                        <Badge tone="ok">{translate("Qua Tunnel")}</Badge>
                      ) : h.zone || st.error ? (
                        <Badge tone="off">{translate("Chưa bật")}</Badge>
                      ) : (
                        <Badge tone="off">
                          {translate("Không có trong Cloudflare")}
                        </Badge>
                      )}
                    </span>
                  </label>
                </li>
              ))}
              {!sites.length && (
                <li className="px-5 py-6 text-center text-sm text-muted-foreground">
                  {translate("Không có tên miền nào.")}
                </li>
              )}
            </ul>
          </section>

          <section className="card space-y-3 p-5">
            <div>
              <h2 className="text-sm font-semibold">
                {translate("Mở trang quản trị X-Panel qua Tunnel")}
              </h2>
              <p className="mt-1 text-xs leading-5 text-muted-foreground">
                {translate(
                  "Bất kỳ ai biết địa chỉ này đều thấy trang đăng nhập. Chỉ bật khi cần quản lý từ xa, dùng mật khẩu mạnh và bật xác thực 2 bước.",
                )}
              </p>
            </div>
            {panelHost ? (
              <div className="flex flex-wrap items-center gap-3 text-sm">
                <a
                  className="inline-flex items-center gap-1 font-medium underline"
                  href={`https://${panelHost.hostname}`}
                  target="_blank"
                  rel="noreferrer"
                >
                  {panelHost.hostname}
                  <ExternalLink className="size-3" />
                </a>
                {panelHost.dns_wrong && (
                  <Badge tone="warn">
                    {translate("DNS không còn trỏ về Tunnel")}
                  </Badge>
                )}
                <Button
                  size="sm"
                  variant="outline"
                  disabled={locked}
                  onClick={() => remove([panelHost.hostname])}
                >
                  {translate("Gỡ khỏi Tunnel")}
                </Button>
              </div>
            ) : (
              <form
                className="flex flex-wrap items-center gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  publish({ panel });
                }}
              >
                <input
                  className="input max-w-xs"
                  required
                  aria-label={translate("Tên miền cho trang quản trị")}
                  placeholder="panel.example.com"
                  value={panel}
                  onChange={(e) => setPanel(e.target.value.trim())}
                />
                <Button type="submit" size="sm" disabled={locked || !panel}>
                  {translate("Đưa ra internet")}
                </Button>
              </form>
            )}
          </section>
        </>
      )}

      {dialog === "token" && (
        <Modal title="Đổi token" onClose={() => setDialog("")}>
          <TokenForm onStart={start} changing />
        </Modal>
      )}
      {dialog === "off" && (
        <Modal title="Tắt Cloudflare Tunnel?" onClose={() => setDialog("")}>
          <div className="space-y-4 text-sm leading-6">
            <p>
              {translate(
                "Các tên miền đang đi qua Tunnel sẽ không truy cập được từ internet nữa, trừ khi bản ghi DNS cũ còn đúng. Panel khôi phục DNS cũ, xóa tunnel trên Cloudflare và gỡ cloudflared khỏi máy chủ. Dữ liệu website không bị ảnh hưởng.",
              )}
            </p>
            {panelHost && (
              <p className="font-medium">
                {translate(
                  "Nếu bạn đang mở panel qua {0}, bạn sẽ mất kết nối. Hãy chắc chắn vào được panel bằng địa chỉ nội bộ.",
                  [panelHost.hostname],
                )}
              </p>
            )}
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setDialog("")}>
                {translate("Hủy")}
              </Button>
              <Button variant="destructive" onClick={turnOff}>
                {translate("Tắt Tunnel")}
              </Button>
            </div>
          </div>
        </Modal>
      )}
      {ask && (
        <Modal title="Thay bản ghi DNS đang có?" onClose={() => setAsk(null)}>
          <div className="space-y-4 text-sm">
            <p>
              {translate(
                "Các tên miền sau đang trỏ tới nơi khác. Nếu tiếp tục, bản ghi cũ được thay bằng Tunnel; khi gỡ khỏi Tunnel, bản ghi cũ được khôi phục.",
              )}
            </p>
            <ul className="space-y-2">
              {ask.conflicts.map((c) => (
                <li key={c.hostname} className="rounded-lg border p-3">
                  <p className="font-medium break-all">{c.hostname}</p>
                  <p className="font-mono text-xs break-all text-muted-foreground">
                    {c.current.join(" · ")}
                  </p>
                </li>
              ))}
            </ul>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setAsk(null)}>
                {translate("Hủy")}
              </Button>
              <Button
                onClick={() =>
                  publish(
                    ask.want,
                    ask.conflicts.map((c) => c.hostname),
                  )
                }
              >
                {translate("Thay và tiếp tục")}
              </Button>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}
