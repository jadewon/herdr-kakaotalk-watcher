package main

// The person to watch lives in a .env file that git ignores (the repo ships
// .env.example), so the name never enters the source or the launchd plist.
// install.sh writes the absolute path of the repo's .env into the plist as -env.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const senderKey = "WATCH_SENDER"

var errSenderNotSet = errors.New(senderKey + " not set")

// resolveSender returns the name to watch: -sender when given, else WATCH_SENDER
// from the env file. Errors never contain the name.
func resolveSender(flagSender, envPath string) (string, error) {
	if flagSender != "" {
		return flagSender, nil
	}
	f, err := os.Open(envPath)
	if err != nil {
		return "", fmt.Errorf("cannot read env file: %w", err)
	}
	defer f.Close()
	vars, err := parseEnv(f)
	if err != nil {
		return "", fmt.Errorf("env file: %w", err)
	}
	if s := vars[senderKey]; strings.TrimSpace(s) != "" {
		return s, nil
	}
	return "", errSenderNotSet
}

// parseEnv reads KEY=VALUE lines. Blank lines and lines starting with # are
// skipped, and a leading "export " is allowed. A value wrapped in matching single
// or double quotes is taken literally (no escapes) and may then be followed only
// by a comment; an unquoted value ends where a # follows whitespace. A later key
// wins. Errors name the line number, never its text.
func parseEnv(r io.Reader) (map[string]string, error) {
	vars := map[string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if n == 1 {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf") // some editors start the file with a BOM
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(rest)
		}
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t\"'") {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", n)
		}
		if q := strings.TrimSpace(val); q != "" && (q[0] == '"' || q[0] == '\'') {
			end := strings.IndexByte(q[1:], q[0])
			if end < 0 {
				return nil, fmt.Errorf("line %d: unclosed quote", n)
			}
			if after := strings.TrimSpace(q[end+2:]); after != "" && !strings.HasPrefix(after, "#") {
				return nil, fmt.Errorf("line %d: text after the closing quote", n)
			}
			vars[key] = q[1 : end+1]
			continue
		}
		vars[key] = strings.TrimSpace(cutInlineComment(val))
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return vars, nil
}

// cutInlineComment drops a trailing comment from an unquoted value as written
// after the =: a # that follows a space or tab starts it (so "KEY= # note" is
// empty, while "KEY=#1" is "#1").
func cutInlineComment(val string) string {
	for i := 1; i < len(val); i++ {
		if val[i] == '#' && (val[i-1] == ' ' || val[i-1] == '\t') {
			return val[:i]
		}
	}
	return val
}
