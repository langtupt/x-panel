"use client";
import { t as translate } from "@/lib/i18n";
import { FormEvent, useState } from "react";
import { api, errMsg } from "@/lib/api";
import { ErrorBox } from "@/components/ui";

export type MailShared = {
  shared: "" | "m365" | "google" | "other";
  shared_host: string;
  mx_here: boolean;
};

/** One domain used together with Microsoft 365, Google Workspace or another mail server. */
export function SharedDomain({
  id,
  domain,
  host,
  value,
  admin,
  onSaved,
}: {
  id: number;
  domain: string;
  host: string;
  value: MailShared;
  admin: boolean;
  onSaved: () => void;
}) {
  const [v, setV] = useState<MailShared>(value);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");

  const providers: { id: MailShared["shared"]; label: string }[] = [
    { id: "", label: translate("Chỉ dùng máy chủ này") },
    { id: "m365", label: "Microsoft 365" },
    { id: "google", label: "Google Workspace" },
  ];
  if (admin || value.shared === "other")
    providers.push({ id: "other", label: translate("Máy chủ thư khác") });
  const name =
    v.shared === "other"
      ? translate("Máy chủ thư khác")
      : (providers.find((p) => p.id === v.shared)?.label ?? "");

  function pick(shared: MailShared["shared"]) {
    setSaved(false);
    setV({
      shared,
      // Turning it on: the provider normally receives first.
      mx_here: shared === "" ? true : v.shared === "" ? false : v.mx_here,
      shared_host:
        shared === value.shared
          ? value.shared_host
          : shared === "m365"
            ? `${domain.replaceAll(".", "-")}.mail.protection.outlook.com`
            : "",
    });
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api(`/mail/domains/${id}/shared`, { method: "PUT", body: v });
      setSaved(true);
      onSaved();
    } catch (err) {
      setError(errMsg(err));
    }
    setBusy(false);
  }

  const steps: string[] = [];
  if (v.shared === "m365") {
    steps.push(
      translate(
        "Exchange admin center → Mail flow → Accepted domains: đổi {0} sang Internal relay.",
        [domain],
      ),
      translate(
        "Mail flow → Connectors: tạo connector từ Office 365 tới “Your organization's email server”, áp dụng cho tên miền {0}, smart host là {1}.",
        [domain, host],
      ),
      translate(
        "Tạo connector ngược lại, từ “Your organization's email server” tới Office 365, nhận diện bằng IP của máy chủ này, để thư chuyển sang không bị coi là giả mạo.",
      ),
      translate("Bật DKIM cho {0} trong Microsoft Defender.", [domain]),
    );
  } else if (v.shared === "google") {
    steps.push(
      translate(
        "Google Admin → Apps → Google Workspace → Gmail → Hosts: thêm máy chủ {0}, cổng 25.",
        [host],
      ),
      translate(
        "Gmail → Routing: thêm quy tắc cho thư đến và thư nội bộ, đổi tuyến sang máy chủ vừa thêm, chỉ chọn tài khoản không nhận diện được (Unrecognized / Catch-all).",
      ),
      translate(
        "Gmail → Spam, phishing and malware → Inbound gateway: thêm IP của máy chủ này.",
      ),
      translate("Gmail → Authenticate email: bật DKIM cho {0}.", [domain]),
    );
  } else if (v.shared === "other") {
    steps.push(
      translate(
        "Trên máy chủ bên kia: chuyển thư của địa chỉ không có ở đó về {0}, cổng 25.",
        [host],
      ),
      translate("Cho phép máy chủ này gửi thư của {0} sang.", [domain]),
    );
  }
  if (v.shared)
    steps.push(
      translate(
        "Mở tab DNS, cập nhật MX, SPF và DMARC theo giá trị mới sau khi lưu. Giữ lại bản ghi DKIM của cả hai bên.",
      ),
    );

  return (
    <form onSubmit={submit} className="space-y-4">
      <p className="text-sm text-muted-foreground">
        {translate(
          "Dùng khi một số địa chỉ của tên miền nằm ở máy chủ này, số còn lại nằm ở Microsoft 365, Google Workspace hoặc máy chủ thư khác. Mỗi địa chỉ chỉ nên có ở một bên.",
        )}
      </p>
      <div className="flex flex-wrap gap-2">
        {providers.map((p) => (
          <button
            type="button"
            key={p.id}
            aria-pressed={v.shared === p.id}
            onClick={() => pick(p.id)}
            className={`rounded-lg border px-3 py-2 text-sm ${v.shared === p.id ? "border-foreground bg-foreground text-background" : "hover:bg-muted"}`}
          >
            {p.label}
          </button>
        ))}
      </div>
      {(v.shared === "m365" || v.shared === "other") && (
        <div>
          <label className="label" htmlFor="shared-host">
            {v.shared === "m365"
              ? translate("Máy chủ MX của Microsoft 365")
              : translate("Địa chỉ máy chủ thư bên kia")}
          </label>
          <input
            id="shared-host"
            className="input font-mono text-sm"
            required
            value={v.shared_host}
            onChange={(e) => {
              setSaved(false);
              setV({ ...v, shared_host: e.target.value });
            }}
            placeholder={v.shared === "other" ? "mail.congty.vn" : ""}
          />
          {v.shared === "m365" && (
            <p className="mt-1 text-xs text-muted-foreground">
              {translate(
                "Kiểm tra lại giá trị này trong Microsoft 365 admin center → Settings → Domains → bản ghi MX.",
              )}
            </p>
          )}
        </div>
      )}
      {v.shared && (
        <fieldset className="space-y-2">
          <legend className="label">
            {translate("Thư từ bên ngoài đến đâu trước (bản ghi MX)")}
          </legend>
          {[
            {
              here: false,
              label: translate("{0} (nên dùng)", [name]),
              hint: translate(
                "Bên đó lọc spam rồi chuyển về đây thư của các địa chỉ nó không có.",
              ),
            },
            {
              here: true,
              label: translate("Máy chủ này"),
              hint: translate(
                "Thư của địa chỉ không có ở đây được chuyển sang bên kia.",
              ),
            },
          ].map((o) => (
            <label
              key={String(o.here)}
              className="flex cursor-pointer items-start gap-3 rounded-xl border p-3 text-sm"
            >
              <input
                type="radio"
                name="mx"
                className="mt-1"
                checked={v.mx_here === o.here}
                onChange={() => {
                  setSaved(false);
                  setV({ ...v, mx_here: o.here });
                }}
              />
              <span>
                <span className="block font-medium">{o.label}</span>
                <span className="text-xs text-muted-foreground">{o.hint}</span>
              </span>
            </label>
          ))}
        </fieldset>
      )}
      {steps.length > 0 && (
        <div className="rounded-xl border bg-muted/40 p-4">
          <p className="mb-2 text-sm font-medium">
            {translate("Việc cần làm thêm")}
          </p>
          <ol className="list-decimal space-y-1.5 pl-5 text-sm">
            {steps.map((s) => (
              <li key={s}>{s}</li>
            ))}
          </ol>
        </div>
      )}
      <ErrorBox msg={error} />
      <div className="flex items-center gap-3">
        <button className="btn-primary" disabled={busy}>
          {busy ? translate("Đang lưu…") : translate("Lưu")}
        </button>
        {saved && (
          <span className="text-sm text-emerald-700" role="status">
            {translate("Đã lưu. Nhớ cập nhật DNS.")}
          </span>
        )}
      </div>
    </form>
  );
}
