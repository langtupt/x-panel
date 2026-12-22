"use client";
import { t as translate } from "@/lib/i18n";

import { FormEvent, useEffect, useState } from "react";
import { api, errMsg } from "@/lib/api";
import { ErrorBox, Modal } from "@/components/ui";

type Status = { connected: boolean; zones: string[]; error?: string };

/** Connects the hosting account's own Cloudflare API token. */
export function CloudflareCard() {
  const [st, setSt] = useState<Status | null>(null);
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    api<Status>("/me/cloudflare")
      .then(setSt)
      .catch((e) => setError(errMsg(e)));
  }, []);

  async function connect(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      setSt(
        await api<Status>("/me/cloudflare", { method: "PUT", body: { token } }),
      );
      setToken("");
    } catch (err) {
      setError(errMsg(err));
    } finally {
      setBusy(false);
    }
  }

  async function disconnect() {
    setBusy(true);
    setError("");
    try {
      await api("/me/cloudflare", { method: "DELETE" });
      setSt({ connected: false, zones: [] });
    } catch (err) {
      setError(errMsg(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={connect} className="card space-y-4 p-5">
      <div>
        <h2 className="font-semibold">Cloudflare</h2>
        <p className="text-sm text-slate-500">
          {translate(
            "Tự tạo bản ghi DNS cho website, email và cấp chứng chỉ wildcard. Tạo API token tại Cloudflare → My Profile → API Tokens với mẫu Edit zone DNS, chỉ chọn các tên miền cần dùng.",
          )}
        </p>
      </div>
      {st?.connected && (
        <div className="space-y-2 text-sm">
          <p>
            {translate("Đã kết nối:")}{" "}
            <b>{st.zones.length ? st.zones.join(", ") : "—"}</b>
          </p>
          <ErrorBox msg={st.error ?? ""} />
          <p className="text-xs text-slate-500">
            {translate(
              "Ngắt kết nối không xóa bản ghi DNS nào, nhưng chứng chỉ wildcard sẽ không tự gia hạn được nữa.",
            )}
          </p>
        </div>
      )}
      <div className="flex flex-wrap items-end gap-3">
        <div className="min-w-64 flex-1">
          <label className="label" htmlFor="cf-token">
            API token
          </label>
          <input
            id="cf-token"
            className="input font-mono"
            type="password"
            autoComplete="off"
            required
            placeholder={st?.connected ? translate("(đã đặt)") : ""}
            value={token}
            onChange={(e) => setToken(e.target.value.trim())}
          />
        </div>
        <button className="btn-primary" disabled={busy}>
          {translate(
            busy ? "Đang kiểm tra…" : st?.connected ? "Đổi token" : "Kết nối",
          )}
        </button>
        {st?.connected && (
          <button
            type="button"
            className="btn-ghost text-red-600"
            disabled={busy}
            onClick={disconnect}
          >
            {translate("Ngắt kết nối")}
          </button>
        )}
      </div>
      <ErrorBox msg={error} />
    </form>
  );
}

type Row = {
  type: string;
  name: string;
  value: string;
  priority?: number;
  action: "ok" | "create" | "conflict" | "no_zone";
  current?: string[];
};

const ACTIONS: Record<Row["action"], { label: string; cls: string }> = {
  ok: { label: "Đã đúng", cls: "bg-emerald-50 text-emerald-700" },
  create: { label: "Sẽ tạo", cls: "bg-brand-50 text-brand-700" },
  conflict: { label: "Đang khác", cls: "bg-amber-50 text-amber-800" },
  no_zone: {
    label: "Không có trong Cloudflare",
    cls: "bg-slate-100 text-slate-600",
  },
};

/** Compares DNS records with Cloudflare and creates the missing ones. */
export function CloudflareDNSDialog({
  title,
  path,
  onClose,
}: {
  title: string;
  /** /sites/{id}/dns or /mail/domains/{id}/dns */
  path: string;
  onClose: () => void;
}) {
  const [rows, setRows] = useState<Row[] | null>(null);
  const [replace, setReplace] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    api<Row[]>(path)
      .then(setRows)
      .catch((e) => setError(errMsg(e)));
  }, [path]);

  async function apply() {
    setBusy(true);
    setError("");
    setDone(false);
    try {
      setRows(await api<Row[]>(path, { method: "POST", body: { replace } }));
      setReplace([]);
      setDone(true);
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy(false);
    }
  }

  const pending =
    !!rows && (rows.some((r) => r.action === "create") || replace.length > 0);
  return (
    <Modal title={title} onClose={onClose} size="wide">
      <div className="space-y-3">
        {!rows && !error && (
          <p className="text-sm text-muted-foreground">
            {translate("Đang đọc DNS từ Cloudflare…")}
          </p>
        )}
        {rows?.map((r) => {
          const key = `${r.type} ${r.name}`;
          return (
            <div
              key={key + r.value}
              className="space-y-2 rounded-xl border p-3 text-sm"
            >
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <b>{r.type}</b>
                <span className="font-mono">{r.name}</span>
                <span
                  className={`rounded-full px-2 py-0.5 font-medium ${ACTIONS[r.action].cls}`}
                >
                  {translate(ACTIONS[r.action].label)}
                </span>
              </div>
              <code className="block break-all rounded-lg bg-muted/50 px-3 py-2 text-xs">
                {r.priority ? `${r.priority} ` : ""}
                {r.value}
              </code>
              {r.action === "conflict" && (
                <label className="flex items-start gap-2 text-xs text-amber-800">
                  <input
                    type="checkbox"
                    className="mt-0.5"
                    checked={replace.includes(key)}
                    onChange={(e) =>
                      setReplace(
                        e.target.checked
                          ? [...replace, key]
                          : replace.filter((k) => k !== key),
                      )
                    }
                  />
                  <span className="min-w-0 break-all">
                    {translate("Xóa và thay thế bản ghi đang có:")}{" "}
                    {r.current?.join(" · ")}
                  </span>
                </label>
              )}
            </div>
          );
        })}
        {done && (
          <p className="rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-800">
            {translate("Đã cập nhật DNS trên Cloudflare.")}
          </p>
        )}
        <ErrorBox msg={error} />
        <div className="flex justify-end gap-2">
          <button type="button" className="btn-ghost" onClick={onClose}>
            {translate("Đóng")}
          </button>
          <button
            type="button"
            className="btn-primary"
            disabled={busy || !pending}
            onClick={apply}
          >
            {translate(busy ? "Đang cập nhật…" : "Cập nhật DNS")}
          </button>
        </div>
      </div>
    </Modal>
  );
}
