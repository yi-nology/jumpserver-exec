package koko

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func testHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return signer.PublicKey()
}

// Unconfigured host-key verification must REFUSE, not silently trust
// whatever key the peer presents.
func TestHostKeyVerificationRefusesUnconfigured(t *testing.T) {
	_, err := hostKeyCallback(Config{})
	if err == nil {
		t.Fatal("an unconfigured koko connection accepted any host key")
	}
	if !strings.Contains(err.Error(), "JMS_KOKO_HOST_KEY") || !strings.Contains(err.Error(), "JMS_KOKO_KNOWN_HOSTS") {
		t.Fatalf("error %q should name JMS_KOKO_HOST_KEY / JMS_KOKO_KNOWN_HOSTS", err)
	}
}

func TestHostKeyFingerprintPin(t *testing.T) {
	key := testHostKey(t)
	other := testHostKey(t)
	fp := ssh.FingerprintSHA256(key)
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	for _, configured := range []string{fp, strings.TrimPrefix(fp, "SHA256:")} {
		cb, err := hostKeyCallback(Config{HostKeyFingerprint: configured})
		if err != nil {
			t.Fatalf("hostKeyCallback(%q): %v", configured, err)
		}
		if err := cb("koko:2222", remote, key); err != nil {
			t.Errorf("matching fingerprint %q rejected: %v", configured, err)
		}
		if err := cb("koko:2222", remote, other); err == nil {
			t.Errorf("mismatched key accepted for fingerprint %q", configured)
		}
	}
}

func TestHostKeyKnownHostsFile(t *testing.T) {
	key := testHostKey(t)
	other := testHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("127.0.0.1:2222")}, key) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	cb, err := hostKeyCallback(Config{KnownHostsPath: path})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	if err := cb("127.0.0.1:2222", remote, key); err != nil {
		t.Errorf("known host rejected: %v", err)
	}
	if err := cb("127.0.0.1:2222", remote, other); err == nil {
		t.Error("unknown host key accepted by the known_hosts callback")
	}
}

func TestHostKeyInsecureOptIn(t *testing.T) {
	key := testHostKey(t)
	cb, err := hostKeyCallback(Config{InsecureHostKey: true})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	if err := cb("koko:2222", &net.TCPAddr{}, key); err != nil {
		t.Errorf("explicit insecure opt-in rejected the key: %v", err)
	}
}

// dialKoko must route through the configured host-key callback.
func TestDialKokoUsesTheHostKeyCallback(t *testing.T) {
	f := newFakeSSH(t)
	host, portStr, err := net.SplitHostPort(f.addr())
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	cfg := Config{Host: host, Port: port, HostKeyFingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	_, err = dialKoko(context.Background(), cfg, connectionToken{ID: "id", Value: "value"}, 3*time.Second)
	if err == nil {
		t.Fatal("dialKoko connected despite a mismatched host key fingerprint")
	}
	if !strings.Contains(err.Error(), "fingerprint mismatch") && !strings.Contains(err.Error(), "host key") {
		t.Fatalf("dialKoko error %q does not show the host key verification failure", err)
	}
}
