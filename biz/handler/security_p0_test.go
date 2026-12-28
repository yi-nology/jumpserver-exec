package handler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yi-nology/jumpserver-exec/internal/config"
	"github.com/yi-nology/jumpserver-exec/internal/service/policy"
	"github.com/yi-nology/jumpserver-kit/pkg/reg"
	"github.com/yi-nology/jumpserver-kit/pkg/testsupport"
)

// #53: background output paths must stay inside the jmsx-managed /tmp prefix.
// cleanup=true derives rm -f targets from the path, so an arbitrary path such
// as /etc/crontab would let a poll delete any file on the asset.
func TestBgToolsRefuseNonManagedPaths(t *testing.T) {
	cs := testsupport.NewSession(t, "p0-bg-path", reg.Options{Policy: policy.Table},
		func(r *reg.Registry) { RegisterTransferTools(r, config.Config{}, nil) })

	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"bg_check cleanup", "jmsx_bg_check", map[string]any{"asset": "web1", "path": "/etc/crontab", "cleanup": true, "confirm": true}},
		{"bg_check traversal", "jmsx_bg_check", map[string]any{"asset": "web1", "path": "/tmp/jmsx-bg-x/../../etc/crontab", "cleanup": true, "confirm": true}},
		{"bg_start redirect", "jmsx_bg_start", map[string]any{"asset": "web1", "command": "id", "path": "/etc/crontab"}},
		{"bg_cancel", "jmsx_bg_cancel", map[string]any{"asset": "web1", "path": "/home/victim/.ssh/authorized_keys", "confirm": true}},
		{"newline", "jmsx_bg_check", map[string]any{"asset": "web1", "path": "/tmp/jmsx-bg-1.log\nrm -rf /"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			txt := testsupport.ToolText(t, res)
			if !res.IsError || !strings.Contains(txt, "jmsx-managed") {
				t.Fatalf("%s accepted a non-managed path (or failed later instead of at the path check): isError=%v %s",
					tc.tool, res.IsError, txt)
			}
		})
	}
}

func TestValidateBgPathAcceptsTheDefaultShape(t *testing.T) {
	for _, p := range []string{"/tmp/jmsx-bg-1700000000000000000.log", "/tmp/jmsx-bg-1.log"} {
		got, err := validateBgPath(p)
		if err != nil || got != p {
			t.Errorf("validateBgPath(%q) = %q, %v; want it accepted unchanged", p, got, err)
		}
	}
	for _, p := range []string{"", "/etc/passwd", "/tmp/jmsx-bg-x/../../etc/passwd", "/tmp/other", "/tmp/jmsx-bg-a\nb", "/tmp/jmsx-bg-.."} {
		if _, err := validateBgPath(p); err == nil {
			t.Errorf("validateBgPath(%q) accepted an unsafe path", p)
		}
	}
}

// #54: a .pid written as 0/00 makes kill -TERM "-0" signal the current
// process group (the SSH shell itself). The cancel line must reject zero and
// one along with non-numeric pids, and must answer NOMARK without signalling
// its own group.
func TestBgCancelCommandRejectsZeroPidWithoutSignalling(t *testing.T) {
	line := bgCancelCommand("/tmp/jmsx-bg-1.log")
	if !strings.Contains(line, "case $pid in ''|*[!0-9]*|0*|1)") {
		t.Fatalf("cancel line does not reject 0*/1 pids: %s", line)
	}
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX sh")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	for _, pid := range []string{"0", "00", "1", ""} {
		t.Run("pid="+pid, func(t *testing.T) {
			dir := t.TempDir()
			job := filepath.Join(dir, "job.log")
			if err := os.WriteFile(job+".pid", []byte(pid), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, sh, "-c", bgCancelCommand(job))
			// Own process group so a buggy kill -TERM -0 can only kill the
			// child, never the test runner's group.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("cancel script was killed or failed for pid %q (the kill -TERM -%s bug): %v\n%s", pid, pid, err, out)
			}
			if !strings.Contains(string(out), "NOMARK") || strings.Contains(string(out), "CANCELLED") {
				t.Fatalf("pid %q answered %q, want NOMARK", pid, out)
			}
		})
	}
}

// #55: get_file/get_dir writing to local_path must require confirm=true, and
// read-only mode must refuse the local write outright.
func TestGetFileLocalPathRequiresConfirmAndRefusesReadOnly(t *testing.T) {
	local := filepath.Join(t.TempDir(), "never-written")
	args := map[string]any{
		"asset": "web1", "remote_path": "/tmp/x", "local_path": local,
	}
	call := func(cfg config.Config, extra map[string]any) (*mcp.CallToolResult, string) {
		cs := testsupport.NewSession(t, "p0-getfile", reg.Options{Policy: policy.Table},
			func(r *reg.Registry) { RegisterTransferTools(r, cfg, nil) })
		a := map[string]any{}
		for k, v := range args {
			a[k] = v
		}
		for k, v := range extra {
			a[k] = v
		}
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "jmsx_get_file", Arguments: a})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		return res, testsupport.ToolText(t, res)
	}

	res, txt := call(config.Config{}, nil)
	if !res.IsError || !strings.Contains(txt, "confirm=true") {
		t.Fatalf("get_file with local_path and no confirm did not refuse: isError=%v %s", res.IsError, txt)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("the local file was written without confirmation: %v", err)
	}
	res, txt = call(config.Config{ReadOnly: true}, map[string]any{"confirm": true})
	if !res.IsError || !strings.Contains(strings.ToLower(txt), "read-only") {
		t.Fatalf("read-only mode allowed get_file local_path with confirm=true: isError=%v %s", res.IsError, txt)
	}
	// Without local_path a read-only get_file still reaches the session layer
	// (it fails there because no bastion is configured, not on a local gate).
	res, txt = call(config.Config{ReadOnly: true}, map[string]any{"local_path": ""})
	if !res.IsError || !strings.Contains(txt, "every session backend failed") {
		t.Fatalf("read-only get_file without local_path was refused locally: isError=%v %s", res.IsError, txt)
	}
}

func TestGetDirLocalPathRequiresConfirmAndRefusesReadOnly(t *testing.T) {
	local := filepath.Join(t.TempDir(), "never-created")
	base := map[string]any{"asset": "web1", "remote_path": "/tmp/x", "local_path": local}
	call := func(cfg config.Config, extra map[string]any) (*mcp.CallToolResult, string) {
		cs := testsupport.NewSession(t, "p0-getdir", reg.Options{Policy: policy.Table},
			func(r *reg.Registry) { RegisterTransferTools(r, cfg, nil) })
		a := map[string]any{}
		for k, v := range base {
			a[k] = v
		}
		for k, v := range extra {
			a[k] = v
		}
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "jmsx_get_dir", Arguments: a})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		return res, testsupport.ToolText(t, res)
	}
	res, txt := call(config.Config{}, nil)
	if !res.IsError || !strings.Contains(txt, "confirm=true") {
		t.Fatalf("get_dir with local_path and no confirm did not refuse: isError=%v %s", res.IsError, txt)
	}
	res, txt = call(config.Config{ReadOnly: true}, map[string]any{"confirm": true})
	if !res.IsError || !strings.Contains(strings.ToLower(txt), "read-only") {
		t.Fatalf("read-only mode allowed get_dir local_path: isError=%v %s", res.IsError, txt)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("the local directory was created: %v", err)
	}
}
