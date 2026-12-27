# Thiết kế: ứng dụng AI router cho người mới (macOS trước)

- Ngày: 2026-12-27
- Trạng thái: đã duyệt 2026-12-27
- Tên sản phẩm: **D-Router** (Quyết định). Trong tài liệu gọi tắt là **App**
- Nhãn: "(Quyết định)" = chủ dự án đã chốt; "(Đề xuất)" = lựa chọn của người viết, có thể sửa

## 1. Mục đích

9router giải quyết đúng nhu cầu (một endpoint local, nhiều nhà cung cấp AI, tự chuyển khi lỗi) nhưng khó với người mới: phải có Node và Terminal, dùng mật khẩu mặc định `123456`, nhiều khái niệm (combo, proxy pool, MITM, translator), danh sách model trả về 1.161 mục ngay cả khi chưa kết nối nhà cung cấp nào (đo trên v0.6.5).

App cho người dùng tải về, mở lên, dán một API key và dùng được với công cụ code của họ mà không mở Terminal.

**Tiêu chí thành công của v1:** người chưa từng dùng AI router, trên máy Mac chưa cài Node/Go, đi từ mở file `.dmg` đến request đầu tiên chạy qua Claude Code hoặc Codex trong tối đa 5 phút, không cần hướng dẫn ngoài App. Đo với ít nhất 5 người đã cài sẵn công cụ code và có API key còn dùng được. App v1 không cài hộ công cụ, chỉ dẫn link.

## 2. Phạm vi

### Đã chốt (Quyết định)

- Phát hành công khai.
- Chỉ dùng API key. Không đăng nhập gói thuê bao, không cookie web, không nhà cung cấp "miễn phí không cần đăng nhập".
- Viết bằng Go hoặc Rust, không dùng Electron.
- macOS trước, mã nguồn chạy được trên Windows và Linux về sau.

### Có trong v1 (Đề xuất)

| Nhóm | Nội dung |
|---|---|
| Nhà cung cấp | OpenAI, Anthropic, Gemini (AI Studio), OpenRouter, DeepSeek, và "Tùy chỉnh" (URL tương thích OpenAI + key) |
| Công cụ tự cấu hình | Claude Code, Codex CLI, OpenCode |
| Công cụ khác | Màn hình "Kết nối thủ công": copy URL, key, tên model |
| API vào | `POST /v1/chat/completions`, `POST /v1/responses`, `POST /v1/messages`, `POST /v1/messages/count_tokens`, `GET /v1/models` |
| Định tuyến | Danh sách model có thứ tự, tự chuyển khi lỗi |
| Theo dõi | Số request, token, lỗi gần nhất theo nhà cung cấp |
| Hệ thống | Menu bar, tự chạy khi đăng nhập máy, tự cập nhật, tiếng Việt và tiếng Anh |

### Không làm trong v1

OAuth gói thuê bao, MITM, tunnel/remote access, cloud sync, nhiều người dùng, nén token (RTK), media (ảnh, TTS, STT), embeddings, import dữ liệu 9router, tính tiền theo giá model.

### Điều sẽ khiến sản phẩm thất bại dù chạy đúng kỹ thuật

- Người mới gặp thuật ngữ như "combo", "translator", "executor".
- App làm hỏng hoặc làm mất cấu hình sẵn có của công cụ.
- API key bị lộ qua file, log hoặc mạng LAN.

## 3. Các phương án đã cân nhắc

| Phương án | Ưu điểm | Nhược điểm |
|---|---|---|
| Electron bọc engine 9router | Ít việc nhất, có sẵn khoảng 150 nhà cung cấp | Nặng; kéo theo phần OAuth không được dùng. **Chủ dự án không chọn** |
| Rust + Tauri 2 | Framework desktop trưởng thành, có sẵn plugin updater, autostart, single-instance | Phần dịch format phải tự viết từ đầu; Rust khó tuyển và chậm hơn khi sửa theo thay đổi của API |
| **Go + Wails 3 (chọn)** | Một tiến trình, một binary; `net/http` hợp với proxy streaming; có mã Go MIT để tham khảo phần dịch format | Wails 3 mới stable, ít được kiểm chứng hơn Tauri |

Chủ dự án chốt "Go/Rust"; chọn Go là đề xuất của người viết. Lý do quyết định: việc tốn công nhất là dịch format giữa các API, không phải cửa sổ desktop. [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) (Go, MIT) đã có phần dịch Anthropic Messages sang OpenAI (khoảng 2.000 dòng) và Responses sang OpenAI Chat (khoảng 4.000 dòng).

Không nhúng nguyên CLIProxyAPI: dự án gần 500.000 dòng, chứa OAuth và cơ chế giả dạng client, và phần cần dùng nằm trong `internal/` nên không import được từ ngoài. Chỉ chép có chọn lọc, giữ copyright notice trong `THIRD_PARTY_NOTICES.md`. 9router (JS, MIT) dùng làm tài liệu đối chiếu hành vi.

**Phương án lùi:** nếu Wails 3 không qua mốc M0, giữ engine Go và chuyển vỏ sang Tauri 2 chạy engine dạng sidecar. Vì vậy engine không được import Wails.

## 4. Kiến trúc

```
App (một tiến trình Go)
├── Vỏ desktop (Wails 3): cửa sổ, menu bar, autostart, updater
├── UI (React + TypeScript, WebView hệ thống) -- gọi Go qua Wails bindings
└── Engine (package Go độc lập)
    ├── server      HTTP tại 127.0.0.1:20777
    ├── router      chọn nhà cung cấp, chuyển khi lỗi
    ├── translate   dịch request, response, stream
    ├── provider    gọi API từng nhà cung cấp
    ├── toolconfig  đọc, sao lưu, ghi, khôi phục cấu hình công cụ
    ├── secrets     Keychain
    └── store       SQLite: cài đặt, nhà cung cấp, thống kê
```

- UI không gọi HTTP quản trị. Engine chỉ mở các endpoint `/v1/*`, nên không có dashboard web, không có mật khẩu quản trị.
- Đóng cửa sổ thì App vẫn chạy ở menu bar. "Thoát" mới dừng engine.
- SQLite dùng `modernc.org/sqlite` (không cần CGO cho phần này). Dữ liệu macOS ở `~/Library/Application Support/<App>/`.

### 4.1 Cổng và xác thực

- Chỉ bind `127.0.0.1`. v1 không có tùy chọn mở ra LAN.
- Cổng mặc định 20777, khác 9router (20128) để chạy song song. Nếu cổng bận: báo tên lỗi và cho chọn cổng khác. Không tự đổi cổng âm thầm, vì cấu hình công cụ đang trỏ vào cổng cũ. Khi người dùng đổi cổng, App ghi lại cấu hình các công cụ đang kết nối.
- App sinh ngẫu nhiên một key local. Mọi request `/v1/*` phải có key này, kể cả từ localhost, qua `Authorization: Bearer` hoặc `x-api-key`.
- Từ chối request có header `Origin`, và request có `Host` khác `127.0.0.1`/`localhost`, để giảm rủi ro trang web gọi vào engine.

### 4.2 Lưu key

- API key của nhà cung cấp và key local lưu trong Keychain, không ghi vào SQLite hay log. M0 đo được: với thư viện hiện tại, chương trình khác của cùng người dùng đọc được các key này mà không bị hỏi (xem `docs/m0-results.md`). (9router lưu key nhà cung cấp dạng plaintext trong SQLite; đã kiểm chứng.)
- Key local vẫn phải ghi vào file cấu hình của công cụ. Key này chỉ dùng được với engine trên máy đó.
- UI chỉ hiển thị 4 ký tự cuối của key nhà cung cấp.

### 4.3 Định tuyến

Người dùng thấy hai danh sách có thứ tự, mỗi mục là một model của một nhà cung cấp:

- **Model chính** (`main`): việc code thông thường.
- **Model nhanh** (`fast`): việc nhẹ chạy nền. Để trống thì dùng `main`.

`GET /v1/models` trả `main`, `fast` và các model người dùng đã thêm theo dạng `provider/model`. Gọi trực tiếp `provider/model` thì không chuyển sang model khác. Tên model lạ trả 404 kèm danh sách hợp lệ.

Quy tắc chuyển sang mục kế tiếp:

| Tình huống | Xử lý |
|---|---|
| Lỗi mạng, quá giới hạn thời gian (xem dưới), 5xx | Chuyển; tạm bỏ qua mục đó 30 giây |
| 429 | Chuyển; tạm bỏ qua theo `Retry-After`, nếu không có thì 60 giây |
| 401, 403, 402 | Chuyển; đánh dấu nhà cung cấp "Cần kiểm tra key" đến khi người dùng sửa hoặc thử lại |
| 404 model | Chuyển; đánh dấu model không khả dụng |
| 400, 413, 422 | Không chuyển; trả lỗi về công cụ |
| Đã gửi byte nội dung đầu tiên cho công cụ | Không chuyển; kết thúc stream bằng sự kiện lỗi đúng format |

Request streaming có giới hạn riêng cho từng giai đoạn: kết nối 30 giây, gửi request 5 phút, chờ response header 30 giây; khi đang stream, 5 phút không nhận được byte nào thì dừng. Request không streaming dùng 10 phút cho toàn bộ. Hết danh sách thì trả lỗi cuối cùng cùng tóm tắt các mục đã thử. Nếu mọi mục đều lỗi do key thì trả 502, vì công cụ hiểu 401 là lỗi đăng nhập của chính nó. Mỗi nhà cung cấp có một key trong v1.

### 4.4 Dịch format

Mỗi nhà cung cấp khai báo một hoặc nhiều format gốc. Mặc định: Anthropic dùng Messages; OpenAI dùng Responses và Chat; Gemini, OpenRouter, DeepSeek, Tùy chỉnh dùng Chat (Gemini qua endpoint tương thích OpenAI). Ở M1 kiểm tra endpoint Messages gốc của OpenRouter; nếu tool call chạy đúng thì dùng để bớt một lượt dịch. Với DeepSeek giữ Chat, vì mã nguồn 9router ghi nhận endpoint Messages của họ từ chối tool do client định nghĩa.

- Cùng format: chuyển thẳng, chỉ thay model và header xác thực, giữ nguyên các trường App không biết và các header thật do công cụ gửi (ví dụ `anthropic-beta`, `User-Agent`); trừ header có tên giống thông tin đăng nhập hoặc phiên (chứa `auth`, `token`, `key`, `secret`, `cookie`, `session`, `password`, `credential`, `jwt`), kể cả `Idempotency-Key`.
- Khác format: các cặp cần có là Messages sang Chat, Responses sang Chat, Chat sang Messages, Responses sang Messages (đi qua Chat). Messages gửi tới OpenAI cũng đi qua Chat. Model OpenAI chỉ hỗ trợ Responses thì v1 chỉ cho dùng với công cụ gọi Responses, và UI ghi rõ điều này.
- Phải hỗ trợ: text, ảnh base64, system prompt, tool định nghĩa/gọi/kết quả, tool gọi song song, streaming, usage, stop reason.
- Request gửi tới Anthropic mà công cụ không đặt `max_tokens` thì dùng 32000.
- Trường không dịch được thì bỏ và ghi log cục bộ tên trường. Khối thinking không chuyển giữa hai nhà cung cấp khác nhau.
- Một số nhà cung cấp yêu cầu gửi lại dữ liệu suy luận cùng kết quả tool. Khi format của công cụ không chứa được dữ liệu này, engine giữ nó trong bộ nhớ theo tool call ID, tối đa 1 giờ và có giới hạn dung lượng, không ghi ra đĩa. M1 phải có bài thử nhiều lượt tool cho Gemini và DeepSeek.
- Tool chạy phía server của nhà cung cấp (ví dụ web search) chỉ hoạt động khi cùng format; khác format thì bỏ khỏi danh sách tool.
- `count_tokens`: chuyển thẳng nếu mục đầu của danh sách là Anthropic; ngược lại trả ước lượng (số ký tự / 4).
- Không giả dạng: App không tự tạo header nhận dạng của công cụ khác. Khi dịch khác format, App dùng User-Agent của chính mình.

### 4.5 Cấu hình công cụ

Với mỗi công cụ có 4 thao tác: phát hiện, xem trước, kết nối, ngắt kết nối.

- Trước khi ghi: sao lưu nguyên file dưới dạng mã hóa (khóa mã hóa nằm trong Keychain, giữ 3 bản gần nhất), và lưu giá trị cũ của từng khóa App sẽ sửa.
- Ghi bằng file tạm rồi rename, giữ quyền file và các khóa App không quản lý.
- File không parse được thì dừng và báo, không ghi đè.
- Ngắt kết nối: khôi phục giá trị cũ của các khóa App đã sửa. Nếu người dùng đã tự đổi khóa đó sau khi kết nối thì giữ nguyên giá trị của họ. (Chức năng reset của 9router xóa hẳn `ANTHROPIC_BASE_URL` và `ANTHROPIC_AUTH_TOKEN`, kể cả giá trị có từ trước.)
- Giá trị cũ có thể là secret, nên lưu trong file đã mã hóa ở thư mục dữ liệu của App; Keychain chỉ giữ khóa mã hóa.
- Trước khi kết nối, App báo rõ: từ lúc này công cụ dùng API key và tính tiền theo mức sử dụng, thay cho gói thuê bao đang đăng nhập (nếu có). Không chọn sẵn công cụ nào.

| Công cụ | File | Nội dung |
|---|---|---|
| Claude Code | `~/.claude/settings.json` | `env`: URL (không kèm `/v1`), token, model opus/sonnet = `main`, haiku = `fast` |
| Codex CLI | `~/.codex/config.toml` | thêm model provider, `wire_api = "responses"`, model = `main` |
| OpenCode | `~/.config/opencode/opencode.json` | thêm provider tương thích OpenAI, model = `main` |

Người thực hiện phải đối chiếu tên khóa với tài liệu hiện hành của từng công cụ khi làm. Đã đối chiếu với tài liệu ngày 2026-12-27, chưa chạy thử: Codex chỉ nhận `wire_api = "responses"`; OpenCode có hai kiểu cấu hình (`provider` + `npm` và `providers` + `package`), cần chọn theo phiên bản đang cài.

Với Claude Code phải luôn ghi cả URL và token. Nếu chỉ ghi URL, công cụ gửi token gói thuê bao qua gateway. Engine từ chối mọi request không mang key local và không bao giờ chuyển tiếp header `Authorization` của công cụ. Anthropic ghi rõ họ không hỗ trợ việc chạy Claude Code với model không phải Claude qua gateway; App hiển thị lưu ý này khi `main` hoặc `fast` là model của hãng khác.

### 4.6 Người dùng có gói thuê bao (Đề xuất)

App không nhận đăng nhập và không giữ token của gói thuê bao. Mỗi công cụ có công tắc hai chế độ:

- **Gói của bạn:** App khôi phục cấu hình gốc. Công cụ chính thức tự đăng nhập và gọi thẳng tới nhà cung cấp, không đi qua App.
- **D-Router:** công cụ gọi qua App bằng API key, có tự chuyển khi lỗi.

Chuyển chế độ bằng một nút, từ cửa sổ hoặc menu bar. App nhắc khởi động lại phiên của công cụ nếu cần. Chuyển từ gói sang API key không diễn ra tự động, vì App không thấy request khi ở chế độ gói. Đây là giới hạn được chấp nhận.

Không dùng chú thích hoặc hộp đồng ý để thay cho sự cho phép của nhà cung cấp:

| Gói | Tình trạng | Nguồn |
|---|---|---|
| Claude | Không cho bên thứ ba cung cấp đăng nhập Claude.ai hoặc định tuyến qua gói | code.claude.com/docs/en/legal-and-compliance |
| Google (Gemini CLI / Code Assist) | Truy cập bằng phần mềm bên thứ ba là vi phạm, có thể bị khóa tài khoản | google-gemini/gemini-cli, docs/resources/tos-privacy.md |
| ChatGPT | Có chương trình chính thức, nhưng điều khoản 3.1 không cho cung cấp API dùng chung cho công cụ khác (mới đọc qua trích đoạn tìm kiếm) | openai.com/policies/sign-in-with-chatgpt-terms |
| GitHub Copilot | OpenCode được hỗ trợ chính thức; chưa thấy quy định cho router | github.blog/changelog, 2026-01-16 |

Chỉ thêm đăng nhập gói khi nhà cung cấp cho phép bằng văn bản đối với trường hợp router.

## 5. Giao diện

### Lần mở đầu

```
Bước 1/3  Chọn nhà cung cấp
  [OpenRouter]  [OpenAI]  [Anthropic]  [Gemini]  [DeepSeek]  [Khác]
  API key: [________________]   Lấy key ở đâu? (mở trang của nhà cung cấp)
  Key hợp lệ. Model chính: [gợi ý sẵn v]

Bước 2/3  Kết nối công cụ
  [ ] Claude Code   đã cài    Xem thay đổi
  [ ] Codex         đã cài    Xem thay đổi
  [ ] OpenCode      chưa cài
  Lưu ý: công cụ sẽ tính tiền theo API key, không dùng gói thuê bao.
  Công cụ khác: kết nối thủ công

Bước 3/3  Thử
  [Gửi thử]   Trả lời sau 1,2 giây qua OpenRouter
  [Hoàn tất]
```

- Kiểm tra key bằng API liệt kê model của nhà cung cấp. Với OpenRouter dùng endpoint xem thông tin key vì danh sách model là công khai. Mất mạng và key sai là hai thông báo khác nhau.
- Bước 3 gửi một request rất ngắn qua engine tới `main`; nút ghi rõ thao tác này có thể tốn một ít token.
- Có thể bỏ qua bước 2 và 3.

### Màn hình chính

```
  Đang chạy                                   [Tạm dừng]
  Model chính   1. OpenRouter / ...    2. DeepSeek / ...    [Sửa]
  Model nhanh   1. Gemini / ...                              [Sửa]
  Nhà cung cấp  OpenRouter: tốt | DeepSeek: cần kiểm tra key
  Công cụ       Claude Code   ( ) Gói của bạn  (o) D-Router
  Hôm nay       128 request | 1,2 triệu token | 3 lần tự chuyển
```

Các màn hình còn lại: Nhà cung cấp, Công cụ, Lịch sử, Cài đặt (ngôn ngữ, tự chạy, cổng, cập nhật, xuất log).

"Tạm dừng" làm engine trả 503 với thông báo rõ ràng, không ngắt kết nối công cụ. Khi thoát App mà công cụ còn kết nối, công cụ sẽ lỗi: hộp thoại thoát nhắc điều này và có nút "Ngắt kết nối công cụ rồi thoát". Kéo App vào Thùng rác không kích hoạt hộp thoại nào, nên đây là giới hạn được chấp nhận trong v1; Cài đặt có mục "Chuẩn bị gỡ cài đặt" và trang hỗ trợ có hướng dẫn khôi phục thủ công.

Lỗi hiển thị theo cấu trúc: chuyện gì xảy ra, cần làm gì, nút hành động. Mã lỗi gốc nằm trong "Chi tiết".

## 6. Quyền riêng tư

- Không thu thập telemetry trong v1. App chỉ gọi mạng tới nhà cung cấp đã cấu hình và máy chủ cập nhật.
- Lịch sử chỉ lưu thời gian, model, nhà cung cấp, token, thời lượng, mã lỗi. Không lưu prompt hoặc câu trả lời. Giữ 30 ngày.
- Log xuất ra để hỗ trợ phải che key và không chứa nội dung request.

## 7. Phát hành

- macOS: `.dmg` universal (Apple Silicon và Intel), ký Developer ID, notarize. Cần tài khoản Apple Developer của chủ dự án.
- Phiên bản macOS tối thiểu: 13, theo mức của Go 1.27 (xác định ở M0).
- Cập nhật bằng updater của Wails 3, provider `endpoint`: manifest và file cập nhật có chữ ký đặt ở GitHub Releases. Provider `github` không mang chữ ký nên không dùng. App tự so phiên bản của bản vừa tải trước khi khởi động lại, vì số phiên bản trong manifest không được ký. Cập nhật khi người dùng đồng ý.
- Danh sách model gợi ý nằm trong App và cập nhật theo bản phát hành. Danh sách đầy đủ lấy trực tiếp từ nhà cung cấp.
- Mã nguồn mở, license MIT (Đề xuất).
- Tên và logo App không dùng tên 9router, Claude, OpenAI hoặc nhà cung cấp khác; chỉ nhắc tên dạng chữ để mô tả tương thích.

## 8. Kiểm thử

- **Dịch format:** bộ request/response mẫu cho từng cặp, gồm stream bị cắt giữa chừng, tool gọi song song, ảnh, tiếng Việt bị chia giữa hai chunk.
- **Định tuyến:** server giả trả từng loại lỗi trong bảng 4.3.
- **Cấu hình công cụ:** file trống, file có sẵn cấu hình, file hỏng, người dùng sửa sau khi kết nối; kết nối rồi ngắt phải trả các khóa về giá trị ban đầu.
- **Bảo mật:** quét SQLite, log và gói log xuất ra để tìm key thử; kiểm tra engine không nhận kết nối từ IP LAN.
- **Thật:** chạy Claude Code, Codex, OpenCode qua App với từng nhà cung cấp, có tác vụ đọc và sửa file.

## 9. Thứ tự thực hiện

| Mốc | Kết quả | Điều kiện qua |
|---|---|---|
| M0 | Bản thử kỹ thuật trên Mac thật, bỏ đi sau khi dùng | Wails 3 chạy được menu bar, autostart, updater, Keychain; `.dmg` ký và notarize mở được trên máy khác |
| M1 | Engine chạy từ dòng lệnh | Claude Code và Codex hoàn thành tác vụ sửa file qua ít nhất 2 nhà cung cấp |
| M2 | App macOS đầy đủ | Đạt kiểm thử mục 8 |
| M3 | Beta kín | 5 người mới đạt tiêu chí mục 1 |
| M4 | Phát hành macOS công khai | Lỗi nghiêm trọng từ M3 đã xử lý |
| Sau v1 | Windows, Linux | Thiết kế riêng cho đóng gói và lưu key từng OS |

M0 không qua thì áp dụng phương án lùi ở mục 3. Nếu chưa có Developer ID lúc M0, phần ký dời sang trước M3, các phần khác vẫn làm.

## 10. Rủi ro

| Rủi ro | Cách xử lý |
|---|---|
| Điều khoản nhà cung cấp. [Anthropic](https://code.claude.com/docs/en/legal-and-compliance) không cho bên thứ ba cung cấp đăng nhập Claude.ai hoặc định tuyến qua gói thuê bao | Chỉ API key của chính người dùng. Điều khoản của OpenAI, Google, OpenRouter, DeepSeek [Chưa xác minh], phải đọc trước M3 |
| Dịch format sai làm hỏng tool call | Ưu tiên chuyển thẳng cùng format; bộ mẫu ở mục 8 |
| Wails 3 còn mới | Mốc M0, engine tách khỏi vỏ |
| Công cụ đổi định dạng cấu hình | Xem trước, sao lưu, luôn có kết nối thủ công |
| Đã có đối thủ: OmniRoute có app desktop cho 3 OS | Tập trung vào trải nghiệm lần đầu và tiếng Việt; cài thử OmniRoute trước M2 để so sánh |

## 11. Để người thực hiện quyết định

Cấu trúc package chi tiết, thư viện UI, schema SQLite, thư viện Keychain (gợi ý `zalando/go-keyring`), công cụ CI, cách đánh số phiên bản.
