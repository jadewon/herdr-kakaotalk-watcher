package main

// Sending is UI automation of the KakaoTalk app, the same steps as kakaocli's
// `send` (Sources/KakaoCore/Automation/KakaoAutomator.swift with AXHelpers.swift
// and AppLifecycle.swift, v0.6.0), written as a JXA script (send.js) that
// osascript runs through System Events. The watcher starts osascript, so macOS
// asks for Accessibility (and Automation of System Events) for the watcher and
// for nothing else. The request (names, text) goes to osascript on stdin, never
// on its command line.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"os/exec"
	"strings"
	"time"
)

//go:embed send.js
var sendJS string

// sendJob is what send.js reads on stdin.
type sendJob struct {
	Names []string `json:"names,omitempty"` // the watched chat's names; the row must match one exactly
	Self  bool     `json:"self,omitempty"`  // the self chat instead (send-test only)
	Text  string   `json:"text"`
}

// Errors send.js may throw. They name no app and no person, so the dialog can show
// them; anything else is logged and shown as errSendFailed.
var sendErrors = []string{
	"chat app not running",
	"chat app not signed in",
	"chat app window not found",
	"chat list not found",
	"chat not found in the list",
	"more than one chat matches",
	"chat window did not open",
	"chat window title unreadable",
	"chat window is not the watched chat",
	"input field not found",
	"chat app lost focus",
	"pasted text unreadable",
	"pasted text did not match",
	"text left in the input",
}

var errSendFailed = errors.New("send failed")

// sendFunc sends to the watched chat as the last reading found it: the names come
// from the watcher's own reading, never from the request. run is runSendJS.
func sendFunc(live *liveChat, run func(sendJob) error) func(string) error {
	return func(text string) error {
		names := live.target()
		if len(names) == 0 {
			return errors.New("chat not loaded")
		}
		return run(sendJob{Names: names, Text: text})
	}
}

// sendTestFunc sends the fixed test line to the self chat and nowhere else.
func sendTestFunc(run func(sendJob) error) func() error {
	return func() error { return run(sendJob{Self: true, Text: sendTestLine}) }
}

func runSendJS(job sendJob) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", sendJS)
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return sendError(strings.TrimSpace(stderr.String()), err)
	}
	if out := strings.TrimSpace(stdout.String()); out != "sent" {
		log.Printf("send: unexpected output %q", lastLine(out, ""))
		return errSendFailed
	}
	return nil
}

// sendError turns osascript's stderr into an error fit for the screen.
func sendError(stderr string, runErr error) error {
	line := lastLine(stderr, runErr.Error())
	for _, e := range sendErrors {
		if strings.Contains(line, e) {
			return errors.New(e)
		}
	}
	switch {
	case strings.Contains(line, "-1719"), strings.Contains(line, "assistive access"), strings.Contains(line, "-25211"):
		return errors.New("Accessibility permission missing for the watcher")
	case strings.Contains(line, "-1743"), strings.Contains(line, "Not authorized to send Apple events"):
		return errors.New("Automation permission for System Events missing for the watcher")
	}
	log.Printf("send: %s", line)
	return errSendFailed
}
