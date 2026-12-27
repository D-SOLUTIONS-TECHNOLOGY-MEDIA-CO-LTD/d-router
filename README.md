# D-Router

Ứng dụng định tuyến AI chạy trên máy của bạn: một địa chỉ duy nhất cho các công cụ code, dùng API key của chính bạn, tự chuyển sang model khác khi có lỗi.

> **Trạng thái: đang phát triển.** App macOS đang được thử, chưa có trang tải. Bạn có thể tự đóng gói, hoặc dùng bản dòng lệnh (`drouter`).

## App macOS

Cần macOS 13 trở lên.

**Đóng gói.** Chạy trên máy Mac có Xcode Command Line Tools, Go 1.27 và Node 22. File `.dmg` nằm trong `desktop/bin`.

```sh
desktop/build/package.sh 0.1.0
```

**Cài.** Mở file `.dmg`, kéo D-Router vào Applications, rồi mở D-Router từ Applications. Nếu mở thẳng từ `.dmg`, app sẽ đề nghị chuyển vào Applications trước khi kết nối công cụ.

**Bản này chưa có chữ ký của Apple.** Nếu bạn tải file `.dmg` từ nơi khác về, macOS sẽ chặn ở lần mở đầu. Chỉ cho phép nếu bạn tin nguồn của file: mở Cài đặt hệ thống, mục Quyền riêng tư & Bảo mật, kéo xuống phần Bảo mật và bấm "Vẫn mở".

**Dùng.** App hướng dẫn ba bước: thêm API key, kết nối công cụ, gửi thử. Đóng cửa sổ thì D-Router vẫn chạy ở thanh menu. Khi thoát mà còn công cụ đang kết nối, app sẽ hỏi có ngắt kết nối trước không.

## Chạy thử từ dòng lệnh

Cần [Go](https://go.dev/dl/) 1.27 trở lên và một API key của nhà cung cấp. Các lệnh dưới đây dùng OpenAI và Codex; xem bảng bên dưới để thay bằng tên khác.

**1. Tải và build**

```sh
git clone https://github.com/D-SOLUTIONS-TECHNOLOGY-MEDIA-CO-LTD/d-router.git
cd d-router
go build -o drouter ./cmd/drouter
```

**2. Thêm nhà cung cấp.** Lệnh sẽ hỏi API key và kiểm tra key trước khi lưu. Không gõ key vào dòng lệnh.

```sh
./drouter provider add openai
```

**3. Chọn model.** Lệnh đầu liệt kê tên, lệnh sau chọn. Thay `openai/TEN-MODEL` bằng một tên trong danh sách.

```sh
./drouter models openai
./drouter route set main openai/TEN-MODEL
```

**4. Kết nối công cụ.** Lệnh in ra những gì sẽ thay đổi trong file cấu hình và giữ lại giá trị cũ.

```sh
./drouter tool connect codex
```

**5. Chạy D-Router** và để cửa sổ này mở. Khởi động lại công cụ nếu nó đang chạy, rồi dùng như bình thường.

```sh
./drouter serve
```

**Ngắt kết nối.** Nhấn Ctrl+C ở cửa sổ `serve`, rồi trả công cụ về cấu hình cũ:

```sh
./drouter tool disconnect codex
```

Nếu tắt `serve` mà không ngắt kết nối, công cụ sẽ báo lỗi cho đến khi bạn chạy lại `serve` hoặc ngắt kết nối.

| | Tên dùng trong lệnh |
|---|---|
| Nhà cung cấp | `openai`, `anthropic`, `gemini`, `openrouter`, `deepseek` |
| Nhà cung cấp khác | tên tự đặt, kèm địa chỉ: `./drouter provider add may-chu --base-url https://dia-chi/v1` |
| Công cụ | `claude-code`, `codex`, `opencode` |

### Cần biết

- Khi đã kết nối, công cụ dùng API key và tính tiền theo mức sử dụng, không dùng gói thuê bao.
- Tự chuyển khi lỗi: thêm nhiều model theo thứ tự, ví dụ `./drouter route set main openai/MODEL-A anthropic/MODEL-B`. Việc nhẹ chạy nền có danh sách riêng: `route set fast`.
- Xem trước mà không đổi gì: `./drouter tool preview codex`. Xem tình trạng: `./drouter status`.
- Khi `serve` đang chạy, chỉ các lệnh xem dùng được: `status`, `provider list`, `tool list`, `tool preview`. Các lệnh khác báo "already running"; hãy dừng `serve` trước.
- Cổng mặc định là 20777. Nếu bị chiếm: `./drouter port 20888`. Các công cụ đang kết nối được ghi lại cổng mới. Nếu một công cụ chưa nhận được cổng mới, `status` và `tool list` sẽ báo; chạy lại cùng lệnh `port` để sửa.
- Codex hiện cảnh báo "Model metadata for `main` not found". Đây là điều bình thường.
- API key lưu trong kho khóa của hệ điều hành (Keychain trên macOS; Linux cần một dịch vụ Secret Service như GNOME Keyring). Trên macOS, chương trình khác chạy dưới cùng tài khoản đọc được các key này mà không bị hỏi. `--secrets dev` lưu key **không mã hóa** trong một file, chỉ dành cho phát triển; nếu dùng thì phải thêm vào mọi lệnh.
- Trước khi xóa D-Router, hãy ngắt kết nối mọi công cụ.

### Chưa kiểm chứng

Đã thử trên Linux: Claude Code, Codex và OpenCode sửa được file qua D-Router với DeepSeek và OpenRouter thật. Trên một máy Mac: thêm key, Keychain và một câu hỏi từ Claude Code tới thẳng Anthropic đều chạy. **Chưa thử** sửa file qua Anthropic trực tiếp, OpenAI, Gemini, và Windows. Chi tiết: [docs/m1-verification.md](docs/m1-verification.md).

## Dự kiến có trong bản đầu

- Cài bằng file `.dmg`, không cần Terminal hay Node.
- Nhà cung cấp: OpenAI, Anthropic, Gemini, OpenRouter, DeepSeek và API tương thích OpenAI.
- Tự cấu hình Claude Code, Codex, OpenCode, và trả lại cấu hình gốc khi ngắt kết nối.
- Hai danh sách "Model chính" và "Model nhanh", tự chuyển khi nhà cung cấp lỗi.
- API key lưu trong Keychain. Không telemetry, không lưu nội dung prompt.
- macOS trước, Windows và Linux sau.

## Không hỗ trợ

D-Router chỉ dùng API key. Ứng dụng không nhận đăng nhập và không định tuyến qua gói thuê bao như Claude Pro/Max hay ChatGPT Plus. Nếu có gói thuê bao, bạn có thể chuyển công cụ về cấu hình gốc để dùng trực tiếp.

## Tài liệu

- [Thiết kế](docs/superpowers/specs/2026-12-27-desktop-ai-router-design.md)
- [Kế hoạch engine](docs/superpowers/plans/2026-12-27-m1-engine.md)
- [Kế hoạch thử trên macOS](docs/superpowers/plans/2026-12-27-m0-macos-spike.md)

## Ghi nhận

Ý tưởng và một phần hành vi tham khảo từ [9router](https://github.com/decolua/9router) và [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI), đều theo license MIT.

## Lưu ý

D-Router là dự án độc lập, không liên kết với các nhà cung cấp hoặc công cụ được nhắc tên. Tên và nhãn hiệu thuộc về chủ sở hữu tương ứng.

## License

[MIT](LICENSE)
