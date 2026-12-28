// Package lifecycle lets resources created inside a service (e.g. a DB pool) outlive
// the service context, so that they are released only after all services have stopped.
package lifecycle

import (
	"context"
	"slices"
	"sync"
)

type contextKey struct{}

type Closers struct {
	mu     sync.Mutex
	closed bool
	fns    []func()
}

func WithClosers(ctx context.Context) (context.Context, *Closers) {
	c := &Closers{}
	return context.WithValue(ctx, contextKey{}, c), c
}

func OnShutdown(ctx context.Context, fn func()) bool {
	c, ok := ctx.Value(contextKey{}).(*Closers)
	if !ok {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.fns = append(c.fns, fn)
	return true
}

func (c *Closers) Close() {
	c.mu.Lock()
	fns := c.fns
	c.fns = nil
	c.closed = true
	c.mu.Unlock()

	for i := range slices.Backward(fns) {
		fns[i]()
	}
}
