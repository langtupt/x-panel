# Cloudflare Tunnel: đưa website ra internet không cần mở port

Dành cho máy chủ đặt ở nhà hoặc công ty: không có IP tĩnh, nằm sau router hoặc CGNAT, không mở (NAT) được port.
**Thuê VPS có IP công khai thì không cần bật.**

Tính năng **mặc định tắt**. Khi tắt, panel không cài cloudflared, không thêm dịch vụ hay cấu hình nginx nào. Tắt đi sau khi
đã dùng thì máy chủ trở lại đúng như trước khi bật.

## Bật

1. Thêm tên miền vào Cloudflare và đổi nameserver theo hướng dẫn của Cloudflare (gói miễn phí dùng được).
2. Cloudflare → *My Profile → API Tokens → Create Token → Create Custom Token*, thêm ba quyền:

   | Loại | Mục | Quyền |
   |---|---|---|
   | Account | Cloudflare Tunnel | Edit |
   | Zone | Zone | Read |
   | Zone | DNS | Edit |

   Ở *Zone Resources* chọn các tên miền cần dùng. Không dùng Global API Key.
3. Panel (admin) → **Cloudflare Tunnel** → dán token → **Bật Tunnel**. Panel tạo tunnel, cài cloudflared từ kho chính thức
   của Cloudflare và chờ kết nối.
4. Đánh dấu các tên miền rồi bấm **Đưa ra internet**. Panel tạo bản ghi DNS. Nếu tên miền đang trỏ nơi khác, panel hỏi trước
   khi thay; khi gỡ khỏi Tunnel, bản ghi cũ được khôi phục. Bản ghi MX và TXT không bị đụng tới.

Không cần cấp SSL cho website đi qua Tunnel: Cloudflare lo HTTPS, và tự chuyển http sang https.

## Cần biết

- Máy chủ chỉ cần kết nối **đi ra** cổng 7844 (TCP và UDP).
- Chỉ website và trang quản trị đi qua Tunnel. Email, FTP, SSH, phpMyAdmin, Adminer và Webmail thì không.
- Gói miễn phí giới hạn mỗi lần tải lên 100 MB, kể cả khi dùng trình quản lý file của panel qua Tunnel.
- Chứng chỉ miễn phí của Cloudflare chỉ gồm `example.com` và `*.example.com`. Tên miền như `a.b.example.com` cần chứng chỉ
  nâng cao (trả phí).
- Mọi tên miền phải nằm trong cùng một tài khoản Cloudflare với tunnel. Khách tự giữ tên miền ở tài khoản khác thì không dùng
  chung tunnel này được.
- Website và ứng dụng nhận đúng IP của khách truy cập. Nhưng vì mọi kết nối đến từ cloudflared, **chặn IP ở tường lửa của
  panel không có tác dụng với khách đi qua Tunnel**: hãy chặn ở Cloudflare (Security → WAF). Giới hạn số yêu cầu mỗi IP và
  khóa đăng nhập sai của panel vẫn có tác dụng.
- Xóa website hoặc tên miền phụ thì panel tự gỡ khỏi Tunnel trong vài phút.
- Quy tắc bạn tự thêm cho tunnel này trên trang Cloudflare được giữ nguyên.

## Trang quản trị qua Tunnel

Không bật thì trang quản trị không ra internet. Muốn quản lý từ xa, nhập một tên miền riêng (ví dụ `panel.example.com`) ở cuối
trang. Hãy dùng mật khẩu mạnh, bật xác thực 2 bước, và nên thêm Cloudflare Access trước địa chỉ này.

## Khi có lỗi

- **Chưa kết nối:** trang hiện log của cloudflared. Thường do mạng chặn cổng 7844. Bấm **Sửa chữa / cập nhật** sau khi xử lý.
- **DNS không còn trỏ về Tunnel:** bản ghi đã bị sửa trên Cloudflare. Đánh dấu và bấm **Đưa ra internet** lại.
- **Token hết hạn hoặc bị thu hồi:** website vẫn chạy; bấm **Đổi token** để tiếp tục thêm, gỡ tên miền.
- **Lỗi 1033 hoặc 502 của Cloudflare:** cloudflared không chạy. Xem `systemctl status xpanel-tunnel`.
