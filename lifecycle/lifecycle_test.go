package lifecycle_test

import (
	"context"
	"testing"

	"github.com/bhmj/goblocks/lifecycle"
	"github.com/stretchr/testify/assert"
)

func TestClosers(t *testing.T) {
	a := assert.New(t)

	a.False(lifecycle.OnShutdown(context.Background(), func() {}), "context is not managed")

	ctx, closers := lifecycle.WithClosers(context.Background())
	derived, cancel := context.WithCancel(ctx)
	defer cancel()

	var calls []int
	a.True(lifecycle.OnShutdown(ctx, func() { calls = append(calls, 1) }))
	a.True(lifecycle.OnShutdown(derived, func() { calls = append(calls, 2) }))

	closers.Close()
	closers.Close()
	a.Equal([]int{2, 1}, calls)
	a.False(lifecycle.OnShutdown(ctx, func() {}), "already closed")
}
