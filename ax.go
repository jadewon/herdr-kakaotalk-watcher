package main

// The chat app's windows as the Accessibility API shows them, and the read-only
// walks over them that a send and -ax-dump share: the open chat windows, the
// input and send button inside one, and (for the dump only) the main window's
// Chats tab, chat list and a row's texts. The live implementation is
// ax_darwin.go; tests give a fake tree.
//
// A chat window is any window of the app that is not the main window and reads
// AXMinimized false; its AXTitle is the chat's name. Inside it, a bounded walk
// (findControls) collects the text areas whose AXValue can be set and the
// buttons (AXButton, AXMenuButton, AXSplitGroup) labelled as a send button that
// offer AXPress; it does not go into
// lists, tables, rows, menus, toolbars or texts, and stops at a sheet or dialog.
// Measured on KakaoTalk 26.10.0: one such text area and one such button per chat
// window, the button disabled while the input is empty.
//
// A row of the main window's chat list (dump only) matches when a text inside its
// cells, a few levels down and never inside a scroll area, reads exactly one of
// the watched chat's names.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	chatBundle   = "com.kakao.KakaoTalkMac"
	mainWindowID = "Main Window"    // the main window's AXIdentifier; every other window is a chat
	chatsTabID   = "chatrooms"      // the Chats tab's AXIdentifier
	selfBadge    = "badge me"       // the self chat row's image description
	rowDepth     = 4                // levels below a row's cell the matcher looks at
	tabMaxDepth  = 6                // how deep the Chats tab is looked for
	walkMaxDepth = 18               // how deep findControls goes into a chat window
	walkMaxElems = 450              // how many elements findControls reads in one walk
	dumpRows     = 12               // rows -ax-dump outlines
	dumpBudget   = 30 * time.Second // a whole -ax-dump
	axTimeout    = 2 * time.Second  // one AX call (the messaging timeout)
)

// Attribute, action and role names as the AX API spells them.
const (
	axRoleAttr      = "AXRole"
	axKidsAttr      = "AXChildren"
	axValueAttr     = "AXValue"
	axTitleAttr     = "AXTitle"
	axIDAttr        = "AXIdentifier"
	axDescAttr      = "AXDescription"
	axHelpAttr      = "AXHelp"
	axWinsAttr      = "AXWindows"
	axSheetsAttr    = "AXSheets"
	axMinimizedAttr = "AXMinimized"
	axEnabledAttr   = "AXEnabled"
	axPress         = "AXPress"
	roleRow         = "AXRow"
	roleCell        = "AXCell"
	roleText        = "AXStaticText"
	roleImage       = "AXImage"
	roleScroll      = "AXScrollArea"
	roleTable       = "AXTable"
	roleOutline     = "AXOutline"
	roleList        = "AXList"
	roleWebArea     = "AXWebArea"
	roleMenu        = "AXMenu"
	roleToolbar     = "AXToolbar"
	roleSheet       = "AXSheet"
	roleDialog      = "AXDialog"
	roleTextArea    = "AXTextArea"
	roleButton      = "AXButton"
	roleMenuButton  = "AXMenuButton"
	roleSplitGroup  = "AXSplitGroup"
	roleCheckBox    = "AXCheckBox"
)

// sendLabels: a button is the send button when its title, description, help or
// identifier, trimmed and lowercased, is exactly one of these.
var sendLabels = []string{"전송", "보내기", "메시지 전송", "메시지 보내기", "send", "send message", "sendbutton", "send button"}

// errAXRead is a read the AX API did not complete (a timeout, an element that
// went away). An attribute the element does not have is not an error.
var errAXRead = errors.New("accessibility read failed")

// axElem is one element of another app's accessibility tree.
type axElem interface {
	// Reads. ok is false when the element has no such attribute (or it is not
	// of that type); err is set only when the read itself failed.
	str(attr string) (v string, ok bool, err error)
	flag(attr string) (v bool, ok bool, err error)
	elems(attr string) ([]axElem, error)
	settable(attr string) (bool, error)    // AXUIElementIsAttributeSettable
	hasAction(action string) (bool, error) // the action is in AXUIElementCopyActionNames
	same(other axElem) bool                // CFEqual: the same element of the app, however it was reached
	// Writes. set says whether the app took the value; act returns the AXError
	// code as the app gave it.
	set(attr, v string) bool
	act(action string) int
}

// axSystem is everything outside one element: the permission, the running app
// and the clock. It has no way to activate an app, raise a window or post a key
// or mouse event: a send cannot change which app or window is in front.
type axSystem interface {
	trusted() bool
	app(bundle string) (el axElem, ok bool) // the running app's element; ok false when it does not run
	sleep(d time.Duration)
	now() time.Time
}

// ---- reads (AXHelpers.swift); the Chats tab and chat list ones serve the dump only ----

func roleOf(e axElem) (string, error) {
	r, _, err := e.str(axRoleAttr)
	return r, err
}

func children(e axElem) ([]axElem, error) { return e.elems(axKidsAttr) }

func strOr(e axElem, attr string) string {
	v, _, _ := e.str(attr)
	return v
}

// findByID looks breadth-first for an element of role with identifier id, never
// into a scroll area. A failed read counts as not found.
func findByID(root axElem, role, id string, maxDepth int) axElem {
	level := []axElem{root}
	for d := 0; d <= maxDepth && len(level) > 0; d++ {
		var next []axElem
		for _, el := range level {
			r, _ := roleOf(el)
			if r == role && strOr(el, axIDAttr) == id {
				return el
			}
			if r != roleScroll {
				ks, _ := children(el)
				next = append(next, ks...)
			}
		}
		level = next
	}
	return nil
}

// chatList is the main window's scroll area that holds a table, and that table.
func chatList(win axElem) (area, table axElem) {
	areas, _ := children(win)
	for _, a := range areas {
		if r, _ := roleOf(a); r != roleScroll {
			continue
		}
		ks, _ := children(a)
		for _, t := range ks {
			if r, _ := roleOf(t); r == roleTable {
				return a, t
			}
		}
	}
	return nil, nil
}

// listRows is the table's AXRow children.
func listRows(table axElem) ([]axElem, error) {
	ks, err := children(table)
	if err != nil {
		return nil, err
	}
	var rows []axElem
	for _, k := range ks {
		r, err := roleOf(k)
		if err != nil {
			return nil, err
		}
		if r == roleRow {
			rows = append(rows, k)
		}
	}
	return rows, nil
}

// someInRow calls f on every element inside the row's cells, rowDepth levels
// down, never into a scroll area, until f returns true. A failed read is an
// error: a row that could not be read cannot be ruled out.
func someInRow(row axElem, f func(el axElem, role string) (bool, error)) (bool, error) {
	cells, err := children(row)
	if err != nil {
		return false, err
	}
	for _, cell := range cells {
		r, err := roleOf(cell)
		if err != nil {
			return false, err
		}
		if r != roleCell {
			continue
		}
		level, err := children(cell)
		if err != nil {
			return false, err
		}
		for d := 1; d <= rowDepth && len(level) > 0; d++ {
			var next []axElem
			for _, el := range level {
				r, err := roleOf(el)
				if err != nil {
					return false, err
				}
				hit, err := f(el, r)
				if err != nil {
					return false, err
				}
				if hit {
					return true, nil
				}
				if r != roleScroll && d < rowDepth {
					ks, err := children(el)
					if err != nil {
						return false, err
					}
					next = append(next, ks...)
				}
			}
			level = next
		}
	}
	return false, nil
}

// rowHasName: a text in the row reads exactly one of the names.
func rowHasName(row axElem, names []string) (bool, error) {
	if len(names) == 0 {
		return false, nil
	}
	return someInRow(row, func(el axElem, r string) (bool, error) {
		if r != roleText {
			return false, nil
		}
		v, ok, err := el.str(axValueAttr)
		return ok && slices.Contains(names, v), err
	})
}

// isSelfRow: the self chat's row carries the "badge me" image.
func isSelfRow(row axElem) (bool, error) {
	return someInRow(row, func(el axElem, r string) (bool, error) {
		if r != roleImage {
			return false, nil
		}
		d, _, err := el.str(axDescAttr)
		return strings.Contains(d, selfBadge), err
	})
}

func mainWindowOf(app axElem) axElem {
	ws, _ := app.elems(axWinsAttr)
	for _, w := range ws {
		if strOr(w, axIDAttr) == mainWindowID {
			return w
		}
	}
	return nil
}

// chatWindows is every window of the app that is not the main window and reads
// AXMinimized false. A window whose AXMinimized does not read false (minimized,
// or not readable) is left out: a send never writes into it. err: the window
// list, or a window's identifier, could not be read.
func chatWindows(app axElem) ([]axElem, error) {
	ws, err := app.elems(axWinsAttr)
	if err != nil {
		return nil, err
	}
	var out []axElem
	for _, w := range ws {
		id, _, err := w.str(axIDAttr)
		if err != nil {
			return nil, err
		}
		if id == mainWindowID {
			continue
		}
		if minimized, ok, err := w.flag(axMinimizedAttr); err != nil || !ok || minimized {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}

// titleIn: the window's AXTitle is exactly one of the names.
func titleIn(w axElem, names []string) (bool, error) {
	t, ok, err := w.str(axTitleAttr)
	if err != nil {
		return false, err
	}
	return ok && len(names) > 0 && slices.Contains(names, t), nil
}

// windowsTitled is every chat window whose title is one of the names. A window
// whose title cannot be read could be one of them, so it is an error, not a miss.
func windowsTitled(app axElem, names []string) ([]axElem, error) {
	ws, err := chatWindows(app)
	if err != nil {
		return nil, err
	}
	var hits []axElem
	for _, w := range ws {
		hit, err := titleIn(w, names)
		if err != nil {
			return nil, err
		}
		if hit {
			hits = append(hits, w)
		}
	}
	return hits, nil
}

// hasSheet: the window shows a sheet (AXSheets is not empty).
func hasSheet(w axElem) (bool, error) {
	s, err := w.elems(axSheetsAttr)
	return len(s) > 0, err
}

// controls is what findControls saw in one chat window.
type controls struct {
	inputs  []axElem // AXTextArea whose AXValue can be set
	buttons []axElem // AXButton / AXMenuButton / AXSplitGroup labelled as send, with AXPress
	sheet   bool     // an AXSheet or AXDialog inside the window
	partial bool     // the walk did not see the whole window: a read failed, a limit or ctx ran out
}

// isSendButton: one of the button's labels is in sendLabels and it offers AXPress.
func isSendButton(el axElem) (bool, error) {
	label := false
	for _, attr := range []string{axTitleAttr, axDescAttr, axHelpAttr, axIDAttr} {
		v, ok, err := el.str(attr)
		if err != nil {
			return false, err
		}
		if ok && slices.Contains(sendLabels, strings.ToLower(strings.TrimSpace(v))) {
			label = true
		}
	}
	if !label {
		return false, nil
	}
	return el.hasAction(axPress)
}

// findControls walks the chat window, reads only, within walkMaxDepth levels and
// walkMaxElems elements. It does not go into lists, tables, rows, cells, web
// areas, menus, toolbars or static texts (the messages live there), nor into a
// text area, and stops at a sheet or dialog. A failed read, a limit reached or ctx
// done make the result partial: it cannot prove that there is only one input or
// one send button.
func findControls(ctx context.Context, win axElem) controls {
	var c controls
	left := walkMaxElems
	var walk func(el axElem, depth int)
	walk = func(el axElem, depth int) {
		if depth >= walkMaxDepth || left <= 0 || ctx.Err() != nil {
			c.partial = true
			return
		}
		left--
		role, _, err := el.str(axRoleAttr)
		if err != nil {
			c.partial = true
			return
		}
		switch role {
		case roleSheet, roleDialog:
			c.sheet = true
			return
		case roleTable, roleOutline, roleList, roleRow, roleCell, roleWebArea, roleMenu, roleToolbar, roleText:
			return
		case roleTextArea:
			ok, err := el.settable(axValueAttr)
			if err != nil {
				c.partial = true
			} else if ok {
				c.inputs = append(c.inputs, el)
			}
			return
		case roleButton, roleMenuButton, roleSplitGroup: // the roles the measured walk checked
			hit, err := isSendButton(el)
			if err != nil {
				c.partial = true
				return
			}
			if hit {
				c.buttons = append(c.buttons, el)
			}
		}
		kids, err := children(el)
		if err != nil {
			c.partial = true
			return
		}
		for _, k := range kids {
			walk(k, depth+1)
		}
	}
	walk(win, 0)
	return c
}

// enabled: AXEnabled reads true. Unreadable or absent is not enabled.
func enabled(el axElem) bool {
	v, ok, err := el.flag(axEnabledAttr)
	return err == nil && ok && v
}

// ---- -ax-dump: what a send sees, without sending ----

// axDumpOut is -ax-dump's one JSON object. No text value leaves: a window is
// reported by counts and whether its title is one of the names, never by its
// title; a value by its length and whether it is one of the names; a description
// only when it is a `badge …` marker (the self-chat sign) and names no one. Any
// other description can be a person's name, Latin letters included, so it prints
// as "<text>".
type axDumpOut struct {
	Accessibility     bool         `json:"accessibility"`
	AppRunning        bool         `json:"appRunning"`
	WindowsUnreadable bool         `json:"windowsUnreadable"` // the window list could not be read; a send refuses then
	ChatWindows       []dumpWindow `json:"chatWindows"`       // every chat window a send would consider
	MainWindow        bool         `json:"mainWindow"`        // the rest is the main window's chat list, which a send does not use
	ChatsTab          bool         `json:"chatsTab"`
	List              bool         `json:"list"`
	NameCount         int          `json:"nameCount"`
	RowCount          int          `json:"rowCount"`
	MatchCount        int          `json:"matchCount"`
	SelfMatchCount    int          `json:"selfMatchCount"`
	ReadErrors        int          `json:"readErrors"` // rows whose walk hit a failed read
	TimedOut          bool         `json:"timedOut"`   // dumpBudget ran out: what follows that point was not read
	Rows              [][]dumpNode `json:"rows"`
	ElapsedMs         int64        `json:"elapsedMs"`
}

// dumpWindow is one chat window as a send would see it. A send needs exactly one
// window with titleMatches, and in it sheet false, partial false,
// writableTextAreas 1 and sendButtons 1 (enabledSendButtons is 0 while the input
// is empty).
type dumpWindow struct {
	TitleMatches       bool `json:"titleMatches"` // the title is one of the names (the title itself is never printed)
	Sheet              bool `json:"sheet"`
	WritableTextAreas  int  `json:"writableTextAreas"`
	SendButtons        int  `json:"sendButtons"`
	EnabledSendButtons int  `json:"enabledSendButtons"`
	Partial            bool `json:"partial"` // the window could not be read in full (title or tree)
}

type dumpNode struct {
	Depth       int     `json:"depth"`
	Role        *string `json:"role"`
	ID          *string `json:"id"`
	Desc        *string `json:"desc"`
	ValueLength *int    `json:"valueLength"`
	ValueIsName bool    `json:"valueIsName"`
}

// dumpJSON is the dump as printed: one line, "<text>" as written (no HTML escaping).
func dumpJSON(out axDumpOut) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()), nil
}

var (
	dumpIDPattern   = regexp.MustCompile(`^[A-Za-z0-9 _:.-]{1,40}$`)
	dumpDescPattern = regexp.MustCompile(`^badge[a-z _-]{0,34}$`)
)

// plain is s as the dump may print it: nil when empty, "<text>" when it does not
// fit re or when it holds (or is part of) one of the names.
func plain(names []string, s string, re *regexp.Regexp) *string {
	if s == "" {
		return nil
	}
	if !re.MatchString(s) || slices.ContainsFunc(names, func(n string) bool {
		return n != "" && (strings.Contains(s, n) || strings.Contains(n, s))
	}) {
		t := "<text>"
		return &t
	}
	return &s
}

func dumpNoteOf(el axElem, role string, depth int, names []string) dumpNode {
	n := dumpNode{
		Depth: depth,
		Role:  plain(names, role, dumpIDPattern),
		ID:    plain(names, strOr(el, axIDAttr), dumpIDPattern),
		Desc:  plain(names, strOr(el, axDescAttr), dumpDescPattern),
	}
	if v, ok, err := el.str(axValueAttr); ok && err == nil {
		l := utf8.RuneCountInString(v)
		n.ValueLength = &l
		n.ValueIsName = slices.Contains(names, v)
	}
	return n
}

// outline is the row and everything the matcher reads in it.
func outline(row axElem, names []string) []dumpNode {
	r, _ := roleOf(row)
	out := []dumpNode{dumpNoteOf(row, r, 0, names)}
	cells, _ := children(row)
	for _, cell := range cells {
		cr, _ := roleOf(cell)
		out = append(out, dumpNoteOf(cell, cr, 1, names))
		if cr != roleCell {
			continue
		}
		level, _ := children(cell)
		for d := 1; d <= rowDepth && len(level) > 0; d++ {
			var next []axElem
			for _, el := range level {
				r, _ := roleOf(el)
				out = append(out, dumpNoteOf(el, r, d+1, names))
				if r != roleScroll && d < rowDepth {
					ks, _ := children(el)
					next = append(next, ks...)
				}
			}
			level = next
		}
	}
	return out
}

// axDump reads the app's existing windows and nothing else: no launch, no
// activation, no raise, no press, no key, no click, no value set. A hidden or
// minimized window is reported, not shown. The chat windows are found and walked
// with the send's own functions (chatWindows, findControls). It stops once ctx is
// done (timedOut), so an app that answers every read only at the timeout cannot
// keep it running.
func axDump(ctx context.Context, sys axSystem, names []string) (out axDumpOut) {
	t0 := sys.now()
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "" })
	out = axDumpOut{Accessibility: sys.trusted(), NameCount: len(names), ChatWindows: []dumpWindow{}, Rows: [][]dumpNode{}}
	defer func() { out.ElapsedMs = sys.now().Sub(t0).Milliseconds() }()
	if !out.Accessibility {
		return out
	}
	app, ok := sys.app(chatBundle)
	if !ok {
		return out
	}
	out.AppRunning = true
	wins, err := chatWindows(app)
	if err != nil {
		out.WindowsUnreadable = true
	}
	for _, w := range wins {
		if ctx.Err() != nil {
			out.TimedOut = true
			return out
		}
		var d dumpWindow
		hit, terr := titleIn(w, names)
		sheet, serr := hasSheet(w)
		c := findControls(ctx, w)
		d.TitleMatches = hit
		d.Sheet = sheet || c.sheet
		d.Partial = c.partial || terr != nil || serr != nil
		d.WritableTextAreas = len(c.inputs)
		d.SendButtons = len(c.buttons)
		for _, b := range c.buttons {
			if enabled(b) {
				d.EnabledSendButtons++
			}
		}
		out.ChatWindows = append(out.ChatWindows, d)
	}
	main := mainWindowOf(app)
	if main == nil {
		return out
	}
	out.MainWindow = true
	out.ChatsTab = findByID(main, roleCheckBox, chatsTabID, tabMaxDepth) != nil
	_, table := chatList(main)
	if table == nil {
		return out
	}
	out.List = true
	rows, err := listRows(table)
	if err != nil {
		out.ReadErrors++
	}
	out.RowCount = len(rows)
	for i, row := range rows {
		if ctx.Err() != nil {
			out.TimedOut = true
			break
		}
		hit, err := rowHasName(row, names)
		self, serr := isSelfRow(row)
		if err != nil || serr != nil {
			out.ReadErrors++
		}
		if hit {
			out.MatchCount++
		}
		if self {
			out.SelfMatchCount++
		}
		if i < dumpRows {
			out.Rows = append(out.Rows, outline(row, names))
		}
	}
	return out
}
