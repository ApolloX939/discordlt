package main

import (
	"slices"
	"strings"
	"testing"
)

const mirrorChannel = "400"

func newMirrorRelay() (*Relay, *fakeChat) {
	r, chat := newTestRelay()
	r.cfg.Relay.MirrorChannelIDs = []string{mirrorChannel}
	return r, chat
}

func sentTo(chat *fakeChat) []string {
	var channels []string
	for _, s := range chat.log {
		channels = append(channels, s.channel)
	}
	return channels
}

func TestMirrorChatBothWays(t *testing.T) {
	for from, to := range map[string]string{mainChannel: mirrorChannel, mirrorChannel: mainChannel} {
		r, chat := newMirrorRelay()
		poll(t, r)
		r.HandleMessage(message(from, "hello"))
		drain(r)
		want := sent{"send", to, "", "<Nick@Discord> hello"}
		if len(chat.log) != 1 || chat.log[0] != want {
			t.Fatalf("from %s: sent %v, want %v", from, chat.log, want)
		}
		if p := poll(t, r); len(p.Messages) != 1 || p.Messages[0].Content != "hello" {
			t.Fatalf("from %s: game got %v", from, p.Messages)
		}
	}
}

func TestMirrorHasNoAccount(t *testing.T) {
	r, _ := newMirrorRelay()
	poll(t, r)
	login(t, r)
	r.HandleMessage(message(mirrorChannel, "hi"))
	r.HandleMessage(message(mainChannel, "hi"))
	p := poll(t, r)
	if len(p.Messages) != 2 || p.Messages[0].Account != "" || p.Messages[1].Account != "alex" {
		t.Fatalf("accounts: %v", p.Messages)
	}
}

func TestGameChatReachesEveryChannel(t *testing.T) {
	for _, batched := range []bool{false, true} {
		r, chat := newMirrorRelay()
		r.cfg.Relay.SendEvery3s = batched
		post(t, r, `{"type":"DISCORD-RELAY-MESSAGE","content":"hi"}`)
		r.flushBatch()
		if got := sentTo(chat); !slices.Equal(got, []string{mainChannel, mirrorChannel}) {
			t.Fatalf("batched %t: sent to %v", batched, got)
		}
	}
}

func TestRepliesStayInTheirChannel(t *testing.T) {
	for _, channel := range []string{mainChannel, mirrorChannel} {
		r, chat := newMirrorRelay()
		poll(t, r)
		login(t, r)
		chat.log = nil
		r.HandleMessage(message(channel, "!status"))
		p := poll(t, r)
		if len(p.Commands) != 1 || p.Commands[0].Context != channel {
			t.Fatalf("status in %s: %v", channel, p.Commands)
		}
		if len(chat.log) != 0 {
			t.Fatalf("command was mirrored: %v", chat.log)
		}
	}
	r, _ := newMirrorRelay()
	poll(t, r)
	login(t, r)
	r.HandleMessage(message(mainChannel, "!cmd privs"))
	if p := poll(t, r); len(p.Commands) != 1 || p.Commands[0].Context != mainChannel {
		t.Fatalf("cmd reply would be mirrored: %v", p.Commands)
	}
}

func TestMirrorHasNoAccountCommands(t *testing.T) {
	r, chat := newMirrorRelay()
	poll(t, r)
	login(t, r)
	chat.log = nil
	for _, text := range []string{"!cmd privs", "!msg alex hi", "!whoami", "!logout"} {
		r.HandleMessage(message(mirrorChannel, text))
	}
	if p := poll(t, r); len(p.Commands) != 0 || len(chat.log) != 0 {
		t.Fatalf("commands %v, sent %v", p.Commands, chat.log)
	}
	if r.authenticated[userID] != "alex" {
		t.Fatal("logged out from a mirror channel")
	}
	r.HandleMessage(message(mirrorChannel, "!help"))
	r.HandleMessage(message(mainChannel, "!help"))
	drain(r)
	if len(chat.log) != 2 || strings.Contains(chat.log[0].text, "!cmd") ||
		!strings.Contains(chat.log[1].text, "!cmd") {
		t.Fatalf("help: %v", chat.log)
	}
}

func TestMirrorStillRemovesPostedPasswords(t *testing.T) {
	r, chat := newMirrorRelay()
	poll(t, r)
	r.HandleMessage(message(mirrorChannel, "!login alex secret"))
	drain(r)
	if len(chat.log) == 0 || chat.log[0].kind != "delete" {
		t.Fatalf("not deleted: %v", chat.log)
	}
	for _, s := range chat.log {
		if s.channel == mainChannel || strings.Contains(s.text, "secret") {
			t.Fatalf("password spread: %v", s)
		}
	}
}

func TestMirrorChannelValidation(t *testing.T) {
	for _, id := range []string{"abc", mainChannel, otherChannel} {
		cfg := defaultConfig()
		cfg.Bot.Token = "t"
		cfg.Relay.ChannelID = mainChannel
		cfg.Relay.CommandChannelIDs = []string{otherChannel}
		cfg.Relay.MirrorChannelIDs = []string{id}
		if cfg.validate() == nil {
			t.Errorf("accepted %q", id)
		}
	}
}
