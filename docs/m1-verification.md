# Kiểm chứng M1

Ngày chạy: 2026-12-27. Máy: Linux x86-64, Go 1.27.5, Node 22.24.

## Tóm tắt

| Nội dung | Tình trạng |
|---|---|
| Claude Code, Codex, OpenCode sửa một file qua D-Router, nhà cung cấp giả lập | Đạt trên Linux |
| Mọi cặp 3 format công cụ và 3 loại nhà cung cấp, có và không stream | Đạt (test tự động) |
| Claude Code, Codex, OpenCode sửa một file qua DeepSeek và OpenRouter thật | Đạt trên Linux |
| Anthropic gọi trực tiếp với key thật | Một câu hỏi không dùng tool đạt (xem dưới) |
| OpenAI, Gemini gọi trực tiếp với key thật | **Chưa chạy** |
| macOS | Test tự động đạt trên CI; một lần dùng thật với Claude Code đạt (xem dưới) |
| Windows | **Chưa chạy**; mã chỉ được biên dịch và `go vet` |
| Kho khóa thật của hệ điều hành | Keychain đạt trên một máy Mac. Credential Manager, Secret Service **chưa chạy**; các lần chạy trên Linux dùng `--secrets dev` |

Điều kiện qua M1 trong bản thiết kế là "qua ít nhất 2 nhà cung cấp": đạt với DeepSeek và OpenRouter thật.

## Công cụ thật, nhà cung cấp giả lập

### Cách chạy

- Mỗi lần chạy có thư mục home, `XDG_CONFIG_HOME`, `CODEX_HOME` và `--data-dir` tạm. Công cụ chạy với `env -i`, nên không thừa hưởng key hay token nào.
- Tất cả nằm trong một network namespace chỉ có loopback, nên không thể gọi ra ngoài.
- Nhà cung cấp giả lập nghe HTTPS trên loopback dưới tên miền thật (`api.openai.com`, ...) với chứng chỉ thử. D-Router chạy đúng bản build, không sửa gì. "custom" là nhà cung cấp thêm bằng `--base-url http://127.0.0.1:...`.
- Kịch bản: model yêu cầu đọc `notes.txt`, sửa file, rồi trả lời. Nội dung mới có tiếng Việt, dấu nháy, dấu `\` và emoji.

Các lệnh, với `DIR` là thư mục tạm:

```sh
echo "$KEY" | drouter --data-dir DIR --secrets dev provider add <nhà cung cấp>
drouter --data-dir DIR --secrets dev models <nhà cung cấp>
drouter --data-dir DIR --secrets dev route set main <nhà cung cấp>/<model>
drouter --data-dir DIR --secrets dev tool connect <công cụ>
drouter --data-dir DIR --secrets dev serve

claude -p --permission-mode acceptEdits "<yêu cầu>"
codex exec --skip-git-repo-check --sandbox workspace-write "<yêu cầu>"
opencode run "<yêu cầu>"

drouter --data-dir DIR --secrets dev tool disconnect <công cụ>
```

Tắt telemetry và tự cập nhật bằng biến môi trường hoặc cờ của từng công cụ. Với Claude Code, `ANTHROPIC_BASE_URL` cũng được đặt trong môi trường để phòng ngừa; token và tên model vẫn chỉ đến từ file mà `tool connect` ghi.

### Kết quả

Mọi dòng: file được sửa đúng từng ký tự, công cụ và `serve` kết thúc với mã 0.

| Công cụ | Phiên bản | Nhà cung cấp | Format gửi đi | Dịch |
|---|---|---|---|---|
| Claude Code (`@anthropic-ai/claude-code`) | 2.1.358 | anthropic | Messages | không |
| | | openai, gemini, deepseek | Chat | có |
| Codex (`@openai/codex`) | 0.180.0 | openai | Responses | không |
| | | gemini | Chat | có |
| | | anthropic | Messages | có |
| OpenCode 1 (`opencode-ai`) | 1.19.6 | custom, gemini | Chat | không |
| | | anthropic | Messages | có |
| OpenCode 2 (`@opencode/cli`) | 2.6.7 | custom, deepseek | Chat | không |
| | | anthropic | Messages | có |

Nhà cung cấp giả lập cũng kiểm tra từng request:

- key đúng của nhà cung cấp, không có key local trong header hoặc nội dung;
- mỗi kết quả tool có ID của một lời gọi trước đó;
- dữ liệu suy luận phải gửi lại (chữ ký của Gemini, `reasoning_content` của DeepSeek) có mặt ở các lượt sau.

Sau `tool disconnect`:

- Claude Code, Codex, OpenCode 2: file cấu hình giống từng byte với trước khi kết nối.
- OpenCode 1: chỉ thêm dòng `"$schema"`. Dòng này do chính OpenCode 1 ghi khi khởi động, D-Router để nguyên.

### Phát hiện

- Claude Code có công cụ `ToolSearch`. Kết quả của nó là khối `tool_reference`, trước đây bị D-Router từ chối (HTTP 400) khi dịch sang Chat. Claude Code thử lại ba lần, rồi tắt tính năng này và vẫn làm xong. Đã sửa và chạy lại với gemini: không còn lỗi 400. Với anthropic, khối được chuyển nguyên.
- Codex in cảnh báo "Model metadata for `main` not found". Đây là điều đã biết, không ảnh hưởng kết quả ở đây.
- Claude Code in một dòng `unrecognized_model` cho tên `main[1m]` ra stderr. Request vẫn đến đúng model.

### Chưa thử với công cụ thật

- Giao diện tương tác (chỉ thử chế độ chạy một lệnh), sub-agent, MCP, ảnh, phiên dài có nén ngữ cảnh.
- Hủy giữa chừng và tự chuyển khi lỗi: chỉ có trong test tự động.

## Test tự động

`go test -race ./...` không gọi mạng. `internal/e2e` chạy engine thật qua HTTP với nhà cung cấp giả lập:

- hội thoại ba lượt (đọc hai file cùng lúc, sửa, tóm tắt) cho 3 format công cụ x anthropic, openai, gemini, có và không stream: 18 trường hợp;
- nhà cung cấp đầu lỗi giữa hội thoại, mục thứ hai nhận đủ lịch sử: 18 trường hợp;
- người dùng hủy: kết nối tới nhà cung cấp đóng ngay, nhà cung cấp không bị đánh dấu lỗi;
- key, key local và nội dung không có trong SQLite, log và thông báo lỗi. Ngoại lệ có chủ ý: khi nhà cung cấp từ chối request (400), thông báo của họ được trả về cho công cụ.

`cmd/drouter` chạy `serve` trong tiến trình riêng: SIGINT, SIGTERM, khóa thư mục dữ liệu (kể cả khi tiến trình bị kill), lệnh xem chạy song song.

## Test với nhà cung cấp thật

Ngày chạy: 2026-12-27, với key thật của DeepSeek và OpenRouter.

### Công cụ thật

Mỗi dòng: `tool connect`, `serve`, công cụ đọc rồi sửa một file, `tool disconnect`. File được sửa đúng từng ký tự, file cấu hình trở về đúng từng byte. Công cụ chạy trong network namespace chỉ có loopback và không có thông tin đăng nhập nào.

| Công cụ | Nhà cung cấp và model |
|---|---|
| Claude Code 2.1.358 | DeepSeek: `deepseek-flash`, `deepseek-v4-pro` |
| | OpenRouter: `anthropic/claude-haiku-5.5`, `google/gemini-3.8-flash`, `openai/gpt-5.4-mini` |
| Codex 0.180.0 | DeepSeek: `deepseek-flash`; OpenRouter: `openai/gpt-5.4-mini` |
| OpenCode 1.19.6 | DeepSeek: `deepseek-flash` |
| OpenCode 2.6.7 | OpenRouter: `anthropic/claude-haiku-5.5` |

### Test `live`

- Text, hai lượt tool, có và không stream, cho 3 format công cụ: đạt với hai model của DeepSeek và năm model qua OpenRouter.
- Dữ liệu suy luận của DeepSeek được gửi lại ở các lượt sau; vòng tool chạy tiếp được sau khi D-Router khởi động lại.
- Chuyển nhà cung cấp giữa vòng tool, cả hai chiều DeepSeek và OpenRouter: đạt sau khi sửa (xem dưới).

### Trên máy Mac thật

Chủ dự án chạy ngày 2026-12-27: build từ mã nguồn, `provider add anthropic` với key thật, `tool connect claude-code`, `serve`, một câu hỏi từ Claude Code, `tool disconnect`. Key đọc lại được từ Keychain qua nhiều lần chạy. Request tới thẳng Anthropic (`claude-opus-4-8`) trả 200 sau 5,8 giây. Chưa thử vòng đọc rồi sửa file, nên phần tool và thinking với Anthropic trực tiếp vẫn chưa kiểm chứng.

### Phát hiện

- DeepSeek trả 400 khi vòng tool đang dở có lời gọi của nhà cung cấp khác, vì thiếu `reasoning_content`. DeepSeek chấp nhận giá trị rỗng, nên D-Router điền giá trị này. Chỉ áp dụng cho nhà cung cấp `deepseek`; địa chỉ tùy chỉnh thì không.
- Endpoint Messages của OpenRouter chạy được và đã vào danh mục, nhưng chỉ cho model `anthropic/`. Với một số model khác, nó từ chối tool nạp sau (`defer_loading`) của Claude Code, nên các model đó vẫn được dịch sang Chat.
- Qua OpenRouter, model của Anthropic chấp nhận vòng tool thiếu khối thinking và chấp nhận `temperature` cùng `top_p`. OpenRouter có thể đã sửa request, nên vẫn cần thử trực tiếp với Anthropic.

### Chạy lại

```sh
export DROUTER_LIVE_OPENAI_KEY=...      # hoặc ANTHROPIC, GEMINI, OPENROUTER, DEEPSEEK
go test -tags live -run Live -v ./internal/e2e
```

- Nhà cung cấp không có key thì được bỏ qua. Test tốn một ít tiền.
- Model nhỏ được chọn từ danh sách của nhà cung cấp; muốn chọn khác thì đặt `DROUTER_LIVE_<TÊN>_MODEL`.
- Với OpenRouter, test gọi thêm endpoint Messages và ghi dòng `RESULT`.
- Với Gemini và DeepSeek, dòng `NOT CHECKED` nghĩa là model không trả dữ liệu suy luận, nên phần đó chưa được kiểm tra.

## Việc còn lại trước khi coi M1 là xong

1. Trên macOS: nhà cung cấp tùy chỉnh không có key (giá trị rỗng), cổng bị chương trình khác chiếm trên `0.0.0.0`, và Claude Code sửa một file qua Anthropic trực tiếp.
2. Chạy test `live` trực tiếp với Anthropic, OpenAI và Gemini. Gemini cần nhất: nếu thiếu chữ ký suy luận, vòng tool đang dở có thể bị từ chối.
