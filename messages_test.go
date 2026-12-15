package main

import "testing"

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
