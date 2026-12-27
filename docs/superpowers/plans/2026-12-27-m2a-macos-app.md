# M2a: App macOS dùng được từ lần mở đầu - Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Người dùng mở `.dmg`, kéo D-Router vào Applications, dán một API key, kết nối công cụ và gửi được request đầu tiên mà không mở Terminal.

**Architecture:** Engine ở `internal/` giữ nguyên vai trò và được bổ sung phần giao diện cần. Vỏ là module Go riêng `drouter/desktop` dùng Wails 3, nên module gốc không phụ thuộc Wails. Giao diện React gọi một service Go duy nhất (`API`) qua Wails bindings và nhận một sự kiện "đã thay đổi". Cùng mã đó build với tag `server` để chạy không cần màn hình trong test.

**Tech Stack:** Go 1.27, Wails v3.2.0 và `@wailsio/runtime` 3.2.0, React 19, TypeScript, Vite 8, Vitest, Playwright, CSS thuần (không thư viện UI).

**Spec:** `docs/superpowers/specs/2026-12-27-desktop-ai-router-design.md`, mục 1, 4.3, 4.5, 4.6, 5, 6, 8. Kết quả M0: `docs/m0-results.md`.

## Chia M2 thành hai kế hoạch

| | Nội dung | Kết thúc khi |
|---|---|---|
| **M2a (tài liệu này)** | Ba bước lần mở đầu; màn hình chính; Nhà cung cấp; Công cụ; menu bar; tự chạy; tiếng Việt và tiếng Anh; `.dmg` chưa ký | Chủ dự án cài và dùng được với Claude Code trên máy mình |
| **M2b (viết sau khi có M2a)** | Tự cập nhật an toàn; màn hình Lịch sử; đổi cổng; xuất log; chuẩn bị gỡ cài đặt; khôi phục khi cơ sở dữ liệu hỏng; kết nối thủ công; cách lưu key trong Keychain; giấy phép thư viện | Đạt kiểm thử mục 8 của bản thiết kế |

Ký Developer ID và notarize không thuộc M2. Phần này cần tài khoản Apple Developer, và phải xong trước M3 (người ngoài dùng thử).

## Đã kiểm chứng trước khi viết

Chạy thử trên Linux ngày 2026-12-27, trừ dòng cuối.

| Điều đã biết | Ảnh hưởng |
|---|---|
| Module con `drouter/desktop` với `replace drouter => ../` import được `drouter/internal/engine` | `go vet ./...` và `go test ./...` ở gốc không cần Wails hay CGO |
| Build với tag `server` và `CGO_ENABLED=0` tạo app chạy qua HTTP, không cần màn hình | Playwright thử được giao diện với engine thật trên CI Linux |
| `wails3 generate bindings -ts` tạo hàm TypeScript từ method của service, trên Linux | Bindings được commit; CI tạo lại và so sánh |
| `GOOS=darwin go vet -tags purego` chạy được trên Linux | Bắt lỗi biên dịch của phần macOS trước khi chờ máy macOS |
| Theo mã nguồn Wails: lỗi trả về từ method được mã hóa JSON vào `error.cause` | Lỗi có cấu trúc tới được giao diện |

## Global Constraints

- Mọi ràng buộc của M1 còn hiệu lực: chỉ bind `127.0.0.1`, cổng `20777` không tự đổi; chỉ API key; không ghi API key, key local, prompt, câu trả lời vào SQLite, log hay thông báo lỗi; test không gọi mạng.
- Module gốc không phụ thuộc Wails. Không package nào dưới `internal/` import Wails.
- Giao diện không gọi mạng ngoài. Không font, script, ảnh từ CDN. CSP: `default-src 'self'; style-src 'self' 'unsafe-inline'`.
- API key đi từ giao diện vào Go một chiều. Không method nào trả lại key; giao diện chỉ nhận 4 ký tự cuối.
- Tag `server` chỉ dùng trong test. Bản phát hành không được build với tag này.
- Không gọi Keychain từ main thread và không chờ Keychain trước khi cửa sổ hiện (M0, A5).
- Chữ trên giao diện nằm trong `vi.ts` và `en.ts`, cùng bộ khóa. Không dùng các từ: combo, translator, executor, endpoint, proxy, upstream.
- Dữ liệu và Keychain service giống CLI, để cấu hình đã tạo bằng dòng lệnh vẫn dùng được.
- Bundle identifier `vn.dsolutions.drouter`, `LSMinimumSystemVersion` 13.0, ký ad-hoc.
- Mỗi task kết thúc với, ở gốc: `gofmt -l .` trống, `go vet ./...`, `go test -race ./...`; ở `desktop`: `CGO_ENABLED=0 go vet -tags server ./...`, `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go vet -tags purego ./...`, `go test -tags server ./...`; ở `desktop/web`: `npm run check` (tsc và vitest).

## Review Focus

1. **Mở app khi `drouter serve` đang chạy ở Terminal:** app nói rõ D-Router đang chạy ở nơi khác và có nút thử lại, không đóng đột ngột (Task 2).
2. **Keychain đang khóa lúc đăng nhập:** icon trên thanh menu vẫn hiện, trạng thái "Đang chờ Keychain", và tự tiếp tục khi người dùng mở khóa (Task 2).
3. **Mở từ `.dmg`:** app đề nghị chuyển vào Applications; bật tự chạy và kết nối công cụ bị khóa cho tới khi chuyển xong (Task 4).
4. **Thoát app khi công cụ còn kết nối:** hộp thoại nói công cụ sẽ lỗi, có nút ngắt rồi thoát; tắt máy hoặc đăng xuất không bị hộp thoại giữ lại (Task 4).
5. **Đóng cửa sổ khi đang kiểm tra key hoặc gửi thử:** thao tác chạy tiếp hoặc hủy sạch; mở lại thấy đúng trạng thái, không thấy vòng quay mãi (Task 3).

## Cấu trúc file

```
internal/engine/monitor.go       thông báo thay đổi, lỗi gần nhất, lần bị từ chối gần nhất
internal/engine/trial.go         gửi thử
internal/provider/suggest.go     gợi ý model
desktop/go.mod                   module drouter/desktop
desktop/main.go                  ghép app
desktop/api.go                   service cho giao diện
desktop/problem.go               đổi lỗi Go thành mã lỗi
desktop/session.go               mở engine ở nền, giữ trạng thái
desktop/shell.go                 cửa sổ, thanh menu, thoát
desktop/mac_darwin.go            Apple event lúc đăng nhập, giữ app không ngủ (cgo)
desktop/mac_other.go             bản rỗng cho server và purego
desktop/place.go                 nhận biết và chuyển app vào Applications
desktop/build/                   Info.plist, icon, script đóng gói
desktop/web/src/bindings/        do Wails sinh ra
desktop/web/src/api/             client.ts (thật), fake.ts (dữ liệu mẫu)
desktop/web/src/i18n/            vi.ts, en.ts
desktop/web/src/screens/         Welcome, Home, Providers, Tools
desktop/web/e2e/                 Playwright
.github/workflows/desktop.yml
```

---

### Task 1: Engine bổ sung phần giao diện cần

**Files:** Create `internal/engine/monitor.go`, `internal/engine/trial.go`, `internal/provider/suggest.go` và `_test.go`. Modify `internal/server/server.go`, `internal/engine/{engine,lifecycle,tools,usage}.go`, `cmd/drouter/tools.go`, `docs/m1-decisions.md`.

**Produces:**

```go
// server.Options
OnRefused func(tool, reason string, status int) // request bị từ chối trước router; nil được

// engine
type Refusal struct { At time.Time; Tool, Reason string; Status int }
type ProviderError struct { At time.Time; Model, Reason string; Status int }
type Trial struct { Ref config.ModelRef; Duration time.Duration; Switched bool }

// Status có thêm
LastRefusal *Refusal                 // nil: chưa có từ khi mở
LastErrors  map[string]ProviderError // theo provider ID, xóa khi provider trả lời được

func (e *Engine) Changes() <-chan struct{}      // gộp; đệm 1
func (e *Engine) RetryProvider(id string) error
func (e *Engine) KeyHint(id string) (string, error) // 4 ký tự cuối; "" nếu không có key
func (e *Engine) Tools() []toolconfig.ToolStatus
func (e *Engine) PreviewTool(id string) ([]toolconfig.Change, []toolconfig.Note, error)
func (e *Engine) Try(ctx context.Context) (Trial, error)

// provider
func Suggest(preset string, models []string) (main, fast string) // "" nếu không chắc
```

- [ ] **Step 1: Viết test từ chối request.** Bảng: sai key 401, có `Origin` 403, `Host` lạ 403, đường dẫn lạ 404, sai method 405, tạm dừng 503. Mỗi dòng: `OnRefused` được gọi đúng một lần với `reason` là một trong `wrong key`, `web page`, `wrong host`, `unknown address`, `wrong method`, `paused`. Request hợp lệ: không gọi. Test thêm: log của engine có dòng `msg=refused` và không chứa giá trị header hay đường dẫn đã gửi.
- [ ] **Step 2: Chạy `go test ./internal/server ./internal/engine`.** Expected: lỗi biên dịch `unknown field OnRefused`.
- [ ] **Step 3: Thêm `OnRefused`,** nối vào engine: ghi `Warn("refused", "tool", "reason", "status")`, lưu `LastRefusal`. Cùng một `reason` chỉ ghi log mỗi 10 giây một lần, vì công cụ có thể thử lại liên tục; `LastRefusal` luôn cập nhật.
- [ ] **Step 4: Viết test theo dõi.** `Changes` có tín hiệu sau: thêm hoặc xóa nhà cung cấp, `SetRoutes`, `SetPort`, `SetPaused`, `Start`, `Stop`, kết nối hoặc ngắt công cụ, một request xong, một request bị từ chối. 100 thay đổi liên tiếp khi không ai đọc: không thao tác nào bị chặn, đọc được đúng một tín hiệu. `LastErrors["a"]` có sau khi `a` trả 500 và `b` trả lời thay; biến mất sau khi `a` trả 200. `RetryProvider` đưa `check_key` về `ok`; ID lạ trả lỗi.
- [ ] **Step 5: Viết test `KeyHint`:** key `sk-abcdef1234` cho `1234`; key 8 ký tự trở xuống cho `""`, vì 4 ký tự khi đó là quá nhiều; provider không có key cho `""`.
- [ ] **Step 6: Viết phần theo dõi, `KeyHint`, `Tools`, `PreviewTool`.** Interface `engine.Tools` thêm `Preview` và `Notes`. `cmd/drouter/tools.go` dùng method mới thay cho gọi thẳng `toolconfig`. Chạy lại test ở step 1, 4, 5. Expected: PASS.
- [ ] **Step 7: Viết test `Try`** với nhà cung cấp giả: trả 200 cho `Trial.Ref` đúng model đầu; model đầu trả 500, model sau trả 200 cho `Switched == true`; cả hai trả 401 cho lỗi; engine chưa chạy cho lỗi; hủy context thì kết thúc trong 1 giây. Bản ghi usage có `Tool == "d-router"`.
- [ ] **Step 8: Viết `Try`:** một request Messages không streaming tới chính server local bằng key local, model `main`, một câu `Hi`, `max_tokens` 64. Đi qua HTTP thật để bắt cả lỗi cổng và key. Mọi trả lời 200 là đạt, kể cả nội dung rỗng.
- [ ] **Step 9: Viết test `Suggest`** bằng danh sách model thật lưu trong `testdata/models-<preset>.txt` (lấy bằng `drouter models`; preset chưa có key thì lấy từ tài liệu của nhà cung cấp và ghi nguồn ở dòng đầu). Kết quả phải nằm trong danh sách đã cho; danh sách rỗng hoặc lạ cho `"", ""`; không chọn model có `preview`, `exp`, `image`, `audio`, `embedding`, `:free` trong tên.
- [ ] **Step 10: Viết `Suggest`:** mỗi preset có một danh sách tiền tố theo thứ tự ưu tiên cho `main` và `fast`; lấy tiền tố đầu tiên có trong danh sách, nếu nhiều model cùng tiền tố thì lấy phiên bản lớn nhất. `main` là dòng cân bằng của hãng, không phải dòng đắt nhất, vì người mới trả theo mức dùng.
- [ ] **Step 11: Chạy toàn bộ kiểm tra của gốc.** Expected: đạt. Bỏ các dòng đã làm khỏi mục "M2" trong `docs/m1-decisions.md`. Commit `engine: report refusals, last errors and changes; suggest models`.

---

### Task 2: Module desktop và service cho giao diện

**Files:** Create `desktop/{go.mod,main.go,api.go,problem.go,session.go,mac_other.go}`, `_test.go`, `desktop/web/` (khung Vite), `.github/workflows/desktop.yml`.

**Consumes:** mọi thứ Task 1 tạo ra; `engine.Open`, `engine.ErrInUse`, `engine.ErrPortBusy`, các lỗi của `provider` và `toolconfig`.

**Produces:**

```go
type Problem struct { Code, Detail string } // Detail: chữ gốc để hiện trong "Chi tiết", không có key
type Phase string // "opening", "waiting_keychain", "running", "paused", "port_busy", "in_use", "failed"

type View struct {
	Phase     Phase
	Problem   *Problem
	Version, Language string // Language: "vi", "en"
	Port      int
	Welcome   bool // chưa hoàn tất lần mở đầu
	InPlace   bool // đang chạy từ Applications
	Autostart bool
	Providers []ProviderView // ID, Name, Preset, BaseURL, State, LastError
	Main, Fast []ModelView   // Provider, Model, State
	Tools     []ToolView     // ID, Name, Installed, Connected, Changed
	Refusal   *RefusalView
	Today     Totals
}

func (a *API) View() View
func (a *API) Retry() error                       // mở engine hoặc cổng lại
func (a *API) Presets() []Preset                  // ID, Name, KeyURL
func (a *API) SaveProvider(ctx context.Context, p ProviderInput) ([]string, error) // trả danh sách model
func (a *API) RemoveProvider(id string) error
func (a *API) RetryProvider(id string) error
func (a *API) KeyHint(id string) (string, error)
func (a *API) Models(ctx context.Context, provider string) (ModelList, error) // Models, SuggestedMain, SuggestedFast
func (a *API) SetRoutes(main, fast []config.ModelRef) error
func (a *API) PreviewTool(id string) (Preview, error)
func (a *API) SetTool(id string, connected bool) error
func (a *API) Try(ctx context.Context) (TrialView, error)
func (a *API) SetPaused(paused bool) error
func (a *API) SetAutostart(on bool) error
func (a *API) SetLanguage(lang string) error
func (a *API) FinishWelcome() error
func (a *API) MoveToApplications() error
func (a *API) OpenKeyPage(preset string) error    // chỉ mở URL trong danh mục
```

Sự kiện `changed` (không dữ liệu); giao diện nhận xong thì gọi `View`. Phát nhiều nhất 4 lần mỗi giây.

- [ ] **Step 1: Tạo module và test `session`.** Dùng `secrets` giả có thể treo. (a) `Open` treo 2 giây: `View` trả ngay với `opening`, sau 1 giây thành `waiting_keychain`, xong thì `running`. (b) `ErrInUse` cho `in_use`; giải phóng rồi `Retry` cho `running`. (c) `ErrPortBusy` cho `port_busy`, `Problem.Detail` có số cổng. (d) đóng app khi `Open` còn treo: kết thúc trong 1 giây.
- [ ] **Step 2: Chạy `go test -tags server ./...` ở `desktop`.** Expected: FAIL, chưa có `session`.
- [ ] **Step 3: Viết `session.go`:** một goroutine sở hữu vòng đời engine; mọi thứ chờ Keychain nằm ở đó. `Failures()` của engine đưa `Phase` về `failed` và phát `changed`.
- [ ] **Step 4: Viết test bảng cho `problem.go`.** Mã: `bad_key`, `offline`, `in_use`, `port_busy`, `keychain`, `file_unreadable` (`ErrUnparsable`), `file_ignored` (`ErrIgnoredByTool`), `file_not_editable`, `originals_lost`, `credentials_withheld`, `not_in_place`, `no_model`, `all_failed`, `cancelled`, `unknown`. Lỗi bọc nhiều lớp chọn mã cụ thể nhất. Test đưa một key giả vào từng lỗi của nhà cung cấp: `Detail` không chứa key đó.
- [ ] **Step 5: Viết `problem.go`, `api.go`.** `SaveProvider` dùng ID bằng tên preset; preset đã có thì thay key. `Language`, `Welcome` lưu trong `desktop.json` ở thư mục dữ liệu, ghi bằng file tạm rồi rename; file thiếu hoặc hỏng thì dùng ngôn ngữ hệ thống và `Welcome` bằng "chưa có nhà cung cấp nào".
- [ ] **Step 6: Test `API` với engine thật và nhà cung cấp giả:** thêm key, chọn model, kết nối một công cụ trong HOME tạm, gửi thử, ngắt; sau mỗi bước `View` đúng. Quét `desktop.json`, SQLite, log và mọi giá trị `API` trả về: không có key thử.
- [ ] **Step 7: Sinh bindings, viết `desktop.yml`:** job Linux chạy các kiểm tra ở Global Constraints và `wails3 generate bindings` rồi `git diff --exit-code`. Chỉ chạy khi `desktop/`, `internal/` hoặc `go.mod` đổi.
- [ ] **Step 8: Kiểm tra module gốc không kéo theo Wails:** `go list -m all | grep -c wails` ở gốc. Expected: `0`. Commit `desktop: add the service behind the interface`.

---

### Task 3: Giao diện, có điểm dừng chờ duyệt

**Files:** Create `desktop/web/src/**`, `desktop/web/e2e/screens.spec.ts`.

**Consumes:** các kiểu và method của `API` ở Task 2 qua `bindings`.
**Produces:** `interface Client` (cùng method với `API`, cộng `onChanged(fn): () => void`); `fakeClient(scenario)` cho test và bản xem trước.

- [ ] **Step 1: Xem lần mở đầu của OmniRoute** (tài liệu và ảnh công khai), ghi 3 điều nên học và 3 điều nên tránh vào `docs/m2-ui-notes.md`, có nguồn. Bản thiết kế yêu cầu việc này trước M2.
- [ ] **Step 2: Viết `fake.ts` và các tình huống:** `first-open`, `running`, `key-problem`, `all-failed`, `port-busy`, `in-use`, `waiting-keychain`, `from-dmg`, `refused`, `paused`.
- [ ] **Step 3: Viết test Vitest,** mỗi mục một test:
  - Dán key có khoảng trắng: gửi đi đúng một lần khi bấm nút; ô key được xóa khỏi trạng thái sau khi lưu thành công.
  - `bad_key` và `offline` hiện hai câu khác nhau, mỗi câu có một nút hành động.
  - `Suggest` trả rỗng: người dùng phải tự chọn model, nút tiếp tục bị khóa.
  - Không công cụ nào được chọn sẵn. Kết nối xong hiện lời nhắc mở lại phiên của công cụ.
  - Trước khi kết nối, danh sách thay đổi hiện đủ dòng và lời báo về tính tiền theo API key.
  - Bước 2 và 3 bỏ qua được. Bước 3 ghi rõ có thể tốn một ít token.
  - `main` là model của hãng khác và công cụ là Claude Code: hiện lưu ý ở mục 4.5 của bản thiết kế.
  - `refused`: màn hình chính nói công cụ nào bị từ chối và nút kết nối lại.
  - Đóng rồi mở lại cửa sổ giữa lúc kiểm tra key: không còn vòng quay.
  - `vi.ts` và `en.ts` cùng bộ khóa, không khóa nào rỗng, không chứa từ bị cấm.
- [ ] **Step 4: Chạy `npm run check`.** Expected: FAIL, chưa có màn hình.
- [ ] **Step 5: Viết bốn màn hình:** `Welcome` (3 bước), `Home`, `Providers`, `Tools`, theo khung ở mục 5 của bản thiết kế. Cửa sổ 720 x 560, co tới 560 x 480. Theo nền sáng và tối của hệ thống. Dùng được hoàn toàn bằng bàn phím; ô key là `type="password"` có nút hiện.
- [ ] **Step 6: Playwright chụp mọi tình huống** ở nền sáng, nền tối, hai ngôn ngữ; kiểm tra không có chữ tràn (`scrollWidth <= clientWidth`) và độ tương phản chữ tối thiểu 4.5.
- [ ] **Step 7: DỪNG, chờ chủ dự án duyệt.** Gửi bản xem trước bấm được, chạy bằng dữ liệu mẫu, và ảnh các màn hình. Sửa theo góp ý trước khi sang Task 4. Commit `desktop: add the interface`.

---

### Task 4: Vỏ macOS

**Files:** Create `desktop/{shell.go,place.go,mac_darwin.go}`, `_test.go`. Modify `desktop/main.go`. Tham khảo `spike/m0` trên nhánh `m0-spike`; viết lại, không chép nguyên.

**Consumes:** `session`, `API`, `View` (Task 2).
**Produces:** `func inPlace(executable string) bool`; `func moveToApplications(bundle, dest string) error`; `func quitChoice(connected []string, systemQuit bool) choice`.

- [ ] **Step 1: Viết test `place`:** đường dẫn có `/AppTranslocation/` hoặc bắt đầu bằng `/Volumes/` là chưa đúng chỗ; `/Applications/D-Router.app/...` và `~/Applications/...` là đúng; binary ngoài bundle (lúc phát triển) là đúng. Chuyển vào thư mục tạm: chép xong mới đổi tên; đích đã có bản cũ thì giữ bản cũ tới khi bản mới vào chỗ, chép lỗi thì bản cũ còn nguyên.
- [ ] **Step 2: Viết `place.go`.** Đang chạy ở bản sao thì chép bundle bằng `ditto`, mở bản mới, rồi thoát. Không ghi được vào `/Applications` thì hướng dẫn kéo tay. Khi chưa đúng chỗ, `SetAutostart` và `SetTool(id, true)` trả `not_in_place`.
- [ ] **Step 3: Viết test `quitChoice`:** không công cụ nào kết nối thì thoát ngay; có thì hỏi; `systemQuit` (đăng xuất, tắt máy) thì thoát ngay.
- [ ] **Step 4: Viết `shell.go`:** một tiến trình; mở lần hai và bấm đúp trong Finder đều hiện cửa sổ; đóng cửa sổ thì ẩn cùng icon Dock. Menu: trạng thái, Mở, Tạm dừng, từng công cụ hai chế độ "Gói của bạn" và "D-Router", Thoát. Hộp thoại thoát: "Ngắt kết nối rồi thoát", "Vẫn thoát", "Ở lại". Ngắt lỗi thì không thoát và nói công cụ nào.
- [ ] **Step 5: Viết `mac_darwin.go`:** đọc Apple event để biết app được mở lúc đăng nhập (có thì không bật cửa sổ; không rõ thì coi là người dùng mở); `NSProcessInfo beginActivityWithOptions:NSActivityUserInitiatedAllowingIdleSystemSleep` khi server đang chạy, kết thúc khi dừng. Máy vẫn ngủ bình thường.
- [ ] **Step 6: Biên dịch và vet cho macOS bằng `purego`,** chạy test. Expected: đạt. Commit `desktop: add the macOS shell`.

---

### Task 5: Thử đầu cuối và đóng gói

**Files:** Create `desktop/web/e2e/flow.spec.ts`, `desktop/build/{Info.plist,package.sh,smoke.sh}`, icon. Modify `.github/workflows/desktop.yml`, `README.md`.

- [ ] **Step 1: Viết `flow.spec.ts`,** chạy app thật build với tag `server`, HOME tạm, `secrets` trong file dev, nhà cung cấp giả:
  - Lần mở đầu: dán key sai thấy lỗi, dán key đúng, kết nối Claude Code, gửi thử, hoàn tất. `settings.json` đúng nội dung; một request gửi như công cụ làm được trả lời; màn hình chính đếm thêm một request trong 2 giây.
  - Ngắt kết nối: `settings.json` giống từng byte với trước khi kết nối.
  - Gửi request với key sai: màn hình chính báo bị từ chối.
  - Chiếm cổng 20777 trước khi mở: thấy `port_busy`; giải phóng rồi bấm thử lại thì chạy.
- [ ] **Step 2: Chạy trên Linux.** Expected: PASS, dưới 2 phút.
- [ ] **Step 3: Viết `package.sh`:** build arm64 và amd64 với tag `production`, `lipo`, `Info.plist`, ký ad-hoc, `.dmg`. Dừng nếu binary có chế độ server (`go version -m` không được có tag `server`). Icon riêng của D-Router thay cho icon mẫu của Wails.
- [ ] **Step 4: Viết `smoke.sh` và job macOS,** chỉ chạy khi có PR vào `main`: app mở được, có cửa sổ, server trả 401 khi thiếu key, thoát sạch, ảnh chụp là artifact. Cài đặt thử được chuẩn bị trước bằng CLI trên keychain tạm.
- [ ] **Step 5: README:** thêm cách cài từ `.dmg`, nói rõ bản này chưa ký nên macOS chặn ở lần mở đầu và cách cho phép. Commit `desktop: package for macOS`.

---

### Task 6: Chủ dự án thử trên máy Mac

- [ ] **Step 1: Gửi `.dmg` và hướng dẫn một trang.** Không cần Terminal, trừ một lệnh đo ở M4.

| Mã | Việc | Đạt khi |
|---|---|---|
| M1 | Mở từ `.dmg` | App đề nghị chuyển vào Applications và tự mở lại từ đó |
| M2 | Lần mở đầu với key thật | Từ lúc mở `.dmg` tới request đầu tiên qua Claude Code dưới 5 phút |
| M3 | Claude Code đọc và sửa một file, qua Anthropic trực tiếp | File đúng; phần còn thiếu của M1 |
| M4 | 10 phút dùng pin, cửa sổ đóng, không thoát app | Không khoảng nghỉ nào quá 2 giây (thay cho B3 của M0) |
| M5 | Bật tự chạy, đăng xuất, đăng nhập | App ở thanh menu, không bật cửa sổ (thay cho B2 của M0) |
| M6 | Tắt D-Router trong Mục đăng nhập của macOS | Công tắc trong app thành "tắt" |
| M7 | Thoát khi Claude Code còn kết nối | Hộp thoại hiện; chọn ngắt thì cấu hình cũ trở lại |

- [ ] **Step 2: M4 không đạt** thì tách engine thành tiến trình riêng, viết kế hoạch riêng. **M5 không đạt** thì app luôn khởi động im lặng.
- [ ] **Step 3: Ghi `docs/m2-verification.md`,** review toàn nhánh bằng một reviewer độc lập, sửa, tạo PR. Viết kế hoạch M2b.

## Quyết định trong kế hoạch này

| Quyết định | Lý do | Nếu sai |
|---|---|---|
| Giữ cách lưu key hiện tại trong M2a | Gọi thẳng Keychain API gắn quyền đọc với chữ ký app. App chưa có Developer ID thì mỗi bản dựng là một chữ ký khác, macOS có thể hỏi mật khẩu sau mỗi lần cập nhật [Suy luận] | Chuyển key một lần khi có Developer ID; đã có interface `secrets.Store` |
| Bundle identifier `vn.dsolutions.drouter` | Mục đăng nhập và quyền của macOS gắn với tên này | Đổi sau khi phát hành thì người dùng phải bật lại tự chạy |
| CSS thuần, không thư viện UI | Bốn màn hình; ít phụ thuộc phải cập nhật và kèm giấy phép | Viết thêm vài thành phần |
| Chuyển app vào Applications thay vì chỉ nhắc | Tiêu chí 5 phút, không cần hướng dẫn | Bỏ nút, còn lời nhắc |
