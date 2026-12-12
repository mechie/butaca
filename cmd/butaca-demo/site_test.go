package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A release that changes only the app still changes the worker, or
// browsers keep the worker they have and the app it runs.
func TestSiteWorkerNamesTheApp(t *testing.T) {
	worker := func(app string) []byte {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "demo"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "demo", "butaca.wasm"), []byte(app), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := buildSite(t.Context(), dir, filepath.Join("..", "..", "site")); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "sw.js"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if bytes.Equal(worker("one release"), worker("the next")) {
		t.Error("two apps get the same worker")
	}
}
