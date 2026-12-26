import type { Site } from "@/lib/api";
import { t as translate } from "@/lib/i18n";

/** Asks before a working certificate of another kind is replaced. */
export function confirmReplaceSSL(s: Site, by: "letsencrypt" | "selfsigned") {
  const current = s.ssl_type || "letsencrypt";
  if (s.ssl_status !== "active" || current === by) return true;
  return confirm(
    by === "selfsigned"
      ? translate(
          "Thay chứng chỉ đang dùng của {0} bằng chứng chỉ tự ký? Trình duyệt của khách sẽ hiện cảnh báo.",
          [s.domain],
        )
      : translate(
          "Thay chứng chỉ đang dùng của {0} bằng Let's Encrypt?",
          [s.domain],
        ),
  );
}

export function confirmDisableSSL(s: Site) {
  return confirm(
    translate(
      "Tắt HTTPS cho {0}? Địa chỉ https:// của website sẽ không còn truy cập được.",
      [s.domain],
    ),
  );
}
