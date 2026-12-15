package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// jsFunctions maps each top-level `function name(` of send.js to its source, with
// line comments removed; the body ends at its matching brace.
func jsFunctions(t *testing.T) map[string]string {
	t.Helper()
	src := regexp.MustCompile(`(?m)^\s*//.*$|\s//\s.*$`).ReplaceAllString(sendJS, "")
	fns := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^function (\w+)\(`).FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		open := strings.Index(src[m[0]:], "{")
		depth, end := 0, -1
		for i := m[0] + open; i < len(src) && end < 0; i++ {
			switch src[i] {
			case '{':
				depth++
			case '}':
				if depth--; depth == 0 {
					end = i + 1
				}
			}
		}
		if open < 0 || end < 0 {
			t.Fatalf("function %s: no matching brace", name)
		}
		fns[name] = src[m[0]:end]
	}
	return fns
}

// Every function send.js's dump mode can reach: -ax-dump must read the app's
// windows and nothing else. A call that activates, raises, presses, clicks,
// types or touches the clipboard anywhere in that closure fails the test.
func TestAXDumpOnlyReads(t *testing.T) {
	fns := jsFunctions(t)
	if _, ok := fns["dump"]; !ok {
		t.Fatal("send.js has no dump()")
	}
	call := regexp.MustCompile(`\b(\w+)\b`) // a call or a function passed by name
	seen := []string{"dump"}
	for i := 0; i < len(seen); i++ {
		for _, m := range call.FindAllStringSubmatch(fns[seen[i]], -1) {
			if _, ok := fns[m[1]]; ok && !slices.Contains(seen, m[1]) {
				seen = append(seen, m[1])
			}
		}
	}
	for _, want := range []string{"rowHasName", "isSelfRow", "someInRow", "chatList", "mainWindow"} {
		if !slices.Contains(seen, want) {
			t.Errorf("dump does not use %s: it must count with the send path's own matcher", want)
		}
	}
	acting := []string{"ensureReady", "bringToFront", "showMainWindow", "assertFront", "mouse", "perform",
		"closeWindow", "saveClipboard", "restoreClipboard", "fail"}
	tokens := []string{"activate", "frontmost", "keyCode", "keystroke", ".click(", "CGEventPost",
		".selected =", ".focused =", "setStringForType", "clearContents", "AXPress", "AXRaise"}
	for _, f := range seen {
		if slices.Contains(acting, f) {
			t.Errorf("dump reaches %s()", f)
		}
		for _, tok := range tokens {
			if strings.Contains(fns[f], tok) {
				t.Errorf("dump reaches %s(), which uses %q", f, tok)
			}
		}
	}
	run := fns["run"]
	d := strings.Index(run, "if (job.dump) return dump(job)")
	if d < 0 {
		t.Fatal("run() does not branch to dump on job.dump")
	}
	for _, later := range []string{"fail(", "ensureReady(", "frontmostApplication", "try {"} {
		if i := strings.Index(run, later); i >= 0 && i < d {
			t.Errorf("run() reaches %q before the dump branch", later)
		}
	}
}

// A row matches on its text, not on the `_NS:18` identifier kakaocli was written
// against for an older app build (a reply on build 26.10.0 found no row).
func TestRowMatcherIgnoresIdentifier(t *testing.T) {
	fns := jsFunctions(t)
	for name, body := range fns {
		if strings.Contains(body, "_NS:") {
			t.Errorf("%s() depends on an _NS: identifier", name)
		}
	}
	if !strings.Contains(fns["run"], "rowHasName(r, names)") {
		t.Error("the send path does not pick its row with rowHasName")
	}
}
