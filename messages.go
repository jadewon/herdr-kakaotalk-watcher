package main

// The reply dialog's view of the watched chat: its last messages, read with each
// reading of the DB and kept in this process's memory only. Nothing here is ever
// written to disk or logged.

import (
	"errors"
	"fmt"
	"slices"
	"sync"
)

const messageCount = 20

// Message is one line of the dialog. Text is the message as sent; a message that
// carries no text (a photo, a sticker) gets a short label instead.
type Message struct {
	Text string `json:"text"`
	At   int64  `json:"at"` // unix seconds
	Me   bool   `json:"me"`
}

// errNoMessages is what the dialog sees while nothing is loaded. The reason (DB,
// permission, name) stays in the state file and the log, never on screen.
var errNoMessages = errors.New("messages unavailable")

// Message types as kakaocli's Message.swift lists them, for messages without text.
var typeLabels = map[int]string{2: "(photo)", 3: "(video)", 4: "(voice)", 5: "(sticker)", 6: "(file)", 7: "(location)"}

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
	var rows []struct {
		Text   *string `json:"t"`
		At     int64   `json:"at"`
		Author int64   `json:"a"`
		Type   int     `json:"ty"`
	}
	var me []struct {
		ID int64 `json:"me"`
	}
	if err := decodeRows(body[0], &rows); err != nil {
		return nil, err
	}
	if err := decodeRows(body[1], &me); err != nil {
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
		out = append(out, Message{Text: text, At: r.At, Me: r.Author == me[0].ID})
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
}

func (l *liveChat) set(names []string, msgs []Message, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names, l.msgs, l.err = names, msgs, err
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

// messages answers the dialog: a copy, or errNoMessages when nothing is loaded.
func (l *liveChat) messages() ([]Message, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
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
