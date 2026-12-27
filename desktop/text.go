package main

// texts are those outside of the window. The window has its own in web/src/i18n.
type texts struct {
	phases                                            map[Phase]string
	keychain, noModel, open, pause, resume, own, quit string
	quitTitle, quitText                               string
	quitDisconnect, quitAnyway, stay, ok              string
	notDisconnected, flawTitle, flawText              string
	disconnected, restart                             string
}

func textsOf(language string) texts {
	if language == "vi" {
		return vietnamese
	}
	return english
}

var vietnamese = texts{
	phases: map[Phase]string{
		PhaseOpening: "Đang mở", PhaseKeychain: "Đang chờ Keychain", PhaseRunning: "Đang chạy", PhasePaused: "Đang tạm dừng",
		PhasePortBusy: "Không chạy: cổng đang bị chương trình khác dùng", PhaseInUse: "Không chạy: D-Router đang mở ở nơi khác",
		PhaseFailed: "Không chạy: có lỗi",
	},
	keychain: "Không chạy: chưa mở được Keychain", noModel: "Chưa có model chính", open: "Mở D-Router", pause: "Tạm dừng", resume: "Chạy tiếp", own: "Gói của bạn", quit: "Thoát D-Router",
	quitTitle:      "Thoát D-Router?",
	quitText:       "%s đang gọi model qua D-Router và sẽ báo lỗi khi D-Router không chạy. Ngắt kết nối thì công cụ dùng lại cài đặt cũ.",
	quitDisconnect: "Ngắt kết nối rồi thoát", quitAnyway: "Vẫn thoát", stay: "Ở lại", ok: "Đã hiểu",
	notDisconnected: "Chưa ngắt được kết nối",
	flawTitle:       "Đã ngắt kết nối, nhưng thiếu cài đặt cũ",
	flawText:        "Một phần cài đặt cũ của %s không trả lại được. Hãy mở file cài đặt của công cụ và nhập lại nếu bạn cần.",
	disconnected:    "%s đã về cài đặt cũ",
	restart:         "Hãy đóng và mở lại %s để dùng cài đặt đó.",
}

var english = texts{
	phases: map[Phase]string{
		PhaseOpening: "Opening", PhaseKeychain: "Waiting for the Keychain", PhaseRunning: "Running", PhasePaused: "Paused",
		PhasePortBusy: "Not running: another program uses the port", PhaseInUse: "Not running: D-Router is open somewhere else",
		PhaseFailed: "Not running: there was an error",
	},
	keychain: "Not running: the Keychain did not open", noModel: "No main model", open: "Open D-Router", pause: "Pause", resume: "Resume", own: "Your plan", quit: "Quit D-Router",
	quitTitle:      "Quit D-Router?",
	quitText:       "%s calls models through D-Router and gets errors while it does not run. If you disconnect, the tool uses its old settings again.",
	quitDisconnect: "Disconnect and quit", quitAnyway: "Quit anyway", stay: "Stay", ok: "OK",
	notDisconnected: "Could not disconnect",
	flawTitle:       "Disconnected, but old settings are missing",
	flawText:        "Some of the old settings of %s could not be put back. Open the settings file of the tool and enter them again if you need them.",
	disconnected:    "%s has its old settings again",
	restart:         "Close and reopen %s to use them.",
}
