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

// A fake chat app: its accessibility tree, the keyboard, the clock. Keys, clicks
// and AX writes act on it the way the app would; every call that changes something
// is recorded in w.log, every axSystem call in w.sysCalls.

const (
	appPID    = 42 // the chat app
	beforePID = 77 // the app that had the keyboard before the send
	watched   = "홍길동"
	secret    = "비밀 답장 7f3a"
)

type fakeEl struct {
	w       *world
	label   string
	attrs   map[string]string
	failing map[string]bool // reads of these fail
	kids    []*fakeEl
	one     map[string]*fakeEl
	flags   map[string]bool
	rect    *axRect
	chat    string              // a row: the title of the chat window it opens
	keep    func(string) string // an input: what it stores when a value is set
	press   func()              // what AXPress does
	isApp   bool                // the application element: AXWindows is w.windows
}

func (w *world) el(role string, kids ...*fakeEl) *fakeEl {
	return &fakeEl{w: w, label: role, attrs: map[string]string{axRoleAttr: role}, failing: map[string]bool{},
		one: map[string]*fakeEl{}, flags: map[string]bool{}, kids: kids}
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
	if e.failing[attr] {
		return false, false, errAXRead
	}
	v, ok := e.flags[attr]
	return v, ok, nil
}

func (e *fakeEl) elems(attr string) ([]axElem, error) {
	if e.failing[attr] {
		return nil, errAXRead
	}
	var src []*fakeEl
	switch {
	case attr == axKidsAttr:
		src = e.kids
	case attr == axWinsAttr && e.isApp:
		src = e.w.windows
	}
	out := make([]axElem, 0, len(src))
	for _, k := range src {
		out = append(out, k)
	}
	return out, nil
}

func (e *fakeEl) elem(attr string) (axElem, error) {
	if e.failing[attr] {
		return nil, errAXRead
	}
	if x, ok := e.one[attr]; ok {
		return x, nil
	}
	return nil, nil
}

func (e *fakeEl) frame() (axRect, error) {
	if e.rect == nil {
		return axRect{}, errAXRead
	}
	return *e.rect, nil
}

func (e *fakeEl) set(attr, v string) bool {
	e.w.log = append(e.w.log, "set "+e.label+" "+attr)
	if attr == axValueAttr && e.keep != nil {
		v = e.keep(v)
	}
	e.attrs[attr] = v
	return true
}

func (e *fakeEl) setFlag(attr string, v bool) bool {
	e.w.log = append(e.w.log, fmt.Sprintf("setFlag %s %s %v", e.label, attr, v))
	if attr == axSelAttr && e.w.noSelect {
		return true // acknowledged, without effect
	}
	e.flags[attr] = v
	return true
}

func (e *fakeEl) setRows(attr string, row axElem) bool {
	e.w.log = append(e.w.log, "setRows "+e.label)
	if e.w.noSelect {
		return true // acknowledged, without effect
	}
	for _, k := range e.kids {
		k.flags[axSelAttr] = k == row
	}
	return true
}

func (e *fakeEl) perform(action string) bool {
	e.w.log = append(e.w.log, "perform "+e.label+" "+action)
	if action == axPress && e.press != nil {
		e.press()
	}
	return true
}

type world struct {
	log      []string // every change, in order
	sysCalls []string // every axSystem call
	reads    int
	events   []string // keys, clicks and scrolls, with who had the keyboard
	sent     []string // "<window title>: <text>" per Enter that sent
	clock    time.Time
	sleeps   int
	onSleep  func() // called after each sleep

	trust, running  bool
	front           int
	ignoreActivate  bool // the chat app never gets the keyboard
	noSelect        bool // the table refuses a selection
	inputKeep       func(string) string
	inputUnreadable bool
	titleUnreadable bool
	appEl, main     *fakeEl
	table           *fakeEl
	area            *fakeEl
	windows         []*fakeEl
	lastInput       *fakeEl // the input field of the last chat window opened
}

func (w *world) trusted() bool { w.sysCalls = append(w.sysCalls, "trusted"); return w.trust }
func (w *world) launch(string) bool {
	w.sysCalls = append(w.sysCalls, "launch")
	w.log = append(w.log, "launch")
	return true
}
func (w *world) focusedPID() (int, error) {
	w.sysCalls = append(w.sysCalls, "focusedPID")
	return w.front, nil
}
func (w *world) activate(pid int) bool {
	w.sysCalls = append(w.sysCalls, "activate")
	w.log = append(w.log, fmt.Sprintf("activate %d", pid))
	if pid != appPID || !w.ignoreActivate {
		w.front = pid
	}
	return true
}
func (w *world) sleep(d time.Duration) {
	w.clock = w.clock.Add(d)
	w.sleeps++
	if w.onSleep != nil {
		w.onSleep()
	}
}
func (w *world) now() time.Time { return w.clock }

func (w *world) app(string) (axElem, int, bool) {
	w.sysCalls = append(w.sysCalls, "app")
	if !w.running {
		return nil, 0, false
	}
	return w.appEl, appPID, true
}

func (w *world) event(s string) {
	w.sysCalls = append(w.sysCalls, "event")
	w.log = append(w.log, s)
	w.events = append(w.events, fmt.Sprintf("%s front=%d", s, w.front))
}

func (w *world) key(code int, cmd bool) {
	w.event(fmt.Sprintf("key %d cmd=%v", code, cmd))
	if w.front != appPID {
		return
	}
	input, win := w.focusedInput()
	switch {
	case code == keyReturn && !cmd && input != nil:
		if v := input.attrs[axValueAttr]; v != "" {
			w.sent = append(w.sent, win.attrs[axTitleAttr]+": "+v)
			input.attrs[axValueAttr] = ""
		}
	case code == keyReturn && !cmd:
		for _, r := range w.table.kids {
			if r.flags[axSelAttr] {
				w.openChat(r.chat)
			}
		}
	}
}

func (w *world) click(x, y float64, clicks int) {
	w.event(fmt.Sprintf("click %d", clicks))
	if w.front != appPID || clicks != 2 {
		return
	}
	for _, r := range w.table.kids {
		if f := r.rect; f != nil && x >= f.X && x <= f.X+f.W && y >= f.Y && y <= f.Y+f.H {
			w.openChat(r.chat)
		}
	}
}

func (w *world) scroll(x, y float64, lines int) { w.event(fmt.Sprintf("scroll %d", lines)) }

func (w *world) focusedInput() (*fakeEl, *fakeEl) {
	for _, win := range w.windows[1:] {
		if in := win.kids[1].kids[0]; in.flags[axFocusAttr] {
			return in, win
		}
	}
	return nil, nil
}

func (w *world) openChat(title string) {
	input := w.el(roleTextArea)
	input.label = "input"
	input.keep = w.inputKeep
	input.rect = &axRect{X: 400, Y: 500, W: 200, H: 40}
	if w.inputUnreadable {
		input.failing[axValueAttr] = true
	}
	w.lastInput = input
	win := w.el("AXWindow",
		w.el(roleScroll, w.el(roleTable)), // the message list
		w.el(roleScroll, input),
	).with(axTitleAttr, title).with(axIDAttr, "chat")
	win.label = "chat window"
	if w.titleUnreadable {
		win.failing[axTitleAttr] = true
	}
	btn := w.el("AXButton")
	btn.label = "close button"
	btn.press = func() {
		w.windows = slices.DeleteFunc(w.windows, func(x *fakeEl) bool { return x == win })
	}
	win.one[axCloseAttr] = btn
	w.windows = append(w.windows, win)
}

func (w *world) text(v string) *fakeEl  { return w.el(roleText).with(axValueAttr, v) }
func (w *world) image(d string) *fakeEl { return w.el(roleImage).with(axDescAttr, d) }

// row is a chat list row whose one cell holds kids; opening it opens a chat
// window titled chat.
func (w *world) row(chat string, kids ...*fakeEl) *fakeEl {
	r := w.el(roleRow, w.el(roleCell, kids...))
	r.chat = chat
	r.label = "row " + chat
	return r
}

// fresh is a running, signed-in app with its main window open, in the back; its
// chat list holds the rows that rows(w) builds.
func fresh(rows func(w *world) []*fakeEl) *world {
	w := &world{trust: true, running: true, front: beforePID, clock: time.Unix(1_800_000_000, 0)}
	return w.build(rows(w)...)
}

func (w *world) build(rows ...*fakeEl) *world {
	for i, r := range rows {
		r.rect = &axRect{X: 0, Y: float64(i * 60), W: 300, H: 60}
	}
	w.table = w.el(roleTable, rows...)
	w.table.label = "table"
	w.area = w.el(roleScroll, w.table)
	w.area.rect = &axRect{X: 0, Y: 0, W: 300, H: 600}
	tab := w.el(roleCheckBox).with(axIDAttr, chatsTabID)
	tab.label = "chats tab"
	w.main = w.el("AXWindow", w.el("AXGroup", tab), w.area).with(axIDAttr, mainWindowID).with(axTitleAttr, "main")
	w.main.label = "main window"
	w.appEl = w.el("AXApplication")
	w.appEl.isApp = true
	w.windows = []*fakeEl{w.main}
	return w
}

// standardRows: the self chat, the watched chat, and near misses of its name.
func standardRows(w *world) []*fakeEl {
	return []*fakeEl{
		w.row("me", w.image("badge me"), w.text("my name")),
		w.row(watched, w.image("profile"), w.text(watched), w.text("last line")),
		w.row(watched+" ", w.text(watched+" ")),
		w.row(watched+"2", w.text(watched+"2")),
		w.row("group", w.text(watched+", someone")),
	}
}

// send runs one send against w and returns its log lines and error.
func send(t *testing.T, w *world, job sendJob) ([]string, error) {
	t.Helper()
	var lines []string
	err := runSend(context.Background(), w, job, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	checkEvents(t, w)
	return lines, err
}

// checkEvents: every key, click and scroll went to the chat app while it had the keyboard.
func checkEvents(t *testing.T, w *world) {
	t.Helper()
	for _, e := range w.events {
		if !strings.HasSuffix(e, fmt.Sprintf("front=%d", appPID)) {
			t.Errorf("an event was posted while another app had the keyboard: %s", e)
		}
	}
}

func errText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

func TestSendOpensTheOneRowAndSends(t *testing.T) {
	w := fresh(standardRows)
	lines, err := send(t, w, sendJob{Names: []string{"길동이", watched}, Text: secret})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !slices.Equal(w.sent, []string{watched + ": " + secret}) {
		t.Fatalf("sent %q", w.sent)
	}
	if len(w.windows) != 1 {
		t.Errorf("the chat window was not closed: %d windows", len(w.windows))
	}
	if w.front != beforePID {
		t.Errorf("the keyboard went back to %d, want %d", w.front, beforePID)
	}
	step := regexp.MustCompile(`^send step: [a-z-]+ \d+ms$`)
	if len(lines) == 0 {
		t.Fatal("no step lines")
	}
	for _, l := range lines {
		if !step.MatchString(l) || strings.Contains(l, watched) || strings.Contains(l, secret) {
			t.Errorf("log line %q", l)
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
		{"exact text", w.row("", w.text(watched)), true},
		{"second name", w.row("", w.text("길동이")), true},
		{"trailing space", w.row("", w.text(watched+" ")), false},
		{"longer text", w.row("", w.text(watched+"님")), false},
		{"part of a list", w.row("", w.text("길동이, "+watched)), false},
		{"name as a description", w.row("", w.image(watched)), false},
		{"name on a button", w.row("", w.el("AXButton").with(axValueAttr, watched)), false},
		{"depth 4", w.row("", deep(4, w.text(watched))), true},
		{"depth 5", w.row("", deep(5, w.text(watched))), false},
		{"inside a scroll area", w.row("", w.el(roleScroll, w.text(watched))), false},
		{"outside a cell", w.el(roleRow, w.text(watched)), false},
		{"identifier ignored", w.row("", w.text(watched).with(axIDAttr, "_NS:99")), true},
	}
	for _, c := range cases {
		got, err := rowHasName(c.row, names)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v %v, want %v", c.name, got, err, c.want)
		}
	}
	if got, _ := rowHasName(w.row("", w.text(watched)), nil); got {
		t.Error("no names must match nothing")
	}
	bad := w.text(watched)
	bad.failing[axValueAttr] = true
	if _, err := rowHasName(w.row("", w.text("x"), bad), names); err == nil {
		t.Error("a failed read must be an error, not a miss")
	}
	if self, err := isSelfRow(w.row("", deep(2, w.image("badge me")))); !self || err != nil {
		t.Errorf("self row: %v %v", self, err)
	}
	if self, _ := isSelfRow(w.row("", w.text("badge me").with(axDescAttr, "badge me"))); self {
		t.Error("the self row is marked by an image, not a text")
	}
}

func TestSendNeedsExactlyOneRow(t *testing.T) {
	for _, c := range []struct {
		name string
		rows func(w *world) []*fakeEl
		want string
	}{
		{"none", func(w *world) []*fakeEl { return []*fakeEl{w.row("x", w.text(watched+" "))} }, "chat not found in the list"},
		{"two", func(w *world) []*fakeEl {
			return []*fakeEl{w.row(watched, w.text(watched)), w.row(watched, w.el("AXGroup", w.text(watched)))}
		}, "more than one chat matches"},
		{"unreadable second row", func(w *world) []*fakeEl {
			r := w.row("other", w.text("other"))
			r.kids[0].failing[axKidsAttr] = true
			return []*fakeEl{w.row(watched, w.text(watched)), r}
		}, "chat list unreadable"},
	} {
		w := fresh(c.rows)
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != c.want {
			t.Errorf("%s: got %v, want %s", c.name, err, c.want)
		}
		if len(w.events) != 0 || len(w.sent) != 0 || len(w.windows) != 1 {
			t.Errorf("%s: something was pressed or opened: %v", c.name, w.log)
		}
		if w.front != beforePID {
			t.Errorf("%s: the keyboard was not given back", c.name)
		}
	}
}

func TestSelfChatIsFoundByItsBadge(t *testing.T) {
	w := fresh(standardRows)
	_, err := send(t, w, sendJob{Self: true, Names: []string{watched}, Text: sendTestLine})
	if err != nil || !slices.Equal(w.sent, []string{"me: " + sendTestLine}) {
		t.Fatalf("got %v, sent %q", err, w.sent)
	}
}

func TestOpenedWindowMustBeTheWatchedChat(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  string
	}{
		{"another title", func(w *world) { w.table.kids[1].chat = "someone else" }, "chat window is not the watched chat"},
		{"unreadable title", func(w *world) { w.titleUnreadable = true }, "chat window title unreadable"},
	} {
		w := fresh(standardRows)
		c.setup(w)
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != c.want {
			t.Errorf("%s: got %v", c.name, err)
		}
		if len(w.sent) != 0 || slices.ContainsFunc(w.log, func(l string) bool { return strings.HasPrefix(l, "set input") }) {
			t.Errorf("%s: text went in: %v", c.name, w.log)
		}
		if len(w.windows) != 1 {
			t.Errorf("%s: the wrong window was left open", c.name)
		}
	}
}

func TestEnterOnlyAfterExactReadBack(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(w *world)
		want  string
	}{
		{"changed text", func(w *world) {
			w.inputKeep = func(s string) string { // the field drops the last character
				r := []rune(s)
				return string(r[:max(len(r)-1, 0)])
			}
		}, "pasted text did not match"},
		{"unreadable input", func(w *world) { w.inputUnreadable = true }, "pasted text unreadable"},
	} {
		w := fresh(standardRows)
		c.setup(w)
		_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
		if errText(err) != c.want {
			t.Errorf("%s: got %v", c.name, err)
		}
		if len(w.sent) != 0 || strings.Count(strings.Join(w.events, "\n"), "key 36") != 1 {
			t.Errorf("%s: Enter pressed in the chat: sent %q, events %v", c.name, w.sent, w.events)
		}
		if w.lastInput == nil || w.lastInput.attrs[axValueAttr] != "" {
			t.Errorf("%s: the field was not cleared: %v", c.name, w.log)
		}
	}
}

func TestNoKeyWithoutTheKeyboard(t *testing.T) {
	w := fresh(standardRows)
	w.ignoreActivate = true
	_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
	if errText(err) != "chat app lost focus" {
		t.Fatalf("got %v", err)
	}
	if len(w.events) != 0 || len(w.sent) != 0 {
		t.Fatalf("posted while another app had the keyboard: %v", w.events)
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

func TestSendStopsWhenTheBudgetIsSpent(t *testing.T) {
	w := fresh(standardRows)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runSend(ctx, w, sendJob{Names: []string{watched}, Text: secret}, func(string, ...any) {})
	if errText(err) != "send took too long" {
		t.Fatalf("got %v", err)
	}
	if len(w.events) != 0 || len(w.sent) != 0 || w.front != beforePID {
		t.Fatalf("events %v, sent %v, front %d", w.events, w.sent, w.front)
	}
}

// The budget can run out at any pause. Whatever the send opened is closed, the
// field is emptied, nothing is sent after the cut, and the keyboard goes back; a
// cut after the final Enter leaves a completed send.
func TestBudgetRunsOutAtEveryPause(t *testing.T) {
	full := fresh(standardRows)
	if _, err := send(t, full, sendJob{Names: []string{watched}, Text: secret}); err != nil {
		t.Fatal(err)
	}
	for k := 1; k <= full.sleeps; k++ {
		w := fresh(standardRows)
		ctx, cancel := context.WithCancel(context.Background())
		w.onSleep = func() {
			if w.sleeps == k {
				cancel()
			}
		}
		err := runSend(ctx, w, sendJob{Names: []string{watched}, Text: secret}, func(string, ...any) {})
		cancel()
		checkEvents(t, w)
		switch {
		case err == nil:
			if len(w.sent) != 1 {
				t.Errorf("cut at pause %d: no error but sent %q", k, w.sent)
			}
		case errText(err) != "send took too long":
			t.Errorf("cut at pause %d: %v", k, err)
		case len(w.sent) != 0:
			t.Errorf("cut at pause %d: sent %q", k, w.sent)
		case w.lastInput != nil && w.lastInput.attrs[axValueAttr] != "":
			t.Errorf("cut at pause %d: the field kept the text", k)
		}
		if len(w.windows) != 1 {
			t.Errorf("cut at pause %d: %d chat windows left open", k, len(w.windows)-1)
		}
		if w.front != beforePID {
			t.Errorf("cut at pause %d: the keyboard was not given back", k)
		}
	}
}

// The app acknowledges the selection but another row stays selected: Enter there
// would open that other chat, so the row is opened by double-click instead.
func TestDoubleClickWhenSelectionDoesNotTake(t *testing.T) {
	w := fresh(standardRows)
	w.noSelect = true
	w.table.kids[0].flags[axSelAttr] = true // the self chat was selected before
	_, err := send(t, w, sendJob{Names: []string{watched}, Text: secret})
	if err != nil || !slices.Equal(w.sent, []string{watched + ": " + secret}) {
		t.Fatalf("got %v, sent %q", err, w.sent)
	}
	if strings.Count(strings.Join(w.events, "\n"), "key 36") != 1 {
		t.Fatalf("Enter on a row that did not read back as selected: %v", w.events)
	}
}

func TestDumpOnlyReadsAndNamesNoOne(t *testing.T) {
	w := fresh(func(w *world) []*fakeEl {
		rows := standardRows(w)
		rows = append(rows,
			w.row("", w.image(watched)),                          // a description that is the name
			w.row("", w.text("x").with(axIDAttr, "id "+watched)), // an identifier holding the name
			w.row("", w.image("badge "+"홍")),                     // part of the name
			w.row("", w.image("Some Latin Name").with(axIDAttr, "_NS:18")))
		for range 10 {
			rows = append(rows, w.row("", w.text("other")))
		}
		return rows
	})
	out := axDump(context.Background(), w, []string{watched, "", "길동이"})
	if len(w.log) != 0 || len(w.events) != 0 {
		t.Fatalf("the dump changed something: %v", w.log)
	}
	for _, c := range w.sysCalls {
		if c != "trusted" && c != "app" {
			t.Fatalf("the dump called %s", c)
		}
	}
	if !out.Accessibility || !out.AppRunning || !out.MainWindow || !out.ChatsTab || !out.List {
		t.Fatalf("flags: %+v", out)
	}
	if out.NameCount != 2 || out.RowCount != 19 || out.MatchCount != 1 || out.SelfMatchCount != 1 || out.ReadErrors != 0 || len(out.Rows) != dumpRows {
		t.Fatalf("counts: %+v", out)
	}
	s, err := dumpJSON(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{watched, "길동이", "my name", "last line", "Some Latin Name", "홍"} {
		if strings.Contains(s, leak) {
			t.Errorf("the dump prints %q", leak)
		}
	}
	for _, want := range []string{`"desc":"badge me"`, `"desc":"<text>"`, `"id":"<text>"`, `"id":"_NS:18"`, `"valueIsName":true`, `"elapsedMs"`} {
		if !strings.Contains(s, want) {
			t.Errorf("the dump lacks %s", want)
		}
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

// A dump whose budget runs out stops between rows and says so.
func TestDumpStopsAtItsBudget(t *testing.T) {
	w := fresh(standardRows)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := axDump(ctx, w, []string{watched})
	if !out.TimedOut || out.RowCount != 5 || out.MatchCount != 0 || out.SelfMatchCount != 0 || len(out.Rows) != 0 {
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
func (r *recSys) app(b string) (axElem, int, bool) { r.rec("app"); return r.axSystem.app(b) }
func (r *recSys) focusedPID() (int, error)         { r.rec("focusedPID"); return r.axSystem.focusedPID() }
func (r *recSys) launch(b string) bool             { r.rec("launch"); return false }
func (r *recSys) activate(int) bool                { r.rec("activate"); return false }
func (r *recSys) key(int, bool)                    { r.rec("key") }
func (r *recSys) click(float64, float64, int)      { r.rec("click") }
func (r *recSys) scroll(float64, float64, int)     { r.rec("scroll") }

// The live backend, in a process without the Accessibility grant (go test from a
// terminal): a send and a dump stop at the permission check and touch nothing.
// With the grant this test would reach the app, so it skips.
func TestLiveBackendStopsWithoutAccessibility(t *testing.T) {
	sys := newCGSystem()
	defer sys.close()
	if sys.trusted() {
		t.Skip("this process has Accessibility: a send would drive the app")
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
