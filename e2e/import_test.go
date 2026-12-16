package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// The demo library, exported from Settings and imported into a second
// user's brand-new one from Home's notice: Home says what came in, and
// offers no import any more.
func TestImportExport(t *testing.T) {
	s := start(t, seeded, withEnv("BUTACA_ALLOWED_LOGINS="+login+","+emptyLogin))
	s.open("/settings")
	file := step(s, "download the export", chromedp.Evaluate[string](
		`fetch(document.querySelector('a[href="/export/json"]').href).then(r => r.text())`, chromedp.EvalAwaitPromise))
	if !strings.Contains(file, `"butaca-export"`) {
		t.Fatalf("not an export: %.200s", file)
	}
	path := filepath.Join(t.TempDir(), "butaca-export.json")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	s.open("/")
	if s.count(`a[href="/import"]`) != 0 {
		t.Error("Home offers an import to a library that isn't brand-new")
	}
	s.open("/import")
	if s.count(`input[name=file]`) != 0 {
		t.Error("a library that isn't empty gets the form")
	}

	e := s.as(emptyLogin)
	e.open("/")
	e.tapToLoad(`a[href="/import"]`)
	step(e, "pick the export", chromedp.SetUploadFiles(`input[name=file]`, []string{path}))
	e.tapToLoad(`[data-hook=import]`)
	if p := e.path(); p != "/" {
		t.Fatalf("after importing: %s", p)
	}
	e.wantContains(`[data-toast]`, "Imported ")
	if e.count(`a[href="/import"]`) != 0 {
		t.Error("Home still offers an import")
	}
	e.open("/import")
	if e.count(`input[name=file]`) != 0 {
		t.Error("the form shows after importing")
	}
}
