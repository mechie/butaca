package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
)

// tinyBackup writes an AntennaPod-shaped backup with two invented feeds:
// one heard in 2025 and 2026, one never heard.
func tinyBackup(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "AntennaPodBackup.db")
	d, err := driver.Open("file:" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{
		`CREATE TABLE Feeds (id INTEGER PRIMARY KEY, title TEXT, custom_title TEXT, download_url TEXT, author TEXT, link TEXT, state INTEGER)`,
		`CREATE TABLE FeedItems (id INTEGER PRIMARY KEY, title TEXT, pubDate INTEGER, read INTEGER, feed INTEGER)`,
		`CREATE TABLE FeedMedia (id INTEGER PRIMARY KEY, duration INTEGER, played_duration INTEGER, last_played_time INTEGER,
			playback_completion_date INTEGER, feeditem INTEGER)`,
		`INSERT INTO Feeds VALUES (1, 'Harbor Talk', NULL, 'https://feeds.example.com/harbor.rss', 'Example Audio', NULL, 0),
			(2, 'Quiet Feed', NULL, 'https://feeds.example.com/quiet.rss', NULL, NULL, 0)`,
		// 2025-06-01 and 2026-06-01, noon UTC; one unplayed episode.
		`INSERT INTO FeedItems VALUES (1, 'A', 1748000000000, 1, 1), (2, 'B', 1780000000000, 1, 1), (3, 'C', 1780000000000, 0, 1),
			(4, 'D', 1780000000000, 0, 2)`,
		`INSERT INTO FeedMedia VALUES (1, 3600000, 3600000, 1748779200000, 1748779200000, 1),
			(2, 3600000, 3600000, 1780315200000, 1780315200000, 2), (3, 3600000, 0, 0, 0, 3), (4, 3600000, 0, 0, 0, 4)`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestImportAntennaPodCmd(t *testing.T) {
	_, backups := testEnv(t)
	// Snapshots are named by the second: clear them between runs.
	clearSnapshots := func() {
		files, _ := os.ReadDir(backups)
		for _, f := range files {
			os.Remove(filepath.Join(backups, f.Name()))
		}
	}
	t.Setenv("TZ", "UTC")
	backup := tinyBackup(t)
	for _, args := range [][]string{
		{backup},                           // no login
		{"-login", "alex@example.com"},     // no file
		{"-plan", "-login", "a@b", backup}, // -plan takes no login
		{"-rollback", "-login", "a@b", backup},
		{"-dry-run", "-rollback", "-login", "a@b"},
	} {
		if code, _, _ := runCmd(t, append([]string{"import", "antennapod"}, args...)...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}

	if code, _, _ := runCmd(t, "import", "keep"); code != 2 {
		t.Errorf("import keep: exit %d", code)
	}

	code, out, errOut := runCmd(t, "import", "antennapod", "-plan", backup)
	if code != 0 || !strings.Contains(out, `"title": "Harbor Talk"`) || !strings.Contains(errOut, "1 podcasts listened to, 1 never") {
		t.Fatalf("plan: %d\n%s\n%s", code, out, errOut)
	}

	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	code, out, errOut = runCmd(t, "import", "antennapod", "-login", "alex@example.com", "-dry-run", backup)
	if code != 0 || !strings.Contains(out, "would import (dry run): 1 podcasts") || !strings.Contains(out, "2025+ 2026+") ||
		!strings.Contains(out, "never listened to (skipped): Quiet Feed") || strings.Contains(out, "snapshot") {
		t.Fatalf("dry run: %d\n%s\n%s", code, out, errOut)
	}
	// Neither the dry run nor a rollback for a login not seen yet makes
	// its user.
	if code, out, errOut := runCmd(t, "import", "antennapod", "-rollback", "-login", "robin@example.com"); code == 0 ||
		!strings.Contains(errOut, "no user with that login") || strings.Contains(out, "snapshot") {
		t.Errorf("rollback for an unknown login: %d\n%s\n%s", code, out, errOut)
	}
	if code, out, _ := runCmd(t, "sql", "-json", "SELECT count(*) AS users FROM users"); code != 0 || !strings.Contains(out, `"users": 0}`) {
		t.Fatalf("users after a dry run: %s", out)
	}
	code, out, errOut = runCmd(t, "import", "antennapod", "-login", "alex@example.com", backup)
	if code != 0 || !strings.Contains(out, "snapshot") || !strings.Contains(out, "1 new entries, 1 new passes, 0 passes with empty dates filled, 2 new years (marked +)") {
		t.Fatalf("import: %d\n%s\n%s", code, out, errOut)
	}
	clearSnapshots()
	code, out, errOut = runCmd(t, "import", "antennapod", "-login", "alex@example.com", backup)
	if code != 0 || !strings.Contains(out, "0 new entries, 0 new passes, 0 passes with empty dates filled, 0 new years (marked +)") || !strings.Contains(out, "imported") {
		t.Fatalf("again: %d\n%s\n%s", code, out, errOut)
	}
	code, out, _ = runCmd(t, "sql", "SELECT started, status, ongoing FROM passes")
	if code != 0 || !strings.Contains(out, "2025-06-01") || !strings.Contains(out, "in_progress") {
		t.Errorf("pass: %s", out)
	}
	clearSnapshots()
	code, out, _ = runCmd(t, "import", "antennapod", "-rollback", "-login", "alex@example.com")
	if code != 0 || !strings.Contains(out, "moved 1 imported entries") || strings.Contains(out, "kept") {
		t.Errorf("rollback: %d %s", code, out)
	}
	// The backup itself was only read.
	if files, _ := os.ReadDir(filepath.Dir(backup)); len(files) != 1 {
		t.Errorf("files next to the backup: %v", files)
	}
}
