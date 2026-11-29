package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type sent struct{ kind, channel, user, text string }

type fakeChat struct {
	log   []sent
	dmErr error
}

func (f *fakeChat) Send(channel, text string) error {
	f.log = append(f.log, sent{"send", channel, "", text})
	return nil
}

func (f *fakeChat) SendDM(user, text string) error {
	if f.dmErr != nil {
		return f.dmErr
	}
	f.log = append(f.log, sent{"dm", "", user, text})
	return nil
}

func (f *fakeChat) Notify(channel, user, text string, _ time.Duration) error {
	f.log = append(f.log, sent{"notify", channel, user, text})
	return nil
}

func (f *fakeChat) Delete(channel, message string) error {
	f.log = append(f.log, sent{"delete", channel, "", message})
	return nil
}

const mainChannel, otherChannel, userID = "100", "200", "42"

func newTestRelay() (*Relay, *fakeChat) {
	cfg := defaultConfig()
	cfg.Relay.ChannelID = mainChannel
	cfg.Relay.CommandChannelIDs = []string{otherChannel}
	cfg.Relay.AllowLogins = true
	chat := &fakeChat{}
	r := NewRelay(cfg, chat)
	r.urgent = func(f func()) { f() }
	r.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	return r, chat
}

func drain(r *Relay) {
	for {
		select {
		case f := <-r.outbox:
			f()
		default:
			return
		}
	}
}

func post(t *testing.T, r *Relay, body string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d for %s", rec.Code, body)
	}
	drain(r)
	return rec.Body.String()
}

func poll(t *testing.T, r *Relay) Poll {
	t.Helper()
	var p Poll
	if err := json.Unmarshal([]byte(post(t, r, `{"type":"DISCORD-REQUEST-DATA"}`)), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func message(channel, content string) Incoming {
	return Incoming{ChannelID: channel, MessageID: "9", AuthorID: userID,
		Username: "user", DisplayName: "Nick", Content: content}
}

func dm(content string) Incoming {
	m := message("300", content)
	m.IsDM = true
	return m
}

func login(t *testing.T, r *Relay) {
	t.Helper()
	post(t, r, `{"type":"DISCORD_LOGIN_RESULT","user_id":"42","username":"alex","success":true}`)
}

func leakResult(t *testing.T, r *Relay, id string, changed bool) {
	t.Helper()
	post(t, r, fmt.Sprintf(`{"type":"DISCORD_LEAK_RESULT","leak_id":%q,"changed":%t}`, id, changed))
}

func TestChatReachesTheGame(t *testing.T) {
	r, _ := newTestRelay()
	r.HandleMessage(message(mainChannel, "before the server is up"))
	if p := poll(t, r); len(p.Messages) != 0 {
		t.Fatalf("queued while down: %+v", p)
	}
	r.HandleMessage(message(mainChannel, "hello\nworld discord.gg/abc"))
	r.HandleMessage(message(otherChannel, "not relayed"))
	self := message(mainChannel, "own message")
	self.FromSelf = true
	r.HandleMessage(self)

	p := poll(t, r)
	// Invite removal is per word, and newlines became "/" first.
	want := GameMessage{Author: "Nick", Content: "hello/world"}
	if len(p.Messages) != 1 || p.Messages[0] != want {
		t.Fatalf("got %+v", p.Messages)
	}
	if p := poll(t, r); len(p.Messages) != 0 {
		t.Fatal("message delivered twice")
	}
}

func TestAccountIsAttachedAfterLogin(t *testing.T) {
	r, chat := newTestRelay()
	poll(t, r)
	r.HandleMessage(dm("!login alex secret"))
	p := poll(t, r)
	if len(p.Logins) != 1 || p.Logins[0] != (LoginRequest{"alex", "secret", userID}) {
		t.Fatalf("got %+v", p.Logins)
	}
	login(t, r)
	if chat.log[len(chat.log)-1].text != "Login successful." {
		t.Fatalf("got %+v", chat.log)
	}
	r.HandleMessage(message(mainChannel, "hi"))
	if p := poll(t, r); len(p.Messages) != 1 || p.Messages[0].Account != "alex" {
		t.Fatalf("got %+v", p.Messages)
	}
}

func TestCmd(t *testing.T) {
	r, chat := newTestRelay()
	r.HandleMessage(message(mainChannel, "!cmd give me"))
	drain(r)
	if chat.log[0].text != serverDown {
		t.Fatalf("got %+v", chat.log)
	}
	poll(t, r)
	r.HandleMessage(message(mainChannel, "!cmd status"))
	drain(r)
	if chat.log[1].text != "Not logged in." {
		t.Fatalf("got %+v", chat.log)
	}
	login(t, r)
	r.HandleMessage(message(otherChannel, "!cmd teleport 1, 2, 3"))
	r.HandleMessage(message("999", "!cmd shutdown"))
	p := poll(t, r)
	want := GameCommand{Name: "alex", Command: "teleport", Params: "1, 2, 3", Context: otherChannel}
	if len(p.Commands) != 1 || p.Commands[0] != want {
		t.Fatalf("got %+v", p.Commands)
	}
}

func TestLoginsCanBeDisabled(t *testing.T) {
	r, _ := newTestRelay()
	r.cfg.Relay.AllowLogins = false
	poll(t, r)
	r.HandleMessage(dm("!login alex secret"))
	r.HandleMessage(dm("!cmd status"))
	if p := poll(t, r); len(p.Logins)+len(p.Commands) != 0 {
		t.Fatalf("got %+v", p)
	}
}

func TestStatusAndTime(t *testing.T) {
	r, chat := newTestRelay()
	poll(t, r)
	r.HandleMessage(message(mainChannel, "!status"))
	p := poll(t, r)
	if len(p.Commands) != 1 || p.Commands[0].Command != "status" || p.Commands[0].Context != "" {
		t.Fatalf("got %+v", p.Commands)
	}
	r.HandleMessage(message(mainChannel, "!time"))
	drain(r)
	if got := chat.log[0].text; got != "Server time: 2026-01-02 03:04:05 UTC" {
		t.Fatal(got)
	}
}

func TestPublicPasswordIsDeletedAndReset(t *testing.T) {
	r, chat := newTestRelay()
	poll(t, r)
	login(t, r)
	r.HandleMessage(message(mainChannel, "!login alex secret"))
	if len(chat.log) < 2 || chat.log[1].kind != "delete" {
		t.Fatalf("message not deleted: %+v", chat.log)
	}
	p := poll(t, r)
	if len(p.Leaks) != 1 || p.Leaks[0].Password != "secret" || len(p.Leaks[0].NewPassword) != 14 {
		t.Fatalf("got %+v", p.Leaks)
	}
	if len(p.Messages) != 0 {
		t.Fatal("password was relayed into the game")
	}
	leakResult(t, r, p.Leaks[0].LeakID, true)
	last := chat.log[len(chat.log)-1]
	if last.kind != "dm" || !strings.Contains(last.text, p.Leaks[0].NewPassword) {
		t.Fatalf("got %+v", last)
	}
	if len(r.authenticated) != 0 {
		t.Fatal("Discord session survived the reset")
	}
}

func TestWrongLeakedPasswordKeepsSessions(t *testing.T) {
	r, chat := newTestRelay()
	login(t, r)
	r.HandleMessage(message(mainChannel, "!login alex wrong"))
	p := poll(t, r)
	leakResult(t, r, p.Leaks[0].LeakID, false)
	if len(r.authenticated) != 1 {
		t.Fatal("session dropped by a wrong password")
	}
	if strings.Contains(chat.log[len(chat.log)-1].text, p.Leaks[0].NewPassword) {
		t.Fatal("unused password was sent")
	}
}

func TestBlockedDMFallsBackToChannel(t *testing.T) {
	r, chat := newTestRelay()
	r.HandleMessage(message(mainChannel, "!login alex secret"))
	p := poll(t, r)
	chat.dmErr = errors.New("blocked")
	leakResult(t, r, p.Leaks[0].LeakID, true)
	last := chat.log[len(chat.log)-1]
	if last.kind != "notify" || strings.Contains(last.text, p.Leaks[0].NewPassword) {
		t.Fatalf("got %+v", last)
	}
}

func TestGameMessages(t *testing.T) {
	r, chat := newTestRelay()
	if got := post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"hi"}`); got != "Acknowledged" {
		t.Fatal(got)
	}
	post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"reply","context":"200"}`)
	post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"bad","context":"../x"}`)
	want := []sent{{"send", mainChannel, "", "hi"}, {"send", otherChannel, "", "reply"}}
	if fmt.Sprint(chat.log) != fmt.Sprint(want) {
		t.Fatalf("got %+v", chat.log)
	}
}

func TestBatchingNeverStalls(t *testing.T) {
	r, chat := newTestRelay()
	r.cfg.Relay.SendEvery3s = true
	long := strings.Repeat("é", 2500)
	post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"`+long+`"}`)
	post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"a"}`)
	post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"b"}`)
	r.flushBatch()
	r.flushBatch()
	rest := strings.Repeat("é", 500) + "\na\nb"
	if len(chat.log) != 2 || len([]rune(chat.log[0].text)) != 2000 || chat.log[1].text != rest {
		t.Fatalf("got %d messages", len(chat.log))
	}
}

func TestHTTPEdges(t *testing.T) {
	r, _ := newTestRelay()
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/", "", 200},
		{http.MethodPost, "/", "not json", 400},
		{http.MethodPut, "/", "", 405},
		{http.MethodGet, "/other", "", 404},
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if rec.Code != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
	}
}

func TestIgnorePrefixWithOtherCommandPrefix(t *testing.T) {
	r, _ := newTestRelay()
	r.cfg.Bot.CommandPrefix = "?"
	poll(t, r)
	r.HandleMessage(message(mainChannel, "!not for the game"))
	if p := poll(t, r); len(p.Messages) != 0 {
		t.Fatalf("got %+v", p.Messages)
	}
}

func TestLogoutAndWhoami(t *testing.T) {
	r, chat := newTestRelay()
	say := func(text, want string) {
		t.Helper()
		r.HandleMessage(dm(text))
		drain(r)
		if got := chat.log[len(chat.log)-1].text; got != want {
			t.Fatalf("%s: got %q", text, got)
		}
	}
	say("!whoami", "Not logged in.")
	login(t, r)
	say("!whoami", "Logged in as `alex`.")
	if p := poll(t, r); fmt.Sprint(p.Accounts) != "[alex]" {
		t.Fatalf("got %v", p.Accounts)
	}
	say("!logout", "Logged out of `alex`.")
	say("!logout", "Not logged in.")
	if p := poll(t, r); len(p.Accounts) != 0 {
		t.Fatalf("got %v", p.Accounts)
	}
}

func TestLogoutCancelsQueuedLogin(t *testing.T) {
	r, _ := newTestRelay()
	r.HandleMessage(dm("!login alex secret"))
	r.HandleMessage(dm("!logout"))
	if p := poll(t, r); len(p.Logins) != 0 {
		t.Fatalf("got %+v", p.Logins)
	}
}

func TestMsgCommand(t *testing.T) {
	r, chat := newTestRelay()
	poll(t, r)
	login(t, r)
	r.HandleMessage(message(mainChannel, "!msg sam in public"))
	r.HandleMessage(dm("!msg sam"))
	r.HandleMessage(dm("!msg sam hello  there\nfriend"))
	p := poll(t, r)
	want := GameCommand{Name: "alex", Command: "msg", Params: "sam hello  there friend", Context: "300"}
	if len(p.Commands) != 1 || p.Commands[0] != want {
		t.Fatalf("got %+v", p.Commands)
	}
	last := chat.log[len(chat.log)-1]
	if last.text != "Usage: !msg <player> <message>" {
		t.Fatalf("got %+v", chat.log)
	}
}

func TestPrivateMessageFromGame(t *testing.T) {
	r, chat := newTestRelay()
	login(t, r)
	send := `{"type":"DISCORD_PRIVATE_MESSAGE","from":"sam","to":"alex","content":"psst"}`
	post(t, r, send)
	last := chat.log[len(chat.log)-1]
	if last.kind != "dm" || last.user != userID || !strings.HasSuffix(last.text, "psst") {
		t.Fatalf("got %+v", last)
	}
	if p := poll(t, r); len(p.Notices) != 0 {
		t.Fatalf("got %+v", p.Notices)
	}

	chat.dmErr = errors.New("blocked")
	post(t, r, send)
	if p := poll(t, r); len(p.Notices) != 1 || p.Notices[0].Name != "sam" {
		t.Fatalf("got %+v", p.Notices)
	}
}

// clock makes r's time adjustable and returns a function that advances it.
func clock(r *Relay) func(time.Duration) {
	now := r.now()
	r.now = func() time.Time { return now }
	return func(d time.Duration) { now = now.Add(d) }
}

func TestLoginAttemptsAreLimited(t *testing.T) {
	r, chat := newTestRelay()
	advance := clock(r)
	poll(t, r)
	for range loginAttempts + 3 {
		r.HandleMessage(dm("!login alex guess"))
	}
	if p := poll(t, r); len(p.Logins) != loginAttempts {
		t.Fatalf("%d logins queued", len(p.Logins))
	}
	if got := chat.log[len(chat.log)-1].text; got != tooManyAttempts {
		t.Fatal(got)
	}
	// A public post is still deleted, but not checked.
	chat.log = nil
	r.HandleMessage(message(mainChannel, "!login alex guess"))
	if p := poll(t, r); len(p.Leaks) != 0 {
		t.Fatal("limit bypassed through a public post")
	}
	if chat.log[0].kind != "delete" {
		t.Fatalf("got %+v", chat.log)
	}
	// Another user is unaffected, and the limit expires.
	other := dm("!login sam guess")
	other.AuthorID = "43"
	r.HandleMessage(other)
	advance(loginWindow)
	r.HandleMessage(dm("!login alex guess"))
	if p := poll(t, r); len(p.Logins) != 2 {
		t.Fatalf("got %+v", p.Logins)
	}
}

func TestPublicPasswordIsDeletedWhenLoginsAreOff(t *testing.T) {
	r, chat := newTestRelay()
	r.cfg.Relay.AllowLogins = false
	poll(t, r)
	r.HandleMessage(message(mainChannel, "!login alex secret"))
	p := poll(t, r)
	if len(p.Leaks)+len(p.Logins)+len(p.Messages) != 0 {
		t.Fatalf("got %+v", p)
	}
	if len(chat.log) != 2 || chat.log[0].kind != "delete" || chat.log[1].kind != "notify" {
		t.Fatalf("got %+v", chat.log)
	}
}

func TestRevoke(t *testing.T) {
	r, chat := newTestRelay()
	poll(t, r)
	login(t, r)
	r.HandleMessage(dm("!cmd home"))
	r.HandleMessage(dm("!status"))
	p := Poll{}
	body := post(t, r, `{"type":"DISCORD_REVOKE","username":"alex","reason":"password changed"}`)
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Accounts) != 0 || len(p.Commands) != 1 || !p.Commands[0].Anonymous {
		t.Fatalf("got %+v", p)
	}
	last := chat.log[len(chat.log)-1]
	if last.kind != "dm" || !strings.HasSuffix(last.text, "password changed") {
		t.Fatalf("got %+v", last)
	}
}

func TestNewPasswordEndsEarlierSessions(t *testing.T) {
	r, _ := newTestRelay()
	login(t, r)
	post(t, r, `{"type":"DISCORD_LOGIN_RESULT","user_id":"43","username":"alex",`+
		`"success":true,"reset_sessions":true}`)
	if len(r.authenticated) != 1 || r.authenticated["43"] != "alex" {
		t.Fatalf("got %v", r.authenticated)
	}
}

func TestLagKeepsChatAndOutagesDropIt(t *testing.T) {
	r, _ := newTestRelay()
	advance := clock(r)
	poll(t, r)
	advance(3 * time.Second)
	r.HandleMessage(message(mainChannel, "during lag"))
	if p := poll(t, r); len(p.Messages) != 1 {
		t.Fatal("dropped during a short stall")
	}
	r.HandleMessage(message(mainChannel, "then the server died"))
	r.HandleMessage(dm("!status"))
	advance(time.Minute)
	if p := poll(t, r); len(p.Messages)+len(p.Commands) != 0 {
		t.Fatalf("stale work delivered: %+v", p)
	}
}

func TestSplit(t *testing.T) {
	got := split("aaa\nbbb\nccc", 7)
	if fmt.Sprintf("%q", got) != `["aaa\nbbb" "ccc"]` {
		t.Fatalf("got %q", got)
	}
	if got := split(strings.Repeat("x", 100), 10); len(got) != maxParts {
		t.Fatalf("got %d parts", len(got))
	}
	if got := split("", 10); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}
