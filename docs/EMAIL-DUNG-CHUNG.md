# Dùng chung một tên miền email với Microsoft 365 / Google Workspace

Ví dụ: `info@congty.vn` nằm trên máy chủ X-Panel, `giamdoc@congty.vn` nằm ở Microsoft 365. Vào **Email → chọn tên miền →
Dùng chung tên miền**, chọn bên còn lại, lưu, rồi làm theo các bước hiện ngay trên trang.

Gmail miễn phí (`@gmail.com`) không dùng được tên miền riêng: chỉ dùng được **Chuyển tiếp**.

## Thư đi như thế nào

| Người gửi | Người nhận | Đường đi |
|---|---|---|
| Hộp thư X-Panel hoặc website đã đăng nhập SMTP | địa chỉ có ở X-Panel | giao ngay tại máy chủ |
| Hộp thư X-Panel hoặc website đã đăng nhập SMTP | địa chỉ khác của tên miền | chuyển sang 365/Google |
| Bên ngoài, MX ở 365/Google (nên dùng) | địa chỉ có ở X-Panel | 365/Google chuyển về X-Panel |
| Bên ngoài, MX ở X-Panel | địa chỉ có ở 365/Google | X-Panel hỏi bên kia có địa chỉ đó không rồi mới nhận và chuyển sang |

Địa chỉ không có ở cả hai bên bị trả lại, không chạy vòng giữa hai máy chủ.

## DNS

Sau khi lưu, tab **DNS** hiện giá trị mới:

- **MX**: trỏ về bên nhận thư trước. Chỉ để MX của **một** bên.
- **SPF**: gồm cả máy chủ này và bên kia, trong **một** bản ghi duy nhất.
- **DMARC**: `p=quarantine`. Khi cả hai bên đã ký DKIM ổn định, có thể tự đổi thành `p=reject`.
- **DKIM**: giữ bản ghi của cả hai bên, tên khác nhau nên không đụng nhau.

## Cần biết

- Máy chủ phải có tên máy thật (SSL hợp lệ), mở cổng 25 cả hai chiều. Nhiều nhà cung cấp VPS chặn cổng 25 chiều ra.
- Không tạo cùng một địa chỉ ở cả hai bên: mỗi bên sẽ giữ thư của riêng nó.
- Địa chỉ vừa tạo ở 365/Google sau khi đã bị trả lại có thể mất vài phút mới nhận được thư (MX ở X-Panel).
- MX ở X-Panel mà bên kia tạm ngừng: thư tới địa chỉ chưa từng nhận được hẹn gửi lại, không mất.
- MX ở 365/Google: thư từ tên miền công bố `p=reject` mà chỉ dựa vào SPF, không ký DKIM, có thể bị X-Panel từ chối sau khi
  được chuyển về.
- Chọn "Máy chủ thư khác" chỉ dành cho quản trị viên.
