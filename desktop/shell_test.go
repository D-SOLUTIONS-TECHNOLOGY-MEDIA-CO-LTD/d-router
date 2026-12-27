package main

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestQuitChoice(t *testing.T) {
	for _, c := range []struct {
		connected []string
		system    bool
		want      choice
	}{
		{nil, false, quitNow},
		{nil, true, quitNow},
		{[]string{"Codex"}, false, askFirst},
		{[]string{"Codex"}, true, quitNow}, // must not hold up a logout
	} {
		if got := quitChoice(c.connected, c.system); got != c.want {
			t.Errorf("%v, %v: %v", c.connected, c.system, got)
		}
	}
}

// fakeDesktop answers dialogs with the given buttons.
type fakeDesktop struct {
	answers []int
	asked   []string
	opened  []string
	quits   int
}

func (d *fakeDesktop) show()              { d.opened = append(d.opened, "") }
func (d *fakeDesktop) showTool(id string) { d.opened = append(d.opened, id) }
func (d *fakeDesktop) quit()              { d.quits++ }
func (d *fakeDesktop) ask(title, text string, buttons ...string) int {
	d.asked = append(d.asked, title+"\n"+text+"\n"+strings.Join(buttons, "|"))
	a := d.answers[0]
	d.answers = d.answers[1:]
	return a
}

func newShell(answers ...int) (*shell, *fakeDesktop, *[]string) {
	d, off := &fakeDesktop{answers: answers}, &[]string{}
	s := &shell{
		desktop: d, language: func() string { return "vi" },
		tools: func() []ToolView {
			all := []ToolView{{ID: "claude-code", Name: "Claude Code", Connected: true}, {ID: "codex", Name: "Codex", Connected: true}, {ID: "opencode", Name: "OpenCode"}}
			return slices.DeleteFunc(all, func(t ToolView) bool { return slices.Contains(*off, t.ID) })
		},
		setTool:   func(id string, on bool) error { *off = append(*off, id); return nil },
		setPaused: func(bool) error { return nil },
	}
	return s, d, off
}

func TestQuitDisconnectsFirst(t *testing.T) {
	s, d, off := newShell(0)
	s.askQuit()
	if !reflect.DeepEqual(*off, []string{"claude-code", "codex"}) || d.quits != 1 || !s.shouldQuit(false) {
		t.Errorf("disconnected %v, quit %d times", *off, d.quits)
	}
	if !strings.Contains(d.asked[0], "Claude Code, Codex") || !strings.Contains(d.asked[0], "Ngắt kết nối rồi thoát|Vẫn thoát|Ở lại") {
		t.Error(d.asked[0])
	}
}

func TestQuitAnyway(t *testing.T) {
	s, d, off := newShell(1)
	s.askQuit()
	if len(*off) != 0 || d.quits != 1 {
		t.Errorf("disconnected %v, quit %d times", *off, d.quits)
	}
}

func TestStay(t *testing.T) {
	s, d, off := newShell(2)
	s.askQuit()
	if len(*off) != 0 || d.quits != 0 {
		t.Errorf("disconnected %v, quit %d times", *off, d.quits)
	}
}

func TestQuitStopsIfDisconnectingFails(t *testing.T) {
	s, d, _ := newShell(0, 0)
	s.setTool = func(id string, on bool) error {
		if id == "codex" {
			return &Problem{"file_unreadable", "line 3"}
		}
		return nil
	}
	s.askQuit()
	if d.quits != 0 || len(d.asked) != 2 || !strings.Contains(d.asked[1], "Codex") || strings.Contains(d.asked[1], "Claude Code") {
		t.Errorf("quit %d times, asked %q", d.quits, d.asked)
	}
}

func TestQuitTellsAboutLostSettings(t *testing.T) {
	s, d, _ := newShell(0, 0)
	s.setTool = func(id string, on bool) error {
		if id == "codex" {
			return &Problem{"originals_lost", ""}
		}
		return nil
	}
	s.askQuit()
	if d.quits != 1 || len(d.asked) != 2 || !strings.Contains(d.asked[1], "Codex") {
		t.Errorf("quit %d times, asked %q", d.quits, d.asked)
	}
}

func labels(items []menuItem) (all []string) {
	for _, i := range items {
		l := i.Label
		if i.Checked {
			l += "*"
		}
		if len(i.Items) > 0 {
			l += "(" + strings.Join(labels(i.Items), ",") + ")"
		}
		all = append(all, l)
	}
	return all
}

func TestMenu(t *testing.T) {
	v := View{Phase: PhaseRunning, Language: "vi", Main: []ModelView{{}}, Tools: []ToolView{
		{ID: "claude-code", Name: "Claude Code", Installed: true, Connected: true},
		{ID: "codex", Name: "Codex", Installed: true},
		{ID: "opencode", Name: "OpenCode"},
	}}
	want := []string{"Đang chạy", "", "Mở D-Router", "Tạm dừng", "", "Claude Code(Gói của bạn,D-Router*)", "Codex(Gói của bạn*,D-Router)", "", "Thoát D-Router"}
	if got := labels(menuOf(v)); !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	v.Phase, v.Language = PhasePaused, "en"
	if got := labels(menuOf(v)); got[0] != "Paused" || got[3] != "Resume" {
		t.Errorf("%q", got)
	}
	for _, p := range []Phase{PhaseOpening, PhaseKeychain, PhasePortBusy, PhaseInUse, PhaseFailed} {
		got := labels(menuOf(View{Phase: p, Language: "vi"}))
		if !reflect.DeepEqual(got[1:], []string{"", "Mở D-Router", "", "Thoát D-Router"}) || got[0] == "" {
			t.Errorf("%s: %q", p, got)
		}
	}
}

func TestMenuActions(t *testing.T) {
	s, d, off := newShell(0, 0)
	s.do(menuItem{Do: doConnect, Tool: "opencode"}) // the window shows first what changes
	if len(*off) != 0 || !reflect.DeepEqual(d.opened, []string{"opencode"}) {
		t.Errorf("connected %v, opened %q", *off, d.opened)
	}
	s.do(menuItem{Do: doDisconnect, Tool: "codex"})
	if !reflect.DeepEqual(*off, []string{"codex"}) || !strings.Contains(d.asked[0], "Codex") {
		t.Errorf("disconnected %v, asked %q", *off, d.asked)
	}
	s.setTool = func(string, bool) error { return errors.New("no") }
	s.do(menuItem{Do: doDisconnect, Tool: "claude-code"})
	if !strings.Contains(d.asked[1], "Claude Code") || d.asked[1] == strings.ReplaceAll(d.asked[0], "Codex", "Claude Code") {
		t.Errorf("%q", d.asked)
	}
}

// The main thread must not wait for a tool that the keychain holds up.
func TestQuittingDoesNotReadTheTools(t *testing.T) {
	s, d, _ := newShell(2)
	s.tools = func() []ToolView { t.Error("the tools were read"); return nil }
	s.saw(View{Tools: []ToolView{{ID: "codex", Name: "Codex", Connected: true}}})
	if !s.shouldQuit(true) {
		t.Error("a logout is held up")
	}
	s.tools = func() []ToolView { return nil }
	if s.shouldQuit(false) {
		t.Error("no question")
	}
	eventually(t, "the end of the app: the tool is not connected any more", func() bool { return s.leaving.Load() })
	if len(d.asked) != 0 {
		t.Errorf("asked %q", d.asked)
	}
}

func TestMenuNamesTheKeychain(t *testing.T) {
	v := View{Phase: PhaseFailed, Language: "vi", Problem: &Problem{Code: "keychain"}}
	if got := labels(menuOf(v))[0]; !strings.Contains(got, "Keychain") {
		t.Errorf("%q", got)
	}
}
