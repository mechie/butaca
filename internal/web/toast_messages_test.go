package web

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// A toast whose message isn't in toastMessages is dropped, its Undo too.
func TestToastMessagesListed(t *testing.T) {
	t.Parallel()
	inSummary := []string{"toast.already_backlogged", "toast.now_backlogged", "toast.with", "toast.no_score", "toast.passes_moved", "toast.plays_moved", "toast.score_kept", "toast.counted_once"}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	id := regexp.MustCompile(`"(toast\.[a-z_]+)"`)
	for _, f := range files {
		src, err := os.ReadFile(f) // #nosec G304 -- this package's own files
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range id.FindAllStringSubmatch(string(src), -1) {
			if !slices.Contains(toastMessages, m[1]) && !slices.Contains(inSummary, m[1]) {
				t.Errorf("%s: %s isn't in toastMessages", f, m[1])
			}
		}
	}
}
