package handler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yi-nology/jumpserver-exec/internal/config"
	"github.com/yi-nology/jumpserver-exec/internal/service/policy"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/testsupport"
)

// #56: every session-opening tool must reject an empty asset (in TUI-only
// mode it used to type an empty search and connect to the first asset) and
// control characters that would inject keystrokes into the koko terminal.
func TestSessionToolsRejectEmptyAndControlCharAssets(t *testing.T) {
	tmp := t.TempDir()
	cs := testsupport.NewSession(t, "p1-asset-input", reg.Options{Policy: policy.Table},
		func(r *reg.Registry) {
			RegisterExecTools(r, config.Config{}, nil)
			RegisterTransferTools(r, config.Config{}, nil)
		})
	call := func(tool string, args map[string]any) (bool, string) {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: call: %v", tool, err)
		}
		return res.IsError, testsupport.ToolText(t, res)
	}

	emptyCases := []struct {
		tool string
		args map[string]any
	}{
		{"jmsx_run", map[string]any{"asset": "", "commands": []string{"hostname"}}},
		{"jmsx_bg_start", map[string]any{"asset": "  ", "command": "id"}},
		{"jmsx_bg_check", map[string]any{"asset": "", "path": "/tmp/jmsx-bg-1.log"}},
		{"jmsx_bg_cancel", map[string]any{"asset": "", "path": "/tmp/jmsx-bg-1.log", "confirm": true}},
		{"jmsx_collect", map[string]any{"asset": "", "checks": []map[string]any{{"name": "h", "command": "hostname"}}}},
		{"jmsx_put_file", map[string]any{"asset": "", "remote_path": "/tmp/x", "content": "x", "confirm": true}},
		{"jmsx_put_dir", map[string]any{"asset": "", "local_path": tmp, "remote_path": "/tmp/x", "confirm": true}},
		{"jmsx_get_file", map[string]any{"asset": "", "remote_path": "/tmp/x"}},
		{"jmsx_get_dir", map[string]any{"asset": "", "remote_path": "/remote", "local_path": filepath.Join(tmp, "out")}},
		{"jmsx_relay_dir", map[string]any{"source": "", "source_path": "/a", "destination": "web2", "destination_path": "/b", "confirm": true}},
		{"jmsx_session_cost", map[string]any{"asset": ""}},
	}
	for _, tc := range emptyCases {
		t.Run(tc.tool+"/empty", func(t *testing.T) {
			isErr, txt := call(tc.tool, tc.args)
			if !isErr || !strings.Contains(txt, "asset is required") {
				t.Fatalf("%s accepted an empty asset: isError=%v %s", tc.tool, isErr, txt)
			}
			if strings.Contains(txt, "every session backend failed") {
				t.Fatalf("%s reached the session layer with an empty asset: %s", tc.tool, txt)
			}
		})
	}

	ctrlCases := []struct {
		tool string
		args map[string]any
	}{
		{"jmsx_exec", map[string]any{"asset": "web1\rid", "command": "hostname"}},
		{"jmsx_run", map[string]any{"asset": "web1\nid", "commands": []string{"hostname"}}},
		{"jmsx_bg_start", map[string]any{"asset": "web1\x1b", "command": "id"}},
		{"jmsx_get_file", map[string]any{"asset": "web1\r", "remote_path": "/tmp/x"}},
		{"jmsx_relay", map[string]any{"source": "web1\r", "source_path": "/a", "destination": "web2", "destination_path": "/b", "confirm": true}},
		{"jmsx_relay_dir", map[string]any{"source": "web1", "source_path": "/a", "destination": "web2\r", "destination_path": "/b", "confirm": true}},
		{"jmsx_exec_multi", map[string]any{"assets": []string{"web1\x00"}, "command": "id"}},
		{"jmsx_collect_multi", map[string]any{"assets": []string{"web1\n"}, "checks": []map[string]any{{"name": "h", "command": "hostname"}}}},
		{"jmsx_run", map[string]any{"asset": "web1", "account": "ops\r", "commands": []string{"hostname"}}},
	}
	for _, tc := range ctrlCases {
		t.Run(tc.tool+"/control", func(t *testing.T) {
			isErr, txt := call(tc.tool, tc.args)
			if !isErr || !strings.Contains(txt, "control characters") {
				t.Fatalf("%s accepted control characters: isError=%v %s", tc.tool, isErr, txt)
			}
		})
	}
}

// #61: put_file must validate mode / local_path / base64 BEFORE opening a
// session; the old order overwrote the remote file and only then rejected a
// malformed mode.
func TestPutFileValidatesAllArgumentsBeforeOpeningASession(t *testing.T) {
	tmp := t.TempDir()
	cs := testsupport.NewSession(t, "p1-putfile-order", reg.Options{Policy: policy.Table},
		func(r *reg.Registry) {
			RegisterExecTools(r, config.Config{}, nil)
			RegisterTransferTools(r, config.Config{}, nil)
		})
	call := func(args map[string]any) (bool, string) {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "jmsx_put_file", Arguments: args})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		return res.IsError, testsupport.ToolText(t, res)
	}
	isErr, txt := call(map[string]any{
		"asset": "web1", "remote_path": "/etc/app.conf", "content": "new",
		"mode": "0755; id", "confirm": true,
	})
	if !isErr || !strings.Contains(txt, "mode must be 3-4 octal digits") {
		t.Fatalf("bad mode was not rejected before the session: isError=%v %s", isErr, txt)
	}
	if strings.Contains(txt, "session backend") {
		t.Fatalf("bad mode reached the session layer: %s", txt)
	}

	missing := filepath.Join(tmp, "does-not-exist")
	isErr, txt = call(map[string]any{
		"asset": "web1", "remote_path": "/tmp/x", "local_path": missing, "confirm": true,
	})
	if !isErr || strings.Contains(txt, "session backend") {
		t.Fatalf("missing local_path reached the session layer: isError=%v %s", isErr, txt)
	}
	if _, statErr := os.Stat(missing); statErr == nil {
		t.Fatal("unexpected file appeared")
	}

	isErr, txt = call(map[string]any{
		"asset": "web1", "remote_path": "/tmp/x", "content_base64": "!!!not-base64!!!", "confirm": true,
	})
	if !isErr || !strings.Contains(txt, "not valid base64") {
		t.Fatalf("bad base64 was not rejected before the session: isError=%v %s", isErr, txt)
	}
}
