package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A fake chat app: its windows as an accessibility tree, and the clock. AX writes
// and the send button's AXPress act on it the way the app would; every write is
// recorded in w.log, every axSystem call except the clock in w.sysCalls. axSystem
// has no way to activate an app or post an event, so no test needs to look for one.

const (
	watched    = "홍길동"
	secret     = "비밀 답장 7f3a"
	axFailCode = -25200 // kAXErrorFailure: what KakaoTalk 26.10.0's send button returns while it sends
)

type fakeEl struct {
	w         *world
	label     string
	attrs     map[string]string
	failing   map[string]bool // reads of these fail
	flags     map[string]bool
	kids      []*fakeEl
	sheets    []*fakeEl
	canSet    map[string]bool
	actions   []string
	keep      func(string) string // an input: what it stores when a value is set
	enabledFn func() bool         // a button: what AXEnabled reads
	press     func()              // what AXPress does
	pressCode int                 // what AXPress returns
	isApp     bool                // the application element: AXWindows is w.windows
}

func (w *world) el(role string, kids ...*fakeEl) *fakeEl {
	return &fakeEl{w: w, label: role, attrs: map[string]string{axRoleAttr: role}, failing: map[string]bool{},
		flags: map[string]bool{}, canSet: map[string]bool{}, kids: kids}
}

func (e *fakeEl) with(attr, v string) *fakeEl { e.attrs[attr] = v; return e }

func (e *fakeEl) str(attr string) (string, bool, error) {
	e.w.reads++
	if e.failing[attr] {
		return "", false, errAXRead
	}
	v, ok := e.attrs[attr]
	return v, ok, nil
}

func (e *fakeEl) flag(attr string) (bool, bool, error) {
	e.w.reads++
	if e.failing[attr] {
		return false, false, errAXRead
	}
	if attr == axEnabledAttr && e.enabledFn != nil {
		return e.enabledFn(), true, nil
	}
	v, ok := e.flags[attr]
	return v, ok, nil
}

func (e *fakeEl) elems(attr string) ([]axElem, error) {
	e.w.reads++
	if e.failing[attr] {
		return nil, errAXRead
	}
	var src []*fakeEl
	switch {
	case attr == axKidsAttr:
		src = e.kids
	case attr == axSheetsAttr:
		src = e.sheets
	case attr == axWinsAttr && e.isApp:
		src = e.w.windows
	}
	out := make([]axElem, 0, len(src))
	for _, k := range src {
		out = append(out, k)
	}
	return out, nil
}

func (e *fakeEl) settable(attr string) (bool, error) {
	if e.failing["settable "+attr] {
		return false, errAXRead
	}
	return e.canSet[attr], nil
}

func (e *fakeEl) hasAction(action string) (bool, error) {
	return slices.Contains(e.actions, action), nil
}

func (e *fakeEl) same(other axElem) bool {
	o, ok := other.(*fakeEl)
	return ok && o == e
}

func (e *fakeEl) set(attr, v string) bool {
	e.w.log = append(e.w.log, "set "+e.label+" "+attr)
	if attr == axValueAttr && e.keep != nil {
		v = e.keep(v)
	}
	e.attrs[attr] = v
	return true
}

func (e *fakeEl) act(action string) int {
	e.w.log = append(e.w.log, "act "+e.label+" "+action)
	if action == axPress {
		e.w.presses++
		if e.press != nil {
			e.press()
		}
	}
	return e.pressCode
}

type world struct {
	log      []string // every write and action, in order
	sysCalls []string // every axSystem call except sleep and now
	reads    int
	presses  int
	sent     []string // "<window title>: <text>" per press that sent
	clock    time.Time
	sleeps   int
	onSleep  func() // called after each sleep

	trust, running bool
	appEl, main    *fakeEl
	table          *fakeEl
	windows        []*fakeEl
	chat           *chatParts // the watched chat's window, as fresh builds it
}

func (w *world) trusted() bool { w.sysCalls = append(w.sysCalls, "trusted"); return w.trust }
func (w *world) sleep(d time.Duration) {
	w.clock = w.clock.Add(d)
	w.sleeps++
	if w.onSleep != nil {
		w.onSleep()
	}
}
func (w *world) now() time.Time { return w.clock }

func (w *world) app(string) (axElem, bool) {
	w.sysCalls = append(w.sysCalls, "app")
	if !w.running {
		return nil, false
	}
	return w.appEl, true
}

// chatParts is one chat window and the two controls a send uses in it.
type chatParts struct{ win, input, button *fakeEl }

// openChat adds a chat window titled title, as KakaoTalk 26.10.0 builds one: the
// message list (a table, whose cells may hold settable text areas and buttons that
// read like a send button: never used), a toolbar (likewise), the input in a scroll
// area and the send button, disabled while the input is empty. A press sends what
// the input holds and empties it, and returns kAXErrorFailure.
func (w *world) openChat(title string) *chatParts {
	input := w.el(roleTextArea).with(axValueAttr, "")
	input.label = "input"
	input.canSet[axValueAttr] = true
	button := w.el(roleButton).with(axDescAttr, "전송")
	button.label = "send button"
	button.actions = []string{axPress}
	button.pressCode = axFailCode
	button.enabledFn = func() bool { return input.attrs[axValueAttr] != "" }
	button.press = func() {
		if v := input.attrs[axValueAttr]; v != "" {
			w.sent = append(w.sent, title+": "+v)
			input.attrs[axValueAttr] = ""
		}
	}
	bubble := w.el(roleTextArea).with(axValueAttr, "a message")
	bubble.canSet[axValueAttr] = true
	inList := w.el(roleButton).with(axTitleAttr, "Send")
	inList.actions = []string{axPress}
	inBar := w.el(roleButton).with(axTitleAttr, "send")
	inBar.actions = []string{axPress}
	emoji := w.el(roleButton).with(axDescAttr, "이모티콘")
	emoji.actions = []string{axPress}
	win := w.el("AXWindow",
		w.el(roleScroll, w.el(roleTable, w.el(roleRow, w.el(roleCell, bubble, inList)))),
		w.el(roleToolbar, inBar),
		w.el("AXGroup", w.el(roleScroll, input), emoji, w.el("AXGroup", button)),
	).with(axTitleAttr, title).with(axIDAttr, "FSChatWindow")
	win.label = "chat window " + title
	win.flags[axMinimizedAttr] = false
	w.windows = append(w.windows, win)
	return &chatParts{win: win, input: input, button: button}
}

func (w *world) text(v string) *fakeEl  { return w.el(roleText).with(axValueAttr, v) }
func (w *world) image(d string) *fakeEl { return w.el(roleImage).with(axDescAttr, d) }

// row is a chat list row whose one cell holds kids.
func (w *world) row(kids ...*fakeEl) *fakeEl {
	return w.el(roleRow, w.el(roleCell, kids...))
}

// fresh is a running app with its main window (whose chat list holds the rows
// that rows(w) builds) and the watched chat's window open, both behind other apps.
func fresh(rows func(w *world) []*fakeEl) *world {
	w := &world{trust: true, running: true, clock: time.Unix(1_800_000_000, 0)}
	w.table = w.el(roleTable, rows(w)...)
	tab := w.el(roleCheckBox).with(axIDAttr, chatsTabID)
	w.main = w.el("AXWindow", w.el("AXGroup", tab), w.el(roleScroll, w.table)).with(axIDAttr, mainWindowID).with(axTitleAttr, "main")
	w.main.label = "main window"
	w.appEl = w.el("AXApplication")
	w.appEl.isApp = true
	w.windows = []*fakeEl{w.main}
	w.chat = w.openChat(watched)
	return w
}

// standardRows: the self chat, the watched chat, and near misses of its name.
func standardRows(w *world) []*fakeEl {
	return []*fakeEl{
		w.row(w.image("badge me"), w.text("my name")),
		w.row(w.image("profile"), w.text(watched), w.text("last line")),
		w.row(w.text(watched + " ")),
		w.row(w.text(watched + "2")),
		w.row(w.text(watched + ", someone")),
	}
}

var stepLine = regexp.MustCompile(`^send step: [a-z]+ \d+ms( ax=-?\d+)?$`)

// send runs one send against w and returns its log lines and error. Every log
// line is a step line and carries neither the text nor a name.
func send(t *testing.T, w *world, job sendJob) ([]string, error) {
	t.Helper()
	var lines []string
	err := runSend(context.Background(), w, job, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	for _, l := range lines {
		if !stepLine.MatchString(l) || strings.Contains(l, watched) || strings.Contains(l, secret) {
			t.Errorf("log line %q", l)
		}
	}
	for _, c := range w.sysCalls {
		if c != "trusted" && c != "app" {
			t.Errorf("the send called %s", c)
		}
	}
	return lines, err
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

var (
	typed   = []string{"set input AXValue"}
	pressed = []string{"set input AXValue", "act send button AXPress"}
	cleared = []string{"set input AXValue", "set input AXValue"}
)

// The whole send: one write, one press, the press's kAXErrorFailure ignored, the
// input emptied by the app = sent.
func TestSendWritesAndPressesOnce(t *testing.T) {
	w := fresh(standardRows)
	w.openChat("someone else") // another chat window, left alone
	lines, err := send(t, w, sendJob{Names: []string{"길동이", watched}, Text: secret})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !slices.Equal(w.sent, []string{watched + ": " + secret}) || !slices.Equal(w.log, pressed) || w.presses != 1 {
		t.Fatalf("sent %q, log %v", w.sent, w.log)
	}
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "send step: press ") && strings.HasSuffix(l, fmt.Sprintf(" ax=%d", axFailCode))
	}) {
		t.Fatalf("no press line with the AX code: %v", lines)
	}
}

func TestSendNeedsExactlyOneChatWindow(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  string
	}{
		{"none open", func(w *world) { w.windows = w.windows[:1] }, "chat window not open"},
		{"minimized", func(w *world) { w.chat.win.flags[axMinimizedAttr] = true }, "chat window not open"},
		{"minimized unreadable", func(w *world) { w.chat.win.failing[axMinimizedAttr] = true }, "chat window not open"},
		{"minimized absent", func(w *world) { delete(w.chat.win.flags, axMinimizedAttr) }, "chat window not open"},
		{"another chat", func(w *world) { w.chat.win.attrs[axTitleAttr] = "someone else" }, "chat window not open"},
		{"near miss", func(w *world) { w.chat.win.attrs[axTitleAttr] = watched + " " }, "chat window not open"},
		{"main window titled so", func(w *world) {
			w.windows = w.windows[:1]
			w.main.attrs[axTitleAttr] = watched
		}, "chat window not open"},
		{"two", func(w *world) { w.openChat(watched) }, "chat window ambiguous"},
		{"two names, two windows", func(w *world) { w.openChat("길동이") }, "chat window ambiguous"},
		{"another title unreadable", func(w *world) { w.openChat("x").win.failing[axTitleAttr] = true }, "chat window unreadable"},
		{"identifier unreadable", func(w *world) { w.openChat("x").win.failing[axIDAttr] = true }, "chat window unreadable"},
		{"window list unreadable", func(w *world) { w.appEl.failing[axWinsAttr] = true }, "chat window unreadable"},
		{"app not running", func(w *world) { w.running = false }, "chat app not running"},
	} {
		w := fresh(standardRows)
		c.setup(w)
		_, err := send(t, w, sendJob{Names: []string{watched, "길동이"}, Text: secret})
		if errText(err) != c.want {
			t.Errorf("%s: got %v, want %s", c.name, err, c.want)
		}
		if len(w.log) != 0 || len(w.sent) != 0 {
			t.Errorf("%s: something was written or pressed: %v", c.name, w.log)
		}
	}
}

func TestSendRefusesABusyWindow(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  string
	}{
		{"a sheet", func(w *world) { w.chat.win.sheets = []*fakeEl{w.el(roleSheet)} }, "chat window busy"},
		{"a dialog inside", func(w *world) { w.chat.win.kids = append(w.chat.win.kids, w.el(roleDialog)) }, "chat window busy"},
		{"sheets unreadable", func(w *world) { w.chat.win.failing[axSheetsAttr] = true }, "chat window unreadable"},
	} {
		w := fresh(standardRows)
		c.setup(w)
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != c.want || len(w.log) != 0 {
			t.Errorf("%s: got %v, log %v", c.name, err, w.log)
		}
	}
}

// Your own draft in the input is never touched.
func TestSendNeverOverwritesADraft(t *testing.T) {
	w := fresh(standardRows)
	w.chat.input.attrs[axValueAttr] = "my draft"
	_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
	if errText(err) != "chat input has a draft" || len(w.log) != 0 || w.chat.input.attrs[axValueAttr] != "my draft" {
		t.Fatalf("got %v, log %v, input %q", err, w.log, w.chat.input.attrs[axValueAttr])
	}
	w = fresh(standardRows)
	w.chat.input.failing[axValueAttr] = true
	if _, err := send(t, w, sendJob{Names: []string{watched}, Text: secret}); errText(err) != "chat window unreadable" || len(w.log) != 0 {
		t.Fatalf("unreadable input: got %v, log %v", err, w.log)
	}
}

func TestSendNeedsExactlyOneInput(t *testing.T) {
	deep := func(w *world, levels int, leaf *fakeEl) *fakeEl {
		for range levels {
			leaf = w.el("AXGroup", leaf)
		}
		return leaf
	}
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  string
	}{
		{"not settable", func(w *world) { w.chat.input.canSet[axValueAttr] = false }, "chat input not found"},
		{"two", func(w *world) {
			other := w.el(roleTextArea).with(axValueAttr, "")
			other.canSet[axValueAttr] = true
			w.chat.win.kids = append(w.chat.win.kids, other)
		}, "chat input not found"},
		{"settable unreadable", func(w *world) { w.chat.input.failing["settable "+axValueAttr] = true }, "chat window unreadable"},
		{"a branch unreadable", func(w *world) { w.chat.win.kids[2].failing[axKidsAttr] = true }, "chat window unreadable"},
		{"a role unreadable", func(w *world) { w.chat.win.kids[1].failing[axRoleAttr] = true }, "chat window unreadable"},
		{"deeper than the walk", func(w *world) { w.chat.win.kids = append(w.chat.win.kids, deep(w, walkMaxDepth, w.el("AXGroup"))) }, "chat window unreadable"},
		{"more elements than the walk", func(w *world) {
			for range walkMaxElems {
				w.chat.win.kids = append(w.chat.win.kids, w.el("AXGroup"))
			}
		}, "chat window unreadable"},
	} {
		w := fresh(standardRows)
		c.setup(w)
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != c.want || len(w.log) != 0 {
			t.Errorf("%s: got %v, log %v", c.name, err, w.log)
		}
	}
}

// The text must read back exactly; otherwise what the write left is cleared and
// nothing is pressed.
func TestReadBackMismatchIsCleared(t *testing.T) {
	w := fresh(standardRows)
	w.chat.input.keep = func(s string) string { // the field drops the last character
		r := []rune(s)
		return string(r[:max(len(r)-1, 0)])
	}
	_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
	if errText(err) != "chat input not confirmed" || !slices.Equal(w.log, cleared) || w.presses != 0 || w.chat.input.attrs[axValueAttr] != "" {
		t.Fatalf("got %v, log %v, input %q", err, w.log, w.chat.input.attrs[axValueAttr])
	}
	// The field takes nothing: nothing to clear, nothing pressed.
	w = fresh(standardRows)
	w.chat.input.keep = func(string) string { return "" }
	if _, err := send(t, w, sendJob{Names: []string{watched}, Text: secret}); errText(err) != "chat input not confirmed" || !slices.Equal(w.log, typed) {
		t.Fatalf("empty field: got %v, log %v", err, w.log)
	}
}

func TestSendButtonMustBeOneAndEnabled(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  string
	}{
		{"never enabled", func(w *world) { w.chat.button.enabledFn = func() bool { return false } }, "send button disabled"},
		{"enabled unreadable", func(w *world) { w.chat.button.failing[axEnabledAttr] = true }, "send button disabled"},
		{"another label", func(w *world) { w.chat.button.attrs[axDescAttr] = "전송하기" }, "send button not found"},
		{"no AXPress", func(w *world) { w.chat.button.actions = nil }, "send button not found"},
		{"two", func(w *world) {
			b := w.el(roleMenuButton).with(axHelpAttr, " Send Message ")
			b.actions = []string{axPress}
			w.chat.win.kids = append(w.chat.win.kids, b)
		}, "send button not found"},
	} {
		w := fresh(standardRows)
		c.setup(w)
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != c.want || !slices.Equal(w.log, cleared) || w.presses != 0 || w.chat.input.attrs[axValueAttr] != "" {
			t.Errorf("%s: got %v, log %v, input %q", c.name, err, w.log, w.chat.input.attrs[axValueAttr])
		}
	}
	// A button that turns enabled a moment after the write is waited for.
	w := fresh(standardRows)
	w.chat.button.enabledFn = func() bool { return w.sleeps >= 3 }
	if _, err := send(t, w, sendJob{Names: []string{watched}, Text: secret}); err != nil || len(w.sent) != 1 {
		t.Fatalf("late button: %v, sent %q", err, w.sent)
	}
}

// Whatever changes between the write and the press stops the send; the input is
// emptied only while it still holds the text.
func TestWindowChangedBeforePress(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(w *world)
		log    []string
		input  string
	}{
		{"title", func(w *world) { w.chat.win.attrs[axTitleAttr] = "someone else" }, cleared, ""},
		{"a second window", func(w *world) { w.openChat(watched) }, cleared, ""},
		{"a sheet", func(w *world) { w.chat.win.sheets = []*fakeEl{w.el(roleSheet)} }, cleared, ""},
		{"minimized", func(w *world) { w.chat.win.flags[axMinimizedAttr] = true }, cleared, ""},
		{"you typed on", func(w *world) { w.chat.input.attrs[axValueAttr] = secret + "!" }, typed, secret + "!"},
	} {
		w := fresh(standardRows)
		enable := w.chat.button.enabledFn
		w.chat.button.enabledFn = func() bool { // the change lands once the button looks ready
			c.change(w)
			w.chat.button.enabledFn = enable
			return enable()
		}
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != "chat window changed" || w.presses != 0 || !slices.Equal(w.log, c.log) || w.chat.input.attrs[axValueAttr] != c.input {
			t.Errorf("%s: got %v, log %v, input %q", c.name, err, w.log, w.chat.input.attrs[axValueAttr])
		}
	}
}

// A press whose result is not seen is reported, never retried, and the text is
// left in the input.
func TestUnconfirmedSendIsLeftAlone(t *testing.T) {
	for _, code := range []int{axFailCode, 0} {
		w := fresh(standardRows)
		w.chat.button.press = nil
		w.chat.button.pressCode = code
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != "send not confirmed" || w.presses != 1 || !slices.Equal(w.log, pressed) || w.chat.input.attrs[axValueAttr] != secret {
			t.Errorf("code %d: got %v, presses %d, log %v, input %q", code, err, w.presses, w.log, w.chat.input.attrs[axValueAttr])
		}
	}
}

func TestUntrustedTouchesNothing(t *testing.T) {
	w := fresh(standardRows)
	w.trust = false
	lines, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
	if errText(err) != "accessibility permission missing" {
		t.Fatalf("got %v", err)
	}
	if !slices.Equal(w.sysCalls, []string{"trusted"}) || len(w.log) != 0 || w.reads != 0 || len(lines) != 0 {
		t.Fatalf("calls %v, changes %v, reads %d, log %v", w.sysCalls, w.log, w.reads, lines)
	}
	for _, job := range []sendJob{{Names: []string{watched}}, {Text: "x"}} {
		w := fresh(standardRows)
		if _, err := send(t, w, job); err == nil || len(w.sysCalls) != 0 {
			t.Errorf("%+v: got %v after %v", job, err, w.sysCalls)
		}
	}
}

// The send test checks the grant and stops: nothing tells the self chat's window
// apart, so nothing is read, typed or pressed.
func TestSendTestNeverTypes(t *testing.T) {
	w := fresh(standardRows)
	w.openChat("me")
	_, err := send(t, w, sendJob{Self: true, Names: []string{watched}, Text: sendTestLine})
	if errText(err) != "self chat cannot be identified" || !slices.Equal(w.sysCalls, []string{"trusted"}) || w.reads != 0 || len(w.log) != 0 {
		t.Fatalf("got %v after %v, reads %d, log %v", err, w.sysCalls, w.reads, w.log)
	}
	w = fresh(standardRows)
	w.trust = false
	if _, err := send(t, w, sendJob{Self: true, Text: sendTestLine}); errText(err) != "accessibility permission missing" {
		t.Fatalf("untrusted: %v", err)
	}
}

func TestSendStopsWhenTheBudgetIsSpent(t *testing.T) {
	w := fresh(standardRows)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runSend(ctx, w, sendJob{Names: []string{watched}, Text: secret}, func(string, ...any) {})
	if errText(err) != "send took too long" || len(w.log) != 0 {
		t.Fatalf("got %v, log %v", err, w.log)
	}
}

// The budget can run out at any pause. Before the press that ends the send with
// the input emptied and nothing pressed; after it the send runs to its end. Never
// more than one press, and nothing written after it.
func TestBudgetRunsOutAtEveryPause(t *testing.T) {
	slow := func() *world {
		w := fresh(standardRows)
		w.chat.button.enabledFn = func() bool { return w.sleeps >= 3 }
		return w
	}
	full := slow()
	if _, err := send(t, full, sendJob{Names: []string{watched}, Text: secret}); err != nil {
		t.Fatal(err)
	}
	if full.sleeps < 4 {
		t.Fatalf("only %d pauses: the test does not reach past the press", full.sleeps)
	}
	for k := 1; k <= full.sleeps; k++ {
		w := slow()
		ctx, cancel := context.WithCancel(context.Background())
		w.onSleep = func() {
			if w.sleeps == k {
				cancel()
			}
		}
		err := runSend(ctx, w, sendJob{Names: []string{watched}, Text: secret}, func(string, ...any) {})
		cancel()
		switch {
		case w.presses > 1:
			t.Errorf("cut at pause %d: %d presses", k, w.presses)
		case w.presses == 1 && err != nil:
			t.Errorf("cut at pause %d: pressed, then %v", k, err)
		case w.presses == 1 && w.log[len(w.log)-1] != "act send button AXPress":
			t.Errorf("cut at pause %d: written after the press: %v", k, w.log)
		case w.presses == 0 && errText(err) != "send took too long":
			t.Errorf("cut at pause %d: %v", k, err)
		case w.presses == 0 && w.chat.input.attrs[axValueAttr] != "":
			t.Errorf("cut at pause %d: the input kept the text", k)
		}
	}
}

func TestFindControlsLabels(t *testing.T) {
	w := &world{}
	btn := func(attr, label string) *fakeEl {
		b := w.el(roleButton).with(attr, label)
		b.actions = []string{axPress}
		return b
	}
	for _, c := range []struct {
		b    *fakeEl
		want bool
	}{
		{btn(axTitleAttr, "전송"), true},
		{btn(axDescAttr, " 보내기 "), true},
		{btn(axHelpAttr, "Send Message"), true},
		{btn(axIDAttr, "sendButton"), true},
		{btn(axTitleAttr, "메시지 보내기"), true},
		{func() *fakeEl {
			g := w.el("AXSplitGroup").with(axDescAttr, "send")
			g.actions = []string{axPress}
			return g
		}(), true},
		{btn(axTitleAttr, "보내기 예약"), false},
		{btn(axTitleAttr, "resend"), false},
		{btn(axValueAttr, "send"), false},
	} {
		got := findControls(context.Background(), w.el("AXWindow", c.b))
		if (len(got.buttons) == 1) != c.want || got.partial {
			t.Errorf("%v: got %d buttons", c.b.attrs, len(got.buttons))
		}
	}
}

func TestRowMatcherIsExactAndBounded(t *testing.T) {
	w := &world{}
	deep := func(levels int, leaf *fakeEl) *fakeEl { // leaf `levels` levels below the cell
		for range levels - 1 {
			leaf = w.el("AXGroup", leaf)
		}
		return leaf
	}
	names := []string{watched, "길동이"}
	cases := []struct {
		name string
		row  *fakeEl
		want bool
	}{
		{"exact text", w.row(w.text(watched)), true},
		{"second name", w.row(w.text("길동이")), true},
		{"trailing space", w.row(w.text(watched + " ")), false},
		{"longer text", w.row(w.text(watched + "님")), false},
		{"part of a list", w.row(w.text("길동이, " + watched)), false},
		{"name as a description", w.row(w.image(watched)), false},
		{"name on a button", w.row(w.el(roleButton).with(axValueAttr, watched)), false},
		{"depth 4", w.row(deep(4, w.text(watched))), true},
		{"depth 5", w.row(deep(5, w.text(watched))), false},
		{"inside a scroll area", w.row(w.el(roleScroll, w.text(watched))), false},
		{"outside a cell", w.el(roleRow, w.text(watched)), false},
		{"identifier ignored", w.row(w.text(watched).with(axIDAttr, "_NS:99")), true},
	}
	for _, c := range cases {
		got, err := rowHasName(c.row, names)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v %v, want %v", c.name, got, err, c.want)
		}
	}
	if got, _ := rowHasName(w.row(w.text(watched)), nil); got {
		t.Error("no names must match nothing")
	}
	bad := w.text(watched)
	bad.failing[axValueAttr] = true
	if _, err := rowHasName(w.row(w.text("x"), bad), names); err == nil {
		t.Error("a failed read must be an error, not a miss")
	}
	if self, err := isSelfRow(w.row(deep(2, w.image("badge me")))); !self || err != nil {
		t.Errorf("self row: %v %v", self, err)
	}
	if self, _ := isSelfRow(w.row(w.text("badge me").with(axDescAttr, "badge me"))); self {
		t.Error("the self row is marked by an image, not a text")
	}
}

func TestDumpOnlyReadsAndNamesNoOne(t *testing.T) {
	w := fresh(func(w *world) []*fakeEl {
		rows := standardRows(w)
		rows = append(rows,
			w.row(w.image(watched)),                          // a description that is the name
			w.row(w.text("x").with(axIDAttr, "id "+watched)), // an identifier holding the name
			w.row(w.image("badge "+"홍")),                     // part of the name
			w.row(w.image("Some Latin Name").with(axIDAttr, "_NS:18")))
		for range 10 {
			rows = append(rows, w.row(w.text("other")))
		}
		return rows
	})
	other := w.openChat("Someone Else")
	other.input.attrs[axValueAttr] = "a draft of mine"
	w.openChat("Minimized One").win.flags[axMinimizedAttr] = true
	out := axDump(context.Background(), w, []string{watched, "", "길동이"})
	if len(w.log) != 0 || w.presses != 0 {
		t.Fatalf("the dump changed something: %v", w.log)
	}
	for _, c := range w.sysCalls {
		if c != "trusted" && c != "app" {
			t.Fatalf("the dump called %s", c)
		}
	}
	if !out.Accessibility || !out.AppRunning || out.WindowsUnreadable || !out.MainWindow || !out.ChatsTab || !out.List {
		t.Fatalf("flags: %+v", out)
	}
	wantWins := []dumpWindow{
		{TitleMatches: true, WritableTextAreas: 1, SendButtons: 1},
		{TitleMatches: false, WritableTextAreas: 1, SendButtons: 1, EnabledSendButtons: 1},
	}
	if !slices.Equal(out.ChatWindows, wantWins) {
		t.Fatalf("chat windows: %+v", out.ChatWindows)
	}
	if out.NameCount != 2 || out.RowCount != 19 || out.MatchCount != 1 || out.SelfMatchCount != 1 || out.ReadErrors != 0 || len(out.Rows) != dumpRows {
		t.Fatalf("counts: %+v", out)
	}
	s, err := dumpJSON(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{watched, "길동이", "my name", "last line", "Some Latin Name", "홍", "Someone Else", "Minimized One", "a draft", "a message"} {
		if strings.Contains(s, leak) {
			t.Errorf("the dump prints %q", leak)
		}
	}
	for _, want := range []string{`"desc":"badge me"`, `"desc":"<text>"`, `"id":"<text>"`, `"id":"_NS:18"`, `"valueIsName":true`, `"elapsedMs"`,
		`"chatWindows":[{"titleMatches":true,"sheet":false,"writableTextAreas":1,"sendButtons":1,"enabledSendButtons":0,"partial":false}`} {
		if !strings.Contains(s, want) {
			t.Errorf("the dump lacks %s", want)
		}
	}
}

// What makes a send refuse a window shows in the dump.
func TestDumpShowsWhyASendRefuses(t *testing.T) {
	w := fresh(standardRows)
	w.chat.win.sheets = []*fakeEl{w.el(roleSheet)}
	w.chat.win.kids[2].failing[axKidsAttr] = true
	out := axDump(context.Background(), w, []string{watched})
	if len(out.ChatWindows) != 1 || !out.ChatWindows[0].Sheet || !out.ChatWindows[0].Partial || !out.ChatWindows[0].TitleMatches {
		t.Fatalf("%+v", out.ChatWindows)
	}
	w = fresh(standardRows)
	w.appEl.failing[axWinsAttr] = true
	if out := axDump(context.Background(), w, []string{watched}); !out.WindowsUnreadable || len(out.ChatWindows) != 0 {
		t.Fatalf("%+v", out)
	}
}

func TestDumpWithoutAccessibilityReadsNothing(t *testing.T) {
	w := fresh(standardRows)
	w.trust = false
	out := axDump(context.Background(), w, []string{watched})
	if out.Accessibility || out.AppRunning || out.RowCount != 0 || !slices.Equal(w.sysCalls, []string{"trusted"}) || w.reads != 0 {
		t.Fatalf("%+v after %v", out, w.sysCalls)
	}
}

// A dump whose budget runs out stops and says so.
func TestDumpStopsAtItsBudget(t *testing.T) {
	w := fresh(standardRows)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := axDump(ctx, w, []string{watched})
	if !out.TimedOut || len(out.ChatWindows) != 0 || out.RowCount != 0 || len(out.Rows) != 0 {
		t.Fatalf("%+v", out)
	}
	if b, _ := dumpJSON(out); !strings.Contains(b, `"timedOut":true`) {
		t.Fatalf("the dump does not say it stopped: %s", b)
	}
}

// recSys records every axSystem call made on the live backend.
type recSys struct {
	axSystem
	calls []string
}

func (r *recSys) rec(n string) { r.calls = append(r.calls, n) }
func (r *recSys) trusted() bool {
	r.rec("trusted")
	return r.axSystem.trusted()
}
func (r *recSys) app(b string) (axElem, bool) { r.rec("app"); return r.axSystem.app(b) }

// The live backend, in a process without the Accessibility grant (go test from a
// terminal): a send and a dump stop at the permission check and touch nothing.
// With the grant this test would reach the app, so it skips.
func TestLiveBackendStopsWithoutAccessibility(t *testing.T) {
	sys := newCGSystem()
	defer sys.close()
	if sys.trusted() {
		t.Skip("this process has Accessibility: a send would reach the app")
	}
	r := &recSys{axSystem: sys}
	err := runSend(context.Background(), r, sendJob{Names: []string{"no such chat 7f3a"}, Text: "x"}, t.Logf)
	if errText(err) != "accessibility permission missing" || !slices.Equal(r.calls, []string{"trusted"}) {
		t.Fatalf("send: %v after %v", err, r.calls)
	}
	r.calls = nil
	if out := axDump(context.Background(), r, []string{"no such chat 7f3a"}); out.Accessibility || out.AppRunning || !slices.Equal(r.calls, []string{"trusted"}) {
		t.Fatalf("dump: %+v after %v", out, r.calls)
	}
}
