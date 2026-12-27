# Thử app macOS (M2)

Hướng dẫn này dành cho người thử trên máy Mac. Bản thử chưa có chữ ký của Apple.

## Đã kiểm tra tự động trên macOS

Mỗi lần có thay đổi, CI đóng gói `.dmg` rồi chạy `desktop/build/smoke.sh` với một nhà cung cấp giả. Lần đầu đạt là ở commit `e03b1fa`:

- App chạy được sau khi chép vào Applications, có đủ bản arm64 và x86_64, server trả lời sau 0,7 giây.
- Cửa sổ hiện; yêu cầu không có key bị từ chối; yêu cầu có key được trả lời.
- Mở lần hai không tạo thêm tiến trình; thoát sạch khi không có công cụ kết nối.
- Còn công cụ kết nối thì có hộp thoại, app vẫn phục vụ trong lúc hỏi; nhận tín hiệu dừng thì thoát không hỏi.
- Không có key trong log.

## Chuẩn bị

1. Tải `D-Router-macos` ở cuối trang của lần chạy `desktop` mới nhất trong mục Actions trên GitHub (cần đăng nhập), rồi giải nén để lấy file `.dmg`.
2. Mở `.dmg`, bấm đúp D-Router. macOS chặn ở lần đầu: mở Cài đặt hệ thống, Quyền riêng tư & Bảo mật, phần Bảo mật, bấm "Vẫn mở".
3. Nếu `drouter serve` đang chạy ở Terminal thì dừng nó trước. App dùng chung cài đặt và key với bản dòng lệnh. Vì vậy, để thử đúng "lần mở đầu", hãy ghi lại các bước còn hiện ra nếu máy đã có sẵn nhà cung cấp.

## Việc cần thử

| Mã | Việc | Đạt khi | Kết quả |
|---|---|---|---|
| M1 | Mở app ngay trong `.dmg`, bấm "Chuyển vào Applications" | App đóng rồi tự mở lại từ Applications, không bị macOS hỏi lại | Chưa thử |
| M2 | Làm hết ba bước với key thật, rồi hỏi một câu bằng Claude Code trong phiên mới | Dưới 5 phút tính từ lúc mở `.dmg` | Chưa thử |
| M3 | Chọn Anthropic làm nhà cung cấp, nhờ Claude Code đọc và sửa một file | File đúng như yêu cầu | Chưa thử |
| M4 | Rút sạc, đóng cửa sổ D-Router (không thoát), chạy lệnh bên dưới | Dòng cuối ghi khoảng nghỉ lớn nhất không quá 2 giây | Chưa thử |
| M5 | Bật "Mở D-Router khi đăng nhập máy", đăng xuất rồi đăng nhập | Có biểu tượng ở thanh menu, không có cửa sổ bật lên | Chưa thử |
| M6 | Tắt D-Router trong Cài đặt hệ thống, mục Mục đăng nhập, rồi mở lại cửa sổ | Ô trong app thành tắt | Chưa thử |
| M7 | Để Claude Code còn kết nối, bấm Thoát ở thanh menu | Có hộp thoại; chọn "Ngắt kết nối rồi thoát" thì Claude Code dùng lại gói của bạn | Chưa thử |

Lệnh của M4 gửi một yêu cầu nhỏ tới D-Router mỗi giây trong 10 phút. Yêu cầu không có key nên bị từ chối ngay, không tới nhà cung cấp và không tốn tiền. Sau khi đo, trang chính có thể báo "Một chương trình gọi D-Router bằng key sai": đó là lệnh này.

```bash
python3 -c '
import time, urllib.request, urllib.error
worst = 0; last = time.time(); end = last + 600
while time.time() < end:
    try: urllib.request.urlopen("http://127.0.0.1:20777/v1/models", timeout=30)
    except urllib.error.HTTPError: pass
    now = time.time(); worst = max(worst, now - last - 1); last = now
    time.sleep(1)
print("khoang nghi lon nhat: %.2f giay" % worst)'
```
