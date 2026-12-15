package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every fail('…') reason in send.js must be on the list the reply window may show;
// a reason missing from it reaches the user only as "send failed".
func TestEverySendFailureIsShown(t *testing.T) {
	ms := regexp.MustCompile(`fail\('([^']+)'\)`).FindAllStringSubmatch(sendJS, -1)
	if len(ms) == 0 {
		t.Fatal("no fail('…') calls found in send.js")
	}
	for _, m := range ms {
		if m[1] == "empty text" { // the watcher rejects empty text before send.js runs
			continue
		}
		if !slices.Contains(sendErrors, m[1]) {
			t.Errorf("send.js fails with %q, which sendErrors does not list", m[1])
		}
	}
}

// Every reason the reply window can show must be explained in both README error tables.
func TestEverySendFailureIsDocumented(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	en, ko, ok := strings.Cut(string(b), "\n# 한국어")
	if !ok {
		t.Fatal("README has no Korean section")
	}
	for _, e := range append([]string{"chat not loaded", errSendFailed.Error()}, sendErrors...) {
		row := "`not sent: " + e + "`"
		if !strings.Contains(en, row) {
			t.Errorf("English README lacks %s", row)
		}
		if !strings.Contains(ko, row) {
			t.Errorf("Korean README lacks %s", row)
		}
	}
}
