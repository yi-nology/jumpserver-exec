package koko

// Differential tests for the hand-written replacements of the settle scan's
// regexps (matchNumberedAt, stripANSI, cleanFrameColumns) and the FNV
// signature. Each compares the fast path with the regexp (or hash/fnv) it
// replaced, on fixed cases and on a fixed pseudo-random sample — so a
// "simplification" that changes what is accepted or stripped has to answer
// for it.

import (
	"hash/fnv"
	"math/rand"
	"regexp"
	"strings"
	"testing"
)

var numberedRefRe = regexp.MustCompile(`^\s*(\d+)(?:-(\d+))?@(.*)$`)

func TestMatchNumberedAtMatchesRegexp(t *testing.T) {
	cases := []string{
		"", " ", "abc", "2node", "1@node", "   1@node", "   12@lots of spaces",
		"  999@value", "12-34@text", " 12-34@text", "12-@text", "12-@", "@text",
		"   12@", "12@", "\t12-3@x", "  12-x@y", "12-34-56@x", "0012@x",
		"-12@x", "12x@y", "12 @x", " 12 -3@x", "12-3 @x", "\n 12@x",
	}
	check := func(in string) {
		loc := numberedRefRe.FindStringSubmatchIndex(in)
		m, ok := matchNumberedAt(in)
		if (loc != nil) != ok {
			t.Fatalf("matchNumberedAt(%q) ok=%v, regexp=%v", in, ok, loc != nil)
		}
		if !ok {
			return
		}
		if m.epochStart != loc[2] || m.epochEnd != loc[3] {
			t.Fatalf("matchNumberedAt(%q) epoch = [%d,%d), regexp [%d,%d)", in, m.epochStart, m.epochEnd, loc[2], loc[3])
		}
		if loc[4] < 0 {
			if m.idxStart >= 0 {
				t.Fatalf("matchNumberedAt(%q) has idx, regexp has none", in)
			}
		} else if m.idxStart != loc[4] || m.idxEnd != loc[5] {
			t.Fatalf("matchNumberedAt(%q) idx = [%d,%d), regexp [%d,%d)", in, m.idxStart, m.idxEnd, loc[4], loc[5])
		}
		if m.textStart != loc[6] {
			t.Fatalf("matchNumberedAt(%q) textStart=%d, regexp=%d", in, m.textStart, loc[6])
		}
	}
	for _, c := range cases {
		check(c)
	}
	rng := rand.New(rand.NewSource(7))
	alphabet := []byte(" \t0123456789-@abcxyz")
	for i := 0; i < 2000; i++ {
		n := rng.Intn(16)
		b := make([]byte, n)
		for j := range b {
			b[j] = alphabet[rng.Intn(len(alphabet))]
		}
		check(string(b))
	}
}

var ansiRefRe = regexp.MustCompile(`\x1b\[[\x30-\x3f]*[\x20-\x2f]*[\x40-\x7e]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][AB0]|\x1b[=>]`)

func stripANSIRef(s string) string {
	return strings.ReplaceAll(ansiRefRe.ReplaceAllString(s, ""), "\r", "")
}

func TestStripANSIMatchesRegexp(t *testing.T) {
	cases := []string{
		"", "hello", "hello\r\n", "\x1b[?1000l\x1b]8;;\x1b\\hello\r\x1b[K",
		"\x1b[0 qtext", "\x1b]0;title\x07body", "\x1b(Babc", "\x1b)0xyz",
		"\x1b=abc", "\x1b>abc", "\x1b", "\x1b[", "\x1b[123", "\x1b]title",
		"\x1b]a\x1bX", "\x1b[1;2;3Hok\x1b[?25h",
	}
	check := func(in string) {
		if got, want := stripANSI(in), stripANSIRef(in); got != want {
			t.Fatalf("stripANSI(%q) = %q, regexp gives %q", in, got, want)
		}
	}
	for _, c := range cases {
		check(c)
	}
	tokens := []string{"\x1b", "[", "]", "(", ")", "=", ">", "0", "1", "A", "B", "a", "z",
		" ", "\\", "\x07", "\r", ";", "?", "m", "\x1b\\"}
	rng := rand.New(rand.NewSource(11))
	for i := 0; i < 2000; i++ {
		var b strings.Builder
		for k := 0; k < rng.Intn(8); k++ {
			b.WriteString(tokens[rng.Intn(len(tokens))])
		}
		check(b.String())
	}
}

var frameRefRe = regexp.MustCompile(`[│┃║]+`)

func cleanFrameColumnsRef(row string) []string {
	var out []string
	for _, col := range frameRefRe.Split(row, -1) {
		col = strings.ReplaceAll(col, spaceMark, " ")
		col = strings.Trim(col, " ─━╭╮╰╯╔╗╚╝┌┐└┘\t")
		if col == "" {
			continue
		}
		if strings.Trim(col, "─━═╭╮╰╯╔╗╚╝┌┐└┘ ") == "" {
			continue
		}
		out = append(out, col)
	}
	return out
}

func TestCleanFrameColumnsMatchesRegexp(t *testing.T) {
	check := func(in string) {
		got, want := cleanFrameColumns(in), cleanFrameColumnsRef(in)
		if len(got) != len(want) {
			t.Fatalf("cleanFrameColumns(%q) = %q, regexp gives %q", in, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("cleanFrameColumns(%q)[%d] = %q, regexp gives %q", in, i, got[i], want[i])
			}
		}
	}
	cases := []string{
		"││   1 node││   2 opsuser││",
		"││" + spaceMark + spaceMark + "2@" + spaceMark + "node" + spaceMark + spaceMark + "││",
		"", "│", "│││", "a│b┃c║d", " ─━╭╮╰╯╔╗╚╝┌┐└┘ ",
		"│x\r│y│z",
	}
	for _, c := range cases {
		check(c)
	}
	tokens := []string{"│", "┃", "║", " ", "─", "━", "═", "╭", "╮", "╰", "╯", "┌", "┐", "└", "┘",
		"a", "1", "@", spaceMark, "\t", "node"}
	rng := rand.New(rand.NewSource(13))
	for i := 0; i < 2000; i++ {
		var b strings.Builder
		for k := 0; k < rng.Intn(10); k++ {
			b.WriteString(tokens[rng.Intn(len(tokens))])
		}
		check(b.String())
	}
}

func TestFNV1a64MatchesHashFnv(t *testing.T) {
	for _, s := range []string{"", "a", "hello", "\x00\xff", "line one"} {
		h := fnv.New64a()
		_, _ = h.Write([]byte(s))
		if got := fnv1a64(fnvOffset64, s); got != h.Sum64() {
			t.Fatalf("fnv1a64(%q) = %d, hash/fnv gives %d", s, got, h.Sum64())
		}
	}
}

func TestResultSignatureMatchesHashFnv(t *testing.T) {
	capture := syntheticCapture(42, 30, 1000)
	m := newMarks()
	rows, code, fp := resultSignature(capture, m, 1000)
	r, c, _ := scanNumbered(capture, m, 1000)
	if rows != len(r) || code != c {
		t.Fatalf("resultSignature = (%d, %d), scanNumbered = (%d, %d)", rows, code, len(r), c)
	}
	h := fnv.New64a()
	for _, line := range r {
		_, _ = h.Write([]byte(line))
		_, _ = h.Write([]byte{0})
	}
	if fp != h.Sum64() {
		t.Fatalf("fingerprint = %d, hash/fnv gives %d", fp, h.Sum64())
	}
}
