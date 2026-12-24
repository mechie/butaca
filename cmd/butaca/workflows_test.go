package main

import (
	"os"
	"regexp"
	"testing"
)

// TestTrufflehogImage checks that security.yml scans with the image of the
// release its trufflehog action is pinned to: Dependabot bumps only the
// action.
func TestTrufflehogImage(t *testing.T) {
	src, err := os.ReadFile("../../.github/workflows/security.yml")
	if err != nil {
		t.Fatal(err)
	}
	pin := func(what, pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindAllSubmatch(src, -1)
		if len(m) != 1 {
			t.Fatalf("security.yml pins %d trufflehog %s, want 1", len(m), what)
		}
		return string(m[0][1])
	}
	action := pin("actions by commit, with the version in a comment",
		`(?m)^\s*- uses: trufflesecurity/trufflehog@[0-9a-f]{40} # v(\S+)\s*$`)
	image := pin("images by version and digest",
		`(?m)^\s*version: (\S+)@sha256:[0-9a-f]{64}\s*$`)
	if action != image {
		t.Errorf("the trufflehog action is %s but its image is %s; give the image the action's version, and that version's digest", action, image)
	}
}
