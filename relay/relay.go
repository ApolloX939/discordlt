package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// The mod polls every 0.2s. The margin covers lag spikes; a silence longer
	// than this means the server is gone.
	serverTimeout = 5 * time.Second
	messageLimit  = 2000
	batchInterval = 3 * time.Second
	maxBody       = 1 << 20
	// Longer text from the game is split, up to this many Discord messages.
	maxParts = 5
	// Password guesses allowed per Discord user within the window.
	loginAttempts = 5
	loginWindow   = 10 * time.Minute
)

// Chat is what the relay needs from Discord.
type Chat interface {
	// Send posts text without pinging anyone.
	Send(channelID, text string) error
	SendDM(userID, text string) error
	// Notify posts text that pings userID only. A non-zero ttl deletes it later.
	Notify(channelID, userID, text string, ttl time.Duration) error
	Delete(channelID, messageID string) error
}

// GameMessage is a Discord chat line on its way into the game.
type GameMessage struct {
	Author  string `json:"author"`
	Content string `json:"content"`
	Account string `json:"account,omitempty"`
}

// GameCommand is a chat command to run as a logged-in player.
type GameCommand struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Params  string `json:"params"`
	Context string `json:"context,omitempty"`
	// Anonymous commands are the relay's own and need no login.
	Anonymous bool `json:"anonymous,omitempty"`
}

// LoginRequest asks the mod to check a password.
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	UserID   string `json:"user_id"`
}

// LeakRequest asks the mod to reset a password that was posted publicly.
type LeakRequest struct {
	LeakID      string `json:"leak_id"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	NewPassword string `json:"new_password"`
}

// Poll is the reply to the mod: everything queued since its last request.
type Poll struct {
	Messages []GameMessage  `json:"messages,omitempty"`
	Commands []GameCommand  `json:"commands,omitempty"`
	Logins   []LoginRequest `json:"logins,omitempty"`
	Leaks    []LeakRequest  `json:"leaks,omitempty"`
	Notices  []Notice       `json:"notices,omitempty"`
	// Accounts logged in from Discord, so the mod knows whose /msg to relay.
	Accounts []string `json:"accounts,omitempty"`
}

// Notice is a line the relay wants shown to one player.
type Notice struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type modRequest struct {
	Type     string `json:"type"`
	From     string `json:"from"`
	To       string `json:"to"`
	Content  string `json:"content"`
	Context  string `json:"context"`
	UserID   string `json:"user_id"`
	Username string `json:"username"`
	Success  bool   `json:"success"`
	LeakID   string `json:"leak_id"`
	Changed  bool   `json:"changed"`
	Reason   string `json:"reason"`
	// The password differs from the one earlier sessions logged in with.
	ResetSessions bool `json:"reset_sessions"`
}

type pendingLeak struct {
	username, password, userID, channelID string
}

// Relay holds the state shared by the HTTP endpoint and the Discord bot.
type Relay struct {
	cfg  Config
	chat Chat
	now  func() time.Time
	// urgent runs work that must not wait behind the outbox.
	urgent func(func())
	outbox chan func()

	mu            sync.Mutex
	lastPoll      time.Time
	queued        Poll
	batch         []string
	authenticated map[string]string // Discord user ID -> game account
	leaks         map[string]pendingLeak
	attempts      map[string][]time.Time // Discord user ID -> recent guesses
}

// NewRelay creates a relay. Call Run to deliver messages to Discord.
func NewRelay(cfg Config, chat Chat) *Relay {
	return &Relay{
		cfg:           cfg,
		chat:          chat,
		now:           time.Now,
		urgent:        func(f func()) { go f() },
		outbox:        make(chan func(), 1000),
		authenticated: map[string]string{},
		leaks:         map[string]pendingLeak{},
		attempts:      map[string][]time.Time{},
	}
}

// Run delivers queued Discord messages in order until ctx is done.
func (r *Relay) Run(ctx context.Context) {
	ticker := time.NewTicker(batchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-r.outbox:
			f()
		case <-ticker.C:
			r.flushBatch()
		}
	}
}

func (r *Relay) enqueue(f func()) {
	select {
	case r.outbox <- f:
	default:
		log.Print("Discord outbox is full, dropping a message")
	}
}

func (r *Relay) send(channelID, text string) {
	r.enqueue(func() { logError("send", r.chat.Send(channelID, text)) })
}

func logError(action string, err error) {
	if err != nil {
		log.Printf("%s failed: %v", action, err)
	}
}

// serverUp must be called with r.mu held.
func (r *Relay) serverUp() bool {
	return r.now().Sub(r.lastPoll) <= serverTimeout
}

// truncate limits s to a number of characters, as Discord counts them.
func truncate(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

// split breaks s into Discord-sized messages, preferably between lines.
func split(s string, limit int) []string {
	var parts []string
	runes := []rune(s)
	for len(runes) > limit && len(parts) < maxParts-1 {
		cut, skip := limit, 0
		for i := limit; i > 0; i-- {
			if runes[i] == '\n' {
				cut, skip = i, 1
				break
			}
		}
		parts = append(parts, string(runes[:cut]))
		runes = runes[cut+skip:]
	}
	if len(runes) > 0 {
		parts = append(parts, truncate(string(runes), limit))
	}
	return parts
}

// allowAttempt records a password guess and reports whether it may be checked.
func (r *Relay) allowAttempt(userID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	recent := slices.DeleteFunc(r.attempts[userID], func(t time.Time) bool {
		return now.Sub(t) >= loginWindow
	})
	allowed := len(recent) < loginAttempts
	if allowed {
		recent = append(recent, now)
	} else {
		log.Printf("Too many login attempts from Discord user ID %s", userID)
	}
	r.attempts[userID] = recent
	return allowed
}

// takeBatch removes as many queued lines as fit into one Discord message.
func (r *Relay) takeBatch() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var lines []string
	length := 0
	for len(r.batch) > 0 {
		next := len([]rune(r.batch[0]))
		if len(lines) > 0 {
			next++ // newline
			if length+next > messageLimit {
				break
			}
		}
		length += next
		lines = append(lines, r.batch[0])
		r.batch = r.batch[1:]
	}
	return strings.Join(lines, "\n")
}

func (r *Relay) flushBatch() {
	if text := r.takeBatch(); text != "" {
		for _, channelID := range r.relayChannels() {
			logError("send", r.chat.Send(channelID, text))
		}
	}
}

// ServeHTTP is the endpoint the mod talks to. It has no authentication, so it
// must only be reachable by the game server.
func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/" {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBody))
	if err != nil {
		http.Error(w, "cannot read body", http.StatusBadRequest)
		return
	}
	var data modRequest
	// An empty body (bare GET, probe) is a plain poll.
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &data); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
	}

	r.mu.Lock()
	if !r.serverUp() {
		// Chat and commands from before an outage are stale. Logins and leaks
		// are meant to wait for the server.
		r.queued.Messages, r.queued.Commands = nil, nil
	}
	r.lastPoll = r.now()
	r.mu.Unlock()

	switch data.Type {
	case "DISCORD-RELAY-MESSAGE":
		r.fromGame(data.Content, data.Context)
		// Return at once so the queued data is left for the next poll.
		_, err := io.WriteString(w, "Acknowledged")
		logError("reply to the mod", err)
		return
	case "DISCORD_PRIVATE_MESSAGE":
		r.privateMessage(data.From, data.To, data.Content)
		_, err := io.WriteString(w, "Acknowledged")
		logError("reply to the mod", err)
		return
	case "DISCORD_LOGIN_RESULT":
		r.loginResult(data.UserID, data.Username, data.Success, data.ResetSessions)
	case "DISCORD_REVOKE":
		r.revoke(data.Username, data.Reason)
	case "DISCORD_LEAK_RESULT":
		r.leakResult(data.LeakID, data.Changed)
	}

	r.mu.Lock()
	reply := r.queued
	r.queued = Poll{}
	reply.Accounts = r.accounts()
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	logError("reply to the mod", json.NewEncoder(w).Encode(reply))
}

func (r *Relay) fromGame(content, channelID string) {
	targets := r.relayChannels()
	if channelID != "" {
		if !snowflakeRe.MatchString(channelID) {
			return
		}
		targets = []string{channelID}
	}
	for _, part := range split(content, messageLimit) {
		if channelID == "" && r.cfg.Relay.SendEvery3s {
			r.mu.Lock()
			r.batch = append(r.batch, part)
			r.mu.Unlock()
			continue
		}
		for _, target := range targets {
			r.send(target, part)
		}
	}
}

// relayChannels lists the main relay channel and its mirrors.
func (r *Relay) relayChannels() []string {
	return append([]string{r.cfg.Relay.ChannelID}, r.cfg.Relay.MirrorChannelIDs...)
}

func (r *Relay) isMirror(channelID string) bool {
	return slices.Contains(r.cfg.Relay.MirrorChannelIDs, channelID)
}

// accounts must be called with r.mu held.
func (r *Relay) accounts() []string {
	return slices.Compact(slices.Sorted(maps.Values(r.authenticated)))
}

// privateMessage forwards an in-game /msg to everyone logged in as `to`.
func (r *Relay) privateMessage(from, to, content string) {
	if from == "" || to == "" || content == "" {
		return
	}
	r.mu.Lock()
	var users []string
	for userID, account := range r.authenticated {
		if account == to {
			users = append(users, userID)
		}
	}
	r.mu.Unlock()

	text := truncate("**DM from `"+from+"`** (in game): "+content, messageLimit)
	r.enqueue(func() {
		delivered := false
		for _, userID := range users {
			err := r.chat.SendDM(userID, text)
			logError("DM", err)
			delivered = delivered || err == nil
		}
		if delivered {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.queued.Notices = append(r.queued.Notices, Notice{
			Name: from,
			Text: "Your message to " + to + " could not be delivered on Discord.",
		})
	})
}

// endSessions logs everyone out of an account and returns their user IDs.
// It must be called with r.mu held.
func (r *Relay) endSessions(username string) []string {
	var users []string
	for userID, account := range r.authenticated {
		if account == username {
			users = append(users, userID)
			delete(r.authenticated, userID)
		}
	}
	r.queued.Commands = slices.DeleteFunc(r.queued.Commands, func(c GameCommand) bool {
		return !c.Anonymous && c.Name == username
	})
	return users
}

// revoke ends sessions the game no longer accepts.
func (r *Relay) revoke(username, reason string) {
	r.mu.Lock()
	users := r.endSessions(username)
	r.mu.Unlock()
	text := "You have been logged out of `" + username + "`: " + reason
	for _, userID := range users {
		r.enqueue(func() { logError("DM", r.chat.SendDM(userID, text)) })
	}
}

func (r *Relay) loginResult(userID, username string, success, resetSessions bool) {
	if !snowflakeRe.MatchString(userID) {
		return
	}
	text := "Login failed."
	if success {
		r.mu.Lock()
		if resetSessions {
			r.endSessions(username)
		}
		r.authenticated[userID] = username
		r.mu.Unlock()
		text = "Login successful."
	}
	r.enqueue(func() { logError("DM", r.chat.SendDM(userID, text)) })
}

// leakResult tells the user what happened to a password they posted publicly.
func (r *Relay) leakResult(leakID string, changed bool) {
	r.mu.Lock()
	leak, ok := r.leaks[leakID]
	delete(r.leaks, leakID)
	if ok && changed {
		// Anyone who logged in on Discord with the leaked password is out.
		r.endSessions(leak.username)
	}
	r.mu.Unlock()
	if !ok {
		return
	}

	text := "The password you posted for `" + leak.username + "` was not correct, " +
		"so nothing was changed. Please only use `login` here in DMs."
	if changed {
		text = "You posted the password for `" + leak.username + "` in a public " +
			"channel, so it has been changed to:\n```\n" + leak.password + "\n```" +
			"Use it to log in, then pick a new one from the pause menu " +
			"(Change Password). To use commands here, `login` again in this DM."
	}
	r.enqueue(func() {
		if err := r.chat.SendDM(leak.userID, text); err == nil {
			return
		}
		log.Printf("Could not DM user ID %s about the leaked password for %q (changed: %t)",
			leak.userID, leak.username, changed)
		if changed {
			logError("send", r.chat.Notify(leak.channelID, leak.userID,
				"The password for `"+leak.username+"` was reset, but I could not DM "+
					"you the new one. Allow DMs from server members, or ask an admin "+
					"to set a new one.", 0))
		}
	})
}
