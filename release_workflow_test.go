package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// release.yml must run the version guard against the pushed tag AND assert
// the built Version before building: a wrong tag must fail the release build
// instead of publishing a binary that reports another version.
func TestReleaseWorkflowGatesTheVersionAgainstTheTag(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	workflow := string(b)
	if !strings.Contains(workflow, "JMS_RELEASE_TAG: ${{ github.ref_name }}") {
		t.Error("release.yml does not pass JMS_RELEASE_TAG to the test job: the version guard cannot run")
	}
	if !strings.Contains(workflow, "Verify the version matches the release tag") {
		t.Error("release.yml has no build-time Version-vs-tag assertion")
	}
	if !strings.Contains(workflow, "GITHUB_REF_NAME") {
		t.Error("release.yml's version assertion does not compare against the pushed tag")
	}
}
