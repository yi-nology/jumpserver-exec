package koko

// The false success that an unreachable asset produced.
//
// Measured on live bastions (2026-12-01 and 2026-12-05): a broken account
// answered every command with exit code 0 and "new ssh client failed: unable
// to authenticate", and a Gateway with its port closed answered with the raw
// "dial tcp ...: connect: connection refused" (koko's direct branch does not
// wrap that error). The exit status was koko's own — it returns without
// sess.Exit when it cannot connect to the asset — so a caller that trusted it
// recorded a command that never ran as a success, on a machine the bastion
// never reached.
//
// These tests pin the two halves of the fix: a connection failure becomes a
// not_sent failure, and a command whose own output merely LOOKS like one is
// NOT refused (the probe asks the asset to say something).

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oekit/concurrency/syncx"
	"github.com/oekit/network/sshx"
	"golang.org/x/crypto/ssh"

	"github.com/yi-nology/jumpserver-kit/model/jms"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
)

// execSSH is a koko stand-in that answers exec requests with canned text
// and exit status 0 — exactly the shape that produced the false success.
type execSSH struct {
	ln     net.Listener
	answer func(command string) string

	mu       sync.Mutex
	commands []string
}

func newExecSSH(t *testing.T, answer func(string) string) *execSSH {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("sign the host key: %v", err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &execSSH{ln: ln, answer: answer}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(conn, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *execSSH) handle(conn net.Conn, cfg *ssh.ServerConfig) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range chReqs {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				f.mu.Lock()
				f.commands = append(f.commands, payload.Command)
				f.mu.Unlock()
				_ = req.Reply(true, nil)
				_, _ = ch.Write([]byte(f.answer(payload.Command)))
				// Exit status 0 is the lie: koko never ran anything.
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				return
			}
		}()
	}
}

func (f *execSSH) addr() string { return f.ln.Addr().String() }

func (f *execSSH) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...)
}

// backendTo wires a tokenBackend to the fake server, with nothing else
// between them.
func backendTo(t *testing.T, f *execSSH) *tokenBackend {
	t.Helper()
	client, err := sshx.Dial(context.Background(), f.addr(), clientConfig(), sshx.DialOptions{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &tokenBackend{
		asset: "mac-mini",
		cfg:   Config{Memory: NewBackendMemory(time.Minute)},
		conn: &pooledConn{
			client: client,
			gate:   syncx.NewGate(1),
			done:   make(chan struct{}),
		},
	}
}

// The measured false success: exit 0 + koko's refusal must become a
// not_sent failure that names the asset.
func TestAnAssetConnectFailureIsNotASuccess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer string
	}{
		// A proxied asset: koko wraps the handshake error.
		{"wrapped handshake", "new ssh client failed: unable to authenticate"},
		// A direct asset: koko returns the raw dial error (measured on a
		// Gateway asset on a live bastion, 2026-12-05).
		{"raw dial", "dial tcp 10.10.10.249:22: connect: connection refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExecSSH(t, func(string) string { return tc.answer })
			tb := backendTo(t, f)

			out, code, _, err := tb.Exec("id -un", 5*time.Second)
			if err == nil {
				t.Fatalf("the failure came back as success: out=%q code=%d", out, code)
			}
			if code != -1 {
				t.Errorf("code = %d, want -1 (no command ran)", code)
			}
			if !errors.Is(err, ErrAssetUnreachable) {
				t.Errorf("error %v is not ErrAssetUnreachable", err)
			}
			if got := reg.DeliveryOf(err); got != jms.Delivery_not_sent {
				t.Errorf("delivery = %v, want not_sent (the command never reached the machine)", got)
			}
			if !strings.Contains(err.Error(), tc.answer) {
				t.Errorf("the answer lost the bastion's text: %v", err)
			}
			// The probe is the SECOND command; the original one came first.
			if seen := f.seen(); len(seen) != 2 || seen[0] != "id -un" || seen[1] != assetProbeCommand {
				t.Errorf("commands sent = %q, want the command then the probe", seen)
			}
		})
	}
}

// A command whose own output is exactly koko's sentence (a grep over a koko
// log, say) is NOT a failure once the asset answers the probe. Refusing it
// would turn a legitimate answer into an accusation about the asset.
func TestTheProbeTellsACommandsOwnOutputFromAConnectFailure(t *testing.T) {
	f := newExecSSH(t, func(command string) string {
		if command == assetProbeCommand {
			return assetProbeMarker + "\n"
		}
		return "new ssh client failed: unable to authenticate"
	})
	tb := backendTo(t, f)

	out, code, _, err := tb.Exec("grep -h 'new ssh client failed' /var/log/koko.log", 5*time.Second)
	if err != nil {
		t.Fatalf("a healthy asset's own output was refused: %v", err)
	}
	if code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	if out != "new ssh client failed: unable to authenticate" {
		t.Errorf("out = %q, want the command's own answer", out)
	}
}

// The single-line shape is what keeps ordinary command output out of the
// probe path.
func TestOnlyASingleFailureLineIsSuspect(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  string
		want bool
	}{
		{"koko's one line", "new ssh client failed: unable to authenticate", true},
		{"trailing newline", "new ssh client failed: unable to authenticate\n", true},
		{"a direct dial error", "dial tcp 10.10.10.249:22: connect: connection refused", true},
		{"a log line among others", "line one\nnew ssh client failed: unable to authenticate\nline two", false},
		{"empty", "", false},
		{"a normal hostname", "node-031", false},
		{"an unrelated failure", "permission denied", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := looksLikeAssetConnectFailure(tc.out); got != tc.want {
				t.Errorf("looksLikeAssetConnectFailure(%q) = %v, want %v", tc.out, got, tc.want)
			}
		})
	}
}
