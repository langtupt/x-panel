"use client";
import { localeTag, t as translate } from "@/lib/i18n";

import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  Bot,
  ChevronRight,
  CirclePause,
  ListChecks,
  Loader2,
  OctagonX,
  Play,
  Settings2,
  ShieldCheck,
  ShieldOff,
  Siren,
  Undo2,
  type LucideIcon,
} from "lucide-react";
import { api, errMsg } from "@/lib/api";
import { ErrorBox, Modal } from "@/components/ui";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";

type Mode = "observe" | "approve" | "auto";
type Severity = "low" | "medium" | "high" | "critical";
type Settings = {
  enabled: boolean;
  mode: Mode;
  trusted: string[];
  ai_enabled: boolean;
  provider: string;
  model: string;
  daily_limit: number;
  keys_set: Record<string, boolean>;
  models: Record<string, string[]>;
};
type Target = {
  ip?: string;
  user?: string;
  domain?: string;
  pid?: number;
  unit?: string;
  sender?: string;
  key?: string;
};
type Action = {
  id: number;
  incident_id: number | null;
  kind: string;
  strong: boolean;
  target: Target;
  decided_by: string;
  status: "proposed" | "done" | "failed" | "rejected" | "undone" | "expired";
  reason: string;
  result: string;
  created_at: string;
  expires_at: string | null;
  undoable: boolean;
};
type Report = {
  type: string;
  verdict: "attack" | "compromise" | "benign" | "unclear";
  severity: Severity;
  confidence: number;
  summary: string;
  entry_point: string;
  timeline: string[];
  recommendations: string[];
};
type Incident = {
  id: number;
  kind: string;
  severity: Severity;
  status: "open" | "closed" | "false_positive";
  title: string;
  events: number;
  report: Report | null;
  ai_state: string;
  opened_at: string;
  updated_at: string;
  pending: number;
};
type GuardEvent = {
  seq: number;
  time: string;
  kind: string;
  severity: Severity;
  key: string;
  detail: string;
  evidence?: Record<string, string>;
};
type Detail = Incident & { event_list: GuardEvent[]; actions: Action[] };
type Overview = {
  settings: Settings;
  status: {
    off: boolean;
    paused: boolean;
    baseline_at: string | null;
    last_check: string | null;
    sensor_errors: string[];
  } | null;
  incidents: Incident[];
  active: Action[];
  proposed: Action[];
  calls_today: number;
};
type Tab = "incidents" | "actions" | "settings";

const severityLabel: Record<Severity, string> = {
  low: "Thấp",
  medium: "Trung bình",
  high: "Cao",
  critical: "Nghiêm trọng",
};
const severityColor: Record<Severity, string> = {
  low: "bg-slate-100 text-slate-700",
  medium: "bg-amber-50 text-amber-800",
  high: "bg-orange-100 text-orange-800",
  critical: "bg-red-100 text-red-800",
};
const kindLabel: Record<string, string> = {
  web_scan: "Dò lỗ hổng website",
  http_flood: "Dồn yêu cầu (flood)",
  miner: "Đào coin",
  reverse_shell: "Shell điều khiển từ xa",
  temp_exec: "Chương trình lạ trong thư mục tạm",
  web_shell: "Website chạy lệnh lạ",
  webshell: "File mã độc mới",
  high_cpu: "Chiếm CPU kéo dài",
  ssh_login: "Đăng nhập SSH từ nơi lạ",
  ssh_break_in: "Dò trúng mật khẩu SSH",
  mail_spike: "Gửi thư tăng đột biến",
  change: "Hệ thống bị thay đổi",
  paused: "Tạm dừng tự xử lý",
};
const actionLabel: Record<string, string> = {
  ban_ip: "Chặn IP",
  limit_site: "Siết giới hạn website",
  kill_process: "Dừng tiến trình",
  scan_account: "Quét mã độc tài khoản",
  block_egress: "Chặn kết nối ra ngoài của tài khoản",
  stop_cron: "Tạm tắt cron của tài khoản",
  hold_mail: "Giữ thư đang chờ gửi",
  disable_key: "Vô hiệu SSH key lạ",
  stop_unit: "Dừng dịch vụ lạ",
  lock_account: "Tạm khóa tài khoản",
};
const statusLabel: Record<Action["status"], string> = {
  proposed: "Chờ duyệt",
  done: "Đã làm",
  failed: "Không làm được",
  rejected: "Đã từ chối",
  undone: "Đã hoàn tác",
  expired: "Đã hết hạn",
};
const verdictLabel: Record<Report["verdict"], string> = {
  attack: "Bị tấn công",
  compromise: "Đã bị xâm nhập",
  benign: "Bình thường",
  unclear: "Chưa rõ",
};
const modes: { id: Mode; label: string; hint: string }[] = [
  {
    id: "observe",
    label: "Quan sát",
    hint: "Chỉ phát hiện, báo động và đề xuất. Không thay đổi gì trên máy chủ.",
  },
  {
    id: "approve",
    label: "Phê duyệt",
    hint: "Tự làm việc nhẹ (chặn IP, siết giới hạn website, dừng tiến trình độc hại, cách ly file). Việc mạnh chờ bạn duyệt.",
  },
  {
    id: "auto",
    label: "Tự động",
    hint: "Tự làm cả việc mạnh (khóa tài khoản, chặn kết nối ra ngoài, vô hiệu SSH key lạ, dừng dịch vụ lạ) rồi báo ngay cho bạn.",
  },
];
const providerLabel: Record<string, string> = {
  claude: "Claude (Anthropic)",
  openai: "OpenAI",
};

const when = (s: string) =>
  new Date(s).toLocaleString(localeTag(), {
    dateStyle: "short",
    timeStyle: "short",
  });

function targetText(t: Target) {
  return (
    t.ip ||
    t.domain ||
    t.unit ||
    t.sender ||
    t.key?.replace(/^sshkey:/, "") ||
    (t.pid ? `PID ${t.pid}${t.user ? ` · ${t.user}` : ""}` : t.user) ||
    ""
  );
}

function SeverityBadge({ severity }: { severity: Severity }) {
  return (
    <span
      className={`shrink-0 rounded-full px-2 py-0.5 text-[11px] font-medium ${severityColor[severity]}`}
    >
      {translate(severityLabel[severity])}
    </span>
  );
}

function ActionRow({
  a,
  busy,
  act,
}: {
  a: Action;
  busy: boolean;
  act: (a: Action, verb: "approve" | "reject" | "undo") => void;
}) {
  return (
    <li className="flex flex-wrap items-center gap-3 border-b px-4 py-3 text-sm last:border-b-0">
      <div className="min-w-0 flex-1">
        <p className="break-words font-medium">
          {translate(actionLabel[a.kind] ?? a.kind)}{" "}
          <span className="break-all font-mono text-xs">
            {targetText(a.target)}
          </span>
        </p>
        <p className="break-words text-xs text-muted-foreground">
          {translate(statusLabel[a.status])}
          {" · "}
          {a.decided_by === "reflex"
            ? translate("tự phản xạ")
            : a.decided_by === "ai"
              ? "AI"
              : a.decided_by}
          {" · "}
          {when(a.created_at)}
          {a.status === "done" && a.expires_at && (
            <> · {translate("đến {0}", [when(a.expires_at)])}</>
          )}
        </p>
        {(a.reason || a.result) && (
          <p className="mt-0.5 break-words text-xs text-muted-foreground">
            {[a.reason, a.result].filter(Boolean).join(" — ")}
          </p>
        )}
      </div>
      {a.status === "proposed" && (
        <div className="flex gap-2">
          <Button size="sm" disabled={busy} onClick={() => act(a, "approve")}>
            {translate("Duyệt")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => act(a, "reject")}
          >
            {translate("Từ chối")}
          </Button>
        </div>
      )}
      {a.undoable && (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => act(a, "undo")}
        >
          <Undo2 className="size-3.5" />
          {translate("Hoàn tác")}
        </Button>
      )}
    </li>
  );
}

function ReportView({ r }: { r: Report }) {
  return (
    <section className="space-y-3 rounded-lg border p-4 text-sm">
      <p className="flex flex-wrap items-center gap-2 font-semibold">
        <Bot className="size-4" />
        {r.type}
        <span className="text-xs font-normal text-muted-foreground">
          {translate(verdictLabel[r.verdict])} ·{" "}
          {translate("độ tin cậy {0}%", [Math.round(r.confidence * 100)])}
        </span>
      </p>
      <p className="whitespace-pre-line break-words">{r.summary}</p>
      {r.entry_point && (
        <p className="break-words">
          <b>{translate("Đường vào")}:</b> {r.entry_point}
        </p>
      )}
      {[
        { title: "Diễn biến", list: r.timeline },
        { title: "Bạn nên làm", list: r.recommendations },
      ].map(
        ({ title, list }) =>
          list?.length > 0 && (
            <div key={title}>
              <b>{translate(title)}</b>
              <ul className="mt-1 list-disc space-y-1 pl-5">
                {list.map((l, i) => (
                  <li key={i} className="break-words">
                    {l}
                  </li>
                ))}
              </ul>
            </div>
          ),
      )}
    </section>
  );
}

function IncidentModal({
  id,
  onClose,
  onChange,
}: {
  id: number;
  onClose: () => void;
  onChange: () => void;
}) {
  const [d, setD] = useState<Detail | null>(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const load = useCallback(() => {
    api<Detail>(`/guard/incidents/${id}`)
      .then(setD)
      .catch((e) => setError(errMsg(e)));
  }, [id]);
  useEffect(load, [load]);
  const running = d?.ai_state === "running";
  useEffect(() => {
    if (!running) return;
    const timer = setInterval(load, 4000);
    return () => clearInterval(timer);
  }, [running, load]);

  async function run(verb: string) {
    setError("");
    setBusy(verb);
    try {
      setD(
        await api<Detail>(`/guard/incidents/${id}/${verb}`, { method: "POST" }),
      );
      onChange();
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy("");
    }
  }
  async function act(a: Action, verb: string) {
    setError("");
    setBusy(verb);
    try {
      await api(`/guard/actions/${a.id}/${verb}`, { method: "POST" });
    } catch (e) {
      setError(errMsg(e));
    }
    setBusy("");
    load();
    onChange();
  }
  return (
    <Modal title={translate("Sự cố #{0}", [id])} onClose={onClose} size="wide">
      <div className="space-y-4">
        <ErrorBox msg={error} />
        {!d && !error && <Skeleton className="h-40 rounded-lg" />}
        {d && (
          <>
            <div className="space-y-1">
              <p className="flex flex-wrap items-center gap-2 font-semibold">
                <SeverityBadge severity={d.severity} />
                {translate(kindLabel[d.kind] ?? d.kind)}
              </p>
              <p className="break-words text-sm">{d.title}</p>
              <p className="text-xs text-muted-foreground">
                {when(d.opened_at)} – {when(d.updated_at)}
              </p>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button
                size="sm"
                disabled={!!busy || running}
                onClick={() => run("investigate")}
              >
                {running ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <Bot className="size-3.5" />
                )}
                {translate(running ? "AI đang điều tra…" : "Cho AI điều tra")}
              </Button>
              {d.status === "open" && (
                <>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={!!busy}
                    onClick={() => run("close")}
                  >
                    {translate("Đã xử lý xong")}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={!!busy}
                    onClick={() =>
                      run(
                        d.event_list.some((e) => e.kind === "change")
                          ? "accept"
                          : "false_positive",
                      )
                    }
                  >
                    {translate(
                      d.event_list.some((e) => e.kind === "change")
                        ? "Đây là thay đổi của tôi"
                        : "Báo nhầm, hoàn tác hết",
                    )}
                  </Button>
                </>
              )}
            </div>
            {d.ai_state &&
              d.ai_state !== "running" &&
              d.ai_state !== "done" && (
                <ErrorBox msg={`AI: ${translate(d.ai_state)}`} />
              )}
            {d.report && <ReportView r={d.report} />}
            {d.actions.length > 0 && (
              <section>
                <h3 className="mb-2 text-sm font-semibold">
                  {translate("Hành động")}
                </h3>
                <ul className="rounded-lg border">
                  {d.actions.map((a) => (
                    <ActionRow key={a.id} a={a} busy={!!busy} act={act} />
                  ))}
                </ul>
              </section>
            )}
            <section>
              <h3 className="mb-2 text-sm font-semibold">
                {translate("Tín hiệu")}
              </h3>
              <ul className="rounded-lg border">
                {[...d.event_list].reverse().map((e, i) => (
                  <li key={i} className="border-b px-4 py-3 last:border-b-0">
                    <details>
                      <summary className="cursor-pointer text-sm">
                        <span className="text-xs text-muted-foreground tabular-nums">
                          {when(e.time)}
                        </span>{" "}
                        <SeverityBadge severity={e.severity} />{" "}
                        <span className="break-words">{e.detail}</span>
                      </summary>
                      <dl className="mt-2 space-y-2 text-xs">
                        {Object.entries(e.evidence ?? {})
                          .filter(([, v]) => v)
                          .map(([k, v]) => (
                            <div key={k}>
                              <dt className="font-medium">{k}</dt>
                              <dd>
                                <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all rounded bg-muted/50 p-2">
                                  {v}
                                </pre>
                              </dd>
                            </div>
                          ))}
                      </dl>
                    </details>
                  </li>
                ))}
              </ul>
            </section>
          </>
        )}
      </div>
    </Modal>
  );
}

function SettingsForm({
  st,
  onSaved,
}: {
  st: Overview;
  onSaved: (o: Overview) => void;
}) {
  const [c, setC] = useState(st.settings);
  const [trusted, setTrusted] = useState(st.settings.trusted.join("\n"));
  const [key, setKey] = useState("");
  const [busy, setBusy] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");

  async function save(e: FormEvent) {
    e.preventDefault();
    setError("");
    setMsg("");
    setBusy("save");
    try {
      const { keys_set: _k, models: _m, ...rest } = c;
      const o = await api<Overview>("/guard", {
        method: "PUT",
        body: {
          ...rest,
          trusted: trusted.split(/[\s,]+/).filter(Boolean),
          ...(key.trim() ? { api_key: key.trim() } : {}),
        },
      });
      setKey("");
      setC(o.settings);
      onSaved(o);
      setMsg(translate("Đã lưu cài đặt."));
    } catch (err) {
      setError(errMsg(err));
    } finally {
      setBusy("");
    }
  }
  async function test() {
    setError("");
    setMsg("");
    setBusy("test");
    try {
      const r = await api<{ answer: string }>("/guard/test-ai", {
        method: "POST",
      });
      setMsg(translate("AI trả lời: {0}", [r.answer]));
    } catch (err) {
      setError(errMsg(err));
    } finally {
      setBusy("");
    }
  }
  return (
    <form onSubmit={save} className="space-y-6">
      <section className="card space-y-4 p-5">
        <label className="flex items-center gap-2 text-sm font-semibold">
          <input
            type="checkbox"
            checked={c.enabled}
            onChange={(e) => setC({ ...c, enabled: e.target.checked })}
          />
          {translate("Bật bảo vệ hệ thống")}
        </label>
        <div className="grid gap-3 md:grid-cols-3">
          {modes.map((m) => (
            <label
              key={m.id}
              className={`cursor-pointer rounded-lg border p-3 text-sm ${c.mode === m.id ? "border-primary bg-muted/40" : ""}`}
            >
              <span className="flex items-center gap-2 font-medium">
                <input
                  type="radio"
                  name="mode"
                  checked={c.mode === m.id}
                  onChange={() => setC({ ...c, mode: m.id })}
                />
                {translate(m.label)}
              </span>
              <span className="mt-1 block text-xs text-muted-foreground">
                {translate(m.hint)}
              </span>
            </label>
          ))}
        </div>
        <div>
          <label className="label" htmlFor="guard-trusted">
            {translate("IP tin cậy, không bao giờ bị chặn")}
          </label>
          <textarea
            id="guard-trusted"
            className="input min-h-20 font-mono"
            placeholder="203.0.113.10"
            value={trusted}
            onChange={(e) => setTrusted(e.target.value)}
          />
          <p className="mt-1 text-[11px] text-muted-foreground">
            {translate(
              "Mỗi dòng một IP hoặc dải mạng. IP bạn đang đăng nhập, IP máy chủ, danh sách cho phép của tường lửa và Cloudflare luôn được bảo vệ sẵn.",
            )}
          </p>
        </div>
      </section>

      <section className="card space-y-4 p-5">
        <label className="flex items-center gap-2 text-sm font-semibold">
          <input
            type="checkbox"
            checked={c.ai_enabled}
            onChange={(e) => setC({ ...c, ai_enabled: e.target.checked })}
          />
          {translate("Cho AI điều tra sự cố nghiêm trọng")}
        </label>
        <p className="text-xs text-muted-foreground">
          {translate(
            "AI nhận hồ sơ sự cố đã che mật khẩu, token và cookie, rồi chỉ được chọn hành động trong danh mục có sẵn. AI không có quyền chạy lệnh tùy ý. Cảm biến và tự phản xạ vẫn chạy khi không có AI.",
          )}
        </p>
        <div className="grid gap-4 md:grid-cols-2">
          <div>
            <label className="label" htmlFor="guard-provider">
              {translate("Nhà cung cấp")}
            </label>
            <select
              id="guard-provider"
              className="input"
              value={c.provider}
              onChange={(e) => {
                setKey("");
                setC({
                  ...c,
                  provider: e.target.value,
                  model: c.models[e.target.value][0],
                });
              }}
            >
              {Object.keys(c.models).map((p) => (
                <option key={p} value={p}>
                  {providerLabel[p] ?? p}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="label" htmlFor="guard-model">
              {translate("Model")}
            </label>
            <select
              id="guard-model"
              className="input"
              value={c.model}
              onChange={(e) => setC({ ...c, model: e.target.value })}
            >
              {c.models[c.provider].map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
          </div>
          <div>
            <label className="label" htmlFor="guard-key">
              API key
            </label>
            <input
              id="guard-key"
              className="input"
              type="password"
              autoComplete="off"
              value={key}
              placeholder={
                c.keys_set[c.provider]
                  ? translate("Đã lưu, để trống nếu không đổi")
                  : c.provider === "claude"
                    ? "sk-ant-…"
                    : "sk-…"
              }
              onChange={(e) => setKey(e.target.value)}
            />
          </div>
          <div>
            <label className="label" htmlFor="guard-limit">
              {translate("Số lượt gọi AI tối đa mỗi ngày")}
            </label>
            <input
              id="guard-limit"
              className="input"
              type="number"
              min={1}
              max={500}
              value={c.daily_limit}
              onChange={(e) =>
                setC({ ...c, daily_limit: Number(e.target.value) || 1 })
              }
            />
            <p className="mt-1 text-[11px] text-muted-foreground">
              {translate("Hôm nay đã dùng {0} lượt.", [st.calls_today])}
            </p>
          </div>
        </div>
      </section>
      <ErrorBox msg={error} />
      {msg && (
        <p className="break-words rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-800">
          {msg}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={!!busy}>
          {busy === "save" && <Loader2 className="size-4 animate-spin" />}
          {translate("Lưu cài đặt")}
        </Button>
        <Button
          type="button"
          variant="outline"
          disabled={!!busy || !st.settings.keys_set[st.settings.provider]}
          onClick={test}
        >
          {busy === "test" && <Loader2 className="size-4 animate-spin" />}
          {translate("Thử kết nối AI")}
        </Button>
      </div>
    </form>
  );
}

export default function GuardPage() {
  const [st, setSt] = useState<Overview | null>(null);
  const [tab, setTab] = useState<Tab>("incidents");
  const [open, setOpen] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    api<Overview>("/guard")
      .then((o) => {
        setSt(o);
        setError("");
      })
      .catch((e) => setError(errMsg(e)));
  }, []);
  useEffect(() => {
    load();
    const timer = setInterval(load, 15000);
    return () => clearInterval(timer);
  }, [load]);

  async function act(a: Action, verb: string) {
    setBusy(true);
    try {
      await api(`/guard/actions/${a.id}/${verb}`, { method: "POST" });
      load();
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy(false);
    }
  }
  async function toggle(off: boolean) {
    setBusy(true);
    try {
      await api("/guard/switch", { method: "POST", body: { off } });
      load();
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy(false);
    }
  }

  const header = (
    <div>
      <div className="mb-2 flex items-center gap-2 text-xs text-muted-foreground">
        <Siren className="size-3.5" />
        {translate("Bảo vệ máy chủ")}
      </div>
      <h1>{translate("Bảo vệ hệ thống (AI)")}</h1>
      <p className="mt-1 text-sm text-muted-foreground">
        {translate(
          "Canh máy chủ 24/7: phát hiện tấn công và xâm nhập, tự ngăn chặn, giữ bằng chứng, để AI điều tra và báo cho bạn.",
        )}
      </p>
    </div>
  );
  if (!st)
    return (
      <div className="space-y-6">
        {header}
        <ErrorBox msg={error} />
        {!error && <Skeleton className="h-64 rounded-xl" />}
      </div>
    );

  const on = st.settings.enabled && !!st.status && !st.status.off;
  const openCount = st.incidents.filter((i) => i.status === "open").length;
  const tabs: { id: Tab; label: string; icon: LucideIcon; count?: number }[] = [
    { id: "incidents", label: "Sự cố", icon: Siren, count: openCount },
    {
      id: "actions",
      label: "Hành động",
      icon: ListChecks,
      count: st.proposed.length + st.active.length,
    },
    { id: "settings", label: "Cài đặt", icon: Settings2 },
  ];
  return (
    <div className="space-y-6">
      {header}
      <ErrorBox msg={error} />
      <section className="card flex flex-wrap items-center gap-4 p-5">
        <div
          className={`flex size-11 items-center justify-center rounded-xl border ${on ? "bg-emerald-50 text-emerald-700" : "bg-muted text-muted-foreground"}`}
        >
          {on ? (
            <ShieldCheck className="size-5" />
          ) : (
            <ShieldOff className="size-5" />
          )}
        </div>
        <div className="min-w-0 flex-1">
          <p className="text-sm font-semibold">
            {!st.status
              ? translate("Không liên lạc được với agent")
              : st.status.off
                ? translate("Đang dừng khẩn cấp")
                : st.settings.enabled
                  ? translate("Đang canh gác · chế độ {0}", [
                      translate(
                        modes.find((m) => m.id === st.settings.mode)!.label,
                      ),
                    ])
                  : translate("Chưa bật")}
          </p>
          <p className="text-xs text-muted-foreground">
            {on && st.status?.last_check
              ? translate("Kiểm tra gần nhất: {0}", [
                  when(st.status.last_check),
                ])
              : translate("Bật trong tab Cài đặt.")}
          </p>
          {st.status?.paused && (
            <p className="mt-1 flex items-center gap-1 text-xs text-amber-700">
              <CirclePause className="size-3.5" />
              {translate(
                "Quá nhiều hành động trong một giờ: tạm dừng tự xử lý, cần bạn xem.",
              )}
            </p>
          )}
          {on &&
            st.status?.sensor_errors.map((e) => (
              <p key={e} className="mt-1 break-words text-xs text-amber-700">
                {translate("Cảm biến lỗi: {0}", [e])}
              </p>
            ))}
        </div>
        {st.settings.enabled && st.status && (
          <Button
            variant={st.status.off ? "default" : "outline"}
            size="sm"
            disabled={busy}
            onClick={() => toggle(!st.status!.off)}
          >
            {st.status.off ? (
              <Play className="size-3.5" />
            ) : (
              <OctagonX className="size-3.5" />
            )}
            {translate(st.status.off ? "Chạy lại" : "Dừng khẩn cấp")}
          </Button>
        )}
      </section>

      <div className="flex flex-wrap gap-1 border-b" role="tablist">
        {tabs.map((x) => (
          <button
            key={x.id}
            type="button"
            role="tab"
            aria-selected={tab === x.id}
            onClick={() => setTab(x.id)}
            className={`flex items-center gap-2 border-b-2 px-3 py-2 text-sm ${tab === x.id ? "border-primary font-medium" : "border-transparent text-muted-foreground hover:text-foreground"}`}
          >
            <x.icon className="size-4" />
            {translate(x.label)}
            {!!x.count && (
              <span className="rounded-full bg-muted px-1.5 text-[11px] tabular-nums">
                {x.count}
              </span>
            )}
          </button>
        ))}
      </div>

      {tab === "incidents" && (
        <section className="card overflow-hidden">
          {st.incidents.length === 0 && (
            <p className="p-8 text-center text-sm text-muted-foreground">
              {translate("Chưa có sự cố nào.")}
            </p>
          )}
          <ul>
            {st.incidents.map((i) => (
              <li key={i.id} className="border-b last:border-b-0">
                <button
                  type="button"
                  onClick={() => setOpen(i.id)}
                  className={`flex w-full items-center gap-3 px-4 py-3 text-left text-sm hover:bg-muted/40 ${i.status !== "open" ? "opacity-60" : ""}`}
                >
                  <SeverityBadge severity={i.severity} />
                  <span className="min-w-0 flex-1">
                    <span className="font-medium">
                      {translate(kindLabel[i.kind] ?? i.kind)}
                    </span>
                    <span className="block truncate text-xs text-muted-foreground">
                      {i.report?.summary || i.title}
                    </span>
                    <span className="text-xs text-muted-foreground sm:hidden">
                      {when(i.updated_at)}
                    </span>
                  </span>
                  {i.pending > 0 && (
                    <span className="shrink-0 rounded-full bg-primary px-2 py-0.5 text-[11px] text-primary-foreground">
                      {translate("{0} chờ duyệt", [i.pending])}
                    </span>
                  )}
                  <span className="hidden shrink-0 text-xs text-muted-foreground sm:inline">
                    {i.status === "open"
                      ? when(i.updated_at)
                      : translate(
                          i.status === "closed" ? "Đã đóng" : "Báo nhầm",
                        )}
                  </span>
                  <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {tab === "actions" && (
        <div className="space-y-6">
          {[
            {
              title: "Chờ bạn duyệt",
              list: st.proposed,
              empty: "Không có đề xuất nào.",
            },
            {
              title: "Đang có hiệu lực",
              list: st.active,
              empty: "Không có hành động nào đang có hiệu lực.",
            },
          ].map(({ title, list, empty }) => (
            <section key={title} className="card overflow-hidden">
              <h2 className="border-b px-4 py-3 text-sm font-semibold">
                {translate(title)}
              </h2>
              {list.length === 0 ? (
                <p className="p-6 text-center text-sm text-muted-foreground">
                  {translate(empty)}
                </p>
              ) : (
                <ul>
                  {list.map((a) => (
                    <ActionRow key={a.id} a={a} busy={busy} act={act} />
                  ))}
                </ul>
              )}
            </section>
          ))}
        </div>
      )}
      {tab === "settings" && <SettingsForm st={st} onSaved={setSt} />}
      {open !== null && (
        <IncidentModal
          id={open}
          onClose={() => setOpen(null)}
          onChange={load}
        />
      )}
    </div>
  );
}
