package main

import (
	"time"

	"github.com/bwmarrin/discordgo"
)

// discordChat implements Chat on top of a discordgo session.
type discordChat struct{ session *discordgo.Session }

// noPings stops game chat from mentioning anyone, including @everyone.
func noPings() *discordgo.MessageAllowedMentions {
	return &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}
}

func (d discordChat) Send(channelID, text string) error {
	_, err := d.session.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:         text,
		AllowedMentions: noPings(),
	})
	return err
}

func (d discordChat) SendDM(userID, text string) error {
	channel, err := d.session.UserChannelCreate(userID)
	if err != nil {
		return err
	}
	return d.Send(channel.ID, text)
}

func (d discordChat) Notify(channelID, userID, text string, ttl time.Duration) error {
	mentions := noPings()
	mentions.Users = []string{userID}
	msg, err := d.session.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:         "<@" + userID + "> " + text,
		AllowedMentions: mentions,
	})
	if err == nil && ttl > 0 {
		time.AfterFunc(ttl, func() { logError("delete", d.Delete(channelID, msg.ID)) })
	}
	return err
}

func (d discordChat) Delete(channelID, messageID string) error {
	return d.session.ChannelMessageDelete(channelID, messageID)
}

func toIncoming(selfID string, m *discordgo.Message) Incoming {
	in := Incoming{
		ChannelID:   m.ChannelID,
		MessageID:   m.ID,
		AuthorID:    m.Author.ID,
		Username:    m.Author.Username,
		DisplayName: m.Author.GlobalName,
		Content:     m.Content,
		IsDM:        m.GuildID == "",
		FromBot:     m.Author.Bot,
		FromSelf:    m.Author.ID == selfID,
	}
	if m.Member != nil && m.Member.Nick != "" {
		in.DisplayName = m.Member.Nick
	}
	return in
}

func newSession(token string) (*discordgo.Session, error) {
	session, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, err
	}
	session.Identify.Intents = discordgo.IntentsGuildMessages |
		discordgo.IntentsDirectMessages | discordgo.IntentsMessageContent
	// Keeps chat in order. HandleMessage only queues work, so it never blocks.
	session.SyncEvents = true
	return session, nil
}
