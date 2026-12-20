package koko

// The screen parser: turning a koko terminal capture into command output.
//
// Everything here is a PURE function of the captured bytes — no session,
// no receiver — because the parsing is the part that has to be replayable
// against a saved capture (see testdata/ and the glued-row regression):
// a parser that can only run inside a live session cannot be debugged
// from what went wrong on one.
//
// The capture is not a rendered screen. tmux repaints the whole pane with
// cursor-move escapes and packs several short rows onto one physical row,
// so the payload arrives interleaved with frame decoration and partial
// repaints. The functions below take that apart: rows are found by their
// `cat -n` number, reassembled by epoch, and read through the frame bars
// that sit between columns.

import (
	"cmp"
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/pkg/stringx"
)

// A Session runs several commands on one shell, and tmux repaints earlier
// output as it scrolls. Fixed markers therefore cannot tell this command's rows
// from the previous command's: `cat -n` restarts numbering at 1 every time, so
// a repaint of the previous result is indistinguishable from the current one --
// four different commands came back as four copies of the first answer.
//
// Giving every command its own token makes the region unambiguous: only text
// carrying *this* invocation's token can be part of this command's output.
type marks struct {
	begin, end, rc string
}

func newMarks() marks {
	tok := fmt.Sprintf("%d_%d", time.Now().UnixNano()%1e9, rand.Int63n(1e9))
	return marks{
		begin: fmt.Sprintf(markBeginFmt, tok),
		end:   fmt.Sprintf(markEndFmt, tok),
		rc:    fmt.Sprintf(markRCFmt, tok),
	}
}

// maxScreen bounds the retained output. A single paint can be large and the
// buffer is scanned repeatedly while waiting.

// connectedAsset pulls the asset name out of the connection banner.
//
// koko announces the session it is opening as
// "ssh://<user>@<asset> 正在连接 <user>(<user>)@<address>", which is the only
// place the session says out loud WHICH asset it ended up on.
func connectedAsset(screen string) string {
	if i := strings.Index(screen, "ssh://"); i >= 0 {
		rest := screen[i+len("ssh://"):]
		// The frame bars count as separators too: koko paints the
		// banner inside a tmux frame, and the bars would otherwise end
		// up in the name the report prints.
		if j := strings.IndexAny(rest, " \t│┃║"); j >= 0 {
			rest = rest[:j]
		}
		if k := strings.Index(rest, "@"); k >= 0 {
			rest = rest[k+1:]
		}
		if rest != "" {
			return rest
		}
	}
	if i := strings.Index(screen, connecting); i >= 0 {
		rest := screen[i+len(connecting):]
		if j := strings.Index(rest, "@"); j >= 0 {
			rest = rest[j+1:]
		}
		if j := strings.IndexAny(rest, " \t│┃║"); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	return ""
}

// connectPrefixedRe matches the connection banner's account part:
// "开始连接到 <name>(<username>)@<address>" (new UI) or
// "正在连接 <name>(<username>)@<address>" (old UI). The name may contain
// spaces; the last "(" before ")@" is what separates it from the username.
var connectPrefixedRe = regexp.MustCompile(`(?:正在连接|开始连接到)\s*(.+)\(([^()]*)\)@`)

// connectBareRe is the fallback when a capture has the "<name>(<username>)@"
// part without the preface.
var connectBareRe = regexp.MustCompile(`([^\s()│┃║]+)\(([^()]*)\)@`)

// isTableRow reports whether the line is one of koko's table rows: a leading
// row number followed by the '|' separator. Unlike "the line contains |",
// this leaves a banner glued after a row visible to the banner parser.
func isTableRow(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || t[0] < '0' || t[0] > '9' {
		return false
	}
	return strings.Contains(t, "|")
}

// connectedAccount pulls the display name and the login name out of the
// connection banner. Table rows (the asset/account tables are '|' separated)
// are skipped: a COMMENT containing a banner-like string must not be taken
// for the connection. The last matching line wins — one session has one
// connection, painted last.
func connectedAccount(screen string) (name, username string) {
	var fallbackName, fallbackUser string
	for _, line := range strings.Split(screen, "\n") {
		if isTableRow(line) && !strings.Contains(line, "正在连接") &&
			!strings.Contains(line, "开始连接到") {
			continue
		}
		if m := connectPrefixedRe.FindStringSubmatch(line); m != nil {
			name, username = strings.TrimSpace(m[1]), m[2]
			continue
		}
		if m := connectBareRe.FindStringSubmatch(line); m != nil {
			fallbackName, fallbackUser = m[1], m[2]
		}
	}
	if username != "" {
		return name, username
	}
	if fallbackUser != "" {
		return fallbackName, fallbackUser
	}
	// The old banner also carries "ssh://<username>@<asset>" before the
	// "正在连接" part; it names the login user even when the connecting part
	// has scrolled away.
	if i := strings.LastIndex(screen, "ssh://"); i >= 0 {
		rest := screen[i+len("ssh://"):]
		if j := strings.IndexAny(rest, " \t│┃║"); j >= 0 {
			rest = rest[:j]
		}
		if k := strings.Index(rest, "@"); k >= 0 {
			rest = rest[:k]
		}
		return "", rest
	}
	return "", ""
}

// shellPromptInTail reports whether a shell prompt is in the last few lines,
// ignoring table rows. koko's asset and account tables are '|' separated and
// share the frame with the connect banner in the new UI, so a COMMENT that
// looks like a prompt must not read as "the shell is up".
func shellPromptInTail(screen string) bool {
	// No fixed window: the callers pass only the bytes captured after the
	// asset/account was chosen, so every line here is in scope.
	for _, line := range strings.Split(screen, "\n") {
		if isTableRow(line) {
			continue
		}
		if promptRe.MatchString(line) {
			return true
		}
	}
	return false
}

// selectAsset walks the TUI: open the search box, type the asset, confirm, and
// land on a shell prompt.
//
// The flow was re-derived against the live bastion on 2026-10-25, because the
// previous one no longer worked at all:
//
//	wait for the panel   -> the hint bar shows "enter:连接"
//	"/"                  -> the search box opens ("我的资产 · 搜索:")
//	type the keyword     -> the box shows "我的资产 · 搜索:<keyword>"
//	Enter                -> the search runs; the hint bar gains "x:清除搜索"
//	Enter                -> the matching asset is selected
//	Enter                -> the account is accepted and the shell opens
//
// Two details cost real time to find. The search box is opened with "/" —
// typing straight into the panel does nothing, because the panel rather than
// the box has focus until "/" is pressed. And a search that matches nothing
// shows "没有匹配的资产" while the list stays unfiltered, so the next Enter
// would connect to whatever row happened to be highlighted. That is why the
// search is verified before the selection is confirmed, and why the
// connection banner is checked against the requested asset: connecting to the
// wrong machine and reporting success is worse than failing.

// stripScaffolding drops the begin/rc marker lines and the echoed command line.
func stripScaffolding(s, command string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	skipEcho := false
	for i, l := range lines {
		if strings.Contains(l, "__JMSX_BEGIN_") {
			skipEcho = true
			continue
		}
		if skipEcho {
			// The shell echoes the whole command line right after the begin
			// marker; it is not program output.
			skipEcho = false
			if i == 0 || strings.Contains(l, command[:min(len(command), 24)]) {
				continue
			}
		}
		if strings.Contains(l, "__JMSX_RC_") {
			continue
		}
		if strings.Contains(l, "__JMSX_END_") {
			continue
		}
		out = append(out, strings.TrimRight(l, "\r"))
	}
	return strings.Join(out, "\n")
}

// resultSignature summarises how complete a capture looks: how many numbered
// rows it holds, plus whether the exit-code marker has arrived.
//
// Both halves are needed. Rows alone are not enough — a command whose only
// output IS the exit code (`false`, `sh -c 'exit 42'`) yields zero rows and
// would then never satisfy a "rows > 0" wait and hang until the deadline. That
// is exactly the regression that dropped exit-code passthrough.
// resultSignature is the "has the paint settled" signal: how many numbered
// rows there are, the exit code, and a fingerprint of their text.
//
// The text is the part that was missing. tmux paints a row's number and its
// text in the same repaint, but a wide payload can be caught mid-paint: the
// row is there with its number and no text yet. The row COUNT does not
// change while that happens, so a count-only signature reported "settled"
// and the parse handed back an empty line.
func resultSignature(s string, m marks, minEpoch int) (rows int, code int, fingerprint uint64) {
	r, c, _ := scanNumbered(s, m, minEpoch)
	h := fnvOffset64
	for _, line := range r {
		h = fnv1a64(h, line)
		h *= fnvPrime64 // the 0 separator byte between lines
	}
	return len(r), c, h
}

// FNV-1a 64-bit, the same constants hash/fnv's New64a uses — written out so
// the signature folds each line's bytes with no []byte conversion per line.
const (
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

func fnv1a64(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime64
	}
	return h
}

// parseOutput reconstructs the command result from the captured screen.
//
// It deliberately does NOT assume the payload sits in one contiguous span
// between the markers. koko's tmux repaints the whole pane on every update, so
// the capture is hundreds of KB of interleaved frames: the begin marker, its own
// row, the result and the end marker routinely land in different repaints, with
// empty border rows in between. A 60-line result measured 967 KB and the very
// first 700 bytes after the begin marker were pure frame decoration.
//
// Instead every painted row is scanned, the ones carrying a `cat -n` number are
// collected, and the numbering reassembles them: line N appears once per repaint
// that included it, so the first occurrence wins and the rest are repaint noise.
// Output that genuinely repeats still gets distinct numbers, so nothing
// legitimate is dropped.
//
// scanNumbered below is the scanner that does that work and also recovers the
// command's exit code; parseOutput joins its lines.
func scanNumbered(s string, m marks, minEpoch int) ([]string, int, bool) {
	type row struct {
		n   int // session-unique sort key (epoch + line index)
		idx int // the plain cat -n line number, for gap detection
		t   string
	}
	var rows []row
	// seen maps a sort key to its position in rows: the same row can be
	// painted more than once, because tmux repaints the whole pane.
	seen := map[int]int{}
	code := -1

	// Scratch reused across lines and columns: the scan runs for every
	// painted row of every settle poll, so a fresh slice per line was pure
	// garbage.
	var cols []string
	type cand struct {
		start int         // where the row's prefix begins, in col
		pos   numberedPos // the match, as offsets within col[start:]
	}
	var ours []cand

	for line := range strings.SplitSeq(s, "\n") {
		cols = appendRawFrameColumns(cols[:0], line)
		for _, col := range cols {
			// The candidates that are rows of THIS command. The ones that
			// are not — a piece of the output that happens to look like
			// a row, a row of an earlier command — are neither reported
			// nor allowed to END the text: a colour-highlighted "2024@foo"
			// inside the output is part of the output.
			//
			// Every candidate is tried, in order: trying only the first
			// would turn "a fragment took the row's place" into "the row
			// is gone" — the same wrong answer in the other direction.
			//
			// The walk is ONE allocation-free match per candidate
			// (matchNumberedAt, the hand-written form of numberedLine):
			// this scan is the hot loop of the settle poll, which re-scans
			// the whole capture every 250 ms.
			ours = ours[:0]
			for i := 0; i < len(col); {
				end := segmentEnd(col, i)
				if pos, ok := matchNumberedAt(col[i:end]); ok && rowIsOursAt(col, i, pos, minEpoch) {
					ours = append(ours, cand{i, pos})
				}
				i = end
			}
			for ci, c := range ours {
				start := c.start
				// The text ends where the NEXT row of this command begins,
				// or where the terminal moves the cursor to the next line —
				// so the content of another pane row cannot end up in this
				// row's answer.
				end := len(col)
				if ci+1 < len(ours) {
					end = ours[ci+1].start
				} else if cm := cursorMoveIndex(col[start:]); cm >= 0 {
					end = start + cm
				}
				text := stripANSI(col[start+c.pos.textStart : end])
				// The sort key: epoch*lineEpochStride+idx when the row
				// carries an epoch, the plain number otherwise (the
				// epochless form only survives when the caller does not
				// know the epoch — minEpoch == 0 — which is the tests).
				// Sorting numerically on it keeps every command in order
				// while making the numbering unique across the session.
				ep, errEp := strconv.Atoi(col[start+c.pos.epochStart : start+c.pos.epochEnd])
				idx := 0
				if c.pos.idxStart >= 0 {
					idx, _ = strconv.Atoi(col[start+c.pos.idxStart : start+c.pos.idxEnd])
				}
				n := ep
				if c.pos.idxStart >= 0 && errEp == nil {
					n = ep*lineEpochStride + idx
				}
				if rc, ok := strings.CutPrefix(text, m.rc); ok {
					if code < 0 {
						if v, err := strconv.Atoi(strings.TrimSpace(rc)); err == nil {
							code = v
						}
					}
					continue
				}
				// The begin/end echoes are numbered like any other line, but they
				// are scaffolding, not output.
				if strings.Contains(text, m.begin) || strings.Contains(text, m.end) {
					continue
				}
				// The same row painted again: keep the MORE COMPLETE of the two.
				//
				// The first paint used to win outright, and that is wrong when
				// the first paint is incomplete: tmux can paint a row's number
				// and its text in different passes, so the first sighting of a
				// row may carry the number and no text at all. Taking that
				// empty paint made the command's output come back as "" — the
				// symptom being a command whose output was empty even though
				// it had plainly run.
				trimmed := strings.TrimLeft(text, " "+spaceMark)
				if at, ok := seen[n]; ok {
					if len(trimmed) > len(rows[at].t) {
						rows[at].t = trimmed
					}
					continue
				}
				seen[n] = len(rows)
				rows = append(rows, row{n, idx, trimmed})
			}
		}
	}

	slices.SortStableFunc(rows, func(a, b row) int { return cmp.Compare(a.n, b.n) })
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, restoreSpaces(r.t))
	}

	// The pane is only as tall as the PTY, so a long result is cut off at the
	// top: the surviving rows keep their original cat -n numbers, leaving a gap
	// between 1 and the first number actually seen. A gap means output was lost,
	// and saying so matters more than the output itself -- an agent that does
	// not know is working from a silently incomplete answer.
	// Line 1 of the piped block is the begin marker and the second to last is
	// the rc marker, so real output starts at 2. When the pane is too short the
	// oldest rows scroll off the top and the first surviving number jumps well
	// past that -- that jump is the signal. (Comparing maxN against len(rows)
	// would false-positive on short output, because the two markers occupy
	// numbers without contributing rows.)
	//
	// The gap has to be read off the plain cat -n index, NOT off the sort key.
	// On a reused session the sort key is epoch*1000+idx, which is always far
	// above 3 — testing it made every result report truncated, turning the one
	// warning that matters into permanent background noise.
	truncated := false
	if len(rows) > 0 && rows[0].idx > 3 {
		truncated = true
	}
	return out, code, truncated
}

// parseOutput joins scanNumbered's rows into the command's output text.
// The why — repaint noise, numbered rows, gap detection — is told once, on
// scanNumbered, which is where that work happens.
func parseOutput(s string, m marks, minEpoch int) (string, int, bool, error) {
	if !strings.Contains(s, m.end) {
		return "", -1, false, fmt.Errorf("no end marker in output")
	}
	if !strings.Contains(s, m.begin) {
		return "", -1, false, fmt.Errorf("no begin marker in output")
	}
	lines, code, truncated := scanNumbered(s, m, minEpoch)
	return strings.Join(lines, "\n"), code, truncated, nil
}

// frameSplit breaks a painted row into its columns. koko renders the asset's
// terminal inside a tmux pane, and tmux happily puts several short lines on one
// physical row, separated by frame bars:
//
//	││   1	hostname││   2	Linux││
//
// So a row is not a line of output; it is a set of columns, and the `cat -n`
// numbering injected by Exec is what puts them back in order.

// rowCandidate is a place in a column where a numbered row may start.
type rowCandidate struct {
	// start is where the row's prefix begins.
	start int
}

// cursorMoveIndex returns the index of the next cursor-positioning escape
// sequence in s, or -1.
//
// It marks the end of a row: tmux moves the cursor to the next pane row
// and writes there, so everything past it belongs to another row.
var cursorMoveRe = regexp.MustCompile(`\x1b\[[0-9;]*H`)

func cursorMoveIndex(s string) int {
	loc := cursorMoveRe.FindStringIndex(s)
	if loc == nil {
		return -1
	}
	return loc[0]
}

// frameBarLen returns 3 when a tmux frame bar rune (│, ┃ or ║ — all
// three-byte UTF-8 starting with 0xE2) starts at s[i], and 0 otherwise.
func frameBarLen(s string, i int) int {
	if i+2 < len(s) && s[i] == 0xE2 {
		b1, b2 := s[i+1], s[i+2]
		if (b1 == 0x94 && (b2 == 0x82 || b2 == 0x83)) || (b1 == 0x95 && b2 == 0x91) {
			return 3
		}
	}
	return 0
}

// appendFrameColumns appends the non-empty columns of one painted row to dst,
// splitting on runs of frame bars (│ ┃ ║) without a regexp. This runs for
// every painted line of every settle poll — the regexp Split and its
// per-column allocations were most of the scan's garbage.
const (
	frameTrimCutset  = " ─━╭╮╰╯╔╗╚╝┌┐└┘\t"
	frameDecorCutset = "─━═╭╮╰╯╔╗╚╝┌┐└┘ "
	// The raw cutsets add the space mark: an unreplaced mark stands for a
	// space, so trimming has to treat it as one.
	frameRawTrimCutset  = frameTrimCutset + spaceMark
	frameRawDecorCutset = frameDecorCutset + spaceMark
)

func appendFrameColumns(dst []string, row string) []string {
	return appendFrameColumnsMode(dst, row, true)
}

// appendRawFrameColumns is the settle scan's form: space marks (\x1e) stay
// in place instead of being restored to a fresh string per column. The scan
// sees the same rows painted again on every repaint (a 60-row result can
// arrive in ~30 repaints), so restoring only the rows actually kept turns
// ~1200 allocations per poll into ~40.
func appendRawFrameColumns(dst []string, row string) []string {
	return appendFrameColumnsMode(dst, row, false)
}

func appendFrameColumnsMode(dst []string, row string, restore bool) []string {
	start := 0
	for i := 0; i < len(row); {
		if frameBarLen(row, i) == 0 {
			i++
			continue
		}
		dst = appendFrameColumn(dst, row[start:i], restore)
		for i < len(row) && frameBarLen(row, i) > 0 {
			i += 3
		}
		start = i
	}
	return appendFrameColumn(dst, row[start:], restore)
}

// appendFrameColumn appends one trimmed column, or nothing when it is blank
// or only frame decoration. A plain helper rather than a closure: the closure
// captured dst and escaped to the heap once per painted line.
func appendFrameColumn(dst []string, col string, restore bool) []string {
	trim, decor := frameTrimCutset, frameDecorCutset
	if restore {
		if strings.IndexByte(col, spaceMark[0]) >= 0 {
			col = strings.ReplaceAll(col, spaceMark, " ")
		}
	} else {
		trim, decor = frameRawTrimCutset, frameRawDecorCutset
	}
	col = strings.Trim(col, trim)
	if col == "" {
		return dst
	}
	if strings.Trim(col, decor) == "" {
		return dst
	}
	return append(dst, col)
}

// restoreSpaces turns the space marks back into spaces — only the rows that
// survived the scan pay for it (see appendRawFrameColumns).
func restoreSpaces(s string) string {
	if strings.IndexByte(s, spaceMark[0]) < 0 {
		return s
	}
	return strings.ReplaceAll(s, spaceMark, " ")
}

// numberedPos is the allocation-free form of numberedLine's submatch
// indexes: byte offsets within the segment the match was attempted on.
type numberedPos struct {
	epochStart, epochEnd int
	idxStart, idxEnd     int // idxStart < 0 when the "-<idx>" part is absent
	textStart            int
}

// matchNumberedAt matches numberedLine at the start of s without the regexp
// engine (optional leading whitespace, the epoch number, an optional
// "-<idx>", '@', then the text). The settle scan runs one match per segment
// of every painted row, and the submatch-index slice was one allocation per
// candidate; a differential test pins this to numberedLine.
func matchNumberedAt(s string) (numberedPos, bool) {
	i := 0
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\f', '\r':
			i++
			continue
		}
		break
	}
	epochStart := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == epochStart {
		return numberedPos{}, false
	}
	epochEnd := i
	idxStart, idxEnd := -1, -1
	if i < len(s) && s[i] == '-' {
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > i+1 {
			idxStart, idxEnd = i+1, j
			i = j
		}
	}
	if i >= len(s) || s[i] != '@' {
		return numberedPos{}, false
	}
	return numberedPos{epochStart: epochStart, epochEnd: epochEnd, idxStart: idxStart, idxEnd: idxEnd, textStart: i + 1}, true
}

// rowIsOursAt says whether a numbered row belongs to this command.
//
// m is matchNumberedAt on the segment that starts at base in col (the index
// form, so the hot scan never materialises submatch strings).
//
// Every row this tool writes carries the epoch of the command that wrote
// it, so a row WITHOUT an epoch (the optional -idx absent) is not one of
// ours: it can only be a piece of the output that happens to look like a
// row (a colour-highlighted "2024@foo", say), and letting it in would
// replace the real row with a fragment of the output — silently.
//
// A row with an OLDER epoch belongs to an earlier command: it is scrollback
// on the pane, not this answer.
//
// The plain form is still accepted when the caller does not know the epoch
// (minEpoch == 0), which is the case in the tests that pin the shape of a
// row.
func rowIsOursAt(col string, base int, m numberedPos, minEpoch int) bool {
	if m.idxStart < 0 {
		return minEpoch == 0
	}
	ep, err := strconv.Atoi(col[base+m.epochStart : base+m.epochEnd])
	return err == nil && ep >= minEpoch
}

// numberedCandidates returns every place in the column where a numbered row
// could start.
//
// Why it exists. The screen buffer is the RAW STREAM, not a rendered
// screen: tmux moves the cursor with an escape sequence and writes the row
// where it lands, so a row can end up on the same stream line as the status
// bar that was repainted just before it:
//
//	^[[50;1H^[[2Kctrl+b:…ssh://opsuser@node-071^[[14;1H…^[[?25h1000-2@node
//
// The numbered row is at the END of that line, and the row matcher wants a
// column that STARTS with the number — so the row was dropped, the answer
// came back with an exit code and no output at all, and the pane looked
// healthy.
//
// Measured on 2026-10-28: one answer in sixteen was empty, on a fresh
// session (where the pane still repaints the status bar around the first
// command).
//
// The rule: a numbered row starts at a SEGMENT BOUNDARY — right after an
// escape sequence — and the FIRST such boundary that carries a row wins.
//
// The FIRST, not the last: the output itself can contain something that
// looks like a row. A colour-highlighted match (grep --color on "2024@foo")
// is a segment of its own, and taking the last match would let it take the
// row's place — the answer would carry the highlighted fragment instead of
// the command's output, silently.
func numberedCandidates(col string) []rowCandidate {
	var out []rowCandidate
	for i := 0; i < len(col); {
		end := segmentEnd(col, i)
		if _, ok := matchNumberedAt(col[i:end]); ok {
			out = append(out, rowCandidate{start: i})
		}
		i = end
	}
	return out
}

// segmentEnd returns the index just past the segment that starts at i.
//
// A segment ends where the next escape sequence begins (or at the end of
// the string), and the escape sequence is consumed WHOLE — including the
// shapes that are not CSI:
//
//   - ESC [ … final    a CSI (cursor moves, colours, the cursor style)
//   - ESC ] … BEL|ST   an OSC (the window title!) — left unconsumed, its
//     text would start the next segment, and the row after it would not
//     look like a row
//   - ESC ( B etc.     a charset selection — two bytes
//   - ESC M, ESC 7 …   a single-byte escape — two bytes. The second byte
//     has to be consumed as well: a digit there would otherwise start the
//     next segment looking like a row.
func segmentEnd(s string, i int) int {
	// The segment runs to the next escape sequence, and the escape sequence
	// is part of it: the text after the escape starts the NEXT segment,
	// which is what lets a row be found at the start of a segment.
	j := i
	for j < len(s) && s[j] != 0x1b {
		j++
	}
	if j >= len(s) {
		return len(s)
	}
	if j+1 >= len(s) {
		return len(s)
	}
	j++
	switch s[j] {
	case '[':
		// CSI: parameter bytes, then intermediate bytes, then a final byte.
		j++
		for j < len(s) && s[j] >= 0x30 && s[j] <= 0x3f {
			j++
		}
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		// The final byte is only consumed when it really is one: a
		// malformed sequence must not eat a byte of the text.
		if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
			j++
		}
		return j
	case ']':
		// OSC: the text runs to BEL or ST.
		for j++; j < len(s); j++ {
			if s[j] == 0x07 {
				j++
				break
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				j += 2
				break
			}
		}
		return j
	case '(', ')', '*', '+', '-', '.', '/':
		// A charset selection (ESC ( B): two bytes.
		return j + 2
	default:
		// A single-byte escape (ESC M, ESC 7, …): two bytes.
		return j + 1
	}
}

// numberedLine matches one "cat -n" line: leading spaces, the number, a tab,
// then the text.
// numberedLine matches one line of the `cat -n | tr '\t' '@'` pipeline:
// leading spaces, the line number, the '@' separator, then the text.
//
// The separator is the literal '@' because that is what Exec converts the tab
// into; matching whitespace here would fail against a real screen, where tmux
// has already collapsed the tab away.
var numberedLine = regexp.MustCompile(`^\s*(\d+)(?:-(\d+))?@(.*)$`)

// cleanFrame removes the frame decoration from a painted row and returns its
// columns, each already trimmed.
// cleanFrameColumns removes the frame decoration from a painted row and
// returns its columns, each already trimmed.
func cleanFrameColumns(row string) []string {
	return appendFrameColumns(nil, row)
}

// Close exits the asset shell and tears the session down.

// ansiRe matches the escape sequences a terminal emits.
//
// The CSI part takes the intermediate bytes into account: "ESC[0 q" (the
// cursor style) is a CSI whose parameters are followed by a SPACE, and a
// pattern that only knows about digits leaves it in the text. That leak was
// hidden for a long time because a column starting with an escape sequence
// never matched the row matcher at all — the row was dropped, and the
// escape never reached an answer.
//
// The cost of taking the intermediate bytes: a payload that contains a bare
// "ESC[" followed by a space and a letter has those three characters eaten.
// It is a trade against leaving a cursor-style sequence in the answer, and
// the trade is worth it — a dropped row is a lost answer, while this costs
// three characters of an output that has to contain a raw escape to be
// affected at all.

func stripANSI(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 && strings.IndexByte(s, '\r') < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == '\r' {
			i++
			continue
		}
		if c == 0x1b {
			if n := ansiSeqLen(s[i:]); n > 0 {
				i += n
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// ansiSeqLen returns the length of the ANSI escape sequence at the start of
// s, or 0 when s does not begin one. It mirrors the shapes the old regexp
// recognised: CSI (params, intermediates, final), OSC (to BEL or ST), the
// charset selections ESC ( A|B|0 / ESC ) A|B|0, and ESC = / ESC >. A
// malformed sequence is left in the text, the same way the regexp left it.
func ansiSeqLen(s string) int {
	if len(s) < 2 || s[0] != 0x1b {
		return 0
	}
	switch s[1] {
	case '[':
		i := 2
		for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
			i++
		}
		for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
			i++
		}
		if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
			return i + 1
		}
		return 0
	case ']':
		for i := 2; i < len(s); i++ {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
		}
		return 0
	case '(', ')':
		if len(s) >= 3 && (s[2] == 'A' || s[2] == 'B' || s[2] == '0') {
			return 3
		}
		return 0
	case '=', '>':
		return 2
	}
	return 0
}

// tail is the LAST n characters of a string, after trimming the edges.
//
// The cut itself is stringx.LastN — 保尾截断（丢前缀留后缀），rune 边界
// 不切半个多字节字符；an error message about a screen wants the END of
// the screen, which is exactly what LastN is for. The TrimSpace stays
// here: a screen frame ends in blank lines, and a trailing newline in an
// error message reads like the message continued.
func tail(s string, n int) string {
	return stringx.LastN(strings.TrimSpace(s), n, "...")
}
