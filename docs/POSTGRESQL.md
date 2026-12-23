# Nâng cấp phiên bản PostgreSQL của khách

Áp dụng cho cluster `customers` (127.0.0.1:5433) chứa database của website. Database của chính panel
(cổng 5432) là cluster khác, không bị đụng tới.

## Có cần nâng cấp không?

Thường là không. Mỗi phiên bản chính được PostgreSQL vá lỗi khoảng 5 năm; bản vá của phiên bản đang
dùng đến từ kho APT, không cần nâng cấp phiên bản chính. Chỉ nên nâng cấp khi phiên bản sắp hết hỗ trợ
hoặc ứng dụng cần tính năng mới.

## Cách làm

1. Kiểm tra ứng dụng và thư viện kết nối database hỗ trợ phiên bản mới.
2. Tạo snapshot VPS, chọn lúc vắng khách.
3. **Ứng dụng → PostgreSQL**, chọn phiên bản có chữ *(nâng cấp)*, bấm **Nâng cấp lên…** và xác nhận.

Website dùng PostgreSQL mất kết nối database trong lúc chuyển dữ liệu. Thời gian tùy dung lượng và tốc
độ ổ đĩa: 0,8 GB mất khoảng 5 giây trên VPS thử nghiệm. Tên database, user, mật khẩu, cổng, extension
và giới hạn kết nối giữ nguyên. Ứng dụng giữ kết nối lâu dài phải biết tự kết nối lại.

## Panel làm gì

- Từ chối nếu ổ đĩa không đủ chỗ cho một bản sao dữ liệu (dung lượng dữ liệu + 20% + 1 GB).
- Cài gói phiên bản mới, kể cả gói extension tương ứng, trước khi ngưng database.
- Chờ tối đa 2 phút cho sao lưu/khôi phục PostgreSQL đang chạy; sao lưu bắt đầu sau đó sẽ đợi nâng cấp xong.
- Ngưng cluster cũ, **sao chép** dữ liệu sang phiên bản mới bằng `pg_upgradecluster --method=upgrade`.
- Nếu có lỗi, agent bị ngắt hoặc máy khởi động lại giữa chừng: bỏ bản mới, chạy lại bản cũ.
- Không cho cập nhật panel hoặc khởi động lại máy từ panel trong lúc nâng cấp.

## Sau khi nâng cấp

Dữ liệu của phiên bản cũ được giữ nguyên và tắt; nó chiếm dung lượng như trước. Khi website đã chạy ổn
định vài ngày, xóa nó bằng nút thùng rác ở mục **Dữ liệu cũ** trong thẻ PostgreSQL.

Không có nút hạ phiên bản: dữ liệu ghi sau khi nâng cấp chỉ có ở bản mới. Nếu ứng dụng không chạy được
với phiên bản mới, khôi phục snapshot hoặc nhập lại bản sao lưu.

Nhật ký chi tiết: tác vụ trong panel và `/var/log/postgresql/`.
