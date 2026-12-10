package observability

import (
	"context"
	"fmt"
	"time"
)

// Shutdown is a convenience function for gracefully shutting down an observability provider.
// A positive timeout is the deadline of the context passed to provider.Shutdown; a zero or
// negative timeout passes a context with no deadline. The framework's own provider bounds itself
// by observability.shutdown.timeout either way (a positive timeout can only shorten that key).
// A custom Provider gets no other bound: when the call returns, and with what error, is up to
// its Shutdown. Returns the provider's error, wrapped.
func Shutdown(provider Provider, timeout time.Duration) error {
	if provider == nil {
		return nil
	}

	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if err := provider.Shutdown(ctx); err != nil {
		return fmt.Errorf("observability shutdown failed: %w", err)
	}

	return nil
}

// MustShutdown is like Shutdown but panics on error.
// Useful for cleanup in defer statements where error handling is not possible.
func MustShutdown(provider Provider, timeout time.Duration) {
	if err := Shutdown(provider, timeout); err != nil {
		panic(err)
	}
}
