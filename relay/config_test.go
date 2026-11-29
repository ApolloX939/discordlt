package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLocalFileOverrides(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "relay.toml", "[relay]\nchannel_id = \"100\"\nport = 9000\n")
	write(t, dir, "relay.local.toml", "[bot]\ntoken = \"abc\"\n")
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Address() != "127.0.0.1:9000" || cfg.Bot.Token != "abc" || cfg.Relay.AllowLogins {
		t.Fatalf("got %+v", cfg.Relay)
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	example, err := os.ReadFile("relay.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, dir, "relay.toml", string(example))
	write(t, dir, "relay.local.toml", "[bot]\ntoken = \"abc\"\n")
	if _, err := LoadConfig(dir); err != nil {
		t.Fatal(err)
	}
}

func TestBadConfig(t *testing.T) {
	good := "[bot]\ntoken = \"abc\"\n[relay]\nchannel_id = \"100\"\n"
	for name, content := range map[string]string{
		"no token":    "[relay]\nchannel_id = \"100\"\n",
		"no channel":  "[bot]\ntoken = \"abc\"\n",
		"typo":        good + "allow_login = true\n",
		"bad port":    good + "port = 70000\n",
		"bad channel": good + "command_channel_ids = [\"x\"]\n",
		"bad regex":   good + "[log]\nexclude = ['(']\n",
	} {
		dir := t.TempDir()
		write(t, dir, "relay.toml", content)
		if _, err := LoadConfig(dir); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := LoadConfig(t.TempDir()); err == nil {
		t.Error("accepted an empty directory")
	}
}

func TestParseErrorDoesNotLeakToken(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "relay.local.toml", "[bot]\ntoken = supersecret\n")
	_, err := LoadConfig(dir)
	if err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("got %v", err)
	}
}
