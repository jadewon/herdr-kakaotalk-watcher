package main

import (
	"strings"
	"testing"
)

// Vectors produced by an independent Python port of the same derivation (itself
// checked against a live KakaoTalk DB) for a made-up UUID and userId. The UUID is
// written in its five groups so it never reads as a real device identifier.
func TestKeyDerivationMatchesPythonPort(t *testing.T) {
	uuid := strings.Join([]string{"1A2B3C4D", "5E6F", "7081", "92A3", "B4C5D6E7F809"}, "-")
	if got, want := databaseName(123456, uuid), "886bc8b42ed2a7f20cd989257048e884233730efb62da7b1c4b8edb3a900f82448a9228b0663d4"; got != want {
		t.Fatalf("databaseName = %s, want %s", got, want)
	}
	if got, want := secureKey(123456, uuid), "f0d0cafe0964981f1c2e5d60dc8e5db5cc0e04b4a41f76d54bda6a55f4cb0ee6d49a4b88b948bf3576c10d73e9a05312076b8ec788149a205482dc4ec808d25bd3e772dc47d47b7d8686f710b969150582568651f54c6f1de4f08e618eb89bbf61826bb3da65dcc10a8898bff5f1b38fc17ea9140f616f761139fff061008d94"; got != want {
		t.Fatalf("secureKey = %s, want %s", got, want)
	}
}
