# Kết quả M0

Kế hoạch: [2026-12-27-m0-macos-spike.md](superpowers/plans/2026-12-27-m0-macos-spike.md). Mã thử nằm trên nhánh `m0-spike`, không merge.

**Trạng thái: chưa xong.** Phần tự động đã chạy; phần cần máy Mac thật (B) và phần ký (C) chưa chạy.

**Kết luận tạm:** chưa có lý do bỏ Wails 3. Quyết định cuối cần B1 và B2.

Phần A chạy trên GitHub Actions, macOS 26.7.3, Apple Silicon, app ký ad-hoc: [lần chạy 52126938583](https://github.com/D-SOLUTIONS-TECHNOLOGY-MEDIA-CO-LTD/d-router/actions/runs/52126938583).

| Mã | Phép thử | Kết quả |
|---|---|---|
| A0 | App mở được, cửa sổ hiện | Đạt, có ảnh chụp |
| A1 | Hiện, đóng, ẩn cửa sổ; icon Dock đi theo; app vẫn chạy | Đạt |
| A2 | Mở lần hai | Đạt: một tiến trình, cửa sổ hiện lên |
| A3 | RAM khi ẩn cửa sổ | App 97 MB, WebKit 69 MB (cộng RSS, có phần dùng chung bị đếm hai lần) |
| A4 | Keychain giữ dữ liệu qua lần mở lại: 1 byte, 2.900 byte, rỗng, tiếng Việt nhiều dòng | Đạt |
| A5 | 4.096 byte | Bị từ chối với lỗi rõ ràng, đúng dự đoán |
| A5 | Keychain đang khóa | **Không đạt:** macOS hỏi mật khẩu, lời gọi chờ đến khi người dùng trả lời. Hộp thoại ghi "security wants to use...", không có tên app |
| A6 | Chương trình khác đọc secret | **Đọc được, không bị hỏi** |
| A7 | Stream 10 phút khi ẩn cửa sổ | Đạt hai lần: 600 sự kiện, khoảng cách lớn nhất 1,03 và 1,27 giây. Máy CI không dùng pin nên chưa nói gì về App Nap |
| A8 | Cập nhật 0.0.1 lên 0.0.2 | Đạt: vài giây, cùng đường dẫn, chữ ký hợp lệ, đọc lại được secret |
| A9 | Bản mới ký hợp lệ nhưng thoát ngay khi mở | **Người dùng mất app:** bản hỏng nằm trong `/Applications`, bản cũ không còn |
| A10 | File cập nhật bị sửa một byte | Bị từ chối (sai mã băm) |
| A11 | Manifest không có chữ ký | Bị từ chối |
| A12 | Manifest ký bằng khóa khác | Bị từ chối |
| A13 | `.dmg` cho hai kiến trúc | Đạt: 12,8 MB, macOS tối thiểu 13.0. Bản Intel chưa chạy thử |
| A14 | Bật, tắt tự chạy | Đạt, qua `SMAppService`. Mở bằng tay thì `atLogin` là false, đúng |
| B1-B5 | Máy Mac thật | Chưa chạy |
| C1-C3 | Developer ID, notarize | Chưa chạy |

## Điều rút ra cho M2

- **Keychain.** `go-keyring` gọi `/usr/bin/security`, nên macOS coi `security` là chủ của secret. Hệ quả là A6 và tên lạ trong hộp thoại ở A5. Hướng khác là gọi thẳng Keychain API; khi đó quyền đọc gắn với chữ ký của app, nên cần Developer ID để đánh giá. Chủ dự án quyết định trước khi viết phần lưu key của M2.
- **Không chờ Keychain ở luồng giao diện.** Lời gọi có thể chờ người dùng vô hạn.
- **Cập nhật.** Updater của Wails kiểm chữ ký của file nhưng không kiểm bản mới có chạy được không. M2 cần giữ bản cũ và quay lại khi bản mới không khởi động được, hoặc chấp nhận rủi ro này và thử kỹ từng bản phát hành.
- **Dùng provider `endpoint`** với manifest đã ký, không dùng provider `github`.
