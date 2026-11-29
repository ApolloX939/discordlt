package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestLogTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "debug.txt")
	appendFile(t, path, "2026-01-01 00:00:00: ERROR[Main]: old\n")
	tail := newLogTail(LogConfig{File: path, Levels: []string{"error"}, Exclude: []string{"boring"}})
	defer tail.close()
	expect := func(want ...string) {
		t.Helper()
		got, err := tail.poll()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	expect() // Existing content is skipped
	appendFile(t, path, "2026-01-01 00:00:01: ERROR[Main]: boom\r\n  trace\n"+
		"2026-01-01 00:00:02: ERROR[Main]: boring\n  hidden\n"+
		"2026-01-01 00:00:03: ACTION[Main]: join\n2026-01-01 00:00:04: ERR")
	expect("2026-01-01 00:00:01: ERROR[Main]: boom", "  trace")
	appendFile(t, path, "OR[Main]: split\n")
	expect("2026-01-01 00:00:04: ERROR[Main]: split")

	// Truncated
	if err := os.WriteFile(path, []byte("2026-01-01 00:00:05: ERROR[Main]: new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expect("2026-01-01 00:00:05: ERROR[Main]: new")

	if runtime.GOOS == "windows" {
		return // An open file cannot be renamed there
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendFile(t, path, "2026-01-01 00:00:06: ERROR[Main]: rotated\n")
	expect("2026-01-01 00:00:06: ERROR[Main]: rotated")
}

func TestCodeBlocks(t *testing.T) {
	entries := []string{strings.Repeat("a", 3000), "```", strings.Repeat("é", 1500), strings.Repeat("b", 1500)}
	blocks := codeBlocks(entries, messageLimit)
	if len(blocks) < 3 {
		t.Fatalf("got %d blocks", len(blocks))
	}
	for _, block := range blocks {
		if n := len([]rune(block)); n > messageLimit {
			t.Errorf("block of %d characters", n)
		}
		if strings.Count(block, "```") != 2 {
			t.Error("code fence broken by an entry")
		}
	}
}
