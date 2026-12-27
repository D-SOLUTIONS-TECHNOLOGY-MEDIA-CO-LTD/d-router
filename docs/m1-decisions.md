# Quyết định trong M1 và việc còn lại

Các quyết định dưới đây được đưa ra trong lúc làm M1, khi bản thiết kế hoặc kế hoạch chưa nói rõ, hoặc khi bản dựng cho thấy cần làm khác. Cột cuối là cái giá phải trả nếu chọn sai.

## Dịch format

| Quyết định | Lý do | Nếu sai |
|---|---|---|
| `max_tokens` mặc định gửi tới Anthropic là 32000, thay cho 8192 | Codex dừng hẳn khi chạm giới hạn | Model cũ có giới hạn thấp hơn trả 400 |
| Với OpenAI, đổi `max_tokens` thành `max_completion_tokens` | Model mới của OpenAI từ chối tên cũ | Sửa một tên trường |
| Tự bật `cache_control` khi dịch sang Anthropic | Phiên dài không phải trả đủ giá đầu vào ở mỗi lượt | Request lẻ trả giá ghi cache 1,25 lần |
| Bỏ khối thinking không có chữ ký khi gửi tới Anthropic | Anthropic từ chối lịch sử do nhà cung cấp khác sinh ra | Mất phần suy luận trong lịch sử |
| Tham số tool hỏng trong lịch sử được bọc lại, không báo lỗi | Một lời gọi hỏng sẽ làm lỗi cả phiên | Một mục lịch sử lạ |
| Lời gọi tool bị cắt do hết độ dài kết thúc bằng `max_tokens` | Giống API gốc; báo lỗi sẽ gây vòng lặp thử lại | Công cụ thấy JSON dở dang |
| Thêm `Hints` để dịch hai chiều tool dạng `custom` của Codex | Không mất thông tin khi dịch về | Đổi chữ ký hàm nội bộ |
| Bộ nhớ đệm suy luận theo dõi luồng qua `Watch` | Lấy dữ liệu mà không làm chậm stream | Không ảnh hưởng người dùng |
| Còn lại chỉ system prompt thì coi là request không hợp lệ | Không có hội thoại để gửi | Công cụ nhận 400 |
| DeepSeek: điền `reasoning_content` rỗng khi thiếu | DeepSeek từ chối vòng tool do nhà cung cấp khác bắt đầu | Địa chỉ tùy chỉnh trỏ tới DeepSeek không được áp dụng |
| OpenRouter: dùng endpoint Messages cho model `anthropic/`, Chat cho model khác | Giữ nguyên thinking và cache của Claude Code; model khác từ chối một số tool | Model khác không dùng được tính năng riêng của Messages |

## Chuyển khi lỗi

| Quyết định | Lý do | Nếu sai |
|---|---|---|
| Streaming: 30 giây kết nối, 5 phút gửi, 30 giây chờ header, 5 phút không có dữ liệu thì dừng | Request lớn không bị tính thời gian gửi vào 30 giây | Chuyển chậm hơn khi gửi bị treo |
| Mọi mục lỗi do key thì trả 502, không trả 401 | 401 khiến công cụ đòi đăng nhập lại | Mã lỗi kém cụ thể |
| 400 có nội dung "key sai" (Gemini) được coi là lỗi key và chuyển tiếp | Gemini không dùng 401 | Chuyển nhầm nếu nhận diện sai |
| Thông báo lỗi 4xx của nhà cung cấp chỉ trả cho công cụ, đã che key; không ghi log | Công cụ cần nó, ví dụ để nén ngữ cảnh | Log ít thông tin hơn |
| Tạm bỏ qua theo từng model; "cần kiểm tra key" theo nhà cung cấp; hết lựa chọn thì thử lại mục đang bị bỏ qua | Một model lỗi không kéo theo model khác | Thêm một request thừa |
| `count_tokens` ước lượng bỏ qua dữ liệu ảnh base64 | Tính cả sẽ vọt lên rất cao | Ước lượng thấp khi có ảnh |
| Ghi log tên các trường bị bỏ khi dịch | Bản thiết kế yêu cầu | Không |

## Key và dữ liệu

| Quyết định | Lý do | Nếu sai |
|---|---|---|
| Giá trị cấu hình cũ nằm trong file mã hóa; Keychain chỉ giữ khóa | Mục trong Keychain bị giới hạn dung lượng | Mất mục Keychain là mất dữ liệu khôi phục |
| Đổi địa chỉ nhà cung cấp phải nhập lại key | Key cũ không bị gửi tới máy chủ mới | Thêm một bước |
| Sự cố đúng lúc giữa lưu key mới và lưu địa chỉ mới có thể ghép sai cặp; chấp nhận | Khoảng thời gian rất ngắn | Người dùng nhập lại key |
| File cấu hình đang có quyền 0644 được giữ nguyên quyền | Theo bản thiết kế | Người dùng khác trên cùng máy đọc được key local và dùng hạn mức |
| `--secrets dev` lưu key không mã hóa, có cảnh báo | Để thử trên máy không có Keychain | Chỉ dành cho phát triển |
| Lọc header theo tên, không dùng danh sách cho phép | Tính năng mới của công cụ vẫn chạy | Mã bí mật dưới tên vô hại vẫn tới nhà cung cấp |

## Cấu hình công cụ

| Quyết định | Lý do | Nếu sai |
|---|---|---|
| Cài đặt vượt mặt D-Router (Bedrock, Vertex, model cố định, header gateway, `apiKeyHelper`) được gỡ tạm, trả lại khi ngắt | Nếu để lại, công cụ đi vòng hoặc gửi nhầm thông tin đăng nhập | Người dùng thấy cài đặt tạm biến mất; có trong bản xem trước |
| Từ chối `settings.json` của Claude Code có chú thích hoặc dấu phẩy thừa | Claude Code bỏ qua cả file và chạy bằng gói thuê bao | Người dùng phải xóa chú thích |
| Địa chỉ và key trong file sau khi ngắt luôn cùng nguồn; nếu không được thì giữ lại và báo | Key không bị gửi tới máy chủ khác | Người dùng tự nhập lại |
| Mọi phần của D-Router đã bị xóa khỏi file thì bấm ngắt vẫn đưa về giá trị gốc | "Ngắt" nghĩa là về trạng thái ban đầu | Giá trị người dùng tự xóa quay lại |
| Codex: `model_context_window = 128000` nếu người dùng chưa đặt | Codex giả định 272000 cho model lạ | Model lớn bị nén sớm |
| Một thư mục dữ liệu chỉ có một tiến trình ghi | CLI và ứng dụng không ghi đè nhau | Lệnh ghi bị từ chối khi `serve` đang chạy |
| Bản ghi kết nối tạo trước commit `3f0945c` không được hỗ trợ riêng | Chưa phát hành bản nào | Bản dựng thử cũ: hãy ngắt công cụ trước khi cập nhật |

## Quy trình và mã nguồn

- `Models` được thêm vào engine cho CLI và giao diện; `toolconfig.go` được tách thành nhiều file.
- `main` được tạo lại thành một commit gốc công khai trước khi đẩy lên lần đầu.
- Commit dùng danh tính trung tính; có thể đổi tác giả trước khi merge.

## Lỗi nhỏ đã chấp nhận

- SSE dùng CR đơn không được hỗ trợ.
- `max_tokens`, `top_p` không được kiểm kiểu khi gửi tới Anthropic; lỗi 400 của nhà cung cấp tới công cụ.
- Hai lời gọi cùng tên, không ID, tham số đầu rỗng bị gộp làm một.
- ID tool do D-Router tự sinh không khớp được với bộ nhớ đệm suy luận.
- Lỗi dạng mảng `detail` (FastAPI) chỉ có thông báo chung.
- Codex: sau một sự cố đúng lúc đang ghi, `model_context_window` có thể không được đặt; bảng con đầu tiên có thể trở về sau bảng cha.
- `port` không nhắc tới công cụ có file cấu hình đang sai cú pháp; `status` báo sau khi file được sửa.
- `status` có thể nhận nhầm một D-Router dùng thư mục dữ liệu khác trên cùng cổng.

## Còn phải làm

### Trước khi coi M1 là xong

- Chạy test `live` trực tiếp với Anthropic, OpenAI và Gemini (đã chạy với DeepSeek và OpenRouter), nhất là vòng tool thiếu dữ liệu suy luận của Gemini.
- Trên Mac thật: nhà cung cấp tùy chỉnh không có key, cổng bị ứng dụng khác chiếm ở `0.0.0.0:20777`, đóng cửa sổ Terminal.
- Codex: cách xử lý sự kiện `error` so với `response.failed`; sub-agent (`agent_message`) chưa được hỗ trợ.

### Trước khi phát hành bản đầu tiên

- Kèm thông báo giấy phép của các thư viện được liên kết.
- OpenCode: gỡ tạm `options.headers` như `http_headers` của Codex. Hiện header thêm vào khi đang kết nối có thể nằm cạnh địa chỉ gốc sau khi ngắt.
- Mỗi khi thêm một cài đặt cần gỡ tạm, xử lý bản ghi của phiên bản cũ; hiện bản ghi cũ làm mất địa chỉ gốc.

### M2

- Engine: lỗi gần nhất của từng nhà cung cấp, "thử lại", trạng thái và xem trước công cụ, 4 ký tự cuối của key, báo thay đổi, khôi phục từ bản sao lưu.
- Ghi log khi từ chối request (sai key, sai đường dẫn, đang tạm dừng). Hiện `serve` im lặng, người dùng không biết công cụ có gọi tới hay không.
- Keychain, cập nhật: xem [m0-results.md](m0-results.md).
- Ngắt công cụ được khi cơ sở dữ liệu cài đặt bị hỏng (hiện `tool list`, `tool disconnect`, `status` đều lỗi).
- Độ dài ngữ cảnh theo từng model; gợi ý model cho người mới.
- Làm sạch tên tool cho Anthropic; quyết định cách đếm request đã hủy.
- Ghim GitHub Actions theo commit và thêm `govulncheck`.
