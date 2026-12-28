package handler

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/oekit/pkg/shellx"
)

// The check's shell line is the whole protocol of bg_check, and it once
// carried a real bug: the ".rc" suffix was appended BOTH inside the Quote
// (Quote(path+".rc")) and outside it (the format string's "%s.rc"), so the
// check tested `<path>.rc.rc` — a file that never exists — and every check
// forever answered RUNNING. These tests pin the two ends of that line: the
// suffix appears exactly once, and the cleanup variant only ever removes
// files in the FINISHED branch, after the exit code has been read.
func TestBgCheckCommandChecksTheMarkerOnce(t *testing.T) {
	cmd := bgCheckCommand("/tmp/jmsx-bg-1.log", false, 0)
	// Three .rc occurrences: the MISSING existence test, the -f test and the
	// cat. One more would mean the suffix was appended both inside the Quote
	// and outside it.
	if strings.Count(cmd, ".rc") != 3 {
		t.Errorf("the .rc suffix appears %d times, want 3 (missing test + -f + cat): %s",
			strings.Count(cmd, ".rc"), cmd)
	}
	if strings.Contains(cmd, ".rc'.rc") || strings.Contains(cmd, ".rc.rc") {
		t.Errorf("the marker path is doubled — the check would test <path>.rc.rc, which never exists: %s", cmd)
	}
	// No cleanup in the plain check: nothing removes anything.
	if strings.Contains(cmd, "rm ") {
		t.Errorf("the plain check removes files: %s", cmd)
	}
	if !strings.Contains(cmd, "wc -c") {
		t.Errorf("the plain check does not report the output size: %s", cmd)
	}
}

func TestBgCheckCommandCleanupRemovesOnlyWhenFinished(t *testing.T) {
	cmd := bgCheckCommand("/tmp/jmsx-bg-1.log", true, 0)
	// The rm sits INSIDE the FINISHED branch: a RUNNING task's files are its
	// live output and must not be touched.
	fin := strings.Index(cmd, "FINISHED")
	rm := strings.Index(cmd, "rm -f")
	els := strings.Index(cmd, "else echo RUNNING")
	if fin < 0 || rm < 0 || els < 0 {
		t.Fatalf("the cleanup command lost its shape: %s", cmd)
	}
	if rm < fin || rm > els {
		t.Errorf("the rm is not inside the FINISHED branch: %s", cmd)
	}
	// The exit code is read BEFORE the removal: the marker is the source of
	// the exit code, and removing it first would report finished with no
	// exit code.
	if cat := strings.Index(cmd, "cat"); cat < 0 || cat > rm {
		t.Errorf("the exit code is not read before the removal: %s", cmd)
	}
	if !strings.Contains(cmd, "JMSX_BG_CLEANED") {
		t.Errorf("the removal is not marked: %s", cmd)
	}
	// Four suffix occurrences here: the MISSING existence test, the -f test,
	// the cat and the rm.
	if strings.Count(cmd, ".rc") != 4 {
		t.Errorf("the .rc suffix appears %d times, want 4 (missing test + -f + cat + rm): %s",
			strings.Count(cmd, ".rc"), cmd)
	}
	if strings.Contains(cmd, ".rc.rc") || strings.Contains(cmd, ".rc'.rc") {
		t.Errorf("the marker path is doubled: %s", cmd)
	}
}

// The parser reads what the builder writes: the two ends of the same shell
// line are tested together, so a marker rename fails here instead of
// silently unmooring the answer from the command.
func TestParseBgCheckOutput(t *testing.T) {
	cases := []struct {
		name     string
		out      string
		state    string
		exitCode string
		cleaned  bool
	}{
		{"still running", "RUNNING\n1234\n", "running", "", false},
		{"finished cleanly", "FINISHED rc=0\n1234\n", "success", "0", false},
		{"finished with a non-zero code", "FINISHED rc=2\n0\n", "error", "2", false},
		{"finished and cleaned", "FINISHED rc=1\nJMSX_BG_CLEANED\nSIZE=0\n", "error", "1", true},
		{"cancelled", "CANCELLED at=1731840000\n1234\n", "cancelled", "", false},
		{"timed out", "TIMEOUT\n1234\n", "timeout", "", false},
		{"no job at that path", "MISSING\n", "missing", "", false},
		{"running with cleanup asked", "RUNNING\nSIZE=512\n", "running", "", false},
	}
	for _, tc := range cases {
		state, code, cleaned := parseBgCheckOutput(tc.out)
		if state != tc.state || code != tc.exitCode || cleaned != tc.cleaned {
			t.Errorf("%s: state=%q exitCode=%q cleaned=%v, want %q/%q/%v",
				tc.name, state, code, cleaned, tc.state, tc.exitCode, tc.cleaned)
		}
	}
}

// The still-there note names the output's size when the check could read
// one, and says "unknown size" rather than going silent when it could not.
func TestBgBytesHint(t *testing.T) {
	if got := bgBytesHint("FINISHED rc=0\n4096\n"); got != "4096 bytes so far" {
		t.Errorf("bgBytesHint = %q, want the size", got)
	}
	if got := bgBytesHint("FINISHED rc=0\n"); got != "unknown size" {
		t.Errorf("bgBytesHint with no size line = %q, want \"unknown size\"", got)
	}
}

// The start line now records three markers: the exit-code file (.rc), the pid
// file (.pid — setsid makes that pid the process-group leader, which is what
// jmsx_bg_cancel kills), and the start timestamp (.started — the timeout
// state's clock).
func TestBgStartCommandRecordsPidAndStarted(t *testing.T) {
	line := bgStartCommand("/tmp/x.log", "sleep 1")
	for _, want := range []string{"/tmp/x.log.pid", "/tmp/x.log.started", "echo $$ >", "setsid nohup"} {
		if !strings.Contains(line, want) {
			t.Fatalf("start line missing %q: %s", want, line)
		}
	}
}

// The five-state vocabulary (kael): cancelled wins over the exit-code file,
// FINISHED maps to success/error by the recorded exit code, TIMEOUT and
// RUNNING are their own states.
func TestBgCheckFiveStates(t *testing.T) {
	if st, _, _ := parseBgCheckOutput("CANCELLED at=1731840000"); st != "cancelled" {
		t.Fatalf("got %q", st)
	}
	if st, rc, _ := parseBgCheckOutput("FINISHED rc=0"); st != "success" || rc != "0" {
		t.Fatalf("got %q rc=%q", st, rc)
	}
	if st, rc, _ := parseBgCheckOutput("FINISHED rc=3"); st != "error" || rc != "3" {
		t.Fatalf("got %q rc=%q", st, rc)
	}
	if st, _, _ := parseBgCheckOutput("TIMEOUT"); st != "timeout" {
		t.Fatalf("got %q", st)
	}
	if st, _, _ := parseBgCheckOutput("RUNNING"); st != "running" {
		t.Fatalf("got %q", st)
	}
}

// The check line knows the .cancelled marker (judged FIRST, before the
// exit-code file) and, only when a TTL is configured, the TIMEOUT branch off
// the .started timestamp. ttl=0 must not emit the timeout branch at all.
func TestBgCheckCommandCancelledAndTtl(t *testing.T) {
	line := bgCheckCommand("/tmp/x.log", false, 3600)
	for _, want := range []string{".cancelled", "CANCELLED", ".started", "TIMEOUT", "FINISHED", "RUNNING"} {
		if !strings.Contains(line, want) {
			t.Fatalf("check line missing %q: %s", want, line)
		}
	}
	c := strings.Index(line, "CANCELLED")
	f := strings.Index(line, "FINISHED")
	if c < 0 || f < 0 || c > f {
		t.Fatalf("CANCELLED must be judged before FINISHED: %s", line)
	}
	if strings.Contains(bgCheckCommand("/tmp/x.log", false, 0), "TIMEOUT") {
		t.Fatal("ttl=0 must not emit the timeout branch")
	}
}

// The cancel line's branches, in priority order: an already-recorded exit
// code means the job finished long ago; no pid file means an old job that
// cannot be cancelled; otherwise SIGTERM the whole process group, give it 5s
// (25 × 0.2s), and record 143 + the .cancelled marker when it dies.
func TestBgCancelCommandLifecycle(t *testing.T) {
	line := bgCancelCommand("/tmp/x.log")
	for _, want := range []string{`kill -TERM "-$pid"`, "ALREADY", "NOMARK", "CANCELLED", "STILLRUNNING", "143"} {
		if !strings.Contains(line, want) {
			t.Fatalf("cancel line missing %q: %s", want, line)
		}
	}
	// The pid is quoted everywhere it is used: an empty or whitespace pid
	// must never reach kill unquoted.
	for _, want := range []string{`kill -TERM "-$pid"`, `kill -0 "$pid"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("cancel line does not quote the pid as %q: %s", want, line)
		}
	}
}

// The natural-finish race (verifier必修): between the opening .rc check and
// the 5s wait the job may exit on its own, and the wrapper then writes the
// REAL exit code into .rc. Writing 143 over it would report "killed" for a
// job that actually succeeded — so the dead-branch re-checks .rc AFTER the
// wait: marker PRESENT ⇒ report ALREADY rc=<real>; marker ABSENT ⇒ we killed
// it ⇒ write 143.
//
// ⚠️ This test is POLARITY-SENSITIVE: the first version asserted only the
// position of the re-check, and a reversed condition (`[ ! -f` instead of
// `[ -f`) sailed through it while breaking both real scenarios (CANCELLED
// unreachable on a real cancel; 143 still overwrites on a natural finish).
// The re-check branch is the ONLY `elif [ -f` in the line, and it must NOT
// be negated. The functional shell test below pins the behavior end to end.
func TestBgCancelCommandRechecksRcBeforeWriting143(t *testing.T) {
	line := bgCancelCommand("/tmp/x.log")
	// Polarity: the .rc re-check must be `[ -f`, never `[ ! -f`. (The NOMARK
	// branch legitimately negates the .pid test — scope the assertion to the
	// .rc path.)
	qrc := shellx.Quote("/tmp/x.log.rc")
	if strings.Contains(line, "elif [ ! -f "+qrc) {
		t.Fatalf("the natural-finish re-check is negated (polarity reversed): %s", line)
	}
	recheck := strings.LastIndex(line, "elif [ -f "+qrc)
	write143 := strings.Index(line, "echo 143 >")
	if recheck < 0 || write143 < 0 {
		t.Fatalf("cancel line lost its shape: %s", line)
	}
	if recheck > write143 {
		t.Fatalf("the natural-finish re-check must come BEFORE the 143 write: %s", line)
	}
	// The re-check reports ALREADY (nothing overwritten, no .cancelled).
	seg := line[recheck:write143]
	if !strings.Contains(seg, "ALREADY") {
		t.Fatalf("the re-check branch does not report ALREADY: %s", seg)
	}
}

// A path with no output file and no marker is NOT a running job: it was never
// started there, or its files were removed by an earlier cleanup. Reporting
// RUNNING made the caller poll a job that does not exist forever.
func TestBgCheckCommandReportsMissingMarkers(t *testing.T) {
	for _, cleanup := range []bool{false, true} {
		line := bgCheckCommand("/tmp/x.log", cleanup, 0)
		miss := strings.Index(line, "MISSING")
		run := strings.Index(line, "echo RUNNING")
		if miss < 0 || run < 0 || miss > run {
			t.Fatalf("cleanup=%v: MISSING must be judged before RUNNING: %s", cleanup, line)
		}
		// The existence test covers all three markers: output, exit code and
		// cancellation. A stale .pid/.started must NOT keep it alive (cleanup
		// leaves those two behind, and that was the ghost-running shape).
		for _, want := range []string{"[ ! -f ", ".rc", ".cancelled"} {
			if !strings.Contains(line[:miss], want) {
				t.Fatalf("cleanup=%v: MISSING branch does not test %q: %s", cleanup, want, line[:miss])
			}
		}
	}
}

// The builder's MISSING branch, executed in a real sh: no files → MISSING,
// an output file → RUNNING, an exit marker → FINISHED.
func TestBgCheckCommandFunctionalShell(t *testing.T) {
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
			t.Fatalf("check script failed: %v\n%s", err, out)
		}
		return string(out)
	}
	job := filepath.Join(t.TempDir(), "job.log")
	if out := run(bgCheckCommand(job, false, 0)); !strings.Contains(out, "MISSING") {
		t.Fatalf("no files: got %q, want MISSING", out)
	}
	if err := os.WriteFile(job, []byte("live output\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := run(bgCheckCommand(job, false, 0)); !strings.Contains(out, "RUNNING") {
		t.Fatalf("output present: got %q, want RUNNING", out)
	}
	if err := os.WriteFile(job+".rc", []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := run(bgCheckCommand(job, false, 0)); !strings.Contains(out, "FINISHED rc=0") {
		t.Fatalf("exit marker present: got %q, want FINISHED rc=0", out)
	}
}

// The two scenarios of the dead branch, run for real in a /bin/sh: the
// structural tests above read the line; these EXECUTE it. A reversed
// re-check polarity fails here even though it passes every structural
// assertion.
func TestBgCancelCommandFunctionalShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX sh")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	// setsid is what makes pgid == pid (the contract the kill relies on).
	// macOS ships no setsid binary; perl's POSIX::setsid is the portable
	// stand-in (perl is preinstalled on macOS and setsid exists there).
	setsid := "setsid"
	if _, err := exec.LookPath("setsid"); err != nil {
		perl, err := exec.LookPath("perl")
		if err != nil {
			t.Skip("neither setsid nor perl available to create a session leader")
		}
		setsid = perl + ` -MPOSIX -e 'POSIX::setsid(); exec @ARGV'`
	}
	run := func(script string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, sh, "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("scenario script failed: %v\n%s", err, out)
		}
		return string(out)
	}

	// Scenario A — a REAL cancel: the job is killed by the group TERM and
	// never writes .rc. Expect CANCELLED, rc=143, .cancelled stamped.
	//
	// 两个就绪等待都不是定长 sleep：(1) 用括号子shell 启动后子shell 立即
	// 退出，wrapper 被 reparent 给 init——它一死 init 立刻收尸，测试 shell
	// 忙闲带来的僵尸窗口被消掉（僵尸会让 kill -0 报活，生产行在 Linux 的
	// 收尸时机下会 flaky）；(2) 轮询 pid 文件落盘 + pgid==pid（组杀的合同），
	// 固定 sleep 在满载机上和 setsid 竞态。
	t.Run("real_cancel_records_143", func(t *testing.T) {
		job := filepath.Join(t.TempDir(), "job.log")
		out := run(fmt.Sprintf(`( %s sh -c 'echo $$ > "$1"; exec sleep 30' _ %s > %s 2>&1 < /dev/null & )
i=0
while { [ ! -s %s ] || [ "$(ps -o pgid= -p $(cat %s 2>/dev/null) 2>/dev/null | tr -d ' ')" != "$(cat %s 2>/dev/null)" ]; } && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done
%s
`, setsid, shellx.Quote(job+".pid"), shellx.Quote(job), shellx.Quote(job+".pid"), shellx.Quote(job+".pid"), shellx.Quote(job+".pid"), bgCancelCommand(job)))
		if !strings.Contains(out, "CANCELLED") || strings.Contains(out, "ALREADY") {
			t.Fatalf("real cancel must answer CANCELLED (and never ALREADY): %q", out)
		}
		if rc, _ := os.ReadFile(job + ".rc"); strings.TrimSpace(string(rc)) != "143" {
			t.Fatalf("rc marker = %q, want 143", rc)
		}
		if _, err := os.Stat(job + ".cancelled"); err != nil {
			t.Fatalf(".cancelled not stamped: %v", err)
		}
	})

	// Scenario B — the natural-finish race: the job ignores TERM, exits 0
	// and writes its REAL rc during the 5s wait. Expect ALREADY rc=0 and the
	// marker left untouched (no 143, no .cancelled). 就绪不等固定 sleep：
	// trap 装好后子进程自己写 ready 文件，轮询它（bounded）再发取消行。
	t.Run("natural_finish_during_wait_reports_real_rc", func(t *testing.T) {
		job := filepath.Join(t.TempDir(), "job.log")
		out := run(fmt.Sprintf(`%s sh -c 'trap "" TERM; echo ready > "$1.ready"; sleep 1; echo 0 > "$1.rc"' _ %s > %s 2>&1 < /dev/null &
echo $! > %s
i=0
while [ ! -s %s ] && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done
%s
`, setsid, shellx.Quote(job), shellx.Quote(job), shellx.Quote(job+".pid"), shellx.Quote(job+".ready"), bgCancelCommand(job)))
		if !strings.Contains(out, "ALREADY rc=0") || strings.Contains(out, "CANCELLED") {
			t.Fatalf("natural finish must answer ALREADY rc=0 (and never CANCELLED): %q", out)
		}
		if rc, _ := os.ReadFile(job + ".rc"); strings.TrimSpace(string(rc)) != "0" {
			t.Fatalf("rc marker = %q, want the real 0 (not overwritten with 143)", rc)
		}
		if _, err := os.Stat(job + ".cancelled"); !os.IsNotExist(err) {
			t.Fatalf(".cancelled must not be stamped on a natural finish: %v", err)
		}
	})
}

// An empty or non-numeric .pid kills NOTHING — the old line reported
// CANCELLED and wrote 143 for it, a fake verdict. Now the pid is validated
// right after it is read, and anything that is not a plain number answers
// NOMARK like a missing marker.
func TestBgCancelCommandRejectsEmptyOrGarbagePid(t *testing.T) {
	line := bgCancelCommand("/tmp/x.log")
	if !strings.Contains(line, `case $pid in ''|*[!0-9]*|0*|1) echo NOMARK`) {
		t.Fatalf("cancel line does not validate the pid: %s", line)
	}
	// Every use of $pid sits INSIDE the numeric arm of the case statement.
	caseAt := strings.Index(line, "case $pid in")
	killAt := strings.Index(line, "kill -TERM")
	if caseAt < 0 || killAt < 0 || killAt < caseAt {
		t.Fatalf("the kill is not guarded by the pid validation: %s", line)
	}
}

// The parser reads what the cancel builder writes — the two ends of one
// shell line, tested together.
func TestParseBgCancelOutput(t *testing.T) {
	cases := map[string]string{
		"CANCELLED":    "cancelled",
		"ALREADY rc=0": "already_finished",
		"ALREADY rc=2": "already_finished",
		"NOMARK":       "no_marker",
		"STILLRUNNING": "still_running",
	}
	for out, want := range cases {
		if st, _ := parseBgCancelOutput(out); st != want {
			t.Fatalf("%q → %q, want %q", out, st, want)
		}
	}
	if _, rc := parseBgCancelOutput("ALREADY rc=7"); rc != "7" {
		t.Fatal("rc not parsed")
	}
}

// The natural-finish simulation: the job died during the 5s wait and the
// wrapper had already written the real exit code, so the machine answers
// ALREADY rc=<real> from the DEAD branch. The parser must read that as
// "already finished with the real code" — never as "cancelled".
func TestParseBgCancelOutputNaturalFinishRace(t *testing.T) {
	st, rc := parseBgCancelOutput("ALREADY rc=0")
	if st != "already_finished" || rc != "0" {
		t.Fatalf("natural finish (rc=0) → %q rc=%q, want already_finished rc=0", st, rc)
	}
	st, rc = parseBgCancelOutput("ALREADY rc=3")
	if st != "already_finished" || rc != "3" {
		t.Fatalf("natural finish (rc=3) → %q rc=%q, want already_finished rc=3", st, rc)
	}
}
