# D-Router

Ứng dụng định tuyến AI chạy trên máy của bạn: một địa chỉ duy nhất cho các công cụ code, dùng API key của chính bạn, tự chuyển sang model khác khi có lỗi.

> **Trạng thái: đang phát triển.** Chưa có bản cài đặt. Engine được làm trước, app macOS làm sau.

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
