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
	mismatch := &koko.GetResult{
		Bytes: 22, Available: 22,
		RemoteSHA256: "0123456789abcdef", LocalSHA256: "fedcba9876543210",
	}
	got := getFileWarnings(mismatch, true)
	if len(got) != 1 || !strings.Contains(got[0], "checksum") || !strings.Contains(got[0], "not intact") {
		t.Fatalf("whole-file checksum mismatch warnings = %v", got)
	}
	intact := &koko.GetResult{Bytes: 22, Available: 22, RemoteSHA256: "0123456789abcdef", ChecksumMatch: true}
	if got := getFileWarnings(intact, true); len(got) != 0 {
		t.Fatalf("intact whole file warned: %v", got)
	}
}

// A host that cannot compute a checksum (sha256sum missing, read failed)
// leaves RemoteSHA256 empty. That is "not verified", NOT "corrupt": claiming
// a complete file was damaged is worse than saying it could not be checked.
func TestGetFileWarningsDistinguishesUnverifiedFromCorrupt(t *testing.T) {
	unverified := &koko.GetResult{Bytes: 22, Available: 22}
	got := getFileWarnings(unverified, true)
	if len(got) != 1 {
		t.Fatalf("unverified whole file warnings = %v, want one explanation", got)
	}
	if !strings.Contains(got[0], "could not") || strings.Contains(got[0], "not intact") {
		t.Fatalf("warning %q should say the checksum could not be read, not that the file is corrupt", got[0])
	}
}
