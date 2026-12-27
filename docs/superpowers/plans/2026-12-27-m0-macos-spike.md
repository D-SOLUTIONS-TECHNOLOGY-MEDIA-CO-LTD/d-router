# M0: Bản thử kỹ thuật trên macOS - Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Trả lời bằng số đo: Wails 3 có làm được vỏ macOS của D-Router không, và M2 phải tránh những bẫy nào.

**Architecture:** Một app nhỏ, bỏ đi sau khi dùng, nằm ở `spike/m0` trên nhánh `m0-spike` với `go.mod` riêng. Mỗi thao tác gọi được từ menu bar và từ một HTTP server local, nên phần lớn phép thử chạy tự động trên máy macOS của GitHub Actions. Máy Mac của chủ dự án chỉ dùng cho những việc cần người nhìn hoặc cần đăng nhập lại.

**Tech Stack:** Go 1.27, Wails v3.2.0, `zalando/go-keyring` v0.2.9, bash, GitHub Actions `macos-latest`.

**Spec:** `docs/superpowers/specs/2026-12-27-desktop-ai-router-design.md`, mục 4, 7 và 9.

## Đã biết trước khi thử

Đọc từ mã nguồn Wails v3.2.0, go-keyring v0.2.9 và Go 1.27; phần có dấu (*) đã chạy thử trên Linux.

| Điều đã biết | Ảnh hưởng |
|---|---|
| Go 1.27 đặt mức tối thiểu macOS 13 cho binary; mẫu `Info.plist` của Wails ghi 12.0 | Phải sửa thành 13.0. Mức tối thiểu của D-Router là macOS 13 |
| `go-keyring` gọi `/usr/bin/security`, một dòng lệnh tối đa 4095 byte | Secret dài khoảng 3.000 byte trở lên bị từ chối. Bản M0 cũ đòi 4 KB, điều đó không thể đạt |
| Secret do `/usr/bin/security` tạo ra | [Suy luận] Chương trình khác của cùng người dùng đọc được bằng chính lệnh này mà không bị hỏi. Task 2 kiểm tra |
| Provider `github` của updater chỉ trả mã băm. Khi có `PublicKey`, updater từ chối bản không có chữ ký | Dùng provider `endpoint` với `manifest.json` đã ký. File vẫn đặt được ở GitHub Releases |
| `wails3 updater genkey / manifest / verify` ký và phát hiện file bị sửa một byte (*) | Không cần tự viết công cụ ký |
| Tự chạy dùng `SMAppService` khi app nằm trong bundle; cách này không truyền được tham số | App không biết mình được mở lúc đăng nhập. Task 1 thử nhận biết qua Apple event |
| Không thấy mã nào của Wails xử lý App Translocation hay App Nap | Task 2 và 4 đo hai việc này |
| Mã dùng các API ở Task 1 biên dịch được cho arm64 và amd64 (*) | Tên API trong kế hoạch là tên thật. Bản dựng thử dùng tag `purego`; M0 dùng CGO như mặc định |

## Global Constraints

- Nhánh `m0-spike` không merge vào `main`. Chỉ `docs/m0-results.md` và sửa đổi tài liệu được đưa vào `main`.
- `go.mod` gốc không thêm Wails. Engine không import Wails.
- Bundle identifier: `vn.dsolutions.drouter.m0`. Keychain service: `D-Router M0`. Cổng: `20778`. Không đụng dữ liệu, Keychain hay cổng của D-Router thật.
- HTTP server chỉ bind `127.0.0.1`.
- Không dùng API key thật. Secret trong phép thử là dữ liệu sinh ra.
- Khóa ký bản cập nhật của M0 được sinh trong lúc chạy và bỏ đi; không commit khóa riêng.
- `LSMinimumSystemVersion` = `13.0`.
- Mỗi phép thử ghi một dòng `RESULT <mã> PASS|FAIL <số đo>`. Không chạy được thì ghi `NOT RUN <lý do>`, không ghi PASS.

## Review Focus

1. **Mở app thẳng từ `.dmg` hoặc thư mục Tải về:** macOS có thể chạy app ở đường dẫn tạm chỉ đọc; tự chạy và cập nhật phải báo rõ, không hỏng âm thầm (Task 4, B5).
2. **Người dùng tắt D-Router trong Cài đặt hệ thống > Mục đăng nhập:** `Status()` phải trả "tắt", không trả lỗi (Task 4, B2).
3. **Máy khởi động lại lúc đang cập nhật, hoặc bản mới không mở được:** app cũ còn chạy được (Task 3, A9).
4. **Mở app lần hai khi cửa sổ đang ẩn:** cửa sổ hiện ra, không có tiến trình thứ hai (Task 2, A2).
5. **Keychain đang khóa:** lỗi trả về phân biệt được với "không có secret" (Task 2, A5).

## Cấu trúc file (nhánh `m0-spike`)

```
spike/m0/main.go             dựng app, cửa sổ, menu bar, updater
spike/m0/actions.go          các thao tác, dùng chung cho menu và HTTP
spike/m0/control.go          HTTP: /state, /do/{tên}, /sse
spike/m0/login_darwin.go     nhận biết app được mở lúc đăng nhập
spike/m0/build/              từ mẫu của wails3 init
spike/m0/check/*.sh          các phép thử
.github/workflows/m0.yml     chạy các phép thử
```

---

### Task 1: App thử chạy được trên máy macOS của CI

**Files:** Create: `spike/m0/*`, `.github/workflows/m0.yml`

**Interfaces - Produces:**
- `GET /state` trả JSON `{"version","pid","windowVisible","dockVisible","launches","atLogin","autostart","autostartStrategy","path","updater","lastError"}`. `launches` tăng mỗi lần app được mở lần hai.
- `POST /do/{show|hide|autostart-on|autostart-off|update|quit}` trả 204, hoặc 500 kèm nội dung lỗi.
- `POST /do/keychain-set?name=N` (body là giá trị), `GET /do/keychain-get?name=N`, `POST /do/keychain-delete?name=N`; không có secret thì trả 404, lỗi khác trả 500.
- `GET /sse` gửi `data: <unix ms>` mỗi giây.
- Biến lúc build: `-X main.version=...`, `-X main.publicKey=<base64>`. Địa chỉ manifest: `http://127.0.0.1:8099/manifest.json`.
- `check/build.sh VERSION PUBLIC_KEY` tạo `bin/m0.app` universal, ký ad-hoc.

- [ ] **Step 1: Tạo khung.** `wails3 init -n m0 -t vanilla`, chuyển vào `spike/m0`. Bỏ `build/linux`, `build/docker`. Thay frontend bằng một trang tĩnh nhúng qua `embed` để không cần Node. Sửa `Info.plist` theo Global Constraints.

- [ ] **Step 2: Viết app.** Các API cần dùng:
  - `application.Options{SingleInstance, Mac.ActivationPolicy: ActivationPolicyAccessory}`;
  - `dock.New()` với `ShowAppIcon` khi hiện cửa sổ và `HideAppIcon` khi ẩn;
  - `RegisterHook(events.Common.WindowClosing, ...)` ẩn cửa sổ rồi `e.Cancel()`;
  - `app.SystemTray.New()` với menu "Mở / Tự chạy / Cập nhật / Thoát";
  - `app.Autostart.Enable`, `Disable`, `Status`;
  - `app.Updater.Init` với `endpoint.New(endpoint.Config{URL})`, `Window: updater.WindowNone`.

- [ ] **Step 3: Nhận biết mở lúc đăng nhập.** Sự kiện của Wails đi qua channel nên tới muộn; phải đọc Apple event ngay trong thông báo. `watchLaunch()` gọi trước `app.Run()`, `launchedAtLogin() bool` đọc kết quả:

```objc
static int atLogin = -1; // -1: chưa biết
static void watchLaunch(void) {
  [[NSNotificationCenter defaultCenter] addObserverForName:NSApplicationDidFinishLaunchingNotification
      object:nil queue:nil usingBlock:^(NSNotification *n) {
    NSAppleEventDescriptor *e = [[NSAppleEventManager sharedAppleEventManager] currentAppleEvent];
    atLogin = e.eventID == kAEOpenApplication &&
        [e paramDescriptorForKeyword:keyAEPropData].enumCodeValue == keyAELaunchedAsLogInItem;
  }];
}
```

- [ ] **Step 4: Viết `check/build.sh`.** Build arm64 và amd64 với `CGO_ENABLED=1`, `MACOSX_DEPLOYMENT_TARGET=13.0`, tag `production`, ghép bằng `lipo`, tạo bundle, `codesign --force --deep --sign -`.

- [ ] **Step 5: Viết `m0.yml`,** chạy khi push vào `m0-spike`, `permissions: contents: read`. Job `smoke`: build, `open bin/m0.app`, chờ tối đa 30 giây cho `/state` trả 200, `POST /do/show`, chụp màn hình bằng `screencapture`, tải ảnh và app lên làm artifact.

- [ ] **Step 6: Push và xem kết quả.** Đạt khi `RESULT A0 PASS`, `windowVisible` là `true` và ảnh chụp có cửa sổ. Nếu máy CI không hiện được cửa sổ thì ghi `NOT RUN` và chạy Task 2, 3 bằng cùng các script trên máy Mac.

---

### Task 2: Cửa sổ, menu bar, Keychain, stream

**Files:** Create: `spike/m0/check/window.sh`, `keychain.sh`, `stream.sh`; Modify: `m0.yml` (mỗi script một job, chạy song song)

**Interfaces - Consumes:** các endpoint và `check/build.sh` của Task 1.

- [ ] **Step 1: `window.sh`**

| Mã | Thao tác | Đạt khi |
|---|---|---|
| A1 | `show`, `hide`, `show` | `windowVisible` và `dockVisible` đổi theo từng bước, `pid` không đổi |
| A2 | `hide`, rồi `open -n bin/m0.app` | Một tiến trình, `launches` = 1, `windowVisible` = true |
| A3 | RAM sau 60 giây ẩn cửa sổ | Ghi số đo, tính cả tiến trình WebKit của app. Không có ngưỡng |

- [ ] **Step 2: `keychain.sh`**

| Mã | Thao tác | Đạt khi |
|---|---|---|
| A4 | Ghi, tắt app, mở lại, đọc: 1 byte, 2.900 byte, chuỗi rỗng, chuỗi tiếng Việt có xuống dòng | Giá trị giống hệt; xóa xong thì đọc trả 404 |
| A5 | Ghi 4.096 byte; đọc khi keychain đã khóa (`security lock-keychain`) | Cả hai trả lỗi 500, không phải 404 và không treo quá 10 giây |
| A6 | Từ terminal: `security find-generic-password -s "D-Router M0" -a test -w` | Ghi lại: đọc được mà không bị hỏi, hay bị từ chối. Đây là số đo, không có đạt/không đạt |

- [ ] **Step 3: `stream.sh`.** Ẩn cửa sổ, `curl -N /sse` trong 600 giây, tính khoảng cách giữa hai sự kiện từ giờ nhận. A7 đạt khi có ít nhất 595 sự kiện và khoảng cách lớn nhất không quá 2 giây.

- [ ] **Step 4: Push, đọc các dòng `RESULT`.** Mỗi `FAIL` phải tìm nguyên nhân trước khi sang Task 3.

---

### Task 3: Tự cập nhật

**Files:** Create: `spike/m0/check/update.sh`; Modify: `m0.yml`

**Interfaces - Consumes:** `check/build.sh VERSION PUBLIC_KEY`, `POST /do/update` (gọi `Check`, `DownloadAndInstall`, `Restart`).

- [ ] **Step 1: Chuẩn bị trong script.** `wails3 updater genkey`; build 0.0.1 và 0.0.2 cùng khóa công khai; `ditto -c -k --keepParent` bản 0.0.2 thành `m0-0.0.2-darwin-universal.zip`; `wails3 updater manifest -version 0.0.2 -key updater.key`; phục vụ thư mục bằng `python3 -m http.server 8099 --bind 127.0.0.1`. Bản 0.0.1 được chép vào `/Applications`.

- [ ] **Step 2: Các phép thử**

| Mã | Tình huống | Đạt khi |
|---|---|---|
| A8 | Cập nhật bình thường | Trong 60 giây `/state` trả `version` 0.0.2, cùng `path`; `codesign --verify --deep --strict` đạt; secret ghi từ bản 0.0.1 đọc được |
| A9 | Bản 0.0.2 có executable thoát ngay với mã 1, ký hợp lệ | Ghi lại: app cũ được khôi phục, hay người dùng mất app |
| A10 | Sửa một byte trong file zip | Bị từ chối, 0.0.1 vẫn chạy, `lastError` có nội dung |
| A11 | Manifest không có chữ ký | Như A10 |
| A12 | Manifest ký bằng khóa khác | Như A10 |

- [ ] **Step 3: Push, đọc kết quả.** A9 không đạt thì không chặn M0, nhưng M2 phải tự giữ bản cũ.

---

### Task 4: Những việc cần máy Mac thật

**Files:** Create: `spike/m0/check/dmg.sh`, `spike/m0/check/mac.sh`, `spike/m0/README.md`

- [ ] **Step 1: `dmg.sh`.** Từ `bin/m0.app` universal, tạo `.dmg` bằng `wails3 tool package --format dmg` với tham số như task `create:dmg` của mẫu. Không dùng `darwin:package:dmg`, vì task đó chỉ build một kiến trúc. A13: `lipo -archs` in cả hai kiến trúc, `vtool -show-build` ghi `minos 13.0`, ghi lại kích thước.

- [ ] **Step 2: Viết `README.md`** cho chủ dự án: tải artifact từ lần chạy CI, từng bước bấm gì, thấy gì thì ghi gì. Cần Xcode Command Line Tools (có `python3`), không cần Go hay Node. Artifact gồm `.dmg` 0.0.1, thư mục cập nhật 0.0.2 đã ký kèm manifest, và `check/mac.sh` chạy B3, B4 bằng một lệnh. App chưa có Developer ID nên macOS sẽ chặn lần mở đầu; README chỉ cách cho phép trong Cài đặt hệ thống > Quyền riêng tư & Bảo mật.

| Mã | Việc | Đạt khi |
|---|---|---|
| B1 | Mở, đóng, mở lại cửa sổ; xem menu bar và Dock ở nền sáng và tối | Icon rõ ở cả hai nền; icon Dock chỉ có khi cửa sổ mở |
| B2 | Bật "Tự chạy", đăng xuất, đăng nhập. Sau đó tắt trong Cài đặt hệ thống | Lần đầu: app chạy, `atLogin` = true, không bật cửa sổ. Sau khi tắt: `autostart` = false, không có lỗi |
| B3 | Chạy `stream.sh` khi dùng pin, cửa sổ ẩn, làm việc khác | Như A7 |
| B4 | Ghi secret, cập nhật app, đọc lại | Ghi lại mọi hộp thoại Keychain hiện ra |
| B5 | Tải `.dmg` bằng trình duyệt, mở app thẳng từ `.dmg`, rồi từ `/Applications` | Ghi lại cảnh báo của macOS và `path`. Nếu `path` chứa `AppTranslocation` thì ghi kết quả của `autostart-on` và `update` ở trạng thái đó |

- [ ] **Step 3: Nếu B3 không đạt,** thêm `NSAppSleepDisabled` = `true` vào `Info.plist`, build lại, đo lại một lần. Ghi cả hai số.

- [ ] **Step 4: Nếu `atLogin` không đúng ở B2,** ghi phương án thay cho M2: sau khi thiết lập xong, app luôn khởi động ở menu bar và không tự bật cửa sổ.

---

### Task 5: Ký và notarize (chỉ khi đã có Developer ID)

- [ ] **Step 1:** Trên máy Mac có chứng chỉ, ký app bằng `wails3 tool sign --input bin/m0.app --notarize`, tạo `.dmg`, rồi notarize và staple `.dmg`. Chứng chỉ và thông tin Apple không đưa lên CI hay vào repo ở mốc này.
- [ ] **Step 2:** C1: `spctl --assess --type execute -vv` trả `accepted`, `source=Notarized Developer ID`.
- [ ] **Step 3:** C2: tải `.dmg` về một máy Mac khác bằng trình duyệt, mở bằng double-click, không có cảnh báo chặn.
- [ ] **Step 4:** C3: lặp lại A8 và B4 với hai bản cùng Developer ID.

Chưa có Developer ID thì ghi `NOT RUN` và dời đến trước M3, đúng như bản thiết kế cho phép.

---

### Task 6: Kết luận

**Files:** Create: `docs/m0-results.md`; Modify: spec mục 4.2, 7; `docs/m1-decisions.md` mục M2 (trên nhánh từ `main`)

- [ ] **Step 1:** Ghi bảng mọi mã A, B, C: kết quả, số đo, link lần chạy CI hoặc phiên bản macOS và loại máy.
- [ ] **Step 2:** Áp dụng quy tắc quyết định:

| Không đạt và không có cách sửa | Quyết định |
|---|---|
| A0, A1, A2, B1 hoặc B2 (phần tự chạy) | Chuyển vỏ sang Tauri 2, engine chạy dạng sidecar |
| A8, A10, A11 hoặc A12 | Giữ Wails, dùng updater khác (ứng viên: Sparkle). Không phát hành updater của Wails |
| A4, A5, hoặc A6 đọc được không bị hỏi | Giữ Wails. Trình chủ dự án chọn: giữ `go-keyring`, hoặc gọi thẳng Keychain API. Cách thứ hai cần Developer ID để đánh giá, vì quyền đọc gắn với chữ ký của app |
| A7 và B3, kể cả sau `NSAppSleepDisabled` | Tách engine thành tiến trình riêng, giữ Wails |

- [ ] **Step 3:** Sửa spec: macOS tối thiểu 13; updater dùng manifest đã ký; các điều rút ra từ B4, B5.
- [ ] **Step 4:** Mở PR chỉ có tài liệu. Giữ nhánh `m0-spike` để tra cứu, không merge.

## Cần chủ dự án

1. Khoảng 30 phút trên máy Mac cho Task 4.
2. Cho biết đã có tài khoản Apple Developer (99 USD/năm) chưa; cần cho Task 5 và bắt buộc trước M3.
3. Trước M2: chốt bundle identifier của D-Router thật. Đổi sau khi phát hành sẽ làm mất tự chạy và các quyền đã cấp cho app.
