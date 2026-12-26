"use client";
import { localeTag } from "@/lib/i18n";
import { t as translate } from "@/lib/i18n";

import { useCallback, useEffect, useState } from "react";
import { api, errMsg, type AuditRow } from "@/lib/api";
import { ErrorBox } from "@/components/ui";

const actionLabel: Record<string, string> = {
  "auth.login": "Đăng nhập",
  "auth.login_failed": "Đăng nhập thất bại",
  "auth.impersonate": "Đăng nhập thay",
  "auth.password_change": "Đổi mật khẩu",
  "auth.2fa_enable": "Bật 2FA",
  "auth.2fa_disable": "Tắt 2FA",
  "user.create": "Tạo tài khoản",
  "user.delete": "Xóa tài khoản",
  "user.status": "Đổi trạng thái tài khoản",
  "user.package": "Đổi gói",
  "user.password": "Đặt lại mật khẩu",
  "package.create": "Tạo gói",
  "package.update": "Sửa gói",
  "package.delete": "Xóa gói",
  "site.create": "Tạo website",
  "site.update": "Sửa website",
  "site.delete": "Xóa website",
  "site.ssl_issue": "Cấp SSL",
  "site.ssl_disable": "Tắt SSL",
  "alerts.settings": "Cài đặt cảnh báo",
  "cloudflare.connect": "Kết nối Cloudflare",
  "cloudflare.disconnect": "Ngắt kết nối Cloudflare",
  "cloudflare.dns": "Cập nhật DNS Cloudflare",
  "tunnel.on": "Bật Cloudflare Tunnel",
  "tunnel.off": "Tắt Cloudflare Tunnel",
  "tunnel.publish": "Đưa tên miền qua Cloudflare Tunnel",
  "tunnel.unpublish": "Gỡ tên miền khỏi Cloudflare Tunnel",
  "database.create": "Tạo database",
  "database.password": "Đổi mật khẩu database",
  "database.delete": "Xóa database",
  "ftp.create": "Tạo FTP",
  "ftp.password": "Đổi mật khẩu FTP",
  "ftp.delete": "Xóa FTP",
  "cron.create": "Tạo cron",
  "cron.update": "Sửa cron",
  "cron.delete": "Xóa cron",
  "php.install": "Cài PHP",
  "pma.install": "Cài phpMyAdmin",
  "app.install": "Cài ứng dụng",
  "app.remove": "Gỡ ứng dụng",
  "auth.login_recovery_code": "Đăng nhập bằng mã dự phòng",
  "auth.2fa_recovery_regenerate": "Tạo lại mã dự phòng 2FA",
  "backup.create": "Tạo bản sao lưu",
  "backup.delete": "Xóa bản sao lưu",
  "backup.destination": "Đổi nơi lưu bản sao lưu",
  "backup.drive_connect": "Kết nối Google Drive",
  "backup.drive_disconnect": "Ngắt kết nối Google Drive",
  "backup.import": "Nhập bản sao lưu từ Drive",
  "backup.restore": "Khôi phục bản sao lưu",
  "backup.settings": "Cài đặt sao lưu",
  "cron.run": "Chạy cron ngay",
  "database.backup": "Sao lưu database",
  "database.backup_delete": "Xóa bản sao lưu database",
  "database.restore": "Khôi phục database",
  "file.upload": "Tải file lên",
  "file.write": "Sửa file",
  "file.create": "Tạo file",
  "file.mkdir": "Tạo thư mục",
  "file.rename": "Đổi tên file",
  "file.move": "Di chuyển file",
  "file.copy": "Sao chép file",
  "file.delete": "Xóa file",
  "file.chmod": "Đổi quyền file",
  "file.extract": "Giải nén file",
  "file.compress": "Nén file",
  "firewall.ban": "Chặn IP",
  "firewall.unban": "Gỡ chặn IP",
  "firewall.unlock": "Mở khóa đăng nhập",
  "firewall.update": "Cài đặt tường lửa",
  "guard.action": "Xử lý đề xuất Guard AI",
  "guard.incident": "Xử lý sự cố Guard AI",
  "guard.settings": "Cài đặt Guard AI",
  "guard.switch": "Bật/tắt Guard AI",
  "mail.alias_create": "Tạo chuyển tiếp email",
  "mail.alias_update": "Sửa chuyển tiếp email",
  "mail.alias_delete": "Xóa chuyển tiếp email",
  "mail.domain_create": "Bật email cho tên miền",
  "mail.domain_delete": "Tắt email của tên miền",
  "mail.domain_shared": "Đổi chế độ email dùng chung tên miền",
  "mail.mailbox_create": "Tạo hộp thư",
  "mail.mailbox_update": "Sửa hộp thư",
  "mail.mailbox_delete": "Xóa hộp thư",
  "malware.install": "Cài ClamAV",
  "malware.scan": "Quét mã độc",
  "malware.clamd": "Bật/tắt ClamAV thường trú",
  "malware.settings": "Cài đặt quét mã độc",
  "malware.analyze": "Phân tích file nghi nhiễm",
  "malware.quarantine": "Cách ly file nghi nhiễm",
  "malware.restore": "Khôi phục file đã cách ly",
  "malware.ignore": "Bỏ qua file nghi nhiễm",
  "malware.delete": "Xóa file nghi nhiễm",
  "malware.clean": "Làm sạch file nghi nhiễm",
  "php.manage": "Cấu hình PHP",
  "settings.smtp": "Cài đặt SMTP",
  "site.build": "Build website",
  "site.restart": "Khởi động lại website",
  "site.php_config": "Cấu hình PHP của website",
  "site.ssl_selfsigned": "Tạo chứng chỉ tự ký",
  "site.ssl_upload": "Tải lên chứng chỉ SSL",
  "system.panel_ssl": "Cấp SSL cho panel",
  "system.reboot": "Khởi động lại máy chủ",
  "system.update": "Cập nhật X-Panel",
  "system.update.auto": "Đổi chế độ tự cập nhật",
  "task.cancel": "Hủy tác vụ",
  "user.email": "Đổi email tài khoản",
  "user.expiry": "Đổi hạn dùng tài khoản",
};

function details(meta: Record<string, unknown>) {
  return Object.entries(meta)
    .filter(
      ([, v]) =>
        v !== null && v !== "" && !(Array.isArray(v) && v.length === 0),
    )
    .map(([k, v]) => `${k}=${typeof v === "string" ? v : JSON.stringify(v)}`)
    .join("  ");
}

export default function AuditPage() {
  const [rows, setRows] = useState<AuditRow[]>([]);
  const [more, setMore] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback((before?: number) => {
    api<AuditRow[]>(`/audit${before ? `?before=${before}` : ""}`)
      .then((r) => {
        setRows((cur) => (before ? [...cur, ...r] : r));
        setMore(r.length === 100);
      })
      .catch((e) => setError(errMsg(e)));
  }, []);
  useEffect(() => load(), [load]);

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold">
          {translate("Nhật ký hoạt động")}
        </h1>
        <p className="text-sm text-slate-500">
          {translate("Mọi thao tác thay đổi dữ liệu trên panel.")}
        </p>
      </div>
      <ErrorBox msg={error} />
      <div className="card overflow-x-auto">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 bg-slate-50 text-xs uppercase text-slate-500">
            <tr>
              <th className="px-4 py-3">{translate("Thời gian")}</th>
              <th className="px-4 py-3">{translate("Người thực hiện")}</th>
              <th className="px-4 py-3">{translate("Hành động")}</th>
              <th className="px-4 py-3">{translate("Chi tiết")}</th>
              <th className="px-4 py-3">IP</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {rows.map((a) => (
              <tr
                key={a.id}
                className={a.action.endsWith("_failed") ? "bg-red-50/50" : ""}
              >
                <td className="px-4 py-2 text-xs whitespace-nowrap text-slate-500">
                  {translate(
                    new Date(a.created_at).toLocaleString(localeTag()),
                  )}
                </td>
                <td className="px-4 py-2">{translate(a.actor ?? "—")}</td>
                <td className="px-4 py-2 whitespace-nowrap">
                  {translate(actionLabel[a.action] ?? a.action)}
                </td>
                <td className="max-w-lg px-4 py-2 font-mono text-xs break-all text-slate-600">
                  {translate(details(a.meta))}
                </td>
                <td className="px-4 py-2 font-mono text-xs text-slate-500">
                  {translate(a.ip)}
                </td>
              </tr>
            ))}
            {rows.length === 0 && (
              <tr>
                <td
                  colSpan={5}
                  className="px-4 py-8 text-center text-slate-500"
                >
                  {translate("Chưa có hoạt động nào.")}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {more && rows.length > 0 && (
        <button
          className="btn-ghost"
          onClick={() => load(rows[rows.length - 1].id)}
        >
          {translate("Xem thêm")}
        </button>
      )}
    </div>
  );
}
