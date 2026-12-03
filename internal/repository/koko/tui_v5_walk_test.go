package koko

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// The v5 screens the walk has to understand, cut down to the lines it reads.
const v5FakeLanding = "张易,  JumpServer 开源堡垒机\r\n\r\n" +
	"\t1) 输入 部分IP，主机名，备注 进行搜索登录(如果唯一).\r\n" +
	"Opt> "

const v5FakeSearchNoPrompt = "\x1b[H\x1b[2J  ID | 名称      | 地址        | 平台       | 组织   | 备注\r\n" +
	"-----+------------+--------------+-------------+---------+---------\r\n" +
	"  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT |\r\n" +
	"页码：1，每页行数：1，总页数：1，总数量：1\r\n" +
	"搜索：k3s-arm-43\r\n"

const v5FakeAccountsNoPrompt = "\x1b[H\x1b[2J  ID | 名称          | 用户名\r\n" +
	"-----+---------------+-------------\r\n" +
	"  1  | root-admin | root\r\n" +
	"  2  | 手动输入      | @INPUT\r\n" +
	"提示：输入资产[k3s-arm-43(10.60.226.43)]的账号ID\r\n返回：B/b\r\n"

func v5FakeShell(address string) string {
	return v5FakeShellAs("root-admin", "root", address)
}

func v5FakeShellAs(name, username, address string) string {
	return fmt.Sprintf("开始连接到 %s(%s)@%s  0.0\r\n"+
		"Welcome to Ubuntu\r\nroot@ubuntu-2404-k3s-master01:~# ", name, username, address)
}

// Two concrete accounts: an unnamed call must refuse rather than let koko pick
// one silently.
const v5FakeAccountsTwo = "\x1b[H\x1b[2J  ID | 名称          | 用户名\r\n" +
	"-----+---------------+-------------\r\n" +
	"  1  | ops           | ops\r\n" +
	"  2  | dba           | dba\r\n" +
	"提示：输入资产[k3s-arm-43(10.60.226.43)]的账号ID\r\n返回：B/b\r\n"

// kokoFeed splits the client's keystrokes into lines and keeps them, so the
// test can assert the exact sequence the walk sent.
type kokoFeed struct {
	ch        chan string
	err       chan error
	keepEmpty bool
	mu        sync.Mutex
	seen      []string
}

func newKokoFeed(r io.Reader) *kokoFeed {
	return newKokoFeedMode(r, false)
}

// newKokoFeedKeepEmpty surfaces a bare Enter as an empty line: the old TUI
// flow sends Enter alone to select a row/account.
func newKokoFeedKeepEmpty(r io.Reader) *kokoFeed {
	return newKokoFeedMode(r, true)
}

func newKokoFeedMode(r io.Reader, keepEmpty bool) *kokoFeed {
	f := &kokoFeed{ch: make(chan string, 16), err: make(chan error, 1), keepEmpty: keepEmpty}
	go func() {
		var buf []byte
		tmp := make([]byte, 256)
		for {
			n, err := r.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
				for {
					i := strings.IndexAny(string(buf), "\r\n")
					if i < 0 {
						break
					}
					line := string(buf[:i])
					buf = buf[i+1:]
					if line == "" && !f.keepEmpty {
						continue
					}
					f.mu.Lock()
					f.seen = append(f.seen, line)
					f.mu.Unlock()
					f.ch <- line
				}
			}
			if err != nil {
				f.err <- err
				return
			}
		}
	}()
	return f
}

func (f *kokoFeed) next() (string, error) {
	select {
	case line := <-f.ch:
		return line, nil
	case err := <-f.err:
		return "", err
	}
}

// pending says whether a line arrived within d, without blocking the script.
func (f *kokoFeed) pending(d time.Duration) (string, bool) {
	select {
	case line := <-f.ch:
		return line, true
	case <-time.After(d):
		return "", false
	}
}

// drain consumes whatever the client sends until it closes the channel.
func (f *kokoFeed) drain() {
	for {
		if _, err := f.next(); err != nil {
			return
		}
	}
}

func (f *kokoFeed) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// fakeKoko is a minimal koko: it accepts one session, answers pty-req and
// shell, and lets a script paint screens and read keystrokes.
type fakeKoko struct {
	ln        net.Listener
	signer    ssh.Signer
	script    func(ssh.Channel, *kokoFeed) error
	keepEmpty bool
	mu        sync.Mutex
	errs      []error
	feeds     []*kokoFeed
}

func newFakeKoko(t *testing.T, script func(ssh.Channel, *kokoFeed) error) *fakeKoko {
	return newFakeKokoMode(t, script, false)
}

func newFakeKokoKeepEmpty(t *testing.T, script func(ssh.Channel, *kokoFeed) error) *fakeKoko {
	return newFakeKokoMode(t, script, true)
}

func newFakeKokoMode(t *testing.T, script func(ssh.Channel, *kokoFeed) error, keepEmpty bool) *fakeKoko {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatalf("sign the host key: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeKoko{ln: ln, signer: signer, script: script, keepEmpty: keepEmpty}
	go f.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeKoko) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeKoko) serve() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *fakeKoko) handle(conn net.Conn) {
	defer conn.Close()
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(f.signer)
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			continue
		}
		feed := newKokoFeedMode(ch, f.keepEmpty)
		f.mu.Lock()
		f.feeds = append(f.feeds, feed)
		f.mu.Unlock()
		go func() {
			for req := range chReqs {
				switch req.Type {
				case "pty-req", "window-change":
					_ = req.Reply(true, nil)
				case "shell":
					_ = req.Reply(true, nil)
					if err := f.script(ch, feed); err != nil {
						f.mu.Lock()
						f.errs = append(f.errs, err)
						f.mu.Unlock()
					}
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}

// writeTestKey writes a private key sshx.LoadSigner can parse. The fake
// server accepts any key (NoClientAuth), so its type does not matter.
func writeTestKey(t *testing.T) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a client key: %v", err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatalf("marshal the client key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write the client key: %v", err)
	}
	return path
}

func (f *fakeKoko) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, feed := range f.feeds {
		out = append(out, feed.snapshot()...)
	}
	return out
}

func (f *fakeKoko) checkErrs(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, err := range f.errs {
		t.Errorf("fake koko script: %v", err)
	}
}

// v5Script is the happy path: each screen is painted only after the line the
// walk should have sent, so a wrong keystroke stalls the script.
func v5Script(address string) func(ssh.Channel, *kokoFeed) error {
	return func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeSearchNoPrompt+"[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeAccountsNoPrompt+"ID> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("account row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeShell(address))
		in.drain()
		return nil
	}
}

func TestV5WalkSendsTheExpectedKeystrokes(t *testing.T) {
	f := newFakeKoko(t, v5Script("10.60.226.43"))
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	k, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 10*time.Second)
	if err != nil {
		t.Fatalf("the v5 walk failed: %v", err)
	}
	defer k.Close()
	if got := strings.Join(f.lines(), "|"); got != "/k3s-arm-43|1|1" {
		t.Errorf("keystrokes = %q, want the search then the two row numbers", got)
	}
	if got := k.Account(); got != "root" {
		t.Errorf("account = %q, want the account koko actually opened", got)
	}
	f.checkErrs(t)
}

func TestV5WalkRefusesTheWrongAddress(t *testing.T) {
	f := newFakeKoko(t, v5Script("10.60.226.44"))
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	if _, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 10*time.Second); err == nil {
		t.Fatal("a session whose banner names a different address was accepted")
	} else if !strings.Contains(err.Error(), "10.60.226.43") {
		t.Errorf("the error does not name the expected address: %v", err)
	}
}

func TestV5WalkWaitsForTheReadPrompts(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		// Rows without the read prompt: the walk must not send the row number.
		fmt.Fprint(ch, v5FakeSearchNoPrompt)
		if line, ok := in.pending(700 * time.Millisecond); ok {
			return fmt.Errorf("input %q arrived before the host prompt", line)
		}
		fmt.Fprint(ch, "[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		// The account tip without the read prompt is not enough either.
		fmt.Fprint(ch, v5FakeAccountsNoPrompt)
		if line, ok := in.pending(700 * time.Millisecond); ok {
			return fmt.Errorf("input %q arrived before the account prompt", line)
		}
		fmt.Fprint(ch, "ID> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("account row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeShell("10.60.226.43"))
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	k, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 10*time.Second)
	if err != nil {
		t.Fatalf("the v5 walk with delayed prompts failed: %v", err)
	}
	defer k.Close()
	if got := strings.Join(f.lines(), "|"); got != "/k3s-arm-43|1|1" {
		t.Errorf("keystrokes = %q", got)
	}
	f.checkErrs(t)
}

// Two matching rows must be refused with a message the caller can act on,
// not a timeout. The reference is deliberately a partial name: an exact name
// legitimately picks its own row even when other rows are listed.
func TestV5WalkRefusesAnAmbiguousSearch(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, "\x1b[H\x1b[2J  ID | 名称      | 地址        | 平台       | 组织   | 备注\r\n"+
			"-----+------------+--------------+-------------+---------+---------\r\n"+
			"  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT |\r\n"+
			"  2  | k3s-arm-44 | 10.60.226.44 | Kylin_Linux | DEFAULT |\r\n"+
			"总数量：2\r\n[Host]> ")
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	_, err := OpenTUI(context.Background(), cfg, "k3s-arm", "", 8*time.Second)
	if err == nil {
		t.Fatal("an ambiguous search was accepted")
	}
	if !strings.Contains(err.Error(), "matches 2 assets") {
		t.Errorf("the error does not report the ambiguity: %v", err)
	}
}

// Once something other than the landing page is on screen, the search line
// must not be sent again: it would land in that prompt, not in a search box.
func TestV5WalkDoesNotRetryAfterAShellAppears(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if _, err := in.next(); err != nil {
			return err
		}
		fmt.Fprint(ch, "\x1b[H\x1b[2Jroot@ubuntu-2404-k3s-master01:~# ")
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	if _, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 8*time.Second); err == nil {
		t.Fatal("the walk accepted a shell without a table")
	}
	// OpenTUI's error path closes the session, which sends "exit"; that is
	// the walk tearing down, not a second search.
	var typed []string
	for _, line := range f.lines() {
		if line != "exit" {
			typed = append(typed, line)
		}
	}
	if got := strings.Join(typed, "|"); got != "/k3s-arm-43" {
		t.Errorf("keystrokes = %q; the walk retried after a shell appeared", got)
	}
}

// A silent koko must not collect extra search lines after the walk's budget
// is spent: every send is a keystroke someone may have to read.
func TestV5WalkStopsAtTheDeadline(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	if _, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 2*time.Second); err == nil {
		t.Fatal("the walk succeeded without a table")
	}
	n := 0
	for _, line := range f.lines() {
		if line == "/k3s-arm-43" {
			n++
		}
	}
	if n > 1 {
		t.Errorf("the search was sent %d times after the deadline", n)
	}
}

// With several accounts and no name the walk refuses before sending a row
// number: koko would otherwise pick one silently and the answer would not say
// which account the command ran as.
func TestV5WalkRefusesAnUnnamedAccountChoice(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeSearchNoPrompt+"[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeAccountsTwo+"ID> ")
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	_, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 8*time.Second)
	if err == nil {
		t.Fatal("an unnamed choice among several accounts was accepted")
	}
	if !strings.Contains(err.Error(), "pass account=") {
		t.Errorf("the refusal does not ask for account=: %v", err)
	}
	for _, line := range f.lines() {
		if line == "2" {
			t.Error("an account row was sent without the caller naming one")
		}
	}
}

// A named account is matched against the table and its row number sent; the
// answer then names that account.
func TestV5WalkSelectsTheNamedAccount(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeSearchNoPrompt+"[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeAccountsTwo+"ID> ")
		if line, err := in.next(); err != nil || line != "2" {
			return fmt.Errorf("account row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeShellAs("dba", "dba", "10.60.226.43"))
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	k, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "dba", 8*time.Second)
	if err != nil {
		t.Fatalf("the named-account walk failed: %v", err)
	}
	defer k.Close()
	if got := k.Account(); got != "dba" {
		t.Errorf("account = %q, want dba", got)
	}
	if got := strings.Join(f.lines(), "|"); got != "/k3s-arm-43|1|2" {
		t.Errorf("keystrokes = %q, want the search, the asset row, the dba row", got)
	}
	f.checkErrs(t)
}

// A prompt-like string in the asset table's COMMENT column must not read as
// "the shell is up", and a table row naming the address must not be taken for
// the connect banner. The real frame carries both tables together.
func TestV5WalkIgnoresCommentBanners(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, "\x1b[H\x1b[2J  ID | 名称      | 地址        | 平台       | 组织   | 备注\r\n"+
			"-----+------------+--------------+-------------+---------+---------\r\n"+
			"  1  | k3s-arm-43 | 10.60.226.43 | Kylin_Linux | DEFAULT | login root(root)@10.60.226.43 ok root@nas:~ #\r\n"+
			"总数量：1\r\n[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		// The account table is APPENDED to the same frame (no clear), as the
		// real capture shows.
		fmt.Fprint(ch, "  ID | 名称          | 用户名\r\n"+
			"-----+---------------+-------------\r\n"+
			"  1  | root-admin | root\r\n"+
			"  2  | 手动输入      | @INPUT\r\n"+
			"提示：输入资产[k3s-arm-43(10.60.226.43)]的账号ID\r\n返回：B/b\r\nID> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("account row = %q, err=%v", line, err)
		}
		// The real connection is to a DIFFERENT address: the comment must not
		// make the walk report success for 10.60.226.43.
		time.Sleep(600 * time.Millisecond)
		fmt.Fprint(ch, v5FakeShell("10.60.226.44"))
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	started := time.Now()
	_, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 8*time.Second)
	if err == nil {
		t.Fatal("a comment row's address was accepted as the connection")
	}
	if !strings.Contains(err.Error(), "not to 10.60.226.43") {
		t.Errorf("the error does not say the connection went elsewhere: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("the wrong-address banner was not rejected quickly (%s)", elapsed)
	}
}

// With one permitted account koko connects without painting the account
// table; the banner is the only place that names the account, and it must be
// reported.
func TestV5WalkReportsADirectConnectionAccount(t *testing.T) {
	script := func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeSearchNoPrompt+"[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeShell("10.60.226.43"))
		in.drain()
		return nil
	}
	f := newFakeKoko(t, script)
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	k, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 8*time.Second)
	if err != nil {
		t.Fatalf("the direct-connect walk failed: %v", err)
	}
	defer k.Close()
	if got := k.Account(); got != "root" {
		t.Errorf("account = %q, want the banner's login name", got)
	}
}

// A named account that koko did not actually open must fail, even when the
// connection happens without an account table.
func TestV5WalkRefusesADirectConnectionAsAnotherAccount(t *testing.T) {
	f := newFakeKoko(t, func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v5FakeLanding)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeSearchNoPrompt+"[Host]> ")
		if line, err := in.next(); err != nil || line != "1" {
			return fmt.Errorf("asset row = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v5FakeShell("10.60.226.43"))
		in.drain()
		return nil
	})
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t)}
	if _, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "ops", 8*time.Second); err == nil {
		t.Fatal("a connection opened as root was accepted for the requested account ops")
	} else if !strings.Contains(err.Error(), "not the requested account") {
		t.Errorf("the error does not name the account mismatch: %v", err)
	}
}
