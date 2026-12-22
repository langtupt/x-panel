# Cảnh báo Telegram, Zalo và Cloudflare

## Cảnh báo qua Telegram và Zalo Bot

Mỗi tài khoản (admin, đại lý, khách) tự đặt kênh của mình ở **Tài khoản của tôi → Cảnh báo qua Telegram và Zalo**.

**Telegram:** chat với `@BotFather`, gửi `/newbot`, chép bot token vào panel. Nhắn một tin cho bot vừa tạo (hoặc thêm bot
vào nhóm), bấm **Tìm chat ID**, chọn cuộc trò chuyện, **Gửi thử**, bật kênh rồi **Lưu**.

**Zalo:** tạo bot tại <https://bot.zaloplatforms.com>, chép bot token vào panel. Bấm **Tìm chat ID** rồi nhắn cho bot trong
10 giây. Nếu bot đang đặt webhook thì Zalo không cho tìm chat ID kiểu này; hãy xóa webhook trước. Mỗi tin nhắn tính vào hạn
mức hàng tháng của bot.

| Cảnh báo | Khi nào báo | Báo lại |
|---|---|---|
| Website không truy cập được | hai lần kiểm tra liên tiếp (cách 3 phút) lỗi HTTP 5xx, không phản hồi hoặc không kết nối được | báo khi hoạt động trở lại |
| Sắp hết dung lượng | ổ đĩa máy chủ (admin) hoặc quota tài khoản từ 90% | máy chủ mỗi ngày, tài khoản mỗi tuần; báo khi xuống dưới 85% |
| SSL sắp hết hạn | còn 14 ngày, 3 ngày và khi đã hết hạn | |
| Sao lưu thất bại | ngay khi tác vụ lỗi | nhiều nhất mỗi ngày một lần; báo khi chạy lại được |
| Mã độc, bảo mật đăng nhập, hạn dùng hosting | như thông báo trong panel | |

- Đại lý và admin nhận cả cảnh báo của các tài khoản do mình tạo. Nhiều website lỗi cùng lúc được gộp vào một tin.
- Website được kiểm tra **từ chính máy chủ này**, nên lỗi DNS hoặc mất mạng của cả máy chủ không được phát hiện. Khi máy chủ
  sập hẳn thì không có gì gửi được tin: nên dùng thêm một dịch vụ giám sát bên ngoài.
- Website chỉ được kiểm tra khi có người bật cảnh báo loại này. Bot token được mã hóa khi lưu và không bao giờ hiện lại.

## Cloudflare

Mỗi tài khoản hosting kết nối **API token của chính mình** (Tài khoản của tôi → Cloudflare). Tạo token tại Cloudflare →
*My Profile → API Tokens → Create Token*, mẫu **Edit zone DNS**, mục *Zone Resources* chỉ chọn các tên miền cần dùng.
Không dùng Global API Key.

- **DNS cho website:** Chứng chỉ SSL → *DNS Cloudflare*. Tạo bản ghi A cho tên miền và các tên miền phụ.
- **DNS cho email:** Email → DNS → *Tạo tự động trên Cloudflare*. Tạo A, MX, SPF, DKIM, DMARC.
- Panel so với DNS đang có trước khi ghi. Bản ghi khác giá trị chỉ bị thay khi bạn đánh dấu vào bản ghi đó; các bản ghi
  không liên quan được giữ nguyên. Bản ghi mới ở chế độ *DNS only*; website đang bật proxy thì vẫn giữ proxy.
- Máy chủ sau NAT (chỉ có IP nội bộ) không tự tạo được bản ghi A.

**Chứng chỉ wildcard:** Chứng chỉ SSL → *Wildcard*. Chứng chỉ gồm `example.com` và `*.example.com`, xác minh qua DNS nên không
cần mở cổng 80, và tự gia hạn khi tài khoản còn kết nối Cloudflare. Tên miền con chưa có website riêng sẽ mở website này.
Mọi tên miền phụ của website cũng phải nằm trong tài khoản Cloudflare đó.
