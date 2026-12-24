// Command any2rss serves Atom feeds for websites without a usable one.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/mtzanidakis/any2rss/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const listenAddr = ":8080"

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	logger.Info("starting", "version", version, "listen", ln.Addr().String())
	return server.Run(ctx, ln, server.New(), logger)
}
