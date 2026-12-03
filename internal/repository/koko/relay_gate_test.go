package koko

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A deployment without REST credentials has cfg.API == nil. Relay used to
// call resolveAsset, which falls back to cfg.API.ResolveAsset, and panicked
// with a nil-pointer dereference before it could say the honest thing: this
// backend cannot relay. The gate must fire before any session is opened.
func TestRelayRefusesWithoutAPIClient(t *testing.T) {
	_, err := Relay(context.Background(), Config{}, "a", "/x", "b", "/y", "", "", time.Second)
	if err == nil {
		t.Fatal("Relay without an API client returned no error")
	}
	if !errors.Is(err, ErrTokenUnavailable) {
		t.Fatalf("Relay error is not ErrTokenUnavailable: %v", err)
	}
	if !strings.Contains(err.Error(), "connection-token") {
		t.Fatalf("Relay error does not name the missing backend: %v", err)
	}
}

func TestRelayDirRefusesWithoutAPIClient(t *testing.T) {
	_, err := RelayDir(context.Background(), Config{}, "a", "/x", "b", "/y", "", "", time.Second)
	if err == nil {
		t.Fatal("RelayDir without an API client returned no error")
	}
	if !errors.Is(err, ErrTokenUnavailable) {
		t.Fatalf("RelayDir error is not ErrTokenUnavailable: %v", err)
	}
	if !strings.Contains(err.Error(), "connection-token") {
		t.Fatalf("RelayDir error does not name the missing backend: %v", err)
	}
}

// resolveAsset is the shared door: a future caller must hit a typed error,
// not a nil dereference, when there is no REST client to resolve with.
func TestResolveAssetWithoutAPIClientDoesNotPanic(t *testing.T) {
	_, err := resolveAsset(context.Background(), Config{}, "node-071")
	if !errors.Is(err, ErrTokenUnavailable) {
		t.Fatalf("resolveAsset error = %v, want ErrTokenUnavailable", err)
	}
}
