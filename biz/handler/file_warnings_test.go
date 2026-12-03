package handler

import (
	"strings"
	"testing"

	"github.com/yi-nology/jumpserver-exec/internal/repository/koko"
)

// A window is not a truncated download and its checksum is not comparable
// with the whole file: warning about either made a correct range read look
// corrupt.
func TestGetFileWarningsOnlyForWholeFileReads(t *testing.T) {
	window := &koko.GetResult{Bytes: 5, Available: 22, Truncated: true}
	if got := getFileWarnings(window, false); len(got) != 0 {
		t.Fatalf("windowed read warned: %v", got)
	}
	mismatch := &koko.GetResult{Bytes: 22, Available: 22}
	got := getFileWarnings(mismatch, true)
	if len(got) != 1 || !strings.Contains(got[0], "checksum") {
		t.Fatalf("whole-file checksum mismatch warnings = %v", got)
	}
	intact := &koko.GetResult{Bytes: 22, Available: 22, ChecksumMatch: true}
	if got := getFileWarnings(intact, true); len(got) != 0 {
		t.Fatalf("intact whole file warned: %v", got)
	}
}
