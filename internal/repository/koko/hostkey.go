package koko

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeyCallback builds the SSH host-key verifier for koko connections.
//
// The default is REFUSE. Without a configured pin or known_hosts file the
// handshake must not accept whatever key the peer presents: an on-path
// attacker could impersonate koko and capture the one-shot connection token
// or read/alter the commands and file bytes (#66).
//
// The explicit settings, in precedence order:
//
//   - KnownHostsPath (JMS_KOKO_KNOWN_HOSTS): an OpenSSH known_hosts file,
//     checked with x/crypto/ssh/knownhosts;
//   - HostKeyFingerprint (JMS_KOKO_HOST_KEY): one pinned SHA256 fingerprint
//     (ssh.FingerprintSHA256, with or without the "SHA256:" prefix);
//   - InsecureHostKey (JMS_KOKO_INSECURE_HOST_KEY): explicit opt-in that
//     skips verification, for a test/lab bastion where pinning is not set up.
func hostKeyCallback(cfg Config) (ssh.HostKeyCallback, error) {
	if path := strings.TrimSpace(cfg.KnownHostsPath); path != "" {
		cb, err := knownhosts.New(path)
		if err != nil {
			return nil, fmt.Errorf("read JMS_KOKO_KNOWN_HOSTS %q: %w", path, err)
		}
		return cb, nil
	}
	if fp := strings.TrimSpace(cfg.HostKeyFingerprint); fp != "" {
		return fixedFingerprintCallback(fp), nil
	}
	if cfg.InsecureHostKey {
		return ssh.InsecureIgnoreHostKey(), nil
	}
	return nil, errors.New("koko host key verification is not configured: set JMS_KOKO_HOST_KEY " +
		"(the SHA256 fingerprint from `ssh-keygen -lf`) or JMS_KOKO_KNOWN_HOSTS; " +
		"to skip verification explicitly set JMS_KOKO_INSECURE_HOST_KEY=1")
}

// fixedFingerprintCallback pins one host key by its SHA256 fingerprint.
func fixedFingerprintCallback(want string) ssh.HostKeyCallback {
	want = strings.TrimSpace(want)
	if !strings.HasPrefix(want, "SHA256:") {
		want = "SHA256:" + want
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		got := ssh.FingerprintSHA256(key)
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			return fmt.Errorf("koko host key fingerprint mismatch for %s (%s): got %s, want %s",
				hostname, remote, got, want)
		}
		return nil
	}
}
