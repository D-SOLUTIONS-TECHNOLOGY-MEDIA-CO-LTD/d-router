# M0: Bản thử kỹ thuật trên macOS

**Mục đích:** xác nhận Wails 3 làm được phần vỏ desktop trước khi viết app thật. Mã của mốc này bỏ đi sau khi dùng.

**Cần có:** máy Mac với Xcode Command Line Tools, Go 1.27, Node 22. Phần 5 cần thêm Developer ID.

**Phiên bản:** `github.com/wailsapp/wails/v3` v3.2.0.

| # | Thử | Đạt khi |
|---|---|---|
| 1 | Icon trên menu bar, menu "Mở / Tạm dừng / Thoát"; đóng cửa sổ | App vẫn chạy, icon Dock ẩn, mở lại được cửa sổ |
| 2 | `app.Autostart.Enable()`, đăng xuất rồi đăng nhập | App tự chạy, không bật cửa sổ; `Disable()` có tác dụng |
| 3 | HTTP server trong cùng tiến trình trả SSE 10 phút khi cửa sổ đóng | Không đứt, không bị App Nap làm chậm |
| 4 | Ghi, đọc, xóa secret 4 KB bằng `zalando/go-keyring` | Hoạt động sau khi khởi động lại; ghi nhận có hộp thoại hỏi quyền hay không, kể cả sau khi cập nhật app |
| 5 | Build universal `.dmg`, ký, notarize, tải về trên máy Mac khác | Mở bằng double-click, không có cảnh báo chặn |
| 6 | Updater từ v0.0.1 lên v0.0.2 qua GitHub Releases | App khởi động lại đúng bản mới, chữ ký còn hợp lệ; file bị sửa một byte thì bị từ chối |
| 7 | Mở app lần hai | Đưa cửa sổ đang chạy lên trước |

**Kết quả cần ghi lại:** đạt/không đạt từng dòng, phiên bản macOS tối thiểu, kích thước `.dmg`, RAM khi cửa sổ đóng.

**Quyết định:** dòng 1, 2, 3 hoặc 4 không đạt và không có cách sửa thì chuyển vỏ sang Tauri 2, engine chạy dạng sidecar. Dòng 5 và 6 có thể dời đến trước M3 nếu chưa có Developer ID.
