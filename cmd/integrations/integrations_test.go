package integrations

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/pkg/cli"

	"github.com/yi-nology/jumpserver-kit/pkg/arch"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	r, err := arch.RepoRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAllIntegrationJSONSnippetsParse(t *testing.T) {
	root := filepath.Join(repoRoot(t), "integrations")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunInstallDryRunAndWrite(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "fake-bin")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 0.0.0-test\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(tmp, "mcp.json")
	manifest := filepath.Join(repoRoot(t), "integrations", "server.json")
	baseArgs := []string{"install", "--manifest", manifest, "--client", "minimax",
		"--config", cfg, "--url", "https://jms.example.com", "--binary", bin}

	t.Setenv("JUMPSERVER_EXEC_TOKEN", "dry-run-token")
	t.Setenv("JUMPSERVER_TOKEN", "dry-run-token")
	var out, errBuf bytes.Buffer
	if code := Run(t.Context(), baseArgs, &out, &errBuf); code != cli.ExitOK {
		t.Fatalf("dry-run exit=%d stderr=%s", code, errBuf.String())
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatal("dry-run created the config file")
	}
	if strings.Contains(out.String(), "dry-run-token") {
		t.Fatal("dry-run output leaked the token")
	}

	t.Setenv("JUMPSERVER_EXEC_TOKEN", "write-token")
	t.Setenv("JUMPSERVER_TOKEN", "write-token")
	out.Reset()
	errBuf.Reset()
	if code := Run(t.Context(), append(baseArgs, "--write"), &out, &errBuf); code != cli.ExitOK {
		t.Fatalf("write exit=%d stderr=%s", code, errBuf.String())
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	servers := doc["mcpServers"].(map[string]any)
	if len(servers) != 1 {
		t.Fatalf("unexpected mcpServers: %v", servers)
	}
}

func TestRunUsageErrors(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run(t.Context(), nil, &out, &errBuf); code != cli.ExitUsage {
		t.Fatalf("empty args exit = %d, want 2", code)
	}
	if code := Run(t.Context(), []string{"bogus"}, &out, &errBuf); code != cli.ExitUsage {
		t.Fatalf("unknown subcommand exit = %d, want 2", code)
	}
}
