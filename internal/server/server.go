// Package server is the HTTP side of any2rss.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 2 * time.Minute
	// shutdownTimeout stays under the 10 seconds Docker waits before SIGKILL.
	shutdownTimeout = 8 * time.Second
)

// New returns the handler with all the routes of the service.
func New(feeds []Feed, logger *slog.Logger) http.Handler {
	return newHandler(feeds, logger, time.Now)
}

func newHandler(feeds []Feed, logger *slog.Logger, now func() time.Time) http.Handler {
	caches := make(map[string]*feedCache, len(feeds))
	for _, f := range feeds {
		caches[f.Config.Name] = &feedCache{Feed: f, logger: logger.With("feed", f.Config.Name), now: now}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /feeds/{name}", func(w http.ResponseWriter, r *http.Request) {
		cache, ok := caches[r.PathValue("name")]
		if !ok {
			http.Error(w, "there is no feed with this name", http.StatusNotFound)
			return
		}
		cache.ServeHTTP(w, r)
	})
	return mux
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok\n")
}

// Run serves h on ln until ctx is done, then lets the open requests finish.
func Run(ctx context.Context, ln net.Listener, h http.Handler, logger *slog.Logger) error {
	return run(ctx, ln, h, logger, shutdownTimeout)
}

func run(ctx context.Context, ln net.Listener, h http.Handler, logger *slog.Logger, grace time.Duration) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", errors.Join(err, srv.Close()))
	}
	return nil
}
