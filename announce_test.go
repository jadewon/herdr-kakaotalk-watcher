package main

import "testing"

func TestAnnounceOnlyOnNewUnread(t *testing.T) {
	var known *bool
	steps := []struct {
		unread, want bool
		name         string
	}{
		{true, true, "first reading unread announces"},
		{true, false, "still unread stays quiet"},
		{false, false, "read clears"},
		{true, true, "new unread announces again"},
	}
	for _, s := range steps {
		var got bool
		got, known = announce(known, s.unread)
		if got != s.want {
			t.Fatalf("%s: got %v, want %v", s.name, got, s.want)
		}
	}
}
