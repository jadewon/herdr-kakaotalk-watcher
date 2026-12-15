package main

// The reply window's view of the watched chat: its last messages, read with each
// reading of the DB and kept in this process's memory only. Nothing here is ever
// written to disk or logged.

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
)

const messageCount = 20

// Message is one line of the reply window. Text is the message as sent; a message that
// carries no text (a photo, a sticker) gets a short label instead.
type Message struct {
	Text string `json:"text"`
	At   int64  `json:"at"` // unix seconds
	Me   bool   `json:"me"`
}

// errNoMessages is what the reply window sees while nothing is loaded. The reason (DB,
// permission, name) stays in the state file and the log, never on screen.
var errNoMessages = errors.New("messages unavailable")

// errNoDiskAccess replaces errNoMessages, and "chat not loaded" on a send, when
// macOS refused the last DB read: the one cause fixed in System Settings (re-add the
// watcher under Full Disk Access after every build), so the window names it.
var errNoDiskAccess = errors.New("full disk access missing")

// Message types as kakaocli's Message.swift lists them, for messages without text.
var typeLabels = map[int]string{2: "(photo)", 3: "(video)", 4: "(voice)", 5: "(sticker)", 6: "(file)", 7: "(location)"}

// unixSeconds reads a sentAt column. KakaoTalk stores unix seconds, on some app
// builds with a fraction (1797318284.395354); the fraction is dropped. A quoted
// number and null (0) are taken too.
type unixSeconds int64

func (u *unixSeconds) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(bytes.TrimSpace(b), `"`)
	if string(b) == "null" || len(b) == 0 {
		*u = 0
		return nil
	}
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("sentAt %q is not a number", b)
	}
	*u = unixSeconds(math.Trunc(f))
	return nil
}

// messageRow is one row of the messages query, as sqlcipher's JSON gives it.
type messageRow struct {
	Text   *string     `json:"t"`
	At     unixSeconds `json:"at"`
	Author int64       `json:"a"`
	Type   int         `json:"ty"`
}

// loadMessages reads the last messageCount messages of one chat, oldest first.
// chatID comes from the DB itself, so the SQL holds no outside text.
func loadMessages(sqlcipher, db, key string, chatID int64) ([]Message, error) {
	body, err := runSQL(sqlcipher, db, key,
		fmt.Sprintf("SELECT m.message AS t, m.sentAt AS at, m.authorId AS a, m.type AS ty FROM NTChatMessage m "+
			"WHERE m.chatId = %d ORDER BY m.sentAt DESC, m.logId DESC LIMIT %d;", chatID, messageCount),
		"SELECT userId AS me FROM NTChatContext LIMIT 1;")
	if err != nil {
		return nil, err
	}
	return decodeMessages(body[0], body[1])
}

// decodeMessages turns the two query outputs (messages newest first, own user id)
// into the reply window's lines, oldest first.
func decodeMessages(rowsBody, meBody string) ([]Message, error) {
	var rows []messageRow
	var me []struct {
		ID int64 `json:"me"`
	}
	if err := decodeRows(rowsBody, &rows); err != nil {
		return nil, err
	}
	if err := decodeRows(meBody, &me); err != nil {
		return nil, err
	}
	if len(me) == 0 {
		return nil, errors.New("own user id not found")
	}
	out := make([]Message, 0, len(rows))
	for _, r := range rows {
		text := ""
		if r.Text != nil {
			text = *r.Text
		}
		if text == "" {
			if text = typeLabels[r.Type]; text == "" {
				text = "(message)"
			}
		}
		out = append(out, Message{Text: text, At: int64(r.At), Me: r.Author == me[0].ID})
	}
	slices.Reverse(out)
	return out, nil
}

// liveChat is what the socket serves: the watched chat's names (the only
// recipient a send can have) and its last messages.
type liveChat struct {
	mu    sync.Mutex
	names []string
	msgs  []Message
	err   error
	// blocked is a screen-safe reason nothing is loaded (errNoDiskAccess), or nil.
	blocked error
}

func (l *liveChat) set(names []string, msgs []Message, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names, l.msgs, l.err, l.blocked = names, msgs, err, nil
}

// block drops what was loaded and keeps reason as what the window and a send report.
func (l *liveChat) block(reason error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names, l.msgs, l.err, l.blocked = nil, nil, nil, reason
}

func (l *liveChat) blockedBy() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.blocked
}

func (l *liveChat) clear() { l.set(nil, nil, nil) }

func (l *liveChat) lastErr() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err == nil {
		return ""
	}
	return l.err.Error()
}

// messages answers the reply window: a copy, or errNoMessages when nothing is loaded.
func (l *liveChat) messages() ([]Message, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.blocked != nil {
		return nil, l.blocked
	}
	if l.err != nil || l.names == nil {
		return nil, errNoMessages
	}
	return slices.Clone(l.msgs), nil
}

func (l *liveChat) target() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.names)
}
