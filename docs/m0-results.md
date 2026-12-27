# Kết quả M0

Kế hoạch: [2026-12-27-m0-macos-spike.md](superpowers/plans/2026-12-27-m0-macos-spike.md). Mã thử nằm trên nhánh `m0-spike`, không merge.

**Kết luận: giữ Wails 3.** Chủ dự án chốt ngày 2026-12-27. Các phép thử có thể khiến dự án đổi vỏ (A0, A1, A2, B1, phần tự chạy của B2) đều đạt.

Chuyển sang M2, đo trên D-Router thật:

- Stream 10 phút khi dùng pin (B3). Nếu không đạt: đặt `NSAppSleepDisabled`; nếu vẫn không đạt thì tách engine thành tiến trình riêng.
- `atLogin` sau khi đăng nhập, và trạng thái tự chạy sau khi tắt trong Mục đăng nhập (B2). Nếu không đạt: app luôn khởi động im lặng ở thanh menu.
- Ký Developer ID và notarize (C1-C3), khi có tài khoản Apple Developer. Cần trước khi phát hành công khai.

Phần A chạy trên GitHub Actions, macOS 26.7.3, Apple Silicon, app ký ad-hoc: [lần chạy 52126938583](https://github.com/D-SOLUTIONS-TECHNOLOGY-MEDIA-CO-LTD/d-router/actions/runs/52126938583).

| Mã | Phép thử | Kết quả |
|---|---|---|
| A0 | App mở được, cửa sổ hiện | Đạt, có ảnh chụp |
| A1 | Hiện, đóng, ẩn cửa sổ; icon Dock đi theo; app vẫn chạy | Đạt, qua lệnh gọi trong app. Nút đỏ thật thử ở B1 |
| A2 | Mở lần hai bằng `open -n` | Đạt: một tiến trình, cửa sổ hiện lên. Bấm đúp trong Finder đi đường khác, thử ở B1 |
| A3 | RAM khi ẩn cửa sổ | App 97 MB, WebKit 69 MB (cộng RSS, có phần dùng chung bị đếm hai lần) |
| A4 | Keychain giữ dữ liệu qua lần mở lại: 1 byte, 2.900 byte, rỗng, tiếng Việt nhiều dòng | Đạt |
| A5 | 4.096 byte | Bị từ chối với lỗi rõ ràng, đúng dự đoán. Theo mã nguồn `go-keyring`, mức dùng được là khoảng 3.000 byte |
| A5 | Keychain đang khóa | **Không đạt:** sau 10 giây chưa có trả lời, macOS đang hiện hộp thoại hỏi mật khẩu. Hộp thoại ghi "security wants to use...", không có tên app. Đo với một keychain tạm, không phải keychain đăng nhập |
| A6 | Chương trình khác đọc secret | **Đọc được, không bị hỏi**, bằng lệnh `/usr/bin/security` mà chương trình nào cũng gọi được. Chưa thử chương trình gọi thẳng Keychain API |
| A7 | Stream 10 phút khi ẩn cửa sổ | Đạt hai lần: 600 sự kiện, khoảng cách lớn nhất 1,03 và 1,27 giây. Máy CI không dùng pin nên chưa nói gì về App Nap |
| A8 | Cập nhật 0.0.1 lên 0.0.2 | Đạt: vài giây, cùng đường dẫn, chữ ký hợp lệ, đọc lại được secret |
| A9 | Bản mới ký hợp lệ nhưng thoát ngay khi mở | **Người dùng mất app:** bản hỏng nằm trong `/Applications`, bản cũ không còn |
| A9 | Tắt máy giữa lúc cập nhật | **Chưa chạy.** Theo mã nguồn, có một khoảng ngắn app cũ đã xóa mà app mới chưa vào chỗ; khi đó chỉ còn `m0.app.bak` và không có gì tự khôi phục |
| A10 | File cập nhật bị sửa một byte | Bị từ chối (sai mã băm) |
| A11 | Bản cập nhật không có chữ ký | Bị từ chối |
| A12 | Bản cập nhật ký bằng khóa khác | Bị từ chối |
| A13 | `.dmg` cho hai kiến trúc | Đạt: 12,8 MB, khai báo macOS tối thiểu 13.0. Chưa chạy thử trên Intel và trên macOS 13 |
| A14 | Bật, tắt tự chạy | Đạt, qua `SMAppService`. Mở bằng tay thì `atLogin` là false, đúng; trường hợp true chờ B2 |
| B1 | Cửa sổ, icon trên máy thật | Đạt theo quan sát của chủ dự án |
| B2 | Tự chạy sau khi đăng nhập lại | App tự chạy, theo quan sát của chủ dự án. Chưa có số đo `atLogin` sau đăng nhập, và chưa thử tắt trong Mục đăng nhập |
| B3 | Stream 10 phút khi dùng pin | **Chưa đo được:** 333 sự kiện, khoảng cách lớn nhất 1,02 giây, rồi chủ dự án thoát app. Máy đang cắm sạc |
| B4 | Cập nhật và Keychain | Đạt: bản 0.0.2 chạy, đọc lại được secret |
| B5 | Mở thẳng từ `.dmg` | macOS chạy app từ một đường dẫn tạm chỉ đọc (App Translocation). Bật tự chạy vẫn báo thành công. Cập nhật báo lỗi `read-only file system` |
| C1-C3 | Developer ID, notarize | **Chưa chạy:** chủ dự án chưa có tài khoản Apple Developer |

Phần B chạy trên máy của chủ dự án: macOS 27.4, Apple Silicon, ngày 2026-12-27.

## Điều rút ra cho M2

- **Keychain.** `go-keyring` gọi `/usr/bin/security`, nên macOS coi `security` là chủ của secret. Hệ quả là A6. Hộp thoại ở A5 mang tên `security` vì đó là chương trình đang hỏi. Hướng khác là gọi thẳng Keychain API; khi đó quyền đọc gắn với chữ ký của app, nên cần Developer ID để đánh giá. Hộp thoại mở khóa vẫn có thể hiện và vẫn làm lời gọi phải chờ [Suy luận]. Chủ dự án quyết định trước khi viết phần lưu key của M2.
- **App phải nằm trong Applications.** Khi mở từ `.dmg`, app cần nhận ra đường dẫn tạm, đề nghị chuyển vào Applications, và không cho bật tự chạy hay cập nhật trước đó. Kết quả "thành công" của tự chạy không dùng làm bằng chứng được.
- **Không chờ Keychain ở luồng giao diện.** Lời gọi có thể chờ người dùng, và `go-keyring` không đặt giới hạn thời gian.
- **Cập nhật.** Updater của Wails kiểm chữ ký của file nhưng không kiểm bản mới có chạy được không. M2 cần giữ bản cũ và quay lại khi bản mới không khởi động được, kể cả khi máy tắt giữa chừng; hoặc chấp nhận rủi ro này và thử kỹ từng bản phát hành.
- **Dùng provider `endpoint`**, không dùng provider `github`. Chữ ký chỉ phủ lên file cập nhật; số phiên bản trong manifest không được ký. Ai sửa được manifest có thể khai số phiên bản mới nhưng trỏ tới một bản cũ có chữ ký hợp lệ, và app sẽ hạ cấp. M2 cần so phiên bản trong app vừa tải với manifest và với bản đang chạy trước khi khởi động lại.
