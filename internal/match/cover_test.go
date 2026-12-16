package match

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

// TestRemoveCover deletes the upload an accepted match dropped, quietly,
// and only that: nothing when none was dropped or there's no covers
// folder, and a logged error when the file can't go.
func TestRemoveCover(t *testing.T) {
	var log bytes.Buffer
	dir := t.TempDir()
	m := &Matcher{Refresh: &refresh.Refresher{Covers: covers.New(dir, "test", slog.New(slog.DiscardHandler))},
		Log: slog.New(slog.NewTextHandler(&log, nil))}
	upload := strings.Repeat("d", 26) + ".jpg"
	if err := os.WriteFile(filepath.Join(dir, upload), []byte("\xff\xd8\xff"), 0o600); err != nil {
		t.Fatal(err)
	}

	m.removeCover(store.AcceptResult{})
	(&Matcher{Log: m.Log}).removeCover(store.AcceptResult{DroppedCover: upload})
	if _, err := os.Stat(filepath.Join(dir, upload)); err != nil {
		t.Fatalf("removed without a dropped cover or a folder: %v", err)
	}
	m.removeCover(store.AcceptResult{DroppedCover: upload})
	if _, err := os.Stat(filepath.Join(dir, upload)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("upload still there: %v", err)
	}
	if log.Len() != 0 {
		t.Errorf("logged: %s", log.String())
	}
	m.removeCover(store.AcceptResult{DroppedCover: "../elsewhere.jpg"})
	if !strings.Contains(log.String(), "removing the custom work's cover") {
		t.Errorf("a refused name isn't logged: %q", log.String())
	}
}
