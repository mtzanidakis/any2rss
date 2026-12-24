// Command any2rss serves Atom feeds for websites without a usable one.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/fetch"
	"github.com/mtzanidakis/any2rss/internal/server"
	"github.com/mtzanidakis/any2rss/internal/source"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Stdout)
	stop()
	if err != nil {
		logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
		// Validation gives one problem per line.
		for problem := range strings.Lines(err.Error()) {
			logger.Error("exiting", "error", strings.TrimSuffix(problem, "\n"))
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, logs io.Writer) error {
	settings, settingsErr := config.LoadSettings()
	configs, feedsErr := config.LoadFeeds(settings.FeedsFile, settings.CacheTTL)
	if err := errors.Join(settingsErr, feedsErr); err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: settings.LogLevel}))

	client := fetch.New(version, settings.FetchTimeout)
	feeds := make([]server.Feed, 0, len(configs))
	for i := range configs {
		cfg := &configs[i]
		src, err := source.New(cfg, client, logger.With("feed", cfg.Name))
		if err != nil {
			return fmt.Errorf("feed %q: %w", cfg.Name, err)
		}
		feeds = append(feeds, server.Feed{Config: cfg, Source: src})
	}

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", settings.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	logger.Info("starting", "version", version, "listen", ln.Addr().String(), "feeds", len(feeds))
	return server.Run(ctx, ln, server.New(feeds, logger), logger)
}
