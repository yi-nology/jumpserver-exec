package koko

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// The old panel: an asset table with a counter and the hint bar, plus a
// search box already painted (the real one opens on "/"). The row's COMMENT
// carries a prompt-like string: it must not be taken for the shell.
const v4FakePanel = "我的资产\r\n" +
	"  1  opsuser@k3s-arm-43 10.60.226.43 Linux DEFAULT login root@nas:~ # ok\r\n" +
	"enter:连接  q:退出  搜索: 搜索:k3s-arm-43\r\n" +
	"1-1/1 "

const v4FakeFound = "\x1b[2J我的资产\r\n" +
	"  1  opsuser@k3s-arm-43 10.60.226.43 Linux DEFAULT\r\n" +
	"enter:连接  q:退出  x:清除搜索\r\n1-1/1 "

func v4FakeShell(name, username, address string) string {
	return fmt.Sprintf("ssh://%s@k3s-arm-43 正在连接 %s(%s)@%s\r\n%s@k3s-arm-43:~$ ",
		username, name, username, address, username)
}

// v4Script is the old-panel happy path. A bare Enter selects the row; the
// banner then names the account, which is the only place the old UI says it.
func v4Script(name, username, address string) func(ssh.Channel, *kokoFeed) error {
	return func(ch ssh.Channel, in *kokoFeed) error {
		fmt.Fprint(ch, v4FakePanel)
		if line, err := in.next(); err != nil || line != "/k3s-arm-43" {
			return fmt.Errorf("search line = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v4FakeFound)
		if line, err := in.next(); err != nil || line != "" {
			return fmt.Errorf("select Enter = %q, err=%v", line, err)
		}
		fmt.Fprint(ch, v4FakeShell(name, username, address))
		in.drain()
		return nil
	}
}

func TestV4WalkReportsTheBannerAccount(t *testing.T) {
	f := newFakeKokoKeepEmpty(t, v4Script("opsuser", "opsuser", "10.60.226.43"))
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t), InsecureHostKey: true}
	k, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "", 10*time.Second)
	if err != nil {
		t.Fatalf("the v4 walk failed: %v", err)
	}
	defer k.Close()
	if got := k.Account(); got != "opsuser" {
		t.Errorf("account = %q, want the banner's login name", got)
	}
	f.checkErrs(t)
}

func TestV4WalkRefusesAnotherAccount(t *testing.T) {
	f := newFakeKokoKeepEmpty(t, v4Script("opsuser", "opsuser", "10.60.226.43"))
	cfg := Config{Host: "127.0.0.1", Port: f.port(), User: "zhangyi01", KeyPath: writeTestKey(t), InsecureHostKey: true}
	_, err := OpenTUI(context.Background(), cfg, "k3s-arm-43", "root", 10*time.Second)
	if err == nil {
		t.Fatal("a session opened as opsuser was accepted for the requested account root")
	}
	if !strings.Contains(err.Error(), "opsuser") {
		t.Errorf("the error does not name the account that was used: %v", err)
	}
}
