# Thử D-Router M0 trên máy Mac

App thử, xóa sau khi dùng. Nó không đụng tới D-Router thật, Claude Code hay API key của bạn. Mất khoảng 20 phút, cộng 10 phút đo ở bước 5 (máy tự chạy).

Cần macOS 13 trở lên và Xcode Command Line Tools. Nếu bạn đã chạy được `git` trong Terminal thì đã có.

Mở [danh sách lần chạy](https://github.com/D-SOLUTIONS-TECHNOLOGY-MEDIA-CO-LTD/d-router/actions/workflows/m0.yml?query=branch%3Am0-spike) bằng trình duyệt (phải đăng nhập GitHub), chọn lần mới nhất, kéo xuống cuối trang, tải `m0-mac`, giải nén, rồi mở Terminal ở thư mục vừa giải nén. Mọi lệnh dưới đây chạy ở thư mục đó.

Mỗi bước có dòng **Ghi lại**. Gửi lại các ghi chú đó cùng file `ket-qua.txt` ở cuối.

## 1. Mở thẳng từ file .dmg (B5)

1. Mở file `.dmg`. **Chưa kéo** app vào Applications; bấm đúp `m0` ngay trong cửa sổ đó.
2. macOS sẽ chặn vì app chưa có chữ ký Apple. Mở Cài đặt hệ thống > Quyền riêng tư & Bảo mật, kéo xuống, bấm **Vẫn mở**.
3. Khi thấy icon mới trên thanh menu, chạy:

```bash
bash check/mac.sh b5
```

4. Bấm icon trên thanh menu > **Thoát**. Bắt buộc: nếu không, các bước sau sẽ thử nhầm bản này.

**Ghi lại:** nguyên văn cảnh báo của macOS (chụp màn hình là tốt nhất).

## 2. Cửa sổ và icon (B1)

1. Kéo `m0` vào Applications, đóng cửa sổ `.dmg`, mở `m0` từ Applications. Nếu macOS lại chặn, làm như bước 1.
2. Bấm icon trên thanh menu > **Mở**. Đóng cửa sổ bằng nút đỏ. Bấm **Mở** lần nữa.
3. Đóng cửa sổ bằng nút đỏ, rồi mở Finder > Applications, bấm đúp `m0`.
4. Đổi máy sang nền tối rồi nền sáng.
5. Chạy `bash check/mac.sh b2` để ghi lại vị trí của app.

**Ghi lại:** icon trên thanh menu có rõ ở cả hai nền không; icon ở Dock có hiện khi mở cửa sổ và biến mất khi đóng không; cửa sổ có hiện lên trước các app khác không; ở mục 3, cửa sổ có hiện lại không.

## 3. Tự chạy khi đăng nhập (B2)

1. Bấm icon trên thanh menu > **Bật tự chạy**. Đăng xuất khỏi máy; trong hộp thoại đăng xuất, **bỏ chọn** "Mở lại cửa sổ khi đăng nhập lại" (nếu để, macOS có thể tự mở app và phép thử không còn giá trị). Đăng nhập lại.
2. Chờ icon hiện trên thanh menu, không bấm gì, rồi chạy:

```bash
bash check/mac.sh b2
```

3. Mở Cài đặt hệ thống > Cài đặt chung > Mục đăng nhập, tắt hoặc xóa `m0`, rồi chạy lại lệnh trên.

**Ghi lại:** sau khi đăng nhập, app có tự chạy không, có tự bật cửa sổ không.

## 4. Cập nhật và Keychain (B4)

```bash
bash check/mac.sh b4
```

**Ghi lại:** có hộp thoại hoặc thông báo nào của macOS không (mật khẩu, Keychain, quyền quản lý app...), hiện ở lúc nào.

## 5. Chạy nền (B3)

Rút sạc, đóng cửa sổ của `m0`, chạy lệnh dưới rồi dùng máy như bình thường 10 phút. Đừng gập máy hay để máy ngủ:

```bash
bash check/mac.sh b3
```

## 6. Dọn dẹp

Bấm icon trên thanh menu > **Tắt tự chạy**, rồi **Thoát**. Xóa `m0` khỏi Applications. Xóa mục thử còn sót trong Keychain (báo "could not be found" là đã sạch):

```bash
security delete-generic-password -s "D-Router M0" -a b4
```

Gửi lại file `ket-qua.txt`.
