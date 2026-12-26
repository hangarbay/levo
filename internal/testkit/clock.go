// Package testkit holds shared test doubles for Levo tests: a fake clock, a
// scripted observation source, a scripted model adapter, and a temp SQLite
// path helper. It depends only on the standard library and internal/domain.
package testkit

import (
	"sync"
	"time"
)

// Clock is the minimal time source contracts need.
type Clock interface {
	Now() time.Time
}

// FakeClock is a manually advanced Clock. It is safe for concurrent use.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFakeClock returns a FakeClock pinned at start.
func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start.UTC()}
}

// Now returns the pinned time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Unix returns the pinned time as Unix epoch seconds, matching the
// core-types timestamp convention.
func (c *FakeClock) Unix() int64 { return c.Now().Unix() }

// Advance moves the clock forward by d.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Set moves the clock to t.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t.UTC()
}
