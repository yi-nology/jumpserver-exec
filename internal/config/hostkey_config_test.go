package config

import (
	"strings"
	"testing"
)

func TestKokoHostKeySettingsAreReadFromTheEnvironment(t *testing.T) {
	t.Setenv("JMS_KOKO_KNOWN_HOSTS", "~/.ssh/known_hosts_koko")
	t.Setenv("JMS_KOKO_HOST_KEY", " SHA256:abc ")
	t.Setenv("JMS_KOKO_INSECURE_HOST_KEY", "false")
	cfg := load(t)
	if !strings.HasSuffix(cfg.Koko.KnownHostsPath, "/.ssh/known_hosts_koko") {
		t.Errorf("KnownHostsPath = %q, want the ~ expanded path", cfg.Koko.KnownHostsPath)
	}
	if cfg.Koko.HostKeyFingerprint != "SHA256:abc" {
		t.Errorf("HostKeyFingerprint = %q, want it trimmed", cfg.Koko.HostKeyFingerprint)
	}
	if cfg.Koko.InsecureHostKey {
		t.Error("InsecureHostKey = true, want false by default")
	}
	t.Setenv("JMS_KOKO_INSECURE_HOST_KEY", "true")
	if !load(t).Koko.InsecureHostKey {
		t.Error("InsecureHostKey = false, want true when explicitly opted in")
	}
}
