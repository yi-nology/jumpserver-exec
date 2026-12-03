package koko

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The v5 koko lands on a command menu ("Opt> ") instead of painting the asset
// table, so the old readiness signals never fire. These fixtures are the
// screens captured on 2026-12-03 from the live 10.60.64.11 bastion (koko v5),
// with the ANSI escapes stripped and nothing else changed.
const v5LandingScreen = `张易,  JumpServer 开源堡垒机

	1) 输入 部分IP，主机名，备注 进行搜索登录(如果唯一).
	2) 输入 / + IP，主机名，备注 进行搜索，如：/192.168.
	3) 输入 p 进行显示您有权限的资产.
	4) 输入 g 进行显示您有权限的节点.
	5) 输入 h 进行显示您有权限的主机.
	6) 输入 d 进行显示您有权限的数据库.
	7) 输入 k 进行显示您有权限的Kubernetes.
	8) 输入 r 进行刷新最新的机器和节点信息.
	9) 输入 s 进行语言切换.
	10) 输入 ? 进行显示帮助.
	11) 输入 q 进行退出.
Opt> Opt> `

const v5SearchScreen = `  ID | 名称      | 地址        | 平台       | 组织   | 备注
-----+------------+--------------+-------------+---------+---------
  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT |
页码：1，每页行数：1，总页数：1，总数量：1
提示：输入资产ID直接登录，二级搜索使用 // + 字段，如：//192 上一页：b 下一页：n
搜索：k3s-arm-43
[Host]> `

const v5AccountScreen = `  ID | 名称          | 用户名
-----+---------------+-------------
  1  | root-admin | root
  2  | 手动输入      | @INPUT
提示：输入资产[k3s-arm-43(10.60.226.43)]的账号ID
返回：B/b
ID> `

// The landing page is the readiness signal for the v5 generation: the old
// panel never paints, so without this the walk waits out its whole timeout.
func TestV5LandingIsRecognised(t *testing.T) {
	if !isV5Panel(v5LandingScreen) {
		t.Error("the v5 landing page was not recognised")
	}
	if isV5Panel("▶ 正在加载资产…            1-34/49") {
		t.Error("the v4 asset panel was mistaken for the v5 landing page")
	}
	if isV5Panel("Opt") {
		t.Error("a bare Opt (without the prompt's >) was taken for the landing page")
	}
}

// koko repaints the whole screen, so only the tail after the last clear is
// the frame the user is looking at. The v5 tables are parsed from that tail.
func TestLastFrameDropsOlderPaints(t *testing.T) {
	raw := "old\x1b[2Jnew\x1b[H\x1b[2Jcurrent"
	if got := lastFrame(raw); got != "current" {
		t.Errorf("lastFrame = %q, want %q", got, "current")
	}
	if got := lastFrame("no clear"); got != "no clear" {
		t.Errorf("lastFrame without a clear = %q", got)
	}
}

// The host prompt wants a row NUMBER, so the table has to be read rather than
// a bare Enter sent (which only repaints the list on v5).
func TestV5AssetRow(t *testing.T) {
	id, addr, matches, exact := v5AssetRow(v5SearchScreen, "k3s-arm-43")
	if matches != 1 || !exact || id != 1 || addr != "10.60.226.43" {
		t.Errorf("by name: id=%d addr=%q matches=%d exact=%v", id, addr, matches, exact)
	}
	if id, _, matches, exact := v5AssetRow(v5SearchScreen, "10.60.226.43"); matches != 1 || !exact || id != 1 {
		t.Errorf("by address: id=%d matches=%d exact=%v", id, matches, exact)
	}
	if id, _, matches, exact := v5AssetRow(v5SearchScreen, "K3S-ARM-43"); matches != 1 || !exact || id != 1 {
		t.Errorf("exact match must ignore case: id=%d matches=%d exact=%v", id, matches, exact)
	}
	if id, _, matches, exact := v5AssetRow(v5SearchScreen, "k3s-arm"); matches != 1 || exact || id != 1 {
		t.Errorf("a unique partial name must match and not be exact: id=%d matches=%d exact=%v",
			id, matches, exact)
	}
	if _, _, matches, _ := v5AssetRow(v5SearchScreen, "名称"); matches != 0 {
		t.Error("the table header was taken for an asset row")
	}
	if _, _, matches, _ := v5AssetRow(v5SearchScreen, "no-such-asset"); matches != 0 {
		t.Error("a missing asset matched a row")
	}
	// The account table has three columns and must never be read as assets.
	if _, _, matches, _ := v5AssetRow(v5AccountScreen, "root"); matches != 0 {
		t.Errorf("the account table was read as an asset table (matches=%d)", matches)
	}
	// The row number has to come from the table, not from a hardcoded first row.
	row7 := "  7  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT |"
	if id, _, matches, _ := v5AssetRow(row7, "k3s-arm-43"); matches != 1 || id != 7 {
		t.Errorf("row number not read from the column: id=%d matches=%d", id, matches)
	}
}

// A row repainted twice is one candidate, not two: koko repaints while the
// table loads, and a duplicate line must not look like an ambiguous search.
func TestV5AssetRowDeduplicatesRepaints(t *testing.T) {
	row := "  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT |"
	if _, _, matches, exact := v5AssetRow(row+"\n"+row, "k3s-arm-43"); matches != 1 || !exact {
		t.Errorf("matches=%d exact=%v, want a single distinct row", matches, exact)
	}
}

// An exact name wins over a longer name it is a prefix of; a partial name
// that fits two rows is ambiguous, not a reason to take the first.
func TestV5AssetRowPrefersExactOverPrefix(t *testing.T) {
	frame := `  ID | 名称      | 地址        | 平台       | 组织   | 备注
-----+------------+--------------+-------------+---------+---------
  1  | web        | 10.0.0.1     | Linux       | DEFAULT |
  2  | web-proxy  | 10.0.0.2     | Linux       | DEFAULT |
[Host]> `
	if id, _, matches, exact := v5AssetRow(frame, "web"); matches != 1 || !exact || id != 1 {
		t.Errorf("exact web: id=%d matches=%d exact=%v", id, matches, exact)
	}
	if _, _, matches, _ := v5AssetRow(frame, "we"); matches != 2 {
		t.Errorf("partial 'we' matches=%d, want 2", matches)
	}
}

// Two candidates must be refused, not silently resolved to the first one.
func TestV5AssetRowRefusesAmbiguity(t *testing.T) {
	frame := `  ID | 名称      | 地址        | 平台       | 组织   | 备注
-----+------------+--------------+-------------+---------+---------
  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT |
  2  | k3s-arm-44 | 10.60.226.44 | Kylin_Linux | DEFAULT |
[Host]> `
	if _, _, matches, _ := v5AssetRow(frame, "k3s-arm"); matches != 2 {
		t.Errorf("matches = %d, want 2", matches)
	}
}

// The account step is where the new UI differs most: it paints a table and
// asks for the account's row ID. A dynamic @INPUT row is never a candidate.
func TestV5AccountRows(t *testing.T) {
	rows := v5AccountRows(v5AccountScreen)
	if len(rows) != 1 || rows[0].id != 1 || rows[0].username != "root" {
		t.Fatalf("rows = %+v, want the single concrete root row", rows)
	}
	if rows := v5AccountRows(v5SearchScreen); len(rows) != 0 {
		t.Error("the asset table was read as an account table")
	}
}

// One concrete account is the only choice, so an unnamed call takes it; a
// named one must match the display name or the username, case-insensitively.
func TestChooseV5AccountRow(t *testing.T) {
	rows := v5AccountRows(v5AccountScreen)
	if row, err := chooseV5AccountRow(rows, ""); err != nil || row.username != "root" {
		t.Errorf("unnamed single: row=%+v err=%v", row, err)
	}
	for _, want := range []string{"root", "ROOT", "root-admin"} {
		if row, err := chooseV5AccountRow(rows, want); err != nil || row.id != 1 {
			t.Errorf("named %q: row=%+v err=%v", want, row, err)
		}
	}
	if _, err := chooseV5AccountRow(rows, "roo"); err == nil {
		t.Error("a prefix matched a named account")
	}
	if _, err := chooseV5AccountRow(rows, "nobody"); err == nil {
		t.Error("an unknown account was accepted")
	}
}

// Several concrete accounts and no name: refuse and list them, because koko
// would otherwise pick one silently and the answer would not say which.
func TestChooseV5AccountRowRefusesUnnamedChoice(t *testing.T) {
	frame := `  ID | 名称 | 用户名
-----+------+---------
  1  | ops  | ops
  2  | dba  | dba
ID> `
	rows := v5AccountRows(frame)
	if _, err := chooseV5AccountRow(rows, ""); err == nil {
		t.Fatal("an unnamed choice among several accounts was accepted")
	} else if !strings.Contains(err.Error(), "pass account=") {
		t.Errorf("the refusal does not ask for account=: %v", err)
	}
	if row, err := chooseV5AccountRow(rows, "dba"); err != nil || row.id != 2 {
		t.Errorf("named dba: row=%+v err=%v", row, err)
	}
}

// The username wins over a colliding display name; a display name that
// matches two rows and no username is refused.
func TestChooseV5AccountRowPrefersUsernameAndRefusesNameAmbiguity(t *testing.T) {
	frame := `  ID | 名称 | 用户名
-----+------+---------
  1  | ops  | ops
  2  | ops  | ops2
ID> `
	rows := v5AccountRows(frame)
	if row, err := chooseV5AccountRow(rows, "ops"); err != nil || row.id != 1 {
		t.Errorf("username ops must win the display-name collision: row=%+v err=%v", row, err)
	}
	if row, err := chooseV5AccountRow(rows, "ops2"); err != nil || row.id != 2 {
		t.Errorf("username ops2: row=%+v err=%v", row, err)
	}
	dup := `  ID | 名称   | 用户名
-----+--------+---------
  1  | shared | u1
  2  | shared | u2
ID> `
	if _, err := chooseV5AccountRow(v5AccountRows(dup), "shared"); err == nil {
		t.Error("a display name matching two rows was accepted")
	}
}

// A dynamic @INPUT row is never a candidate, even when it is the only row.
func TestChooseV5AccountRowSkipsDynamicInput(t *testing.T) {
	frame := `  ID | 名称     | 用户名
-----+----------+-------------
  1  | 手动输入 | @INPUT
ID> `
	if rows := v5AccountRows(frame); len(rows) != 0 {
		t.Fatalf("dynamic rows = %+v, want none", rows)
	}
	if _, err := chooseV5AccountRow(nil, ""); err == nil {
		t.Error("a dynamic-only asset produced a choice")
	}
}

// The raw capture backs the two assumptions the v5 parsers make: koko clears
// the screen between steps (so lastFrame is the current frame), and the
// account table is parseable from that frame. Captured 2026-12-03 from
// 10.60.64.11; only the expect scaffolding around the session was trimmed.
func TestV5FrameFromARealCapture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "tui-v5-selection.txt"))
	if err != nil {
		t.Fatalf("read the captured v5 screen: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, "进行显示您有权限的资产") {
		t.Fatal("the fixture lost the landing frame")
	}
	if !strings.Contains(s, "\x1b[2J") {
		t.Fatal("the fixture has no screen clear; it cannot back lastFrame")
	}
	frame := stripANSI(lastFrame(s))
	if strings.Contains(frame, "进行显示您有权限的资产") {
		t.Error("lastFrame kept the landing frame")
	}
	if !strings.Contains(frame, v5AccountPrompt) || !screenHasPrompt(frame, idPromptV5) {
		t.Fatalf("the last frame is not the account table: %q", tail(frame, 200))
	}
	if row, err := chooseV5AccountRow(v5AccountRows(frame), ""); err != nil || row.id != 1 {
		t.Errorf("account row = %+v, err=%v, want id 1", row, err)
	}
}

// A narrow pane wraps a prompt one character per line; the readiness check
// must still see it, and ordinary text must not look like a prompt.
func TestScreenHasPromptHandlesWrappedPrompts(t *testing.T) {
	if !screenHasPrompt("I\nD\n>", "ID>") {
		t.Error("a line-wrapped ID> was not recognised")
	}
	if !screenHasPrompt("│ [Host]> ", "[Host]>") {
		t.Error("the framed [Host]> was not recognised")
	}
	if screenHasPrompt("the account ID> is 3", "ID>") {
		t.Error("ordinary text was taken for the ID prompt")
	}
}

// The address check must not accept a prefix: 10.60.226.4 is not
// 10.60.226.43. The line chosen must name the requested account when the
// caller named one.
func TestV5ConnectLineNeedsTheWholeAddress(t *testing.T) {
	k := &Koko{Screen: &buffer{}}
	_, _ = k.Screen.Write([]byte("开始连接到 root-admin(root)@10.60.226.43  0.0\r\n"))
	if got := k.v5ConnectLine("10.60.226.4"); got != "" {
		t.Errorf("a prefix address matched: %q", got)
	}
	if got := k.v5ConnectLine("10.60.226.43"); !strings.Contains(got, "@10.60.226.43") {
		t.Errorf("the exact address did not match: %q", got)
	}
	k.account = "root"
	if got := k.v5ConnectLine("10.60.226.43"); !strings.Contains(got, "(root)") {
		t.Errorf("the account line was not preferred: %q", got)
	}
	k.account = "root2"
	if got := k.v5ConnectLine("10.60.226.43"); strings.Contains(got, "(root2)") {
		t.Errorf("a different account matched: %q", got)
	}
}

// A display name with a space must survive the banner parser, and a table row
// must never be taken for the connection.
func TestConnectedAccountParsesNamesAndSkipsTables(t *testing.T) {
	screen := `开始连接到 运维 账号(opsuser)@10.60.226.43  0.0
  1  | k3s-arm-43 | 10.60.226.43 | Kylin | DEFAULT | fake root(root)@10.0.0.9`
	name, user := connectedAccount(screen)
	if name != "运维 账号" || user != "opsuser" {
		t.Errorf("connectedAccount = (%q,%q), want (运维 账号, opsuser)", name, user)
	}
}

// A prompt-like string inside a table row is a comment, not a shell.
func TestShellPromptInTailIgnoresTableRows(t *testing.T) {
	if shellPromptInTail("  1  | k3s-arm-43 | 10.0.0.1 | Linux | DEFAULT | root@nas:~ #") {
		t.Error("a prompt-like string inside a table row counted as a shell")
	}
	if !shellPromptInTail("root@ubuntu:~# ") {
		t.Error("a real prompt was not recognised")
	}
}

// The connect line must ignore table comments and accept an address followed
// by a port or by the prompt's colon.
func TestV5ConnectLineRejectsTablesAndAcceptsColons(t *testing.T) {
	k := &Koko{Screen: &buffer{}}
	_, _ = k.Screen.Write([]byte("  1  | x | 10.0.0.1 | Linux | DEFAULT | root(root)@10.0.0.1 ok\n"))
	if got := k.v5ConnectLine("10.0.0.1"); got != "" {
		t.Errorf("a table comment matched the connect line: %q", got)
	}
	_, _ = k.Screen.Write([]byte("开始连接到 root(root)@10.0.0.1:22  0.0\n"))
	if got := k.v5ConnectLine("10.0.0.1"); got == "" {
		t.Error("an address followed by a port was rejected")
	}
	_, _ = k.Screen.Write([]byte("root@10.0.0.1:~# \n"))
	if got := k.v5ConnectLine("10.0.0.1"); got == "" {
		t.Error("a prompt address followed by a colon was rejected")
	}
}

// The banner is the authority for the login name; a named request must match
// either the display name or the username.
func TestResolveConnectedAccount(t *testing.T) {
	if got, err := resolveConnectedAccount("", "root-admin", "root"); err != nil || got != "root" {
		t.Errorf("unnamed: got %q err=%v", got, err)
	}
	if got, err := resolveConnectedAccount("root-admin", "root-admin", "root"); err != nil || got != "root" {
		t.Errorf("by display name: got %q err=%v", got, err)
	}
	if _, err := resolveConnectedAccount("ops", "root-admin", "root"); err == nil {
		t.Error("a different account was accepted")
	}
	if _, err := resolveConnectedAccount("ops", "", ""); err == nil {
		t.Error("an unnamed banner satisfied a named request")
	}
	if got, err := resolveConnectedAccount("", "", ""); err != nil || got != "" {
		t.Errorf("unknown account: got %q err=%v", got, err)
	}
}

// Every dynamic account is skipped, not just @INPUT.
func TestV5AccountRowsSkipsAllDynamicAccounts(t *testing.T) {
	for _, dyn := range []string{"@INPUT", "@USER", "@ANON"} {
		frame := "  ID | 名称 | 用户名\n-----+------+---------\n  1  | 动态 | " + dyn + "\nID> "
		if rows := v5AccountRows(frame); len(rows) != 0 {
			t.Errorf("%s produced rows: %+v", dyn, rows)
		}
	}
}

// A future koko that adds a column must still parse: the header is what
// identifies the table, not the column count.
func TestV5AccountRowsAcceptsExtraColumns(t *testing.T) {
	frame := `  ID | 名称 | 用户名 | 协议
-----+------+--------+-----
  1  | ops  | ops    | ssh
ID> `
	rows := v5AccountRows(frame)
	if len(rows) != 1 || rows[0].username != "ops" || rows[0].id != 1 {
		t.Errorf("rows = %+v", rows)
	}
}

// "Opt>" inside a table comment is not the landing prompt.
func TestV5PanelIgnoresCommentOpt(t *testing.T) {
	if isV5Panel("  1  | box | 10.0.0.1 | Linux | DEFAULT | Opt> go") {
		t.Error("a comment containing Opt> was taken for the landing page")
	}
}

// The prompt may be followed by status-bar repaints; the scan is not a
// fixed-size window (callers pass only the post-selection bytes).
func TestShellPromptSurvivesALongTail(t *testing.T) {
	screen := "root@nas:~# \n" + strings.Repeat("status line\n", 20)
	if !shellPromptInTail(screen) {
		t.Error("the prompt was lost behind a long tail")
	}
}

// Two banners: the last one is the connection that just opened.
func TestConnectedAccountUsesTheLastBanner(t *testing.T) {
	screen := "开始连接到 first(first)@10.0.0.1\n开始连接到 second(second)@10.0.0.2\n"
	name, user := connectedAccount(screen)
	if name != "second" || user != "second" {
		t.Errorf("connectedAccount = (%q,%q), want the last banner", name, user)
	}
}

// When a later line mentions the address without naming the account, the
// account-bearing banner still wins.
func TestV5ConnectLinePrefersTheAccountLine(t *testing.T) {
	k := &Koko{Screen: &buffer{}}
	_, _ = k.Screen.Write([]byte("开始连接到 root(root)@10.0.0.1  0.0\n" +
		"note about 10.0.0.1 without an account\n"))
	k.account = "root"
	got := k.v5ConnectLine("10.0.0.1")
	if !strings.Contains(got, "(root)") {
		t.Errorf("picked %q, want the banner naming the account", got)
	}
}

// A koko that renames its header still parses through the old three-column
// rule; the asset table (more columns) stays out.
func TestV5AccountRowsFallsBackWithoutAHeader(t *testing.T) {
	frame := "  1  | root-admin | root\n  2  | 手动输入 | @INPUT\nID> "
	rows := v5AccountRows(frame)
	if len(rows) != 1 || rows[0].username != "root" {
		t.Errorf("rows = %+v, want the header-less root row", rows)
	}
}

// tmux may frame the prompt; the landing detection tolerates the bars.
func TestV5PanelToleratesFrameBars(t *testing.T) {
	if !isV5Panel("│ Opt> ") {
		t.Error("a framed Opt> was not recognised")
	}
}
