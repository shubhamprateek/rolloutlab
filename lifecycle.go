package main

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// On cancellation, stop accepting connections and allow active handlers to
// finish. If the bounded drain expires, close remaining connections. The
// shutdown context must not inherit the cancellation that initiated the drain.
func serveUntilCanceled(ctx context.Context, server *http.Server, serve func() error, drain time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- serve() }()

	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), drain)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			// Close is a bounded-drain fallback, not a successful shutdown.
			closeErr := server.Close()
			return errors.Join(err, closeErr)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
