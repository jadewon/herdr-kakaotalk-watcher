package main

// Sending writes the reply into the watched chat's open chat window through the
// Accessibility API, called in this process (ax.go, ax_darwin.go), and presses
// that window's send button with AXPress. The chat app stays where it is, behind
// other apps if it was there: nothing here activates an app, raises or focuses a
// window, or posts a key or mouse event, so there is no front app to give back.
// macOS asks for Accessibility for the watcher and for nothing else.
//
// The steps, each one failing closed:
//  0. (sendFunc) the text is not your last message in the chat from under two
//     minutes ago, so a retry after a late "send not confirmed" cannot post twice;
//  1. exactly one open, unminimized chat window whose title is one of the
//     watched chat's names (the names come from the watcher's DB reading, never
//     from the request), with no sheet;
//  2. in it, exactly one text area whose value can be set, and it is empty (a
//     draft of yours is never overwritten);
//  3. the text as its AXValue, read back exactly;
//  4. exactly one send button, enabled;
//  5. right before the press: the same window, still the only one with that
//     title, no sheet, the input still holding the text;
//  6. AXPress, once. Its return code does not decide anything (on KakaoTalk
//     26.10.0 it returns kAXErrorFailure and sends): the send counts as done when
//     the input reads empty again within a few seconds.
//
// Every exit between the write and the press empties the input again, but only
// while it still holds what this send put there. After the press nothing is
// written or pressed again. Each step's time goes to the log by step name only.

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
	Names []string // the watched chat's names; the chat window's title must be one of them
	Self  bool     // the self chat instead (send-test only)
	Text  string
}

// Reasons a send stops with. They name no app and no person, so the reply window can
// show them; every fail("…") in the send code is one of them (senderrors_test.go).
var sendErrors = []string{
	"accessibility permission missing",
	"self chat cannot be identified",
	"chat app not running",
	"chat window unreadable",
	"chat window not open",
	"chat window ambiguous",
	"chat window busy",
	"chat input not found",
	"chat input has a draft",
	"chat input not confirmed",
	"send button not found",
	"send button disabled",
	"chat window changed",
	"send took too long",
	"send not confirmed",
	"already sent",
}

var (
	errSendFailed    = errors.New("send failed")
	errChatNotLoaded = errors.New("chat not loaded")
)

const (
	sendBudget     = 45 * time.Second // a whole send up to the press; the client waits 90 s
	readBackWait   = time.Second      // how long the input may take to show the text
	buttonWait     = time.Second      // how long the send button may take to turn enabled
	confirmWait    = 4 * time.Second  // how long the input may take to empty after the press
	pollStep       = 100 * time.Millisecond
	buttonPollStep = 200 * time.Millisecond
	confirmStep    = 200 * time.Millisecond
	// resendGuard: a send whose text equals your last message in the chat, sent less than
	// this long ago, stops with "already sent". It catches the retry after a "send not
	// confirmed" whose message did go out late, which would otherwise arrive twice.
	resendGuard = 2 * time.Minute
)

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
		if msgs, err := live.messages(); err == nil && justSent(msgs, text, time.Now()) {
			return fail("already sent")
		}
		return run(sendJob{Names: names, Text: text})
	}
}

// justSent: your last message in the chat (the database's reading) is this text and is
// younger than resendGuard.
func justSent(msgs []Message, text string, now time.Time) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i]; m.Me {
			return strings.TrimSpace(m.Text) == strings.TrimSpace(text) &&
				now.Sub(time.Unix(m.At, 0)) < resendGuard
		}
	}
	return false
}

// sendTestFunc asks for the fixed test line to the self chat and nowhere else.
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
	last time.Time
}

// mark logs how long the step that just ended took: its name only.
func (r *sendRun) mark(step string) {
	now := r.sys.now()
	r.logf("send step: %s %dms", step, now.Sub(r.last).Milliseconds())
	r.last = now
}

// live fails once the budget is spent. It is checked up to the press, never after it.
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

// value reads the input's AXValue; ok only on a successful read of a text.
func value(input axElem) (string, bool) {
	v, ok, err := input.str(axValueAttr)
	return v, ok && err == nil
}

// clearOwn empties the input, through AX only, when it still holds exactly what
// this send put there; anything else in it is left alone.
func clearOwn(input axElem, ours []string) {
	if v, ok := value(input); ok && v != "" && slices.Contains(ours, v) {
		input.set(axValueAttr, "")
	}
}

// runSend sends job.Text to the watched chat. It returns nil or an error whose
// text is one of sendErrors (or the request checks); anything else is logged and
// returned as errSendFailed.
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
	if !job.Self && len(job.Names) == 0 {
		return fail("chat window not open")
	}
	// Before anything that reads another app.
	if !sys.trusted() {
		return fail("accessibility permission missing")
	}
	// A chat window is told by its title, and nothing here knows the self chat's
	// title (it is your own profile name). Any other way to pick a window could
	// pick a person's chat, so the test line is never sent.
	if job.Self {
		return fail("self chat cannot be identified")
	}
	names := job.Names
	r := &sendRun{ctx: ctx, sys: sys, logf: logf, last: sys.now()}

	// 1. the one chat window
	app, ok := sys.app(chatBundle)
	if !ok {
		return fail("chat app not running")
	}
	hits, werr := windowsTitled(app, names)
	if werr != nil {
		return fail("chat window unreadable")
	}
	if len(hits) == 0 {
		return fail("chat window not open")
	}
	if len(hits) > 1 {
		return fail("chat window ambiguous")
	}
	win := hits[0]
	title, _, terr := win.str(axTitleAttr)
	if terr != nil {
		return fail("chat window unreadable")
	}
	if sheet, serr := hasSheet(win); serr != nil {
		return fail("chat window unreadable")
	} else if sheet {
		return fail("chat window busy")
	}
	r.mark("window")

	// 2. the one input, empty
	c := findControls(ctx, win)
	if err := r.live(); err != nil {
		return err
	}
	switch {
	case c.partial:
		return fail("chat window unreadable")
	case c.sheet:
		return fail("chat window busy")
	case len(c.inputs) != 1:
		return fail("chat input not found")
	}
	input := c.inputs[0]
	before, ok := value(input)
	if !ok {
		return fail("chat window unreadable")
	}
	if before != "" {
		return fail("chat input has a draft")
	}
	r.mark("input")

	// 3. the text, read back exactly. From here on every exit up to the press goes
	// through abort, which empties the input while it holds what this send wrote:
	// the text, or what the input made of it on the first read back.
	if err := r.live(); err != nil {
		return err
	}
	ours := []string{job.Text}
	abort := func(reason error) error {
		clearOwn(input, ours)
		return reason
	}
	input.set(axValueAttr, job.Text)
	first := true
	same, rerr := r.waitFor(readBackWait, pollStep, func() bool {
		v, ok := value(input)
		if ok && first && v != "" {
			first = false
			if v != job.Text {
				ours = append(ours, v)
			}
		}
		return ok && v == job.Text
	})
	if rerr != nil {
		return abort(rerr)
	}
	if !same {
		return abort(fail("chat input not confirmed"))
	}
	r.mark("text")

	// 4. the one send button, enabled. Each look walks the window again: the
	// button may be rebuilt when it turns enabled.
	var button axElem
	var reason error
	_, berr := r.waitFor(buttonWait, buttonPollStep, func() bool {
		c := findControls(ctx, win)
		switch {
		case c.partial:
			reason = fail("chat window unreadable")
		case c.sheet:
			reason = fail("chat window busy")
			return true
		case len(c.inputs) != 1 || !c.inputs[0].same(input):
			reason = fail("chat window changed")
			return true
		case len(c.buttons) != 1:
			reason = fail("send button not found")
		case !enabled(c.buttons[0]):
			reason = fail("send button disabled")
		default:
			button, reason = c.buttons[0], nil
			return true
		}
		return false
	})
	if berr != nil {
		return abort(berr)
	}
	if reason != nil {
		return abort(reason)
	}
	r.mark("button")

	// 5. nothing changed since step 1
	if err := r.live(); err != nil {
		return abort(err)
	}
	again, aerr := windowsTitled(app, names)
	nowTitle, _, nerr := win.str(axTitleAttr)
	sheet, serr := hasSheet(win)
	v, vok := value(input)
	if aerr != nil || len(again) != 1 || !again[0].same(win) || nerr != nil || nowTitle != title ||
		serr != nil || sheet || !vok || v != job.Text {
		return abort(fail("chat window changed"))
	}
	r.mark("check")

	// 6. the press, once. No budget check, no write and no second press after it:
	// the message may be out whatever the code says.
	code := button.act(axPress)
	now := sys.now()
	logf("send step: press %dms ax=%d", now.Sub(r.last).Milliseconds(), code)
	r.last = now
	emptied := false
	for end := sys.now().Add(confirmWait); ; {
		sys.sleep(confirmStep)
		if v, ok := value(input); ok && v == "" {
			emptied = true
			break
		}
		if !sys.now().Before(end) {
			break
		}
	}
	r.mark("confirm")
	if !emptied {
		// The text stays in the input: it may still be on its way, and you see it there.
		return fail("send not confirmed")
	}
	return nil
}
