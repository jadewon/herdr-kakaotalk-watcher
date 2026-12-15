package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseEnv(t *testing.T) {
	cases := []struct {
		name, file, want string
	}{
		{"plain", "WATCH_SENDER=홍길동\n", "홍길동"},
		{"comments and blank lines", "# who to watch\n\n  # indented comment\nWATCH_SENDER=홍길동\n", "홍길동"},
		{"inline comment after unquoted value", "WATCH_SENDER=홍길동  # display name\n", "홍길동"},
		{"hash inside an unquoted word stays", "WATCH_SENDER=Hong#1\n", "Hong#1"},
		{"hash right after = stays", "WATCH_SENDER=#1\n", "#1"},
		{"double quotes keep spaces and hashes", "WATCH_SENDER=\"Gil Dong # 2\"\n", "Gil Dong # 2"},
		{"single quotes", "WATCH_SENDER='홍길동'\n", "홍길동"},
		{"quoted value then comment", "WATCH_SENDER=\"홍길동\" # friend nickname\n", "홍길동"},
		{"export prefix and spaces around =", "export WATCH_SENDER = 홍길동\n", "홍길동"},
		{"equals sign inside the value", "WATCH_SENDER=a=b\n", "a=b"},
		{"later key wins", "WATCH_SENDER=first\nWATCH_SENDER=홍길동\n", "홍길동"},
		{"CRLF and BOM", "\xef\xbb\xbfWATCH_SENDER=홍길동\r\n", "홍길동"},
		{"other keys ignored", "OTHER=x\nWATCH_SENDER=홍길동\n", "홍길동"},
	}
	for _, c := range cases {
		vars, err := parseEnv(strings.NewReader(c.file))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := vars[senderKey]; got != c.want {
			t.Fatalf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestParseEnvRejectsMalformedLines(t *testing.T) {
	for _, file := range []string{
		"WATCH_SENDER\n",
		"=홍길동\n",
		"WATCH SENDER=홍길동\n",
		"WATCH_SENDER=\"홍길동\n",
		"WATCH_SENDER=\"홍\" 길동\n",
	} {
		_, err := parseEnv(strings.NewReader(file))
		if err == nil {
			t.Fatalf("%q: no error", file)
		}
		if strings.Contains(err.Error(), "홍") {
			t.Fatalf("%q: error repeats the line's text: %v", file, err)
		}
	}
}

func TestResolveSender(t *testing.T) {
	dir := t.TempDir()
	envFile := func(body string) string {
		p := filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "_")+".env")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	if got, err := resolveSender("", envFile("WATCH_SENDER=홍길동\n")); err != nil || got != "홍길동" {
		t.Fatalf("set: got %q, %v", got, err)
	}
	for _, body := range []string{"# only a comment\nOTHER=x\n", "WATCH_SENDER=\n", "WATCH_SENDER=\"\"\n", "WATCH_SENDER=   # empty\n"} {
		_, err := resolveSender("", envFile(body))
		if !errors.Is(err, errSenderNotSet) || err.Error() != "WATCH_SENDER not set" {
			t.Fatalf("%q: got %v, want WATCH_SENDER not set", body, err)
		}
	}
	if _, err := resolveSender("", filepath.Join(dir, "missing.env")); err == nil || !strings.HasPrefix(err.Error(), "cannot read env file") {
		t.Fatalf("missing file: got %v", err)
	}
	if got, err := resolveSender("홍길동", filepath.Join(dir, "missing.env")); err != nil || got != "홍길동" {
		t.Fatalf("-sender wins: got %q, %v", got, err)
	}
}
