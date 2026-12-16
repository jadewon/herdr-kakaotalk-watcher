package main

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"testing"
	"time"
)

// KakaoTalk 26.x stores sentAt with a fraction; a whole-number field made every
// reading fail ("cannot unmarshal number 1797318284.395354 into … int64").
func TestDecodeMessagesFractionalSentAt(t *testing.T) {
	rows := `[{"t":"b","at":1797318284.395354,"a":7,"ty":1},` +
		`{"t":null,"at":1797318200,"a":9,"ty":2},` +
		`{"t":"","at":"1797318100.9","a":9,"ty":99},` +
		`{"t":"a","at":null,"a":9,"ty":1}]`
	msgs, err := decodeMessages(rows, `[{"me":7}]`)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []Message{
		{Text: "a", At: 0, Me: false},
		{Text: "(message)", At: 1797318100, Me: false},
		{Text: "(photo)", At: 1797318200, Me: false},
		{Text: "b", At: 1797318284, Me: true},
	}
	if len(msgs) != len(want) {
		t.Fatalf("got %d messages, want %d", len(msgs), len(want))
	}
	for i := range want {
		if msgs[i] != want[i] {
			t.Errorf("message %d: got %+v, want %+v", i, msgs[i], want[i])
		}
	}
	if _, err := decodeMessages(`[{"t":"x","at":"soon","a":1,"ty":1}]`, `[{"me":1}]`); err == nil {
		t.Error("a sentAt that is not a number must fail the reading")
	}
}

// A retry of the text you sent last, within resendGuard, stops before anything is
// written: a "send not confirmed" message that went out late must not go out twice.
func TestRetryOfJustSentTextStops(t *testing.T) {
	now := time.Now()
	live := &liveChat{}
	live.set([]string{"n"}, []Message{
		{Text: "older", At: now.Add(-time.Hour).Unix(), Me: true},
		{Text: "hello ", At: now.Add(-30 * time.Second).Unix(), Me: true},
		{Text: "from them", At: now.Add(-10 * time.Second).Unix(), Me: false},
	}, nil)
	ran := 0
	send := sendFunc(live, func(sendJob) error { ran++; return nil })
	if err := send("hello"); errText(err) != "already sent" || ran != 0 {
		t.Fatalf("retry: got %v ran=%d", err, ran)
	}
	if err := send("older"); err != nil || ran != 1 {
		t.Fatalf("other text: got %v ran=%d", err, ran)
	}
	live.set([]string{"n"}, []Message{{Text: "hello", At: now.Add(-3 * time.Minute).Unix(), Me: true}}, nil)
	if err := send("hello"); err != nil || ran != 2 {
		t.Fatalf("after the guard: got %v ran=%d", err, ran)
	}
}

// A DB read refused by macOS (no Full Disk Access for this build) is what the reply
// window and a send report, until the next good reading replaces it.
func TestRefusedReadIsNamed(t *testing.T) {
	live := &liveChat{}
	refused := fmt.Errorf("cannot list DB folder: %w", &fs.PathError{Op: "open", Path: "x", Err: syscall.EPERM})
	clearOrBlock(live, refused)
	if _, err := live.messages(); err != errNoDiskAccess {
		t.Fatalf("messages: got %v", err)
	}
	ran := false
	if err := sendFunc(live, func(sendJob) error { ran = true; return nil })("hi"); err != errNoDiskAccess || ran {
		t.Fatalf("send: got %v ran=%v", err, ran)
	}
	if sendLogReason(errNoDiskAccess.Error()) != errNoDiskAccess.Error() {
		t.Fatal("the reason is not allowed in the log")
	}
	clearOrBlock(live, errors.New("sqlcipher: exit status 1"))
	if _, err := live.messages(); err != errNoMessages {
		t.Fatalf("other failure: got %v", err)
	}
	clearOrBlock(live, refused)
	live.set([]string{"n"}, nil, nil)
	if _, err := live.messages(); err != nil {
		t.Fatalf("after a good reading: got %v", err)
	}
}
