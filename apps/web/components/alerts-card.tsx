"use client";
import { t as translate } from "@/lib/i18n";

import { FormEvent, useEffect, useState } from "react";
import { api, errMsg } from "@/lib/api";
import { ErrorBox } from "@/components/ui";

type ChannelID = "telegram" | "zalo";
type Channel = { enabled: boolean; token_set: boolean; chat_id: string };
type Settings = Record<ChannelID, Channel> & { events: string[] };
type Chat = { id: string; name: string };

const EVENTS: [string, string][] = [
  ["site", "Website không truy cập được"],
  ["disk", "Sắp hết dung lượng"],
  ["ssl", "SSL sắp hết hạn"],
  ["backup", "Sao lưu thất bại"],
  ["malware", "Phát hiện mã độc"],
  ["security", "Bảo mật đăng nhập"],
  ["expiry", "Hạn dùng hosting"],
];

const CHANNELS: Record<ChannelID, { name: string; steps: string }> = {
  telegram: {
    name: "Telegram",
    steps:
      "Mở Telegram, chat với @BotFather, gửi /newbot để nhận bot token. Sau đó nhắn một tin bất kỳ cho bot vừa tạo (hoặc thêm bot vào nhóm) rồi bấm Tìm chat ID.",
  },
  zalo: {
    name: "Zalo Bot",
    steps:
      "Tạo bot tại bot.zaloplatforms.com để nhận bot token. Bấm Tìm chat ID rồi nhắn một tin cho bot trong vòng 10 giây. Mỗi tin nhắn tính vào hạn mức hàng tháng của bot.",
  },
};

function ChannelForm({
  id,
  value,
  token,
  onChange,
  onToken,
}: {
  id: ChannelID;
  value: Channel;
  token: string;
  onChange: (c: Channel) => void;
  onToken: (t: string) => void;
}) {
  const [busy, setBusy] = useState("");
  const [chats, setChats] = useState<Chat[] | null>(null);
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  const body = {
    channel: id,
    chat_id: value.chat_id,
    ...(token ? { token } : {}),
  };

  async function run(what: string, fn: () => Promise<void>) {
    setBusy(what);
    setError("");
    setMsg("");
    try {
      await fn();
    } catch (e) {
      setError(errMsg(e));
    } finally {
      setBusy("");
    }
  }

  const ready = !!token || value.token_set;
  return (
    <div className="space-y-3 rounded-xl border p-4">
      <label className="flex items-center gap-2 text-sm font-medium">
        <input
          type="checkbox"
          checked={value.enabled}
          onChange={(e) => onChange({ ...value, enabled: e.target.checked })}
        />
        {CHANNELS[id].name}
      </label>
      <p className="text-xs text-muted-foreground">
        {translate(CHANNELS[id].steps)}
      </p>
      <div>
        <label className="label" htmlFor={`${id}-token`}>
          Bot token
        </label>
        <input
          id={`${id}-token`}
          className="input font-mono"
          type="password"
          autoComplete="off"
          placeholder={value.token_set ? translate("(đã đặt)") : ""}
          value={token}
          onChange={(e) => onToken(e.target.value.trim())}
        />
      </div>
      <div>
        <label className="label" htmlFor={`${id}-chat`}>
          Chat ID
        </label>
        <input
          id={`${id}-chat`}
          className="input font-mono"
          value={value.chat_id}
          onChange={(e) =>
            onChange({ ...value, chat_id: e.target.value.trim() })
          }
        />
      </div>
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          className="btn-ghost"
          disabled={!ready || !!busy}
          onClick={() =>
            run("chats", async () =>
              setChats(
                await api<Chat[]>("/me/alerts/chats", { method: "POST", body }),
              ),
            )
          }
        >
          {translate(busy === "chats" ? "Đang chờ tin nhắn…" : "Tìm chat ID")}
        </button>
        <button
          type="button"
          className="btn-ghost"
          disabled={!ready || !value.chat_id || !!busy}
          onClick={() =>
            run("test", async () => {
              await api("/me/alerts/test", { method: "POST", body });
              setMsg("Đã gửi tin nhắn thử.");
            })
          }
        >
          {translate(busy === "test" ? "Đang gửi…" : "Gửi thử")}
        </button>
      </div>
      {chats && (
        <div className="space-y-1 text-sm">
          {chats.length === 0 &&
            translate("Chưa có ai nhắn cho bot. Hãy nhắn một tin rồi thử lại.")}
          {chats.map((c) => (
            <button
              key={c.id}
              type="button"
              className="flex w-full items-center justify-between gap-2 rounded-lg border px-3 py-1.5 text-left hover:bg-muted"
              onClick={() => {
                onChange({ ...value, chat_id: c.id });
                setChats(null);
              }}
            >
              <span className="truncate">{c.name || "—"}</span>
              <code className="text-xs">{c.id}</code>
            </button>
          ))}
        </div>
      )}
      {msg && <p className="text-sm text-emerald-700">{translate(msg)}</p>}
      <ErrorBox msg={error} />
    </div>
  );
}

/** Telegram and Zalo Bot alerts of the signed-in account. */
export function AlertsCard() {
  const [st, setSt] = useState<Settings | null>(null);
  const [tokens, setTokens] = useState<Record<ChannelID, string>>({
    telegram: "",
    zalo: "",
  });
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api<Settings>("/me/alerts")
      .then(setSt)
      .catch((e) => setError(errMsg(e)));
  }, []);

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!st) return;
    setBusy(true);
    setMsg("");
    setError("");
    const channel = (id: ChannelID) => ({
      enabled: st[id].enabled,
      chat_id: st[id].chat_id,
      ...(tokens[id] ? { token: tokens[id] } : {}),
    });
    try {
      setSt(
        await api<Settings>("/me/alerts", {
          method: "PUT",
          body: {
            telegram: channel("telegram"),
            zalo: channel("zalo"),
            events: st.events,
          },
        }),
      );
      setTokens({ telegram: "", zalo: "" });
      setMsg("Đã lưu cảnh báo.");
    } catch (err) {
      setError(errMsg(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={save} className="card space-y-4 p-5">
      <div>
        <h2 className="font-semibold">
          {translate("Cảnh báo qua Telegram và Zalo")}
        </h2>
        <p className="text-sm text-slate-500">
          {translate(
            "Nhận tin ngay khi có sự cố và khi sự cố đã hết. Đại lý và quản trị viên nhận cả cảnh báo của các tài khoản mình tạo.",
          )}
        </p>
      </div>
      {st && (
        <>
          <div className="grid gap-4 lg:grid-cols-2">
            {(["telegram", "zalo"] as const).map((id) => (
              <ChannelForm
                key={id}
                id={id}
                value={st[id]}
                token={tokens[id]}
                onChange={(c) => setSt({ ...st, [id]: c })}
                onToken={(v) => setTokens({ ...tokens, [id]: v })}
              />
            ))}
          </div>
          <fieldset>
            <legend className="label">{translate("Báo khi")}</legend>
            <div className="flex flex-wrap gap-x-5 gap-y-2 text-sm">
              {EVENTS.map(([id, label]) => (
                <label key={id} className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={st.events.includes(id)}
                    onChange={(e) =>
                      setSt({
                        ...st,
                        events: e.target.checked
                          ? [...st.events, id]
                          : st.events.filter((x) => x !== id),
                      })
                    }
                  />
                  {translate(label)}
                </label>
              ))}
            </div>
          </fieldset>
          <button className="btn-primary" disabled={busy}>
            {translate(busy ? "Đang lưu…" : "Lưu")}
          </button>
        </>
      )}
      {msg && (
        <p className="rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-800">
          {translate(msg)}
        </p>
      )}
      <ErrorBox msg={error} />
    </form>
  );
}
