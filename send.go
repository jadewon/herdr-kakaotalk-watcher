package main

// Sending is UI automation of the KakaoTalk app through the Accessibility API,
// called in this process (ax.go, ax_darwin.go), with the steps of kakaocli's
// `send` (Sources/KakaoCore/Automation/KakaoAutomator.swift with AXHelpers.swift
// and AppLifecycle.swift, v0.6.0): make sure the app runs and shows its main
// window, bring it to the front, close other chat windows, open the Chats tab,
// find the row, select it and press Enter (scroll and double-click as the
// fallback), wait for the chat window, find its input field, set the text as the
// field's AXValue, press Enter, close the window. macOS asks for Accessibility
// for the watcher and for nothing else.
//
// Differences, all for safety: the row must match a name exactly and only once
// (the names come from the watcher's DB reading, never from the request) and a
// row that cannot be read fails the send; Enter on the row only once it reads back
// as selected; the opened window's title must be one of the names; Enter in the
// chat only once the input reads back exactly the text (a mismatch is cleared);
// every key press, click or scroll first checks that the app has the keyboard;
// the app that was in front before comes back at the end. Each step's time goes
// to the log by step name only.

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"time"
)

// sendJob is one send: the watched chat by its names, or the self chat (send-test).
type sendJob struct {
	Names []string // the watched chat's names; the row must match one exactly
	Self  bool     // the self chat instead (send-test only)
	Text  string
}

// Reasons a send stops with. They name no app and no person, so the reply window can
// show them; every fail("…") in the send code is one of them (senderrors_test.go).
var sendErrors = []string{
	"chat app not running",
	"chat app not signed in",
	"chat app window not found",
	"accessibility permission missing",
	"chat list not found",
	"chat list unreadable",
	"chat not found in the list",
	"more than one chat matches",
	"chat window did not open",
	"chat window title unreadable",
	"chat window is not the watched chat",
	"input field not found",
	"chat app lost focus",
	"pasted text unreadable",
	"pasted text did not match",
	"text left in the input",
	"send took too long",
}

var (
	errSendFailed    = errors.New("send failed")
	errChatNotLoaded = errors.New("chat not loaded")
)

const (
	sendBudget  = 45 * time.Second // a whole send; the client waits 90 s
	keyReturn   = 36
	scrollTries = 80
)

// The status-bar menu item that shows a hidden main window.
var showWindowTitles = []string{"Open KakaoTalk", "카카오톡 열기"}

// sendFail is one of sendErrors.
type sendFail string

func (e sendFail) Error() string { return string(e) }

func fail(reason string) error { return sendFail(reason) }

// sendLogReason is the reason a send's log line may carry: one of the fixed
// reasons above or the request checks, never anything else (an error text that is
// not on the list could hold the message or a name).
func sendLogReason(r string) string {
	switch {
	case slices.Contains(sendErrors, r),
		r == errSendFailed.Error(), r == errChatNotLoaded.Error(), r == errNoDiskAccess.Error(),
		r == errEmptyText, r == errTooLong:
		return r
	}
	return errSendFailed.Error()
}

// sendFunc sends to the watched chat as the last reading found it: the names come
// from the watcher's own reading, never from the request. run is sendViaAX.
func sendFunc(live *liveChat, run func(sendJob) error) func(string) error {
	return func(text string) error {
		names := live.target()
		if len(names) == 0 {
			if b := live.blockedBy(); b != nil {
				return b
			}
			return errChatNotLoaded
		}
		return run(sendJob{Names: names, Text: text})
	}
}

// sendTestFunc sends the fixed test line to the self chat and nowhere else.
func sendTestFunc(run func(sendJob) error) func() error {
	return func() error { return run(sendJob{Self: true, Text: sendTestLine}) }
}

// sendViaAX is one send against the live system, within sendBudget.
func sendViaAX(job sendJob) error {
	ctx, cancel := context.WithTimeout(context.Background(), sendBudget)
	defer cancel()
	sys := newCGSystem()
	defer sys.close()
	return runSend(ctx, sys, job, log.Printf)
}

// sendRun is the state of one send.
type sendRun struct {
	ctx  context.Context
	sys  axSystem
	logf func(string, ...any)
	app  axElem
	pid  int
	last time.Time
}

// mark logs how long the step that just ended took: its name only.
func (r *sendRun) mark(step string) {
	now := r.sys.now()
	r.logf("send step: %s %dms", step, now.Sub(r.last).Milliseconds())
	r.last = now
}

// live fails once the budget is spent. It is checked between steps up to the
// final Enter, never after it.
func (r *sendRun) live() error {
	if r.ctx.Err() != nil {
		return fail("send took too long")
	}
	return nil
}

func (r *sendRun) pause(d time.Duration) error {
	r.sys.sleep(d)
	return r.live()
}

// waitFor calls f every step until it returns true or total has passed.
func (r *sendRun) waitFor(total, step time.Duration, f func() bool) (bool, error) {
	end := r.sys.now().Add(total)
	for {
		if f() {
			return true, nil
		}
		if !r.sys.now().Before(end) {
			return false, nil
		}
		if err := r.pause(step); err != nil {
			return false, err
		}
	}
}

// assertFront: every key, click or scroll goes to the app that has the keyboard,
// so none is posted unless that is the chat app. An unreadable answer is "no".
func (r *sendRun) assertFront() error {
	pid, err := r.sys.focusedPID()
	if err != nil || pid != r.pid {
		return fail("chat app lost focus")
	}
	return nil
}

func (r *sendRun) bringToFront() error {
	r.sys.activate(r.pid)
	return r.pause(300 * time.Millisecond)
}

// showMainWindow opens the main window from the app's status-bar menu, for an app
// that runs with its window closed (AppLifecycle.showMainWindow, through AX).
func (r *sendRun) showMainWindow() error {
	if err := r.bringToFront(); err != nil {
		return err
	}
	bar, _ := r.app.elem(axMenuExtras)
	if bar == nil {
		return nil
	}
	items, _ := children(bar)
	if len(items) == 0 {
		return nil
	}
	items[0].perform(axPress)
	if err := r.pause(300 * time.Millisecond); err != nil {
		return err
	}
	menus, _ := children(items[0])
	for _, m := range menus {
		if role, _ := roleOf(m); role != roleMenu {
			continue
		}
		entries, _ := children(m)
		for _, e := range entries {
			if role, _ := roleOf(e); role == roleMenuItem && slices.Contains(showWindowTitles, strOr(e, axTitleAttr)) {
				e.perform(axPress)
				return nil
			}
		}
		m.perform(axCancel) // close the menu again
	}
	return nil
}

// ensureReady: the app runs, shows its main window and is signed in.
func (r *sendRun) ensureReady() (axElem, error) {
	app, pid, ok := r.sys.app(chatBundle)
	if !ok {
		r.sys.launch(chatBundle)
		up, err := r.waitFor(15*time.Second, 500*time.Millisecond, func() bool {
			app, pid, ok = r.sys.app(chatBundle)
			return ok && len(appWindows(app)) > 0
		})
		if err != nil {
			return nil, err
		}
		if !up {
			return nil, fail("chat app not running")
		}
	}
	r.app, r.pid = app, pid
	main := mainWindowOf(app)
	if main == nil {
		if err := r.bringToFront(); err != nil {
			return nil, err
		}
		main = mainWindowOf(app)
	}
	if main == nil {
		if err := r.showMainWindow(); err != nil {
			return nil, err
		}
		if _, err := r.waitFor(10*time.Second, time.Second, func() bool {
			if main = mainWindowOf(app); main != nil {
				return true
			}
			r.sys.activate(r.pid)
			return false
		}); err != nil {
			return nil, err
		}
	}
	if main == nil {
		return nil, fail("chat app window not found")
	}
	title := strOr(main, axTitleAttr)
	if strings.Contains(strings.ToLower(title), "log in") || title == "로그인" || findByID(main, roleImage, loginLogoID, logoMaxDepth) != nil {
		return nil, fail("chat app not signed in")
	}
	return main, nil
}

func closeWindow(w axElem) bool {
	b, _ := w.elem(axCloseAttr)
	return b != nil && b.perform(axPress)
}

// scrollIntoView scrolls the list until the row is inside the visible area
// (AXHelpers.scrollRowToVisible) and says whether it is.
func (r *sendRun) scrollIntoView(row, area axElem) (bool, error) {
	a, err := area.frame()
	if err != nil {
		return false, nil
	}
	inside := func() (bool, float64) {
		f, err := row.frame()
		if err != nil {
			return false, 0
		}
		return f.Y >= a.Y && f.Y+f.H <= a.Y+a.H, f.Y
	}
	cx, cy := a.center()
	for range scrollTries {
		in, y := inside()
		if in {
			return true, nil
		}
		if err := r.assertFront(); err != nil {
			return false, err
		}
		lines := 3 // up
		if y > a.Y+a.H {
			lines = -3 // down
		}
		r.sys.scroll(cx, cy, lines)
		if err := r.pause(50 * time.Millisecond); err != nil {
			return false, err
		}
	}
	in, _ := inside()
	return in, nil
}

// clearInput empties the field after a text that must not be sent, through AX
// only: a key press here could land in whatever element has the keyboard (the
// chat list), since setting AXValue does not prove where the focus is.
func clearInput(input axElem) { input.set(axValueAttr, "") }

func norm(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
}

// runSend sends job.Text to one chat (KakaoAutomator.sendMessage). It returns nil
// or an error whose text is one of sendErrors (or the request checks); anything
// else is logged and returned as errSendFailed.
func runSend(ctx context.Context, sys axSystem, job sendJob, logf func(string, ...any)) (err error) {
	defer func() {
		if err != nil && sendLogReason(err.Error()) != err.Error() {
			logf("send: unexpected error")
			err = errSendFailed
		}
	}()
	if job.Text == "" {
		return errors.New(errEmptyText)
	}
	names := job.Names
	if job.Self {
		names = nil
	}
	if !job.Self && len(names) == 0 {
		return fail("chat not found in the list")
	}
	// Before anything that reads another app, activates, presses or restores.
	if !sys.trusted() {
		return fail("accessibility permission missing")
	}

	r := &sendRun{ctx: ctx, sys: sys, logf: logf, last: sys.now()}
	before, _ := sys.focusedPID() // the app to give the keyboard back to; 0 when unreadable
	var chatWin axElem
	ownsChats := false // past step 3 every chat window is one this send opened
	defer func() {
		// 10. close the chat window and give back the front app, also after the
		// budget ran out: each AX call is bounded by its own timeout. Every chat
		// window, not only chatWin: a failure between opening the row and step 7
		// leaves a window chatWin never held.
		if ownsChats {
			if ws := chatWindowsOf(r.app); len(ws) > 0 {
				sys.sleep(300 * time.Millisecond)
				for _, w := range ws {
					closeWindow(w)
				}
			}
		}
		if before > 0 && before != r.pid {
			sys.activate(before)
		}
		r.mark("restore")
	}()

	// 1-2. running, main window shown, in front
	main, err := r.ensureReady()
	if err != nil {
		return err
	}
	r.mark("ready")
	if err := r.bringToFront(); err != nil {
		return err
	}
	r.mark("front")

	// 3. close other chat windows so the text cannot land in the wrong one
	others := chatWindowsOf(r.app)
	for _, w := range others {
		closeWindow(w)
	}
	ownsChats = true
	if len(others) > 0 {
		if err := r.pause(300 * time.Millisecond); err != nil {
			return err
		}
	}
	r.mark("close-others")

	// 4. the Chats tab
	if tab := findByID(main, roleCheckBox, chatsTabID, tabMaxDepth); tab != nil {
		tab.perform(axPress)
		if err := r.pause(300 * time.Millisecond); err != nil {
			return err
		}
	}
	r.mark("tab")

	// 5. the row: exactly one, matched exactly; a row that cannot be read fails
	area, table := chatList(main)
	if table == nil {
		return fail("chat list not found")
	}
	rows, rerr := listRows(table)
	if rerr != nil {
		return fail("chat list unreadable")
	}
	var hits []axElem
	for _, row := range rows {
		if err := r.live(); err != nil {
			return err
		}
		var hit bool
		var herr error
		if job.Self {
			hit, herr = isSelfRow(row)
		} else {
			hit, herr = rowHasName(row, names)
		}
		if herr != nil {
			return fail("chat list unreadable")
		}
		if hit {
			hits = append(hits, row)
		}
	}
	r.mark("list")
	if len(hits) == 0 {
		return fail("chat not found in the list")
	}
	if len(hits) > 1 {
		return fail("more than one chat matches")
	}
	row := hits[0]

	// 6. open it: select + Enter, else scroll + double-click. Enter only once the
	//    row reads back as selected: Enter on a selection that did not take would
	//    open whichever row was selected before.
	main.perform(axRaise)
	if table.setRows(axSelRows, row) || row.setFlag(axSelAttr, true) {
		if err := r.pause(200 * time.Millisecond); err != nil {
			return err
		}
		if sel, ok, err := row.flag(axSelAttr); ok && err == nil && sel {
			if err := r.assertFront(); err != nil {
				return err
			}
			sys.key(keyReturn, false)
			if err := r.pause(500 * time.Millisecond); err != nil {
				return err
			}
		}
	}
	if len(chatWindowsOf(r.app)) == 0 && area != nil {
		in, err := r.scrollIntoView(row, area)
		if err != nil {
			return err
		}
		if in {
			if err := r.pause(300 * time.Millisecond); err != nil {
				return err
			}
			if f, ferr := row.frame(); ferr == nil {
				if err := r.assertFront(); err != nil {
					return err
				}
				x, y := f.center()
				sys.click(x, y, 2)
			}
		}
	}
	r.mark("open")

	// 7. the chat window
	if _, err := r.waitFor(5*time.Second, 500*time.Millisecond, func() bool {
		if ws := chatWindowsOf(r.app); len(ws) > 0 {
			chatWin = ws[0]
		}
		return chatWin != nil
	}); err != nil {
		return err
	}
	if chatWin == nil {
		return fail("chat window did not open")
	}
	if !job.Self {
		// Fail closed: an unreadable title cannot prove this is the watched chat.
		title, ok, terr := chatWin.str(axTitleAttr)
		if terr != nil || !ok || title == "" {
			return fail("chat window title unreadable")
		}
		if !slices.Contains(names, title) {
			return fail("chat window is not the watched chat")
		}
	}
	r.mark("window")

	// 8-9. the input field, focused
	input := inputField(chatWin)
	if input == nil {
		return fail("input field not found")
	}
	chatWin.perform(axRaise)
	if err := r.pause(300 * time.Millisecond); err != nil {
		return err
	}
	if f, ferr := input.frame(); ferr == nil {
		if err := r.assertFront(); err != nil {
			return err
		}
		x, y := f.center()
		sys.click(x, y, 1)
	}
	input.setFlag(axFocusAttr, true)
	if err := r.pause(300 * time.Millisecond); err != nil {
		return err
	}
	r.mark("focus")

	// the text as the field's value, read back, Enter. Fail closed: Enter is
	// pressed only when the input reads back exactly the text; otherwise the field
	// is cleared.
	input.set(axValueAttr, job.Text)
	sys.sleep(300 * time.Millisecond)
	got, ok, gerr := input.str(axValueAttr)
	if gerr != nil || !ok {
		clearInput(input)
		return fail("pasted text unreadable")
	}
	if norm(got) != norm(job.Text) {
		clearInput(input)
		return fail("pasted text did not match")
	}
	r.mark("text")
	if err := r.live(); err != nil {
		clearInput(input)
		return err
	}
	if err := r.assertFront(); err != nil {
		clearInput(input)
		return err
	}
	sys.key(keyReturn, false)
	// After this Enter the message may be out: no budget check from here on.
	sys.sleep(500 * time.Millisecond)
	if left, ok, err := input.str(axValueAttr); err == nil && ok && norm(left) != "" {
		return fail("text left in the input")
	}
	r.mark("enter")
	return nil
}
