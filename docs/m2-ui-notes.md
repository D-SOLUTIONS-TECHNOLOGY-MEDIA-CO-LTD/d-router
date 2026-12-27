# Ghi chú giao diện M2

Bản thiết kế yêu cầu xem lần mở đầu của OmniRoute trước khi làm M2. Đã xem ngày 2026-12-27, chỉ qua tài liệu và ảnh công khai, chưa cài và chạy thử:

- [README](https://github.com/diegosouzapw/OmniRoute#readme), mục "Install, connect a provider, then route through one endpoint"
- [Electron Desktop Guide](https://github.com/diegosouzapw/OmniRoute/blob/HEAD/docs/guides/ELECTRON_GUIDE.md)
- [Setup Guide](https://github.com/diegosouzapw/OmniRoute/blob/HEAD/docs/guides/SETUP_GUIDE.md)
- Ảnh `docs/screenshots/MainOmniRoute.png`

## Nên học

1. **Có hướng dẫn từng bước ngay lần đầu.** `omniroute setup` và trình hướng dẫn trong dashboard dẫn người dùng qua mật khẩu và nhà cung cấp đầu tiên. D-Router làm việc này trong app, ba bước.
2. **Xem trước khi ghi file.** Các lệnh cấu hình có `--dry-run`, in đúng những gì sẽ đổi. D-Router hiện danh sách thay đổi trước nút kết nối.
3. **Mặc định đủ để chạy.** Model `auto` cho phép gọi ngay sau khi có nhà cung cấp. D-Router gợi ý sẵn model chính và model nhanh theo từng hãng.

## Nên tránh

1. **Người dùng tự tạo và sao chép key nội bộ.** Sau khi kết nối nhà cung cấp phải vào Dashboard, tạo key, rồi dán vào công cụ. D-Router tự tạo key này và tự ghi vào công cụ.
2. **Quá nhiều mục ngay từ đầu.** Thanh bên trong ảnh có 11 nhóm (Omniproxy, Analytics, Costs, Monitoring, Dev Tools, Agentic Features...), riêng Analytics có 8 trang, và tài liệu nói tới 22 chiến lược định tuyến. D-Router có ba màn hình và một quy tắc: thử theo thứ tự.
3. **Thuật ngữ của người làm ra nó.** "Combo Health", "Route Trace", "I/O ratio" không nói cho người mới biết việc của họ có chạy không. Màn hình chính của D-Router trả lời ba câu: có chạy không, model nào đang trả lời, công cụ nào đang dùng.

## Hướng thiết kế của D-Router

- Danh sách model vẽ như một tuyến đường: trạm đang trả lời sáng, trạm dự phòng nối bằng nét đứt, trạm lỗi bị bỏ qua. Hình này diễn tả đúng cách engine hoạt động, nên không cần giải thích "tự chuyển khi lỗi".
- Chữ dùng Be Vietnam Pro (giấy phép OFL 1.1), đóng gói sẵn trong app, không tải từ mạng.
- Màu có nghĩa: xanh là đang chạy, vàng là cần để ý, đỏ là đang hỏng. Không dùng ba màu này để trang trí.
