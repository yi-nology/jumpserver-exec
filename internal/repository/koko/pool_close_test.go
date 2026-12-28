package koko

import (
	"context"
	"testing"
	"time"
)

// The reaper goroutine must stop when the pool is closed, and Close must be
// safe to call more than once.
func TestPoolCloseStopsTheSweepGoroutine(t *testing.T) {
	var dials int32
	p := fakePool(time.Minute, &dials)
	if _, _, err := p.get(context.Background(), Config{API: fakeAPI(t)}, "host-1", "", time.Second); err != nil {
		t.Fatalf("get: %v", err)
	}
	done := make(chan struct{})
	go func() {
		p.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Pool.Close did not stop the sweep goroutine")
	}
	p.Close()
}
