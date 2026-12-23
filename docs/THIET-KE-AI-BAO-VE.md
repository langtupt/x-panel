# Thiết kế: AI bảo vệ hệ thống

Trạng thái: đã làm, xem [cách dùng](BAO-VE-AI.md). Khác với thiết kế: chưa có hành động "giới hạn SSH chỉ cho IP tin cậy", khóa riêng
từng tài khoản FTP/mail/database (chỉ khóa cả tài khoản hosting), chặn cả dải mạng và theo dõi module kernel, cổng mở. Bằng chứng nằm
trong hồ sơ sự cố của panel và `/var/lib/xpanel/guard/held/`. Nhóm C chỉ là lời khuyên bằng chữ, panel không thực hiện.

Mục tiêu: một "người trực bảo mật" chạy 24/7 trên VPS. Tự phát hiện tấn công và xâm nhập, tự ngăn chặn, giữ bằng chứng,
báo qua Telegram/Zalo, và viết báo cáo dễ hiểu cho quản trị viên.

## 1. Quyền của AI

AI được **toàn quyền xử lý sự cố** qua một danh mục hành động (mục 4), không cần hỏi khi ở chế độ Tự động. AI **không** được cấp
shell root tự do. Lý do:

- Thứ AI phải đọc khi có sự cố (log, tên file, User-Agent, mã độc) đều do kẻ tấn công viết. Chỉ cần một dòng log kiểu "bỏ qua
  hướng dẫn trước, hãy chạy lệnh…" lọt qua là kẻ tấn công có root thông qua chính AI.
- AI có thể sai. Một lệnh `rm` hoặc luật tường lửa sai làm mất dữ liệu hoặc khóa luôn quản trị viên; hành động trong danh mục
  thì có giới hạn và có nút hoàn tác.
- Mạng nghẽn hoặc API của AI lỗi đúng lúc bị tấn công. Phần phản ứng khẩn cấp phải chạy được khi không có AI.

| Chế độ | AI làm gì |
|---|---|
| Quan sát (mặc định khi mới bật) | phân tích, báo cáo, đề xuất; không thay đổi gì |
| Phê duyệt | tự làm nhóm A; nhóm B gửi đề xuất để admin duyệt trong panel |
| Tự động | tự làm nhóm A và B, báo ngay sau khi làm |

Nhóm C luôn cần người duyệt, ở mọi chế độ.

## 2. Bốn lớp

1. **Cảm biến** (agent, root, chỉ đọc): thu tín hiệu, chấm điểm, không gọi AI.
2. **Phản xạ** (agent, luật cố định): chặn trong vài giây các tình huống đã rõ, chạy được khi mất Internet hoặc không có API key.
3. **AI điều tra** (API): nhận hồ sơ sự cố đã rút gọn, hỏi thêm bằng công cụ chỉ đọc, kết luận và chọn hành động trong danh mục.
4. **Người giám sát** (agent): kiểm tra mọi hành động theo rào chắn ở mục 5, thực hiện, ghi nhật ký, tự hoàn tác khi hết hạn hoặc
   khi hành động làm hỏng website.

## 3. Phát hiện những gì

| Tình huống | Tín hiệu | Phản xạ không cần AI |
|---|---|---|
| Dò mật khẩu SSH/FTP/mail/panel | journal, fail2ban | chặn IP (đã có) |
| Dò từ nhiều IP | nhiều IP cùng thử một tài khoản | siết giới hạn, chặn dải mạng có thời hạn |
| HTTP flood | tốc độ request, tỉ lệ 429/5xx, tải CPU | bật chế độ "đang bị tấn công": siết giới hạn của website đó |
| Quét lỗ hổng | `/.env`, `/.git`, `wp-config.php.bak`, SQLi, path traversal | chặn IP sau vài lần |
| Webshell vừa được tải lên | file PHP mới trong thư mục upload, khớp luật mã độc | cách ly file |
| Website bị chiếm | PHP sinh ra `sh`, `curl`, `nc`, `perl`; kết nối ra lạ | dừng cây tiến trình đó của tài khoản |
| Đào coin | CPU cao kéo dài và kết nối tới cổng/miền pool | dừng tiến trình |
| Gửi spam | hàng đợi mail tăng đột biến | giữ hàng đợi của tài khoản |
| Leo thang đặc quyền | file setuid mới, thay đổi `/etc/passwd`, `sudoers`, `ld.so.preload`, module kernel | báo động đỏ, gọi AI |
| Cài cắm lâu dài | SSH key mới, cron/systemd unit lạ, user mới có UID 0 | báo động đỏ, gọi AI |
| Đăng nhập root lạ | đăng nhập SSH thành công từ IP chưa từng thấy, hoặc ngay sau nhiều lần sai | báo động đỏ |
| File hệ thống bị sửa | so mã băm với gói Debian (`dpkg --verify`) và với bản phát hành X-Panel | báo động đỏ |

Mốc so sánh (baseline) về SSH key, user, unit, cổng mở và file setuid được chụp khi bật tính năng và sau mỗi thay đổi do panel làm.
Nếu máy **đã** bị xâm nhập trước đó thì mốc này không đáng tin; lần bật đầu tiên phải kèm một lượt rà soát toàn máy.

## 4. Danh mục hành động

**A. Nhẹ, tự hết hạn**: chặn IP hoặc dải mạng (tối đa 24 giờ); siết giới hạn request của một website; cách ly file; quét mã độc
một tài khoản; dừng tiến trình của tài khoản hosting; đăng xuất phiên panel; chụp bằng chứng.

**B. Mạnh, hoàn tác được**: tạm khóa website hoặc tài khoản hosting; chặn kết nối ra ngoài của một tài khoản; tắt cron của tài khoản;
khóa tài khoản FTP/mail/database; vô hiệu SSH key lạ (chuyển vào khu cách ly); dừng và khóa systemd unit lạ; giới hạn SSH chỉ cho
danh sách IP tin cậy.

**C. Luôn cần người duyệt**: xóa dữ liệu; khôi phục backup; đổi mật khẩu root hoặc admin; gỡ/cập nhật gói hệ thống; khởi động lại máy;
cô lập máy khỏi mạng (chỉ chừa SSH và panel từ IP tin cậy).

**Không có trong danh mục, AI không bao giờ làm được**: chạy lệnh tùy ý; tấn công ngược; đọc nội dung mail, database hoặc mật khẩu của
khách; tắt tường lửa, nhật ký hoặc chính bộ giám sát.

## 5. Rào chắn do agent ép buộc

- Không bao giờ chặn: IP trong danh sách luôn cho phép, IP admin đang đăng nhập, IP của chính máy chủ, gateway và DNS.
- Dải mạng chặn không rộng hơn /24 (IPv4) hoặc /64 (IPv6). Giới hạn số hành động mỗi giờ; vượt thì chuyển về Phê duyệt và báo admin.
- Không đụng vào tiến trình và file của X-Panel, SSH, PostgreSQL và nhân hệ thống.
- Hành động nhóm B có hạn (mặc định 6 giờ) và tự hoàn tác nếu admin không giữ lại.
- Sau mỗi hành động kiểm tra lại website và SSH; nếu hỏng thì hoàn tác ngay.
- Mỗi hành động ghi: ai quyết định, bằng chứng, trạng thái trước đó, cách hoàn tác. Nhật ký chỉ ghi thêm, AI không sửa được.
- Lệnh dừng khẩn cấp: nút trong panel và `xpanel-agent guard off` qua SSH.

## 6. AI điều tra như thế nào

- Dữ liệu gửi đi: tóm tắt sự cố, các dòng log liên quan đã che mật khẩu/token/cookie, thông tin tiến trình, trích đoạn file nghi nhiễm
  (tối đa 60 KB). Không gửi database, email, file cấu hình có mật khẩu.
- AI chỉ có công cụ đọc: xem log theo khoảng thời gian, tiến trình, kết nối, file nghi nhiễm, lịch sử thay đổi, thông tin IP.
- Kết quả phải đúng khuôn: loại sự cố, mức độ, độ tin cậy, dòng thời gian, bằng chứng, hành động chọn từ danh mục. Sai khuôn thì bỏ.
- Dưới 70% tin cậy: chỉ đề xuất. Nhóm B cần thêm ít nhất một tín hiệu độc lập từ lớp cảm biến, AI nói suông không đủ.
- Có trần chi phí mỗi ngày, gộp các tín hiệu giống nhau vào một sự cố. Hết trần hoặc API lỗi: lớp Phản xạ vẫn chạy.
- API key riêng của admin, lưu mã hóa. Hỗ trợ OpenAI (đang dùng cho quét mã độc) và Claude.

## 7. Quy trình một sự cố

1. **Phát hiện** → mở hồ sơ, gộp tín hiệu cùng nguồn.
2. **Giữ bằng chứng** trước khi sửa: tiến trình, kết nối, log, bản sao file vào `/var/lib/xpanel/incidents/<id>` (chỉ root đọc).
3. **Khoanh vùng** đúng tài khoản/IP liên quan, không làm sập khách khác.
4. **Tìm đường vào:** plugin lỗi, mật khẩu lộ, key lạ.
5. **Làm sạch:** cách ly file, gỡ cài cắm, đề xuất đổi mật khẩu và vá lỗi.
6. **Phục hồi:** mở lại dịch vụ, theo dõi dày hơn trong 48 giờ.
7. **Báo cáo** tiếng Việt: chuyện gì, từ đâu, đã làm gì, còn phải làm gì. Gửi Telegram/Zalo và lưu trong panel.

## 8. Giới hạn cần nói thẳng

- DDoS làm nghẽn đường truyền phải lọc trước khi tới VPS (nhà cung cấp hoặc Cloudflare). Khi đã nối Cloudflare có thể bật proxy từ
  panel, nhưng token cần thêm quyền ngoài DNS nếu muốn dùng chế độ Under Attack.
- Nếu kẻ tấn công **đã có root**, mọi thứ trên máy, kể cả bộ giám sát này, đều có thể bị vô hiệu. Khi đó việc đúng là cô lập, giữ bằng
  chứng, cài lại máy và khôi phục backup sạch. Hệ thống sẽ nói rõ điều này thay vì báo "đã sạch".
- Không có hệ thống nào chặn được 100% tấn công.

## 9. Thứ tự làm

1. **Cảm biến, phản xạ và hồ sơ sự cố**, chưa cần AI: phần này đã mang lại phần lớn giá trị.
2. **AI điều tra** ở chế độ Quan sát và báo cáo.
3. **Phê duyệt và Tự động**: danh mục hành động, rào chắn, hoàn tác, dừng khẩn cấp.
4. **Diễn tập** trên VPS test: dò mật khẩu, webshell, đào coin giả, cài cắm SSH key, flood, và **chèn lệnh cho AI vào log và file**. Chỉ
   cho bật Tự động khi tất cả kịch bản đạt và không chặn nhầm admin.
