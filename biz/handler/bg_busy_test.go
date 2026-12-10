package handler

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oekit/pkg/shellx"
)

// marker 名由 path 派生，所以「显式复用同一路径」启动第二个任务时，前一个
// 任务（仍在飞）的 exit-code 写回会迟到，并落到新任务头上 —— jmsx_bg_check
// 于是把旧任务的结局读成新任务的。修法是 Start 时拒绝：同一路径上有一个
// 「活着的 pid 且没有退出码」的任务就一个字节都不启动。
//
// 结构断言：BUSY 分支必须在清 marker 之前判定，而且判据里必须包含
// 「.rc 不存在」（.rc 在 ⇒ 那个任务早已结束，残留 .pid 只是历史）。
func TestBgStartCommandRefusesALivePath(t *testing.T) {
	line := bgStartCommand("/tmp/x.log", "sleep 1")
	if !strings.Contains(line, "echo BUSY") {
		t.Fatalf("start line has no BUSY branch: %s", line)
	}
	busy := strings.Index(line, "echo BUSY")
	rmf := strings.Index(line, "rm -f")
	if busy < 0 || rmf < 0 || busy > rmf {
		t.Fatalf("the BUSY branch must be judged before the marker cleanup: %s", line)
	}
	// 存活判定必须同时有 ps -p：kill -0 对「属于别的用户的活进程」返回 EPERM，
	// 与「进程不存在」在 shell 里分不开 —— 只看它就会把别人的活进程判成死的。
	if !strings.Contains(line, "ps -p") {
		t.Fatalf("the liveness test must not rely on kill -0 alone (EPERM reads as dead): %s", line)
	}
	if !strings.Contains(line, "[ ! -f "+shellx.Quote("/tmp/x.log.rc")+" ]") {
		t.Fatalf("the BUSY branch must require the exit marker to be ABSENT: %s", line)
	}
	// 拒绝时不许碰任何 marker：清了 marker，旧任务的检查会变成 MISSING。
	if strings.Contains(line[:busy], "rm -f") {
		t.Fatalf("nothing may be removed before the BUSY judgement: %s", line[:busy])
	}
}

// 审阅点名的两格断言（变异 M2/M3 原先都活下来了）：
//   - 拒绝时 `.pid` 必须**原样还在**（偷偷毁掉它 = 旧任务的 cancel 失效 + 下一次启动被放行）；
//   - `ps -p` 的兜底不许被反转：一个 kill 会 EPERM 的活 pid（pid 1）必须判 BUSY。
func TestBgStartCommandKeepsThePidAndSurvivesEperm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX sh")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	run := func(script string) string {
		out, err := exec.Command(sh, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("start script failed: %v (%s)", err, out)
		}
		return string(out)
	}

	// (a) 一个活 pid，拒绝之后 .pid 内容必须一字不差。
	job := filepath.Join(t.TempDir(), "keep.log")
	live := exec.Command(sh, "-c", "sleep 5")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = live.Process.Kill()
		_, _ = live.Process.Wait()
	}()
	pid := strconv.Itoa(live.Process.Pid)
	if err := os.WriteFile(job+".pid", []byte(pid), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := run(bgStartCommand(job, "true")); !strings.Contains(out, "BUSY") {
		t.Fatalf("want BUSY, got %q", out)
	}
	got, err := os.ReadFile(job + ".pid")
	if err != nil {
		t.Fatalf("the refusal removed the pid marker: %v", err)
	}
	if strings.TrimSpace(string(got)) != pid {
		t.Fatalf("the refusal rewrote the pid marker: %q, want %q", got, pid)
	}

	// (b) EPERM 方向：pid 1 活着但不可 signal —— kill -0 失败、ps -p 成功。
	// 只看 kill -0 会把它判成死的而放行（那正是要防的方向）。
	eperm := filepath.Join(t.TempDir(), "eperm.log")
	if err := os.WriteFile(eperm+".pid", []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := run(bgStartCommand(eperm, "true")); !strings.Contains(out, "BUSY") {
		t.Fatalf("a live pid we cannot signal must still read as alive (EPERM): got %q", out)
	}

	// (c) 损坏的 pid 值不算「有任务」：`0` 与 `-1` 都是 kill -0 会「成功」的值，
	// 判成活着会让路径永久 BUSY，而且 cancel 也救不了。
	for _, bad := range []string{"0", "00", "-1", "abc"} {
		j := filepath.Join(t.TempDir(), "bad.log")
		if err := os.WriteFile(j+".pid", []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if out := run(bgStartCommand(j, "true")); strings.Contains(out, "BUSY") {
			t.Fatalf("a malformed pid %q must not block a start: got %q", bad, out)
		}
	}
}
func TestParseBgStartOutput(t *testing.T) {
	if pid, busy := parseBgStartOutput("BUSY pid=1234"); !busy || pid != "1234" {
		t.Fatalf("got pid=%q busy=%v, want 1234/true", pid, busy)
	}
	if _, busy := parseBgStartOutput("started"); busy {
		t.Fatal("a normal start must not read as BUSY")
	}
}

// 这三种结局在真 sh 里跑一遍（结构断言读不懂 shell 语义）：
//   - 活着且没有 .rc ⇒ BUSY，而且输出文件与 .started 都不许出现；
//   - .rc 已在（任务早已结束，残留 .pid 只是历史）⇒ 照旧启动；
//   - pid 不活 ⇒ 照旧启动。
func TestBgStartCommandFunctionalBusy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX sh")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	run := func(script string) string {
		out, err := exec.Command(sh, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("start script failed: %v (%s)", err, out)
		}
		return string(out)
	}
	job := filepath.Join(t.TempDir(), "job.log")

	live := exec.Command(sh, "-c", "sleep 5")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = live.Process.Kill()
		_, _ = live.Process.Wait()
	}()
	if err := os.WriteFile(job+".pid", []byte(strconv.Itoa(live.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	out := run(bgStartCommand(job, "true"))
	if !strings.Contains(out, "BUSY") {
		t.Fatalf("a live pid without an exit marker must refuse: got %q", out)
	}
	if _, err := os.Stat(job + ".started"); !os.IsNotExist(err) {
		t.Fatalf("a refused start must not write the .started marker (stat err=%v)", err)
	}
	if _, err := os.Stat(job); !os.IsNotExist(err) {
		t.Fatalf("a refused start must not create the output file (stat err=%v)", err)
	}

	if err := os.WriteFile(job+".rc", []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = run(bgStartCommand(job, "true"))
	if strings.Contains(out, "BUSY") || !strings.Contains(out, "started") {
		t.Fatalf("a finished job's stale pid must not block a new start: got %q", out)
	}

	// ⚠️ 等上一轮任务真正结束（.rc 写回）再构造残留：wrapper 是 setsid 起的
	// 后台进程，它的 `echo $$ > .pid` 是**异步**的——不等它写完就覆盖 .pid，
	// 它的迟到写回会盖掉测试刚写的值，而它自己（还没退出）就成了「活着的
	// pid」⇒ BUSY。不是被测代码的缺陷，是测试的竞态（CI 慢调度下实测翻车，
	// 本地快跑看不见；2026-12-10 CI 红出）。
	//
	// ⚠️ 等待按环境门控：macOS 没有 setsid ⇒ wrapper 根本起不来（.rc 永远
	// 不出现，也没有谁会迟到写 .pid）⇒ 空等只会把测试等红。Linux（CI）有
	// setsid ⇒ wrapper 真跑，必须等它写完 .rc 再改 .pid。
	if _, err := exec.LookPath("setsid"); err == nil {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(job + ".rc"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the background job did not finish in time (no .rc)")
			}
			time.Sleep(10 * time.Millisecond)
		}
		// 等到了：wrapper 的 pid 写回已发生；摘掉 .rc，让下面的死 pid 分支
		// 真的被走到（留着 .rc 会让判据先短路在「任务早已结束」上）。
		if err := os.Remove(job + ".rc"); err != nil {
			t.Fatal(err)
		}
	}
	// 构造「只有死 pid、没有退出码」的残留（.rc 已在上面按环境处理过：Linux
	// 等 wrapper 写完再摘、macOS 根本没写过）；pid 用**已收割的子进程**
	// —— 999999 这类常数在 pid_max 可达 4194304 的机器上不保证是死的。
	dead := exec.Command(sh, "-c", "true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(job+".pid", []byte(strconv.Itoa(dead.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	out = run(bgStartCommand(job, "true"))
	if strings.Contains(out, "BUSY") || !strings.Contains(out, "started") {
		t.Fatalf("a dead pid must not block a start: got %q", out)
	}
}
