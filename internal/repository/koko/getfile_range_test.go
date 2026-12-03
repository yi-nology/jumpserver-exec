package koko

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// getFileBackend answers the two commands GetFileRange runs and serves the
// bytes. It records the commands so a test can prove a windowed read does
// NOT hash the whole file (the hash would never be comparable anyway).
type getFileBackend struct {
	fakeBackend
	content  []byte
	hash     string
	shaCalls int
	commands []string
}

func (b *getFileBackend) Exec(command string, _ time.Duration) (string, int, bool, error) {
	b.commands = append(b.commands, command)
	switch {
	case strings.HasPrefix(command, "wc -c"):
		return fmt.Sprintf("%d", len(b.content)), 0, false, nil
	case strings.HasPrefix(command, "sha256sum"):
		b.shaCalls++
		return b.hash, 0, false, nil
	}
	return "", 0, false, nil
}

func (b *getFileBackend) PullBytes(_ string, start, total int64, _ time.Duration) ([]byte, error) {
	end := start + total
	if end > int64(len(b.content)) {
		end = int64(len(b.content))
	}
	if start >= int64(len(b.content)) {
		return nil, nil
	}
	return b.content[start:end], nil
}

func TestGetFileRangeFullReadVerifiesTheWholeFile(t *testing.T) {
	content := []byte("hello-from-jmsx-probe\n")
	b := &getFileBackend{content: content, hash: Sha256Prefix(content)}
	s := &Session{backend: b, asset: "node-071"}
	res, err := s.GetFileRange("/tmp/f", "", 0, 0, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !res.ChecksumMatch || res.Truncated {
		t.Fatalf("full read: checksum_match=%v truncated=%v, want true/false", res.ChecksumMatch, res.Truncated)
	}
	if b.shaCalls != 1 || res.RemoteSHA256 == "" {
		t.Fatalf("full read must hash the host's file once: calls=%d remote=%q", b.shaCalls, res.RemoteSHA256)
	}
}

func TestGetFileRangeWindowDoesNotCompareTheWholeFileHash(t *testing.T) {
	content := []byte("hello-from-jmsx-probe\n")
	b := &getFileBackend{content: content, hash: Sha256Prefix(content)}
	s := &Session{backend: b, asset: "node-071"}
	res, err := s.GetFileRange("/tmp/f", "", 6, 5, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Content) != "from-" {
		t.Fatalf("window content = %q, want %q", res.Content, "from-")
	}
	if res.ChecksumMatch || res.RemoteSHA256 != "" {
		t.Fatalf("a window cannot match the whole-file hash: match=%v remote=%q",
			res.ChecksumMatch, res.RemoteSHA256)
	}
	if b.shaCalls != 0 {
		t.Fatalf("a windowed read ran sha256sum %d time(s); the hash is not comparable and costs a round trip", b.shaCalls)
	}
	if !res.Truncated {
		t.Fatal("a window is not the whole file: truncated must be true")
	}
}

// Asking for more than the file holds is still a whole-file read. The
// decision comes from what was read, not from the request shape.
func TestGetFileRangeLengthPastEOFIsStillWhole(t *testing.T) {
	content := []byte("hello-from-jmsx-probe\n")
	b := &getFileBackend{content: content, hash: Sha256Prefix(content)}
	s := &Session{backend: b, asset: "node-071"}
	res, err := s.GetFileRange("/tmp/f", "", 0, 1000, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Whole || !res.ChecksumMatch || res.Truncated {
		t.Fatalf("whole=%v checksum_match=%v truncated=%v, want true/true/false",
			res.Whole, res.ChecksumMatch, res.Truncated)
	}
}
