package koko

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/concurrency/syncx"
	"github.com/oekit/network/sshx"
)

// scriptBackend answers every Exec with the programmed output and exit code.
type scriptBackend struct {
	fakeBackend
	out  string
	code int
	cmd  string
}

func (b *scriptBackend) Exec(command string, _ time.Duration) (string, int, bool, error) {
	b.cmd = command
	return b.out, b.code, false, nil
}

// SizeOf must not turn a failed or unparsable host command into a size of 0.
func TestSizeOfRefusesAFailedOrUnparsableAnswer(t *testing.T) {
	if _, err := (&Session{backend: &scriptBackend{code: 1}, asset: "node-071"}).SizeOf("/x", time.Second); err == nil {
		t.Fatal("SizeOf accepted a command that exited non-zero")
	}
	if _, err := (&Session{backend: &scriptBackend{out: "wc: /x: Permission denied\n"}, asset: "node-071"}).SizeOf("/x", time.Second); err == nil {
		t.Fatal("SizeOf accepted unparsable output")
	}
	got, err := (&Session{backend: &scriptBackend{out: "42\n"}, asset: "node-071"}).SizeOf("/x", time.Second)
	if err != nil || got != 42 {
		t.Fatalf("SizeOf = %d/%v, want 42/nil", got, err)
	}
}

// SHA256Prefix checks the host command's exit code and insists on a real
// hexadecimal prefix: the bytes of an error message are not a checksum.
func TestSHA256PrefixValidatesTheHostsAnswer(t *testing.T) {
	hash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	b := &scriptBackend{out: hash + "  /x\n"}
	got, err := (&Session{backend: b, asset: "node-071"}).SHA256Prefix("/x", time.Second)
	if err != nil || got != "0123456789abcdef" {
		t.Fatalf("SHA256Prefix = %q/%v, want the first 16 hex chars", got, err)
	}
	if strings.Contains(b.cmd, "cut") {
		t.Errorf("SHA256Prefix still pipes through cut: %q", b.cmd)
	}

	bad := []struct {
		name string
		out  string
		code int
	}{
		{"sha256sum missing", "sh: 1: sha256sum: not found\n", 0},
		{"non-zero exit", hash + "  /x\n", 1},
		{"not hexadecimal", "zzzzzzzzzzzzzzzz  /x\n", 0},
		{"too short", "deadbeef  /x\n", 0},
	}
	for _, c := range bad {
		if _, err := (&Session{backend: &scriptBackend{out: c.out, code: c.code}, asset: "node-071"}).SHA256Prefix("/x", time.Second); err == nil {
			t.Errorf("%s: SHA256Prefix accepted the answer %q (exit %d)", c.name, c.out, c.code)
		}
	}
}

// A session that degraded to the terminal is no longer a reused token
// connection, and must say so.
func TestDegradeClearsReused(t *testing.T) {
	tb := &tokenBackend{
		asset:  "node-071",
		reused: true,
		cfg:    Config{Host: "10.0.0.1", Port: 2222, Memory: NewBackendMemory(time.Minute)},
		fallback: func(time.Duration) (Backend, error) {
			return &fakeBackend{out: "ok", code: 0}, nil
		},
	}
	if _, _, _, err := tb.degrade("hostname", time.Second, ErrTokenUnavailable); err != nil {
		t.Fatalf("degrade: %v", err)
	}
	if tb.Reused() {
		t.Fatal("Reused() is still true after degrading to the terminal backend")
	}
}

// reconnect opens a brand-new connection: Reused() must turn false, and the
// caller's context must be able to stop the reconnect.
func TestReconnectClearsReusedAndUsesTheContext(t *testing.T) {
	p := NewPool(Config{API: fakeAPI(t)}, time.Minute)
	defer p.Close()
	var dials atomic.Int32
	p.dial = func(ctx context.Context, cfg Config, asset, account string, timeout time.Duration) (*pooledConn, error) {
		dials.Add(1)
		return &pooledConn{assetName: asset, account: account, gate: syncx.NewGate(1), done: make(chan struct{})}, nil
	}

	tb := &tokenBackend{
		asset:  "host-1",
		pool:   p,
		conn:   &pooledConn{gate: syncx.NewGate(1), done: make(chan struct{})},
		reused: true,
		ctx:    context.Background(),
	}
	if err := tb.reconnect(); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if tb.Reused() {
		t.Error("Reused() is still true after reconnect opened a fresh connection")
	}
	if n := dials.Load(); n != 1 {
		t.Errorf("reconnect dialled %d time(s), want 1", n)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	tb2 := &tokenBackend{
		asset: "host-1",
		pool:  p,
		conn:  &pooledConn{gate: syncx.NewGate(1), done: make(chan struct{})},
		ctx:   canceled,
	}
	if err := tb2.reconnect(); err == nil {
		t.Fatal("reconnect ignored the caller's canceled context")
	}
	if n := dials.Load(); n != 1 {
		t.Errorf("a canceled reconnect dialled a new connection (dials=%d)", n)
	}
}

// timeout <= 0 means "no timeout", not "expired at once": a held gate is
// waited for until released instead of failing as busy.
func TestRunWithoutATimeoutDoesNotFailAsBusy(t *testing.T) {
	f := newFakeSSH(t)
	client, err := sshx.Dial(context.Background(), f.addr(), clientConfig(), sshx.DialOptions{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()
	conn := &pooledConn{client: client, gate: syncx.NewGate(1), done: make(chan struct{})}
	release, err := conn.gate.Acquire(context.Background())
	if err != nil {
		t.Fatalf("hold gate: %v", err)
	}
	tb := &tokenBackend{asset: "node-071", conn: conn}
	done := make(chan error, 1)
	go func() {
		_, err := tb.run("echo hi", nil, nil, nil, 0)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("run with timeout=0 returned while the gate was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected the fake server's channel rejection")
		}
		if strings.Contains(err.Error(), "busy") {
			t.Fatalf("run with timeout=0 failed as busy instead of waiting: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not continue after the gate was released")
	}
}

// The buffers runBinary hands to x/crypto/ssh are written by two copy
// goroutines and read by runBinary; reading them during/after a timeout must
// stay safe, and the buffer type has to expose the snapshot the caller needs.
func TestMergedBuffersAreConcurrencySafe(t *testing.T) {
	// Both writers stop at a fixed budget: an unbounded writer loop grows the
	// buffer while the reader copies it on every String() — that is O(n^2) and
	// exceeded the 10-minute test timeout on CI (PR #74 run 52301197418).
	const perWriter = 2000
	var stdout, stderr mergedBuffer
	started := make(chan struct{}, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	write := func(m *mergedBuffer, s string) {
		defer wg.Done()
		for i := 0; i < perWriter; i++ {
			_, _ = m.Write([]byte(s))
			if i == 0 {
				started <- struct{}{}
			}
		}
	}
	go write(&stdout, "out")
	go write(&stderr, "err")
	// Start reading only after both writers have written once, so the reads
	// below overlap the writers' remaining writes (the race this test exists
	// to catch is a read concurrent with a write).
	<-started
	<-started
	for i := 0; i < 100; i++ {
		_ = stdout.Len()
		_ = stdout.String()
		_ = len(stdout.Bytes())
		_ = stderr.String()
	}
	wg.Wait()
	if got, want := stdout.Len()+stderr.Len(), 3*2*perWriter; got != want {
		t.Errorf("collected %d bytes, want %d: a concurrent write was lost", got, want)
	}
}
