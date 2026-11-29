// Command relay bridges the discordlt Luanti mod and Discord.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"
)

func main() {
	dir := flag.String("config-dir", ".", "directory holding relay.toml and relay.local.toml")
	flag.Parse()
	if err := run(*dir); err != nil {
		log.Fatal(err)
	}
}

func run(configDir string) error {
	cfg, err := LoadConfig(configDir)
	if err != nil {
		return err
	}
	session, err := newSession(cfg.Bot.Token)
	if err != nil {
		return err
	}
	chat := discordChat{session}
	relay := NewRelay(cfg, chat)
	session.AddHandler(func(s *discordgo.Session, m *discordgo.MessageCreate) {
		if m.Author != nil && s.State.User != nil {
			relay.HandleMessage(toIncoming(s.State.User.ID, m.Message))
		}
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	listener, err := net.Listen("tcp", cfg.Address())
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           relay,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.Serve(listener) }()
	defer server.Close()
	log.Printf("Listening on %s", cfg.Address())

	if err := session.Open(); err != nil {
		return fmt.Errorf("cannot connect to Discord: %w", err)
	}
	defer session.Close()
	log.Print("Connected to Discord")

	go relay.Run(ctx)
	if cfg.Log.ChannelID != "" {
		go forwardLog(ctx, cfg.Log, chat)
	}

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return nil
	}
}
