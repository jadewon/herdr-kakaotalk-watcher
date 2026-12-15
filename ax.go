package main

// The chat app's window as the Accessibility API shows it, and the read-only
// walks over it that a send and -ax-dump share: the main window, the Chats tab,
// the chat list, a row's texts. The live implementation is ax_darwin.go; tests
// give a fake tree.
//
// A row matches when a text inside its cells, a few levels down and never inside
// a scroll area, reads exactly one of the watched chat's names. kakaocli found the
// name through one AXStaticText with the identifier `_NS:18`, written for an older
// app build; a row here matches on the text itself, whatever its identifier.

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
	loginLogoID  = "Logo"           // the sign-in screen's AXImage identifier
	selfBadge    = "badge me"       // the self chat row's image description
	rowDepth     = 4                // levels below a row's cell the matcher looks at
	tabMaxDepth  = 6                // how deep the Chats tab is looked for
	logoMaxDepth = 3                // how deep the sign-in screen's logo is looked for
	dumpRows     = 12               // rows -ax-dump outlines
	dumpBudget   = 30 * time.Second // a whole -ax-dump
	axTimeout    = 2 * time.Second  // one AX call (the messaging timeout)
)

// Attribute, action and role names as the AX API spells them.
const (
	axRoleAttr   = "AXRole"
	axKidsAttr   = "AXChildren"
	axValueAttr  = "AXValue"
	axTitleAttr  = "AXTitle"
	axIDAttr     = "AXIdentifier"
	axDescAttr   = "AXDescription"
	axWinsAttr   = "AXWindows"
	axSelAttr    = "AXSelected"
	axSelRows    = "AXSelectedRows"
	axCloseAttr  = "AXCloseButton"
	axFocusAttr  = "AXFocused"
	axMenuExtras = "AXExtrasMenuBar" // the app's status bar menu
	axPress      = "AXPress"
	axRaise      = "AXRaise"
	axCancel     = "AXCancel"
	roleRow      = "AXRow"
	roleCell     = "AXCell"
	roleText     = "AXStaticText"
	roleImage    = "AXImage"
	roleScroll   = "AXScrollArea"
	roleTable    = "AXTable"
	roleTextArea = "AXTextArea"
	roleCheckBox = "AXCheckBox"
	roleMenu     = "AXMenu"
	roleMenuItem = "AXMenuItem"
)

// errAXRead is a read the AX API did not complete (a timeout, an element that
// went away). An attribute the element does not have is not an error.
var errAXRead = errors.New("accessibility read failed")

type axRect struct{ X, Y, W, H float64 }

func (r axRect) center() (float64, float64) { return r.X + r.W/2, r.Y + r.H/2 }

// axElem is one element of another app's accessibility tree.
type axElem interface {
	// Reads. ok is false when the element has no such attribute (or it is not
	// of that type); err is set only when the read itself failed.
	str(attr string) (v string, ok bool, err error)
	flag(attr string) (v bool, ok bool, err error)
	elems(attr string) ([]axElem, error)
	elem(attr string) (axElem, error)
	frame() (axRect, error)
	// Writes; true when the app took them.
	set(attr, v string) bool
	setFlag(attr string, v bool) bool
	setRows(attr string, row axElem) bool
	perform(action string) bool
}

// axSystem is everything outside one element: the permission, the running app,
// which app has the keyboard, and the events a send posts.
type axSystem interface {
	trusted() bool
	app(bundle string) (el axElem, pid int, ok bool) // the running app's element; ok false when it does not run
	focusedPID() (int, error)                        // the app that has the keyboard, asked live
	launch(bundle string) bool
	activate(pid int) bool
	key(code int, cmd bool)
	click(x, y float64, clicks int)
	scroll(x, y float64, lines int)
	sleep(d time.Duration)
	now() time.Time
}

// ---- reads shared by a send and the dump (AXHelpers.swift) ----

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

func appWindows(app axElem) []axElem {
	ws, _ := app.elems(axWinsAttr)
	return ws
}

func mainWindowOf(app axElem) axElem {
	for _, w := range appWindows(app) {
		if strOr(w, axIDAttr) == mainWindowID {
			return w
		}
	}
	return nil
}

func chatWindowsOf(app axElem) []axElem {
	var out []axElem
	for _, w := range appWindows(app) {
		if strOr(w, axIDAttr) != mainWindowID {
			out = append(out, w)
		}
	}
	return out
}

// inputField is the chat window's text area: in a scroll area that holds no table
// (the one with a table is the message list).
func inputField(win axElem) axElem {
	areas, _ := children(win)
	for _, a := range areas {
		if r, _ := roleOf(a); r != roleScroll {
			continue
		}
		ks, _ := children(a)
		if slices.ContainsFunc(ks, func(k axElem) bool { r, _ := roleOf(k); return r == roleTable }) {
			continue
		}
		for _, k := range ks {
			if r, _ := roleOf(k); r == roleTextArea {
				return k
			}
		}
	}
	return nil
}

// ---- -ax-dump: what the matcher sees, without sending ----

// axDumpOut is -ax-dump's one JSON object. No text value leaves: a value is
// reported by its length and whether it is one of the names; a description only
// when it is a `badge …` marker (the self-chat sign) and names no one. Any other
// description can be a person's name, Latin letters included, so it prints as
// "<text>".
type axDumpOut struct {
	Accessibility  bool         `json:"accessibility"`
	AppRunning     bool         `json:"appRunning"`
	MainWindow     bool         `json:"mainWindow"`
	ChatsTab       bool         `json:"chatsTab"`
	List           bool         `json:"list"`
	NameCount      int          `json:"nameCount"`
	RowCount       int          `json:"rowCount"`
	MatchCount     int          `json:"matchCount"`
	SelfMatchCount int          `json:"selfMatchCount"`
	ReadErrors     int          `json:"readErrors"` // rows whose walk hit a failed read; a send refuses the list then
	TimedOut       bool         `json:"timedOut"`   // dumpBudget ran out: the counts cover only the rows read before
	Rows           [][]dumpNode `json:"rows"`
	ElapsedMs      int64        `json:"elapsedMs"`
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
// activation, no raise, no press, no key, no click, no value set. A hidden main
// window is reported, not shown. It counts with the send path's own matcher.
// It stops between rows once ctx is done (timedOut), so an app that answers every
// read only at the timeout cannot keep it running.
func axDump(ctx context.Context, sys axSystem, names []string) (out axDumpOut) {
	t0 := sys.now()
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "" })
	out = axDumpOut{Accessibility: sys.trusted(), NameCount: len(names), Rows: [][]dumpNode{}}
	defer func() { out.ElapsedMs = sys.now().Sub(t0).Milliseconds() }() // the walk a send also does
	if !out.Accessibility {
		return out
	}
	app, _, ok := sys.app(chatBundle)
	if !ok {
		return out
	}
	out.AppRunning = true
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
