# Bảo vệ hệ thống (AI)

Trang **Bảo vệ hệ thống (AI)** (chỉ admin) canh máy chủ liên tục: phát hiện tấn công và xâm nhập, tự ngăn chặn, giữ bằng chứng,
để AI điều tra và báo cho quản trị viên trong panel, qua email, Telegram và Zalo. Tính năng **tắt sẵn**.

## Bật

1. Mở tab **Cài đặt**, chọn chế độ, thêm IP văn phòng/nhà vào **IP tin cậy**, bật rồi lưu.
2. Nên để **Quan sát** vài ngày, xem có báo nhầm không, rồi mới chuyển chế độ.
3. AI là tùy chọn: chọn Claude hoặc OpenAI, nhập API key của bạn, bấm **Thử kết nối AI**. Không có AI thì cảm biến và tự phản xạ
   vẫn chạy.

| Chế độ | Việc nhẹ | Việc mạnh |
|---|---|---|
| Quan sát | chỉ báo | chỉ báo |
| Phê duyệt | tự làm | chờ bạn duyệt |
| Tự động | tự làm | tự làm rồi báo |

- **Việc nhẹ**: chặn IP (tối đa 24 giờ), siết giới hạn một website, dừng tiến trình độc hại, quét mã độc, cách ly file.
- **Việc mạnh**: chặn kết nối ra ngoài hoặc tắt cron của một tài khoản, giữ thư chờ gửi, vô hiệu SSH key lạ, dừng dịch vụ lạ, tạm
  khóa tài khoản. Hết hạn sau 6 giờ và tự hoàn tác, trừ SSH key và dịch vụ lạ: hai thứ này chỉ trở lại khi bạn bấm **Hoàn tác**.

## Phát hiện gì

- Dò lỗ hổng website; dồn yêu cầu từ một IP, hoặc từ nhiều IP khi máy quá tải hay website trả lỗi nhiều (website chỉ đông khách thì
  không bị siết).
- Đào coin, shell điều khiển từ xa, chương trình chạy từ thư mục tạm, website chạy lệnh lạ, chiếm CPU kéo dài.
- File mã độc mới trong mọi tài khoản (khoảng 10 phút một lần, bằng luật có sẵn, không cần ClamAV).
- Đăng nhập SSH từ IP chưa từng thấy, hoặc thành công ngay sau nhiều lần sai.
- SSH key, tài khoản, quyền sudo, dịch vụ, cron hệ thống, file setuid mới; file hệ thống hoặc chương trình X-Panel bị sửa.
- Hàng đợi thư tăng đột biến: từ 200 thư của một người gửi đang chờ (thư đã gửi đi trót lọt ngay thì không đếm được).

Thay đổi do bạn tự làm trên máy (thêm key, thêm dịch vụ) cũng bị báo: mở sự cố, bấm **Đây là thay đổi của tôi**.

## AI được và không được làm gì

AI nhận hồ sơ sự cố đã che mật khẩu, token, cookie và khóa riêng (tối đa khoảng 60 KB), có thể hỏi thêm bằng các câu hỏi chỉ đọc, rồi
chọn hành động **trong danh mục ở trên**. AI không có quyền chạy lệnh tùy ý, vì thứ nó đọc (log, tên file, tham số) do kẻ tấn công
viết. Máy chủ còn kiểm tra lại từng lựa chọn:

- Chỉ nhắm vào IP, tài khoản, tiến trình… mà cảm biến đã ghi nhận trong chính sự cố đó.
- Độ tin cậy dưới 70% thì chỉ đề xuất. Việc mạnh cần thêm tín hiệu mức cao từ cảm biến.
- Không bao giờ chặn: IP tin cậy, IP admin đăng nhập panel trong 7 ngày qua, danh sách luôn cho phép của tường lửa, IP của máy chủ,
  gateway, DNS và Cloudflare. Không đụng tới SSH key và dịch vụ có từ trước, dịch vụ của X-Panel.
- Dù ở chế độ tự động, AI chỉ **đề xuất** và chờ bạn duyệt khi bằng chứng còn yếu: khóa tài khoản mà chỉ có file khớp luật quét
  (file đó đã được cách ly), hoặc chặn IP chỉ vì đăng nhập SSH đúng mật khẩu từ địa chỉ mới.
- Bạn bấm **Mở khóa** một tài khoản do AI khóa thì AI không khóa lại vì cùng sự cố đó.
- Tối đa 30 hành động tự động và 200 lượt chặn IP mỗi giờ. Sau mỗi việc mạnh, nếu nginx, SSH hoặc PostgreSQL ngừng thì hoàn tác ngay.
- Có giới hạn số lượt gọi AI mỗi ngày. Chi phí tính vào API key của bạn. Model `claude-opus-5-6` yêu cầu tài khoản Anthropic cho phép
  lưu dữ liệu 30 ngày; nếu tổ chức của bạn dùng chế độ không lưu dữ liệu, hãy chọn model khác.

## Dừng khẩn cấp

Nút **Dừng khẩn cấp** trong panel, hoặc qua SSH:

```bash
/opt/xpanel/bin/xpanel-agent guard off        # ngừng canh và ngừng tự xử lý
/opt/xpanel/bin/xpanel-agent guard undo-all   # hoàn tác mọi hành động đang có hiệu lực
/opt/xpanel/bin/xpanel-agent guard status
/opt/xpanel/bin/xpanel-agent guard on
```

Bản sao chương trình bị dừng, SSH key và dịch vụ bị gỡ nằm trong `/var/lib/xpanel/guard/held/` (chỉ root đọc được).

## Giới hạn

- DDoS làm nghẽn đường truyền phải lọc trước khi tới VPS (nhà cung cấp hoặc Cloudflare).
- Mốc so sánh được chụp lúc bật. Nếu máy đã bị xâm nhập từ trước thì mốc này không đáng tin.
- Kẻ đã có quyền root có thể tắt mọi thứ, kể cả bộ bảo vệ này. Khi đó cần cô lập máy, giữ bằng chứng, cài lại và khôi phục bản sao
  lưu sạch.
- Không hệ thống nào chặn được 100% tấn công. Vẫn cần cập nhật website, dùng SSH key và sao lưu ra ngoài máy.
- Khi website nằm sau Cloudflare, nhật ký chỉ thấy IP của Cloudflare nên không chặn được từng IP; hãy dùng WAF của Cloudflare.
