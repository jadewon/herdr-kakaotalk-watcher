package main

// The reply window talks to the watcher over a Unix socket in the watcher's
// cache folder (0700, socket 0600): one JSON object per line each way.
//
//	{"op":"messages"}            -> {"messages":[{"text","at","me"}], "error"?}
//	{"op":"send","text":"..."}   -> {"ok":bool,"error":""}
//	{"op":"send-test"}           -> {"ok":bool,"error":""}   a send to your own self chat; it stops at
//	                                                          "self chat cannot be identified" once
//	                                                          Accessibility is granted, before reading the app
//
// The recipient of "send" is always the watched chat; a request cannot name
// another one. Sends run one at a time.

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxTextChars = 2000
	maxLineBytes = 64 << 10
	sendTestLine = "💬 send test"
)

type request struct {
	Op   string `json:"op"`
	Text string `json:"text,omitempty"`
}

type messagesReply struct {
	Messages []Message `json:"messages"`
	Error    string    `json:"error,omitempty"`
}

type sendReply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// Reasons a send request is refused before any send runs.
var (
	errEmptyText = "empty text"
	errTooLong   = fmt.Sprintf("text longer than %d characters", maxTextChars)
)

// handler answers one request. Its functions are the whole outside world, so
// tests give it fakes.
type handler struct {
	messages func() ([]Message, error)
	send     func(text string) error // to the watched chat, and only there
	sendTest func() error            // the fixed line to the self chat (never sent: see runSend)
	logf     func(format string, args ...any)
	sendMu   sync.Mutex // one UI automation at a time
}

// logSend writes the one log line of a send attempt: "send: ok" or
// "send failed: <reason>". Never the text.
func (h *handler) logSend(r sendReply) sendReply {
	logf := h.logf
	if logf == nil {
		logf = log.Printf
	}
	if r.OK {
		logf("send: ok")
	} else {
		logf("send failed: %s", sendLogReason(r.Error))
	}
	return r
}

func (h *handler) handle(line []byte) any {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return sendReply{Error: "bad request"}
	}
	switch req.Op {
	case "messages":
		msgs, err := h.messages()
		if err != nil {
			return messagesReply{Messages: []Message{}, Error: err.Error()}
		}
		if msgs == nil {
			msgs = []Message{}
		}
		return messagesReply{Messages: msgs}
	case "send":
		text := strings.TrimSpace(req.Text)
		if text == "" {
			return h.logSend(sendReply{Error: errEmptyText})
		}
		if utf8.RuneCountInString(text) > maxTextChars {
			return h.logSend(sendReply{Error: errTooLong})
		}
		return h.logSend(h.locked(func() error { return h.send(text) }))
	case "send-test":
		return h.logSend(h.locked(h.sendTest))
	}
	return sendReply{Error: "unknown op"}
}

func (h *handler) locked(f func() error) sendReply {
	h.sendMu.Lock()
	defer h.sendMu.Unlock()
	if err := f(); err != nil {
		return sendReply{Error: err.Error()}
	}
	return sendReply{OK: true}
}

// serveConn answers each request line on one connection until EOF.
func (h *handler) serveConn(rw io.ReadWriter) {
	sc := bufio.NewScanner(rw)
	sc.Buffer(make([]byte, 0, 4096), maxLineBytes)
	enc := json.NewEncoder(rw)
	enc.SetEscapeHTML(false)
	for sc.Scan() {
		if err := enc.Encode(h.handle(sc.Bytes())); err != nil {
			return
		}
	}
}

// listen opens the socket: owner-only folder and socket, a stale socket from a
// previous run removed, a live one (another watcher) refused.
func listen(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("another watcher is serving %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func serve(ln net.Listener, h *handler) {
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("socket: %v", err)
			return
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Minute))
			h.serveConn(c)
		}()
	}
}

// clientRequest builds the request for -client. The text of a send comes from
// -text-b64 when given (Herdr's exec cannot write to stdin), else from stdin.
func clientRequest(op, textB64 string, stdin io.Reader) (request, error) {
	switch op {
	case "messages":
		return request{Op: op}, nil
	case "send":
		var b []byte
		var err error
		if textB64 != "" {
			b, err = base64.StdEncoding.DecodeString(textB64)
		} else {
			b, err = io.ReadAll(io.LimitReader(stdin, maxLineBytes))
		}
		if err != nil {
			return request{}, fmt.Errorf("reading the text: %w", err)
		}
		if !utf8.Valid(b) {
			return request{}, errors.New("the text is not UTF-8")
		}
		return request{Op: op, Text: string(b)}, nil
	}
	return request{}, fmt.Errorf("-client %q: want messages or send", op)
}

// runClient sends one request, prints the reply line and returns the exit code:
// 1 when the watcher cannot be reached or the reply carries an error.
func runClient(sock string, req request, w io.Writer) int {
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		fmt.Fprintln(w, `{"ok":false,"error":"watcher not running"}`)
		return 1
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(90 * time.Second)) // a send drives another app's UI for a few seconds
	b, _ := json.Marshal(req)
	if _, err := c.Write(append(b, '\n')); err != nil {
		fmt.Fprintln(w, `{"ok":false,"error":"watcher not reachable"}`)
		return 1
	}
	line, err := bufio.NewReaderSize(c, maxLineBytes).ReadBytes('\n')
	if err != nil {
		fmt.Fprintln(w, `{"ok":false,"error":"no reply from the watcher"}`)
		return 1
	}
	fmt.Fprint(w, string(line))
	var reply struct {
		OK    *bool  `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &reply) != nil || reply.Error != "" || (reply.OK != nil && !*reply.OK) {
		return 1
	}
	return 0
}
