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

// Chat starting with this is never relayed, in either direction.
const ignorePrefix = "!"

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
	if r.isMirror(m.ChannelID) {
		// Accounts cannot be used from a mirror channel. A posted password is
		// still removed.
		switch name {
		case "cmd", "logout", "whoami", "msg":
			return
		}
	}
	switch name {
	case "cmd":
		r.cmdCommand(m, args)
	case "login":
		r.loginCommand(m, args)
	case "logout":
		r.logoutCommand(m)
	case "whoami":
		r.whoamiCommand(m)
	case "msg":
		r.msgCommand(m, args)
	case "status":
		r.statusCommand(m)
	case "time":
		if r.commandAllowed(m) {
			r.send(m.ChannelID, "Server time: "+r.now().UTC().Format(time.DateTime)+" UTC")
		}
	case "help":
		if r.commandAllowed(m) {
			r.send(m.ChannelID, r.help(m.ChannelID))
		}
	}
}

func (r *Relay) help(channelID string) string {
	p := r.cfg.Bot.CommandPrefix
	lines := []string{
		p + "status - Lists connected players and server information.",
		p + "time - Shows the server time (UTC).",
		p + "help - Shows this message.",
	}
	if r.cfg.Relay.AllowLogins && !r.isMirror(channelID) {
		lines = append(lines,
			p+"login <name> <password> - Logs into your game account. Only use this in DMs.",
			p+"logout - Logs out of your game account.",
			p+"whoami - Shows which game account you are logged in as.",
			p+"msg <player> <message> - Sends a private message. Only use this in DMs.",
			p+"cmd <command> [args] - Runs an in-game command.")
	}
	return "```\n" + strings.Join(lines, "\n") + "\n```"
}

func (r *Relay) relayChat(m Incoming) {
	if !slices.Contains(r.relayChannels(), m.ChannelID) || strings.HasPrefix(m.Content, ignorePrefix) {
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

	// Copy to the other relay channels, even while the game is down. The bot
	// ignores its own messages, so this cannot loop.
	for _, channelID := range r.relayChannels() {
		if channelID != m.ChannelID {
			r.send(channelID, truncate("<"+author+"@Discord> "+content, messageLimit))
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.serverUp() {
		return
	}
	message := GameMessage{Author: author, Content: content}
	// Set by the relay, never by the sender, so mods can trust it.
	if !r.isMirror(m.ChannelID) {
		message.Account = r.authenticated[m.AuthorID]
	}
	r.queued.Messages = append(r.queued.Messages, message)
}

// commandAllowed: commands work in DMs, the relay channel and command channels.
func (r *Relay) commandAllowed(m Incoming) bool {
	return m.IsDM || slices.Contains(r.relayChannels(), m.ChannelID) ||
		slices.Contains(r.cfg.Relay.CommandChannelIDs, m.ChannelID)
}

// replyContext is where the game sends replies; empty means the relay channel,
// and every mirror of it, so replies there are addressed once mirrors exist.
func (r *Relay) replyContext(m Incoming) string {
	if m.ChannelID == r.cfg.Relay.ChannelID && len(r.cfg.Relay.MirrorChannelIDs) == 0 {
		return ""
	}
	return m.ChannelID
}

const (
	serverDown      = "The server currently appears to be down."
	tooManyAttempts = "Too many login attempts. Try again later."
)

func (r *Relay) cmdCommand(m Incoming, args string) {
	command, params := cutWord(args)
	r.runInGame(m, command, strings.ReplaceAll(params, "\n", ""))
}

// msgCommand is a shortcut for `cmd msg`, kept to DMs so it stays private.
func (r *Relay) msgCommand(m Incoming, args string) {
	if !r.cfg.Relay.AllowLogins {
		return
	}
	if !m.IsDM {
		r.enqueue(func() {
			logError("send", r.chat.Notify(m.ChannelID, m.AuthorID,
				"Please only use `msg` in DMs with me.", 10*time.Second))
		})
		return
	}
	player, message := cutWord(args)
	if message == "" {
		r.send(m.ChannelID, "Usage: "+r.cfg.Bot.CommandPrefix+"msg <player> <message>")
		return
	}
	r.runInGame(m, "msg", player+" "+strings.ReplaceAll(message, "\n", " "))
}

// runInGame queues a command to run as the account the author is logged in as.
func (r *Relay) runInGame(m Incoming, command, params string) {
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
	if command == "" {
		return
	}
	r.queued.Commands = append(r.queued.Commands, GameCommand{
		Name:    account,
		Command: command,
		Params:  params,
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
		Name:      "discord_relay",
		Command:   "status",
		Context:   r.replyContext(m),
		Anonymous: true,
	})
}

func (r *Relay) loginCommand(m Incoming, args string) {
	username, rest := cutWord(args)
	password, _ := cutWord(rest)
	// A posted password is removed even when logins are turned off.
	if !m.IsDM {
		r.publicLogin(m, username, password)
		return
	}
	if !r.cfg.Relay.AllowLogins || username == "" {
		return
	}
	if !r.allowAttempt(m.AuthorID) {
		r.send(m.ChannelID, tooManyAttempts)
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

func (r *Relay) logoutCommand(m Incoming) {
	if !r.cfg.Relay.AllowLogins || !r.commandAllowed(m) {
		return
	}
	r.mu.Lock()
	account, ok := r.authenticated[m.AuthorID]
	delete(r.authenticated, m.AuthorID)
	// A login still waiting for the server must not log them back in.
	r.queued.Logins = slices.DeleteFunc(r.queued.Logins, func(l LoginRequest) bool {
		return l.UserID == m.AuthorID
	})
	r.mu.Unlock()
	if !ok {
		r.send(m.ChannelID, "Not logged in.")
		return
	}
	r.send(m.ChannelID, "Logged out of `"+account+"`.")
}

func (r *Relay) whoamiCommand(m Incoming) {
	if !r.cfg.Relay.AllowLogins || !r.commandAllowed(m) {
		return
	}
	r.mu.Lock()
	account, ok := r.authenticated[m.AuthorID]
	r.mu.Unlock()
	if !ok {
		r.send(m.ChannelID, "Not logged in.")
		return
	}
	r.send(m.ChannelID, "Logged in as `"+account+"`.")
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
	if !r.cfg.Relay.AllowLogins {
		notify("Logins are turned off, but I deleted your message in case it held "+
			"a password. If it did, change that password in game.", 15*time.Second)
		return
	}
	if password == "" {
		notify("Please only use `login` in DMs with me.", 10*time.Second)
		return
	}
	if !r.allowAttempt(m.AuthorID) {
		notify("I deleted your message. "+tooManyAttempts+" Your password was not "+
			"checked, so change it in game if it was correct.", 15*time.Second)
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
