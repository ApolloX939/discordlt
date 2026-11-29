package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"regexp"
	"strings"
	"time"
)

var logLineRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d: (\w+)\[`)

// logTail follows Luanti's debug.txt and picks out the entries to forward.
type logTail struct {
	path    string
	levels  map[string]bool
	exclude []*regexp.Regexp

	file    *os.File
	offset  int64
	partial []byte
	// Whether continuation lines belong to an entry that is being forwarded.
	forwarding bool
}

func newLogTail(cfg LogConfig) *logTail {
	t := &logTail{path: cfg.File, levels: map[string]bool{}}
	for _, level := range cfg.Levels {
		t.levels[strings.ToUpper(strings.TrimSpace(level))] = true
	}
	for _, pattern := range cfg.Exclude {
		// Validated when the configuration was loaded.
		t.exclude = append(t.exclude, regexp.MustCompile(pattern))
	}
	t.forwarding = t.levels["*"]
	return t
}

func (t *logTail) close() {
	if t.file != nil {
		t.file.Close()
		t.file = nil
	}
}

// open starts following the file. With fromEnd, existing content is skipped.
func (t *logTail) open(fromEnd bool) error {
	f, err := os.Open(t.path)
	if err != nil {
		return err
	}
	t.file, t.offset, t.partial = f, 0, nil
	if fromEnd {
		if t.offset, err = f.Seek(0, io.SeekEnd); err != nil {
			t.close()
			return err
		}
	}
	return nil
}

// poll returns the matching entries written since the last call.
func (t *logTail) poll() ([]string, error) {
	if t.file == nil {
		return nil, t.open(true)
	}
	onDisk, err := os.Stat(t.path)
	if err != nil {
		t.close()
		return nil, err
	}
	opened, err := t.file.Stat()
	if err != nil {
		t.close()
		return nil, err
	}
	if !os.SameFile(onDisk, opened) { // Replaced
		t.close()
		if err := t.open(false); err != nil {
			return nil, err
		}
	} else if onDisk.Size() < t.offset { // Truncated
		if t.offset, err = t.file.Seek(0, io.SeekStart); err != nil {
			t.close()
			return nil, err
		}
		t.partial = nil
	}

	data, err := io.ReadAll(t.file)
	if err != nil {
		t.close()
		return nil, err
	}
	t.offset += int64(len(data))
	lines := bytes.Split(append(t.partial, data...), []byte("\n"))
	t.partial = lines[len(lines)-1]
	return t.filter(lines[:len(lines)-1]), nil
}

func (t *logTail) filter(lines [][]byte) []string {
	var entries []string
	for _, raw := range lines {
		line := strings.TrimRight(strings.ToValidUTF8(string(raw), "\uFFFD"), "\r")
		if match := logLineRe.FindStringSubmatch(line); match != nil {
			t.forwarding = t.levels["*"] || t.levels[strings.ToUpper(match[1])]
			for _, ex := range t.exclude {
				if ex.MatchString(line) {
					t.forwarding = false
					break
				}
			}
			if t.forwarding {
				entries = append(entries, line)
			}
		} else if t.forwarding && strings.TrimSpace(line) != "" {
			entries = append(entries, line)
		}
	}
	return entries
}

// codeBlocks packs log entries into Discord messages wrapped in code blocks.
func codeBlocks(entries []string, limit int) []string {
	const overhead = len("```\n") + len("\n```")
	var blocks []string
	current, length := "", 0
	for _, entry := range entries {
		entry = truncate(strings.ReplaceAll(entry, "```", "`\u200b``"), limit-overhead)
		n := len([]rune(entry))
		if current != "" && length+n+overhead > limit {
			blocks = append(blocks, "```\n"+current+"```")
			current, length = "", 0
		}
		current += entry + "\n"
		length += n + 1
	}
	if current != "" {
		blocks = append(blocks, "```\n"+current+"```")
	}
	return blocks
}

// forwardLog posts matching log entries until ctx is done.
func forwardLog(ctx context.Context, cfg LogConfig, chat Chat) {
	tail := newLogTail(cfg)
	defer tail.close()
	log.Printf("Log forwarder tailing %s", cfg.File)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	lastError := ""
	for {
		entries, err := tail.poll()
		if err == nil {
			lastError = ""
		} else if err.Error() != lastError { // Report each distinct error once
			log.Printf("Log forwarder: cannot read %s: %v", cfg.File, err)
			lastError = err.Error()
		}
		// discordgo waits out rate limits, so a backlog is delayed, not lost.
		for _, block := range codeBlocks(entries, messageLimit) {
			logError("log send", chat.Send(cfg.ChannelID, block))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
