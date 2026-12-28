package koko

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/jumpserver-kit/pkg/jmsapi"
)

// #56: control characters in the asset/account must never reach the PTY, and
// an empty asset must never let the TUI connect to the first asset in its list.
func TestOpenTUIRefusesEmptyAndControlCharSelectors(t *testing.T) {
	for _, asset := range []string{"", "   ", "web1\rbad", "web1\nbad", "web1\x00", "web1\x1b"} {
		if _, err := OpenTUI(context.Background(), Config{Host: "bastion", Port: 2222, User: "ai"}, asset, "", time.Second); err == nil {
			t.Errorf("OpenTUI accepted unsafe asset %q", asset)
		}
	}
	if _, err := OpenTUI(context.Background(), Config{Host: "bastion", Port: 2222, User: "ai"}, "web1", "ops\r", time.Second); err == nil {
		t.Error("OpenTUI accepted a control character in the account")
	}
}

// #58: the TUI capture path is random (not epoch+pid) and tee runs under umask
// 077 so command output is not world-readable.
func TestNewCapturePathIsUnpredictable(t *testing.T) {
	a, err := newCapturePath()
	if err != nil {
		t.Fatalf("newCapturePath: %v", err)
	}
	b, err := newCapturePath()
	if err != nil {
		t.Fatalf("newCapturePath: %v", err)
	}
	for _, p := range []string{a, b} {
		if !strings.HasPrefix(p, "/tmp/.jmsx-out-") {
			t.Errorf("capture path %q is not under /tmp/.jmsx-out-", p)
		}
		suffix := strings.TrimPrefix(p, "/tmp/.jmsx-out-")
		if len(suffix) != 32 {
			t.Errorf("capture suffix %q is not 128 bits of hex", suffix)
		}
		for _, r := range suffix {
			if !strings.ContainsRune("0123456789abcdef", r) {
				t.Errorf("capture suffix %q is not hex", suffix)
			}
		}
	}
	if a == b {
		t.Fatalf("two capture paths collided: %q", a)
	}
}

// #57: PutDir and GetDir must validate the remote path like the other
// transfer tools do.
func TestPutDirAndGetDirValidateRemotePath(t *testing.T) {
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "a.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/tmp/../etc/target", "rel/../../etc", "/tmp/x\nrm -rf /"} {
		s := &Session{backend: &fakeBackend{}, asset: "host"}
		if _, err := s.PutDir(local, bad, time.Second); err == nil {
			t.Errorf("PutDir accepted unsafe remoteDir %q", bad)
		}
		s = &Session{backend: &fakeBackend{}, asset: "host"}
		if _, err := s.GetDir(bad, filepath.Join(local, "out"), time.Second); err == nil {
			t.Errorf("GetDir accepted unsafe remoteDir %q", bad)
		}
	}
}

// dirCmdBackend records Exec commands and answers the probes PutDir makes.
type dirCmdBackend struct {
	fakeBackend
	cmds []string
}

func (b *dirCmdBackend) CanCarryBytes() bool { return true }

func (b *dirCmdBackend) Exec(command string, timeout time.Duration) (string, int, bool, error) {
	b.cmds = append(b.cmds, command)
	switch {
	case strings.Contains(command, "command -v tar"):
		return "", 0, false, nil
	case strings.Contains(command, "mkdir -p"):
		return "", 0, false, nil
	case strings.Contains(command, "command -v sha256sum"):
		return "", 0, false, nil
	case strings.Contains(command, "ls -1t"):
		return "rel_dir/.jmsx-manifest-123\n", 0, false, nil
	default:
		return "", 0, false, nil
	}
}

func (b *dirCmdBackend) RunInput(command string, stdin io.Reader, timeout time.Duration) (int, error) {
	b.cmds = append(b.cmds, command)
	if _, err := io.Copy(io.Discard, stdin); err != nil {
		return -1, err
	}
	return 0, nil
}

// #57: with a relative remoteDir, the manifest verification cd's into the dir
// and must name the manifest by its basename; the old code passed the full
// "rel_dir/.jmsx-manifest-*" after cd and sha256sum always failed.
func TestPutDirRelativeRemoteDirVerifiesBaseManifest(t *testing.T) {
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "app.conf"), []byte("listen :80"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &dirCmdBackend{}
	s := &Session{backend: b, asset: "host"}
	res, err := s.PutDir(local, "rel_dir", 5*time.Second)
	if err != nil {
		t.Fatalf("PutDir(relative): %v", err)
	}
	if !res.Verified {
		t.Fatalf("PutDir did not verify the relative upload: %+v", res)
	}
	var checkCmd string
	for _, c := range b.cmds {
		if strings.Contains(c, "sha256sum -c") {
			checkCmd = c
		}
	}
	if checkCmd == "" {
		t.Fatalf("no verification command ran; cmds=%v", b.cmds)
	}
	if !strings.Contains(checkCmd, "cd 'rel_dir'") {
		t.Errorf("verification does not cd into the relative dir: %s", checkCmd)
	}
	if !strings.Contains(checkCmd, "sha256sum -c '.jmsx-manifest-123'") {
		t.Errorf("verification does not use the manifest basename after cd: %s", checkCmd)
	}
	if strings.Contains(checkCmd, "rel_dir/.jmsx-manifest-123") {
		t.Errorf("verification still double-prefixes the relative dir: %s", checkCmd)
	}
}

// #63: an explicitly named account that is disabled (is_active=false) must be
// refused, on both the token picker and the TUI pre-flight.
func TestDisabledAccountIsRefusedEvenWhenNamed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "id-1") && !strings.HasSuffix(r.URL.Path, "/assets/") {
			_, _ = io.WriteString(w, `{"id":"id-1","name":"web1","accounts":[{"id":"a1","name":"opsuser","username":"opsuser","is_active":false,"privileged":false}]}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"count": 1,
			"results": []map[string]any{{
				"id": "id-1", "name": "web1", "address": "10.0.0.1",
				"platform": map[string]any{"name": "Linux"},
			}},
		})
	}))
	defer srv.Close()
	c := jmsapi.New(jmsapi.Options{BaseURL: srv.URL, Token: "t", HTTPClient: srv.Client()})

	if _, err := pickAccount(context.Background(), Config{API: c}, "id-1", "opsuser"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("pickAccount accepted a disabled named account: %v", err)
	}
	if err := checkAssetUsable(context.Background(), Config{API: c}, "web1", "opsuser"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("checkAssetUsable accepted a disabled named account: %v", err)
	}
}
