package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWorld is the watcher's outside world for the protocol: a message store and
// a send runner that records jobs instead of driving any app.
type fakeWorld struct {
	live *liveChat
	mu   sync.Mutex
	jobs []sendJob
	fail error
}

func newFakeWorld() *fakeWorld {
	w := &fakeWorld{live: &liveChat{}}
	w.live.set([]string{"홍길동"}, []Message{
		{Text: "밥 먹었어?", At: 1797240000, Me: false},
		{Text: "응 방금", At: 1797240060, Me: true},
	}, nil)
	return w
}

func (w *fakeWorld) run(j sendJob) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobs = append(w.jobs, j)
	return w.fail
}

func (w *fakeWorld) handler() *handler {
	return &handler{messages: w.live.messages, send: sendFunc(w.live, w.run), sendTest: sendTestFunc(w.run)}
}

func reply(t *testing.T, h *handler, req string) map[string]any {
	t.Helper()
	var m map[string]any
	b, _ := json.Marshal(h.handle([]byte(req)))
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMessagesOp(t *testing.T) {
	w := newFakeWorld()
	h := w.handler()
	m := reply(t, h, `{"op":"messages"}`)
	msgs := m["messages"].([]any)
	if len(msgs) != 2 || m["error"] != nil {
		t.Fatalf("got %v", m)
	}
	first := msgs[0].(map[string]any)
	if first["text"] != "밥 먹었어?" || first["at"] != float64(1797240000) || first["me"] != false {
		t.Fatalf("first message: %v", first)
	}

	w.live.set([]string{"홍길동"}, nil, errors.New("sqlcipher: file is not a database"))
	m = reply(t, h, `{"op":"messages"}`)
	if m["error"] != "messages unavailable" || len(m["messages"].([]any)) != 0 {
		t.Fatalf("a load error must reach the reply window only as a generic line: %v", m)
	}
	w.live.clear()
	if m = reply(t, h, `{"op":"messages"}`); m["error"] != "messages unavailable" {
		t.Fatalf("nothing loaded: %v", m)
	}
}

func TestSendGoesOnlyToTheWatchedChat(t *testing.T) {
	w := newFakeWorld()
	h := w.handler()
	m := reply(t, h, `{"op":"send","text":"  지금 갈게\n","names":["someone else"],"to":"someone else","self":true}`)
	if m["ok"] != true || m["error"] != "" {
		t.Fatalf("got %v", m)
	}
	if len(w.jobs) != 1 {
		t.Fatalf("jobs: %v", w.jobs)
	}
	j := w.jobs[0]
	if j.Self || len(j.Names) != 1 || j.Names[0] != "홍길동" || j.Text != "지금 갈게" {
		t.Fatalf("the request chose the recipient or the text was not trimmed: %+v", j)
	}

	m = reply(t, h, `{"op":"send-test","text":"anything"}`)
	if m["ok"] != true || len(w.jobs) != 2 || !w.jobs[1].Self || w.jobs[1].Names != nil || w.jobs[1].Text != sendTestLine {
		t.Fatalf("send-test must go to the self chat with the fixed line: %v %+v", m, w.jobs)
	}

	w.live.clear()
	if m = reply(t, h, `{"op":"send","text":"hi"}`); m["ok"] != false || m["error"] != "chat not loaded" || len(w.jobs) != 2 {
		t.Fatalf("no watched chat known: %v", m)
	}
}

func TestSendValidatesText(t *testing.T) {
	w := newFakeWorld()
	h := w.handler()
	for _, req := range []string{`{"op":"send"}`, `{"op":"send","text":""}`, `{"op":"send","text":" \n\t "}`} {
		if m := reply(t, h, req); m["ok"] != false || m["error"] != "empty text" {
			t.Fatalf("%s: %v", req, m)
		}
	}
	ok, _ := json.Marshal(request{Op: "send", Text: strings.Repeat("가", maxTextChars)})
	if m := reply(t, h, string(ok)); m["ok"] != true {
		t.Fatalf("%d characters must pass: %v", maxTextChars, m)
	}
	long, _ := json.Marshal(request{Op: "send", Text: strings.Repeat("가", maxTextChars+1)})
	if m := reply(t, h, string(long)); m["ok"] != false || m["error"] != "text longer than 2000 characters" {
		t.Fatalf("%d characters must fail: %v", maxTextChars+1, m)
	}
	if len(w.jobs) != 1 {
		t.Fatalf("only the valid text may reach the sender: %d jobs", len(w.jobs))
	}
	for _, req := range []string{`{"op":"delete"}`, `not json`} {
		if m := reply(t, h, req); m["ok"] != false || m["error"] == "" {
			t.Fatalf("%s: %v", req, m)
		}
	}
	w.fail = errors.New("chat not found in the list")
	if m := reply(t, h, `{"op":"send","text":"hi"}`); m["ok"] != false || m["error"] != "chat not found in the list" {
		t.Fatalf("a send error must come back: %v", m)
	}
}

func TestSendsRunOneAtATime(t *testing.T) {
	var now, peak atomic.Int32
	h := &handler{
		messages: func() ([]Message, error) { return nil, nil },
		send: func(string) error {
			n := now.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			time.Sleep(20 * time.Millisecond)
			now.Add(-1)
			return nil
		},
		sendTest: func() error { return nil },
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.handle([]byte(`{"op":"send","text":"hi"}`))
		}()
	}
	wg.Wait()
	if peak.Load() != 1 {
		t.Fatalf("%d sends ran at once", peak.Load())
	}
}

// The socket end to end: permissions, a stale socket replaced, a live one
// refused, and the -client path printing the reply.
func TestSocketAndClient(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kuw-test-") // short: a socket path is limited to 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "cache", "watcher.sock")

	// a stale socket left by a crashed run
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	stale, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()

	ln, err := listen(sock)
	if err != nil {
		t.Fatalf("a stale socket must be replaced: %v", err)
	}
	defer ln.Close()
	if st, _ := os.Stat(filepath.Dir(sock)); st.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(sock); st.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v", st.Mode().Perm())
	}
	if _, err := listen(sock); err == nil {
		t.Fatal("a second watcher must be refused while the first serves")
	}

	w := newFakeWorld()
	go serve(ln, w.handler())

	var out bytes.Buffer
	if code := runClient(sock, request{Op: "messages"}, &out); code != 0 || !strings.Contains(out.String(), "밥 먹었어?") {
		t.Fatalf("messages: exit %d, %s", code, out.String())
	}
	req, err := clientRequest("send", base64.StdEncoding.EncodeToString([]byte("곧 도착")), nil)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := runClient(sock, req, &out); code != 0 || strings.TrimSpace(out.String()) != `{"ok":true,"error":""}` {
		t.Fatalf("send: exit %d, %s", code, out.String())
	}
	req, _ = clientRequest("send", "", strings.NewReader("   "))
	out.Reset()
	if code := runClient(sock, req, &out); code != 1 || !strings.Contains(out.String(), "empty text") {
		t.Fatalf("empty send: exit %d, %s", code, out.String())
	}
	if len(w.jobs) != 1 || w.jobs[0].Text != "곧 도착" || w.jobs[0].Names[0] != "홍길동" {
		t.Fatalf("jobs: %+v", w.jobs)
	}

	out.Reset()
	if code := runClient(filepath.Join(dir, "none.sock"), request{Op: "messages"}, &out); code != 1 || !strings.Contains(out.String(), "watcher not running") {
		t.Fatalf("no watcher: exit %d, %s", code, out.String())
	}
	if _, err := clientRequest("chats", "", nil); err == nil {
		t.Fatal("an unknown -client op must be refused")
	}
}

// The real send.js, run through osascript exactly as a send runs it, on the one
// path that stops before touching any app: no recipient. This proves the script
// loads with -e, reads its job from stdin and that its error reaches the caller.
func TestSendScriptStopsWithoutRecipient(t *testing.T) {
	if _, err := os.Stat("/usr/bin/osascript"); err != nil {
		t.Skip("no osascript")
	}
	if err := runSendJS(sendJob{Text: "x"}); err == nil || err.Error() != "chat not found in the list" {
		t.Fatalf("got %v", err)
	}
}

// Every send attempt leaves exactly one log line, "send: ok" or "send failed:
// <reason>", and the line never carries the text.
func TestEachSendAttemptIsLogged(t *testing.T) {
	w := newFakeWorld()
	h := w.handler()
	var lines []string
	h.logf = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	const secret = "비밀 답장 7f3a"
	send := func(text string) {
		b, _ := json.Marshal(request{Op: "send", Text: text})
		h.handle(b)
	}

	send(secret)
	w.fail = errors.New("chat window did not open")
	send(secret)
	w.fail = errors.New("osascript: " + secret) // an error off the list is logged only as "send failed"
	send(secret)
	w.fail = nil
	send("   ")
	send(strings.Repeat("가", maxTextChars+1))
	h.handle([]byte(`{"op":"send-test"}`))
	w.live.clear()
	send(secret)
	h.handle([]byte(`{"op":"messages"}`))

	want := []string{
		"send: ok",
		"send failed: chat window did not open",
		"send failed: send failed",
		"send failed: empty text",
		"send failed: text longer than 2000 characters",
		"send: ok",
		"send failed: chat not loaded",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("log lines:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for _, l := range lines {
		if strings.Contains(l, secret) || strings.Contains(l, "홍길동") {
			t.Fatalf("a log line carries the text or the name: %q", l)
		}
	}
}
