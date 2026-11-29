package main

import (
	"crypto/rand"
	"encoding/hex"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Incoming is a message received from Discord.
type Incoming struct {
	ChannelID, MessageID string
	AuthorID             string
	Username             string
	DisplayName          string
	Content              string
	IsDM                 bool
	FromBot, FromSelf    bool
}

// No look-alike characters (0/O, 1/l/I), since people type these in by hand.
const passwordChars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// crypto/rand does not fail on supported platforms, hence the panics.
func randomPassword(length int) string {
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(passwordChars))))
		if err != nil {
			panic(err)
		}
		out[i] = passwordChars[n.Int64()]
	}
	return string(out)
}

func randomID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func cleanInvites(s string) string {
	words := slices.DeleteFunc(strings.Fields(s), func(word string) bool {
		return strings.Contains(word, "discord.gg") ||
			strings.Contains(word, "discordapp.com/invite") ||
			strings.Contains(word, "discord.com/invite")
	})
	return strings.Join(words, " ")
}

// cutWord splits off the first whitespace-separated word.
func cutWord(s string) (word, rest string) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

// HandleMessage relays chat to the game and runs bot commands. It only queues
// work, so it never waits on Discord.
func (r *Relay) HandleMessage(m Incoming) {
	if m.FromSelf {
		return
	}
	command, isCommand := strings.CutPrefix(m.Content, r.cfg.Bot.CommandPrefix)
	if !isCommand {
		r.relayChat(m)
		return
	}
	if m.FromBot {
		return
	}
	name, args := cutWord(command)
	switch name {
	case "cmd":
		r.cmdCommand(m, args)
	case "login":
		r.loginCommand(m, args)
	case "status":
		r.statusCommand(m)
	case "time":
		if r.commandAllowed(m) {
			r.send(m.ChannelID, "Server time: "+r.now().UTC().Format(time.DateTime)+" UTC")
		}
	case "help":
		if r.commandAllowed(m) {
			r.send(m.ChannelID, r.help())
		}
	}
}

func (r *Relay) help() string {
	p := r.cfg.Bot.CommandPrefix
	lines := []string{
		p + "status - Lists connected players and server information.",
		p + "time - Shows the server time (UTC).",
		p + "help - Shows this message.",
	}
	if r.cfg.Relay.AllowLogins {
		lines = append(lines,
			p+"login <name> <password> - Logs into your game account. Only use this in DMs.",
			p+"cmd <command> [args] - Runs an in-game command.")
	}
	return "```\n" + strings.Join(lines, "\n") + "\n```"
}

func (r *Relay) relayChat(m Incoming) {
	if m.ChannelID != r.cfg.Relay.ChannelID {
		return
	}
	content := strings.ReplaceAll(m.Content, "\n", "/")
	if r.cfg.Relay.CleanInvites {
		content = cleanInvites(content)
	}
	if content == "" || strings.HasPrefix(content, r.cfg.Bot.CommandPrefix) {
		return
	}
	author := m.Username
	if r.cfg.Relay.UseNicknames && m.DisplayName != "" {
		author = m.DisplayName
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.serverUp() {
		return
	}
	r.queued.Messages = append(r.queued.Messages, GameMessage{
		Author:  author,
		Content: content,
		// Set by the relay, never by the sender, so mods can trust it.
		Account: r.authenticated[m.AuthorID],
	})
}

// commandAllowed: commands work in DMs, the relay channel and command channels.
func (r *Relay) commandAllowed(m Incoming) bool {
	return m.IsDM || m.ChannelID == r.cfg.Relay.ChannelID ||
		slices.Contains(r.cfg.Relay.CommandChannelIDs, m.ChannelID)
}

// replyContext is where the game sends replies; empty means the relay channel.
func (r *Relay) replyContext(m Incoming) string {
	if m.ChannelID == r.cfg.Relay.ChannelID {
		return ""
	}
	return m.ChannelID
}

const serverDown = "The server currently appears to be down."

func (r *Relay) cmdCommand(m Incoming, args string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.serverUp() {
		r.send(m.ChannelID, serverDown)
		return
	}
	if !r.commandAllowed(m) || !r.cfg.Relay.AllowLogins {
		return
	}
	account, ok := r.authenticated[m.AuthorID]
	if !ok {
		r.send(m.ChannelID, "Not logged in.")
		return
	}
	command, params := cutWord(args)
	if command == "" {
		return
	}
	r.queued.Commands = append(r.queued.Commands, GameCommand{
		Name:    account,
		Command: command,
		Params:  strings.ReplaceAll(params, "\n", ""),
		Context: r.replyContext(m),
	})
}

func (r *Relay) statusCommand(m Incoming) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.serverUp() {
		r.send(m.ChannelID, serverDown)
		return
	}
	if !r.commandAllowed(m) {
		return
	}
	r.queued.Commands = append(r.queued.Commands, GameCommand{
		Name:    "discord_relay",
		Command: "status",
		Context: r.replyContext(m),
	})
}

func (r *Relay) loginCommand(m Incoming, args string) {
	username, rest := cutWord(args)
	password, _ := cutWord(rest)
	if !r.cfg.Relay.AllowLogins {
		return
	}
	if !m.IsDM {
		r.publicLogin(m, username, password)
		return
	}
	if username == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queued.Logins = append(r.queued.Logins, LoginRequest{
		Username: username,
		Password: password,
		UserID:   m.AuthorID,
	})
	if !r.serverUp() {
		r.send(m.ChannelID, "The server currently appears to be down, but your login "+
			"attempt has been added to the queue and will be executed as soon as "+
			"the server returns.")
	}
}

// publicLogin handles a password posted where others can read it.
func (r *Relay) publicLogin(m Incoming, username, password string) {
	r.urgent(func() {
		logError("delete of a posted password", r.chat.Delete(m.ChannelID, m.MessageID))
	})

	notify := func(text string, ttl time.Duration) {
		r.enqueue(func() {
			logError("send", r.chat.Notify(m.ChannelID, m.AuthorID, text, ttl))
		})
	}
	if password == "" {
		notify("Please only use `login` in DMs with me.", 10*time.Second)
		return
	}

	// The mod checks the password and only changes it if it was right, so
	// nobody can reset someone else's password with a fake leak.
	leakID, newPassword := randomID(), randomPassword(14)
	r.mu.Lock()
	r.leaks[leakID] = pendingLeak{username, newPassword, m.AuthorID, m.ChannelID}
	r.queued.Leaks = append(r.queued.Leaks, LeakRequest{leakID, username, password, newPassword})
	up := r.serverUp()
	r.mu.Unlock()

	text := "You may have just leaked your password, so I deleted your message. " +
		"If the password was correct, I'll change it and DM you the new one."
	if !up {
		text += " The server is down, so this will happen once it is back."
	}
	notify(text+"\n*This message will be automatically deleted.*", 15*time.Second)
}
