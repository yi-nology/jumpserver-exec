//go:build !windows

package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/oekit/pkg/cli"

	kitint "github.com/yi-nology/jumpserver-kit/pkg/integrations"
)

// 子命令层的测试：旗标 → 调用共用实现 → 退出码与输出流。
// 共用实现的逻辑由 kit 的 pkg/integrations 自己的测试盯着；这里只验这层壳。
// 假的服务二进制是 shell 脚本。

const rpcAnswer = `{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}`

type sandbox struct {
	dir    string
	root   string // 名字故意不叫 <二进制名>-runtime：别按目录名撞上真机上的连接文件
	config string
	name   string // 本进程的二进制名：发布出去的文件叫这个
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	dir := t.TempDir()
	sb := &sandbox{dir: dir, root: filepath.Join(dir, "rt-test"), config: filepath.Join(dir, "mcp.json")}
	sb.name = binaryName()
	return sb
}

func (sb *sandbox) writeConfig(t *testing.T, servers map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sb.config, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (sb *sandbox) stamp(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(sb.root, name, sb.name)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fake 写一个假的服务二进制并返回它的路径（给 --from）。
func (sb *sandbox) fake(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(sb.dir, "fake-binary")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const answering = "#!/bin/sh\necho '" + rpcAnswer + "'\nsleep 5\n"

// run 跑一次子命令；--root / --mcp-config 永远指着沙箱（不碰真机上的任何东西）。
func (sb *sandbox) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	if len(args) == 0 {
		var stdout, stderr bytes.Buffer
		code := Run(context.TODO(), nil, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	full := append([]string{args[0], "--root", sb.root, "--mcp-config", sb.config}, args[1:]...)
	var stdout, stderr bytes.Buffer
	code := Run(context.TODO(), full, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestNoSubcommandAndUnknownSubcommandAreUsageErrors(t *testing.T) {
	sb := newSandbox(t)
	if code, _, err := sb.run(t); code != cli.ExitUsage || !strings.Contains(err, "用法") {
		t.Fatalf("no subcommand: code %d, stderr %q", code, err)
	}
	if code, _, err := sb.run(t, "teleport"); code != cli.ExitUsage || !strings.Contains(err, "未知 runtime 子命令") {
		t.Fatalf("unknown subcommand: code %d, stderr %q", code, err)
	}
	if code, out, _ := sb.run(t, "--help"); code != cli.ExitOK || !strings.Contains(out, "publish") {
		t.Fatalf("help: code %d, stdout %q", code, out)
	}
}

func TestPublishPutsOnlyJSONOnStdoutAndTheProgressOnStderr(t *testing.T) {
	sb := newSandbox(t)
	code, stdout, stderr := sb.run(t, "publish", "--from", sb.fake(t, answering), "--json")
	if code != cli.ExitOK {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
	var res kitint.PublishResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not one JSON document (%v):\n%s", err, stdout)
	}
	if !res.OK || !res.Launch.Answered || !res.CurrentPointed || res.ConnectionPath != res.Current {
		t.Fatalf("%+v", res)
	}
	if res.Binary != filepath.Join(sb.root, res.Stamp, sb.name) || res.Pruned == nil {
		t.Fatalf("%+v; the published binary sits under <root>/<stamp>/<binary>, pruned is a list", res)
	}
	for _, want := range []string{"OK   ", "mcp update", "连接文件指向这个"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stdout, "mcp update") {
		t.Fatalf("stdout must carry only the JSON document:\n%s", stdout)
	}
}

func TestPublishFailedLaunchExitsOneAndNeverRepoints(t *testing.T) {
	sb := newSandbox(t)
	sb.writeConfig(t, map[string]any{"jms-exec": map[string]any{"command": sb.stamp(t, "20260101-000001")}})
	before, _ := os.ReadFile(sb.config)
	code, stdout, stderr := sb.run(t, "publish", "--from", sb.fake(t, "#!/bin/sh\nexit 7\n"),
		"--repoint", sb.config, "--server", "jms-exec", "--json")
	if code != cli.ExitError {
		t.Fatalf("code %d; a binary that did not start is exit 1\n%s", code, stderr)
	}
	for _, want := range []string{"FAIL ", "别把连接文件指向它"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "mcp update") {
		t.Fatalf("a failed launch must not teach anyone to wire it:\n%s", stderr)
	}
	var res kitint.PublishResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if res.OK || res.ConnectionPath != "" || res.Repoint != nil {
		t.Fatalf("%+v; a failed launch has no connection path and no migration", res)
	}
	if after, _ := os.ReadFile(sb.config); !bytes.Equal(before, after) {
		t.Fatal("the config was rewritten although the binary did not start")
	}
	if _, err := os.Lstat(filepath.Join(sb.root, "current")); !os.IsNotExist(err) {
		t.Fatal("current was created after a failed launch")
	}
}

func TestPublishRepointsFollowersAndLeavesPinnedEntries(t *testing.T) {
	sb := newSandbox(t)
	old, pinned := sb.stamp(t, "20260101-000001"), sb.stamp(t, "20251231-000000")
	sb.writeConfig(t, map[string]any{
		"jms-exec":        map[string]any{"command": old, "env": map[string]any{"JUMPSERVER_TOKEN": "a-secret-worth-keeping"}},
		"jms-exec-1060":   map[string]any{"command": old}, // 第二台堡垒机：同一个二进制、同一版
		"jms-exec-canary": map[string]any{"command": pinned},
	})
	code, stdout, stderr := sb.run(t, "publish", "--from", sb.fake(t, answering),
		"--repoint", sb.config, "--server", "jms-exec", "--json")
	if code != cli.ExitOK {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
	var res kitint.PublishResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	// 连接文件里带着凭据；机读的结论会被人抄进日志、贴进对话 ⇒ 一个字都不许带出来。
	if strings.Contains(stdout, "a-secret-worth-keeping") {
		t.Fatalf("the JSON result carries the entry's env (credentials):\n%s", stdout)
	}
	if res.Repoint == nil || strings.Join(res.Repoint.Changed, ",") != "jms-exec,jms-exec-1060" {
		t.Fatalf("%+v; both followers must move", res.Repoint)
	}
	stable := filepath.Join(sb.root, "current", sb.name)
	raw, _ := os.ReadFile(sb.config)
	var doc struct {
		Servers map[string]struct {
			Command string `json:"command"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"jms-exec": stable, "jms-exec-1060": stable, "jms-exec-canary": pinned,
	} {
		if got := doc.Servers[name].Command; got != want {
			t.Fatalf("%s → %s; want %s", name, got, want)
		}
	}
	if !strings.Contains(stderr, "钉版不动：jms-exec-canary") {
		t.Fatalf("stderr must name what stayed pinned:\n%s", stderr)
	}
}

func TestPublishWithoutRepointTouchesNoConfigAndRejectsPositionals(t *testing.T) {
	sb := newSandbox(t)
	sb.writeConfig(t, map[string]any{"jms-exec": map[string]any{"command": "/usr/local/bin/" + sb.name}})
	before, _ := os.ReadFile(sb.config)
	code, stdout, _ := sb.run(t, "publish", "--from", sb.fake(t, answering), "--json")
	if code != cli.ExitOK {
		t.Fatalf("code %d", code)
	}
	var res kitint.PublishResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil || res.Repoint != nil {
		t.Fatalf("%v, %+v; no --repoint means no migration", err, res)
	}
	if after, _ := os.ReadFile(sb.config); !bytes.Equal(before, after) {
		t.Fatal("the config was rewritten without --repoint")
	}
	if code, _, stderr := sb.run(t, "publish", "/some/binary"); code != cli.ExitUsage || !strings.Contains(stderr, "--from") {
		t.Fatalf("a positional argument must be a usage error pointing at --from: code %d, %s", code, stderr)
	}
}

func TestStatusExitsOneWhileSomethingPointsAtAMissingBinary(t *testing.T) {
	sb := newSandbox(t)
	live := sb.stamp(t, "20260101-000001")
	dead := filepath.Join(sb.root, "20260101-000000", sb.name)
	sb.writeConfig(t, map[string]any{
		"live": map[string]any{"command": live},
		"dead": map[string]any{"command": dead},
	})
	code, stdout, _ := sb.run(t, "status", "--json")
	if code != cli.ExitError {
		t.Fatalf("code %d; a MISSING binary is exit 1", code)
	}
	var res kitint.StatusResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if res.Missing != 1 || len(res.Rows) != 2 || res.Current != "" {
		t.Fatalf("%+v", res)
	}
	sb.writeConfig(t, map[string]any{"live": map[string]any{"command": live}})
	code, out, _ := sb.run(t, "status")
	if code != cli.ExitOK || !strings.Contains(out, "live") || !strings.Contains(out, "20260101-000001") || strings.Contains(out, "MISSING") {
		t.Fatalf("code %d, output:\n%s", code, out)
	}
}

func TestPointAcceptsTheStampOnEitherSideOfTheFlags(t *testing.T) {
	sb := newSandbox(t)
	sb.stamp(t, "20260101-000001")
	sb.stamp(t, "20260101-000002")
	for _, args := range [][]string{
		{"point", "20260101-000001", "--json"}, // 位置参数在前
		{"point", "--json", "20260101-000002"}, // 位置参数在后
	} {
		if code, out, stderr := sb.run(t, args...); code != cli.ExitOK {
			t.Fatalf("%v: code %d, out %q, err %q", args, code, out, stderr)
		}
	}
	if target, err := os.Readlink(filepath.Join(sb.root, "current")); err != nil || target != "20260101-000002" {
		t.Fatalf("current → %q, %v", target, err)
	}
	if code, _, stderr := sb.run(t, "point", "not-a-stamp"); code != cli.ExitUsage || !strings.Contains(stderr, "用法错误") {
		t.Fatalf("a malformed stamp is a usage error: code %d, %s", code, stderr)
	}
	if code, _, stderr := sb.run(t, "point", "20260101-000000"); code != cli.ExitError || !strings.Contains(stderr, "MISSING") {
		t.Fatalf("a missing stamp is exit 1: code %d, %s", code, stderr)
	}
	for _, args := range [][]string{{"point"}, {"point", "20260101-000001", "20260101-000002"}} {
		if code, _, _ := sb.run(t, args...); code != cli.ExitUsage {
			t.Fatalf("%v: want a usage error, got %d", args, code)
		}
	}
}

func TestPublishNamesTheDefaultEntryInTheHint(t *testing.T) {
	// 没给 --server、环境里也没有 JMS_MCP_SERVER ⇒ 提示里写的是部署约定的条目名
	//（不是二进制名）：连接文件里那条就是这么叫的。
	t.Setenv("JMS_MCP_SERVER", "")
	sb := newSandbox(t)
	_, out, _ := sb.run(t, "publish", "--from", sb.fake(t, answering)) // 不带 --json：人的输出在 stdout
	if !strings.Contains(out, "mcp update name=jms-exec command=") {
		t.Fatalf("stdout:\n%s", out)
	}
}

func TestSplitPositionalKeepsFlagValuesWithTheirFlags(t *testing.T) {
	fs, _ := newFlags("point", io.Discard)
	flags, positional := splitPositional(fs, []string{
		"20260101-000001", "--root", "/r", "--json", "--server=jms-exec", "20260101-000002",
	})
	want := "--root /r --json --server=jms-exec"
	if strings.Join(flags, " ") != want || strings.Join(positional, ",") != "20260101-000001,20260101-000002" {
		t.Fatalf("flags %v, positional %v; a flag's value must stay with its flag", flags, positional)
	}
	// `--` 之后全是位置参数。
	flags, positional = splitPositional(fs, []string{"--json", "--", "20260101-000001", "--keep"})
	if strings.Join(flags, " ") != "--json" || strings.Join(positional, ",") != "20260101-000001,--keep" {
		t.Fatalf("flags %v, positional %v; everything after -- is positional", flags, positional)
	}
	// 不认识的旗标照样交给 flag 包去报错，不是悄悄当成位置参数。
	unknown, _ := splitPositional(fs, []string{"--nope", "x", "20260101-000001"})
	if err := fs.Parse(unknown); err == nil {
		t.Fatal("an unknown flag must still be reported")
	}
}

func TestPublishRepointFailureKeepsTheJSONAndNamesTheRealState(t *testing.T) {
	// 发布成功（二进制落盘、current 已换靶）而连接文件没迁成：这**不是**「发布失败」。
	// JSON 照出（ok=true、repoint_error 说原因），stderr 把真实状态说清楚，退出码 1。
	sb := newSandbox(t)
	old := sb.stamp(t, "20260101-000001")
	raw := "{\n  // my servers\n  \"mcpServers\": {\"jms-exec\": {\"command\": " + strconv.Quote(old) + "}}\n}\n"
	if err := os.WriteFile(sb.config, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := sb.run(t, "publish", "--from", sb.fake(t, answering),
		"--repoint", sb.config, "--server", "jms-exec", "--json")
	if code != cli.ExitError {
		t.Fatalf("code %d; one of the two requested things did not happen\n%s", code, stderr)
	}
	var res kitint.PublishResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	// 迁移没做成 ⇒ 没有迁移结论（repoint 缺席），原因在 repoint_error。
	if !res.OK || !res.CurrentPointed || res.ConnectionPath != res.Current || res.Repoint != nil ||
		!strings.Contains(res.RepointError, "含注释") {
		t.Fatalf("%+v; the publish succeeded and the JSON must say so, with the migration's reason", res)
	}
	for _, want := range []string{"新版已经发布", "current 已换靶", "连接文件没迁", res.ConnectionPath} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "别把连接文件指向它") {
		t.Fatalf("the binary did start; stderr must not claim otherwise:\n%s", stderr)
	}
	if after, _ := os.ReadFile(sb.config); string(after) != raw {
		t.Fatal("the config with comments was rewritten")
	}
	if target, err := os.Readlink(filepath.Join(sb.root, "current")); err != nil || target != res.Stamp {
		t.Fatalf("current → %q, %v; want the stamp just published", target, err)
	}
}

func TestFlagErrorsAreUsageErrorsAndAreNotPrintedTwice(t *testing.T) {
	// 旗标写错是用法错误（退出码 2），不是 1；flag 包自己已经把原因和用法打到
	// stderr 了，不要再打一遍「错误：…」。
	sb := newSandbox(t)
	code, _, stderr := sb.run(t, "publish", "--keep", "abc")
	if code != cli.ExitUsage || !strings.Contains(stderr, "invalid value") || strings.Contains(stderr, "错误：") {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
	if code, _, stderr := sb.run(t, "point", "--nope", "20260101-000001"); code != cli.ExitUsage ||
		!strings.Contains(stderr, "flag provided but not defined") {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
	if code, _, stderr := sb.run(t, "publish", "-h"); code != cli.ExitOK || !strings.Contains(stderr, "-keep int") {
		t.Fatalf("-h: code %d, stderr:\n%s", code, stderr)
	}
}

func TestPointOutputsJSONAndHonoursTheDoubleDash(t *testing.T) {
	sb := newSandbox(t)
	sb.stamp(t, "20260101-000001")
	sb.stamp(t, "20260101-000002")
	code, stdout, stderr := sb.run(t, "point", "--json", "--", "20260101-000001")
	if code != cli.ExitOK {
		t.Fatalf("code %d, err %q", code, stderr)
	}
	var res kitint.PointResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if res.Stamp != "20260101-000001" || res.Current != "20260101-000001" || res.Link != filepath.Join(sb.root, "current") {
		t.Fatalf("%+v", res)
	}
	// 不带 --json 也一样：`--` 之后全是位置参数。
	if code, _, stderr := sb.run(t, "point", "--", "20260101-000002"); code != cli.ExitOK {
		t.Fatalf("code %d, err %q", code, stderr)
	}
	if target, err := os.Readlink(filepath.Join(sb.root, "current")); err != nil || target != "20260101-000002" {
		t.Fatalf("current → %q, %v", target, err)
	}
}

func TestPublishRejectsKeepAndTimeoutThatWouldSilentlyFallBack(t *testing.T) {
	// 底座把 <=0 当「没给」。传 0 想表达「不保留 / 不等」的人要是静默拿到默认值，
	// 那是在骗人 ⇒ 用法错误，什么都不发布。
	sb := newSandbox(t)
	for _, args := range [][]string{
		{"--keep", "0"}, {"--keep", "-1"}, {"--launch-timeout", "0s"}, {"--launch-timeout", "-3s"},
	} {
		code, _, stderr := sb.run(t, append([]string{"publish", "--from", sb.fake(t, answering), "--json"}, args...)...)
		if code != cli.ExitUsage || !strings.Contains(stderr, "用法错误") {
			t.Fatalf("%v: code %d, stderr %q", args, code, stderr)
		}
	}
	if entries, _ := os.ReadDir(sb.root); len(entries) != 0 {
		t.Fatalf("a rejected publish left %v behind", entries)
	}
}

func TestPublishNamesEnvValuesTheLaunchCheckDidNotGet(t *testing.T) {
	// env 里不是字符串的值带不上 ⇒ 点名。不说，启动自检就是在比真实启动少几个
	// 变量的环境里跑的。
	sb := newSandbox(t)
	sb.writeConfig(t, map[string]any{"jms-exec": map[string]any{
		"command": "/usr/local/bin/" + sb.name,
		"env":     map[string]any{"JUMPSERVER_URL": "https://jms.example", "PORT": 8080, "DEBUG": true},
	}})
	code, _, stderr := sb.run(t, "publish", "--from", sb.fake(t, answering),
		"--repoint", sb.config, "--server", "jms-exec", "--json")
	if code != cli.ExitOK || !strings.Contains(stderr, "env 里 DEBUG、PORT 不是字符串") {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
}

func TestStatusRejectsPositionalsAndExitsOneOnAnUnreadableConfig(t *testing.T) {
	sb := newSandbox(t)
	if code, _, stderr := sb.run(t, "status", "extra"); code != cli.ExitUsage || !strings.Contains(stderr, "不收位置参数") {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	if os.Geteuid() == 0 {
		t.Skip("root 读得了任何文件，这条测不出来")
	}
	sb.writeConfig(t, map[string]any{"jms-exec": map[string]any{"command": sb.stamp(t, "20260101-000001")}})
	if err := os.Chmod(sb.config, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sb.config, 0o600) })
	code, stdout, _ := sb.run(t, "status", "--json")
	if code != cli.ExitError {
		t.Fatalf("code %d; an unreadable connection file makes the listing incomplete", code)
	}
	var res kitint.StatusResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil || len(res.Unreadable) != 1 {
		t.Fatalf("%v, %+v", err, res)
	}
}
