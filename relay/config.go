package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is read from relay.toml, then overlaid with relay.local.toml.
type Config struct {
	Bot   BotConfig   `toml:"bot"`
	Relay RelayConfig `toml:"relay"`
	Log   LogConfig   `toml:"log"`
}

type BotConfig struct {
	Token         string `toml:"token"`
	CommandPrefix string `toml:"command_prefix"`
}

type RelayConfig struct {
	Host              string   `toml:"host"`
	Port              int      `toml:"port"`
	ChannelID         string   `toml:"channel_id"`
	CommandChannelIDs []string `toml:"command_channel_ids"`
	// More relay channels, for example on another Discord server. Chat is
	// mirrored between them and the game; only status, time and help work.
	MirrorChannelIDs []string `toml:"mirror_channel_ids"`
	AllowLogins      bool     `toml:"allow_logins"`
	CleanInvites     bool     `toml:"clean_invites"`
	UseNicknames     bool     `toml:"use_nicknames"`
	SendEvery3s      bool     `toml:"send_every_3s"`
}

// LogConfig enables log forwarding when ChannelID is set.
type LogConfig struct {
	ChannelID string   `toml:"channel_id"`
	File      string   `toml:"file"`
	Levels    []string `toml:"levels"`
	Exclude   []string `toml:"exclude"`
}

var snowflakeRe = regexp.MustCompile(`^\d{1,20}$`)

func defaultConfig() Config {
	return Config{
		Bot: BotConfig{CommandPrefix: "!"},
		Relay: RelayConfig{
			Host:         "0.0.0.0",
			Port:         8080,
			CleanInvites: true,
			UseNicknames: true,
		},
		Log: LogConfig{File: "/logs/debug.txt", Levels: []string{"ERROR", "WARNING"}},
	}
}

// LoadConfig reads the configuration from dir. Either file may be absent, but
// a file that exists and cannot be read or parsed is an error.
func LoadConfig(dir string) (Config, error) {
	cfg := defaultConfig()
	found := false
	for _, name := range []string{"relay.toml", "relay.local.toml"} {
		path := filepath.Join(dir, name)
		meta, err := toml.DecodeFile(path, &cfg)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			var parseErr toml.ParseError
			if errors.As(err, &parseErr) {
				// The full error can quote the file, which may hold the token.
				return cfg, fmt.Errorf("%s: line %d: invalid TOML", path, parseErr.Position.Line)
			}
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
		if unknown := meta.Undecoded(); len(unknown) > 0 {
			return cfg, fmt.Errorf("%s: unknown setting %q", path, unknown[0].String())
		}
		found = true
	}
	if !found {
		return cfg, fmt.Errorf("no relay.toml or relay.local.toml in %s", dir)
	}
	return cfg, cfg.validate()
}

func (c Config) validate() error {
	if c.Bot.Token == "" || strings.HasPrefix(c.Bot.Token, "PUT_TOKEN") {
		return errors.New("no bot token: set [bot] token in relay.local.toml")
	}
	if c.Bot.CommandPrefix == "" {
		return errors.New("[bot] command_prefix must not be empty")
	}
	if c.Relay.Port < 1 || c.Relay.Port > 65535 {
		return errors.New("[relay] port must be between 1 and 65535")
	}
	if !snowflakeRe.MatchString(c.Relay.ChannelID) {
		return errors.New("[relay] channel_id must be a Discord channel ID in quotes")
	}
	for _, id := range c.Relay.CommandChannelIDs {
		if !snowflakeRe.MatchString(id) {
			return fmt.Errorf("[relay] command_channel_ids: %q is not a channel ID", id)
		}
	}
	seen := map[string]bool{c.Relay.ChannelID: true}
	for _, id := range c.Relay.CommandChannelIDs {
		seen[id] = true
	}
	for _, id := range c.Relay.MirrorChannelIDs {
		if !snowflakeRe.MatchString(id) {
			return fmt.Errorf("[relay] mirror_channel_ids: %q is not a channel ID", id)
		}
		if seen[id] {
			return fmt.Errorf("[relay] mirror_channel_ids: %q is already in use", id)
		}
		seen[id] = true
	}
	if c.Log.ChannelID != "" && !snowflakeRe.MatchString(c.Log.ChannelID) {
		return errors.New("[log] channel_id must be a Discord channel ID")
	}
	for _, pattern := range c.Log.Exclude {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("[log] exclude: %w", err)
		}
	}
	return nil
}

// Address is the listen address of the HTTP endpoint.
func (c Config) Address() string {
	return net.JoinHostPort(c.Relay.Host, strconv.Itoa(c.Relay.Port))
}
