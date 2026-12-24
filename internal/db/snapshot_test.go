package db

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSnapshot(t *testing.T) {
	db, _ := migrated(t)
	mustExec(t, db, `CREATE TABLE t(x)`)
	mustExec(t, db, `INSERT INTO t VALUES ('kept')`)

	dir := t.TempDir()
	now := time.Date(2026, 3, 14, 3, 30, 0, 0, time.UTC)
	path, err := Snapshot(t.Context(), db, dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "butaca-20260314-033000Z.sqlite3"); path != want {
		t.Errorf("path %s, want %s", path, want)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("backup dir has %d files, want only the snapshot", len(entries))
	}
	// Only the owner reads it, whatever the umask: it is every user's data.
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("snapshot mode %v, err %v", fi.Mode(), err)
	}

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := scalar[string](t, s, `SELECT x FROM t`); got != "kept" {
		t.Errorf("snapshot has %q", got)
	}

	// A second snapshot in the same second takes the next second's name,
	// and leaves the first alone.
	before, _ := os.ReadFile(path)
	mustExec(t, db, `INSERT INTO t VALUES ('later')`)
	second, err := Snapshot(t.Context(), db, dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "butaca-20260314-033001Z.sqlite3"); second != want {
		t.Errorf("second snapshot %s, want %s", second, want)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, before) {
		t.Error("the second snapshot changed the first")
	}
	if snaps, err := ListSnapshots(dir, time.UTC); err != nil || len(snaps) != 2 || snaps[0].Path != second {
		t.Errorf("snapshots, newest first: %v %v", snaps, err)
	}
}

// Two processes that take one in the same second (the app's own, and one
// by hand) both get it, each with its own name.
func TestSnapshotsAtOnce(t *testing.T) {
	d, _ := migrated(t)
	dir := t.TempDir()
	now := time.Date(2026, 3, 14, 3, 30, 0, 0, time.UTC)
	paths, errs := make([]string, 4), make([]error, 4)
	var wg sync.WaitGroup
	for i := range paths {
		wg.Go(func() { paths[i], errs[i] = Snapshot(t.Context(), d, dir, now) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	for i, p := range paths {
		if want := filepath.Join(dir, SnapshotName(now.Add(time.Duration(i)*time.Second))); p != want {
			t.Errorf("snapshot %d is %s, want %s", i, p, want)
		}
		if err := Verify(t.Context(), p); err != nil {
			t.Error(err)
		}
	}
	if names := list(t, dir); len(names) != 4 {
		t.Errorf("the folder holds %v", names)
	}
}

// On the night the clocks go back, 2:50 comes before 2:10: the names keep
// their order. Those of up to v0.5, in local time, are still read.
func TestListSnapshotsAcrossTheRepeatedHour(t *testing.T) {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first := time.Date(2026, 10, 25, 0, 50, 0, 0, time.UTC).In(madrid)
	second := first.Add(20 * time.Minute)
	old := time.Date(2026, 10, 24, 3, 30, 0, 0, madrid)
	for _, name := range []string{SnapshotName(first), SnapshotName(second), "butaca-20261024-033000.sqlite3"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snaps, err := ListSnapshots(dir, madrid)
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Time{second, first, old}
	if len(snaps) != len(want) {
		t.Fatalf("%d snapshots, want %d", len(snaps), len(want))
	}
	for i, s := range snaps {
		if !s.Taken.Equal(want[i]) || s.Taken.Location() != madrid {
			t.Errorf("snapshot %d taken %v, want %v", i, s.Taken, want[i])
		}
	}
	// The day's newest is the one kept.
	keep := Keep(snaps, Retention{Daily: 1})
	if !keep[snaps[0].Path] || len(keep) != 1 {
		t.Errorf("kept %v, want %s", keep, snaps[0].Path)
	}
}

// A name by the local clock, from before names were in UTC, sorts before a
// snapshot taken since, even in the hour that comes twice.
func TestListSnapshotsReadsLocalNamesEarliest(t *testing.T) {
	for _, c := range []struct {
		zone, name string
		want       time.Time
	}{
		{"Europe/Madrid", "butaca-20261025-020500.sqlite3", time.Date(2026, 10, 25, 0, 5, 0, 0, time.UTC)},
		{"Europe/Madrid", "butaca-20261025-030500.sqlite3", time.Date(2026, 10, 25, 2, 5, 0, 0, time.UTC)},
		{"Australia/Lord_Howe", "butaca-20260405-014500.sqlite3", time.Date(2026, 4, 4, 14, 45, 0, 0, time.UTC)},
		{"Europe/Madrid", "butaca-20261025-030000.sqlite3", time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC)},
		{"Antarctica/Troll", "butaca-20261025-020500.sqlite3", time.Date(2026, 10, 25, 0, 5, 0, 0, time.UTC)},
		{"Europe/Madrid", "butaca-20260329-030500.sqlite3", time.Date(2026, 3, 29, 1, 5, 0, 0, time.UTC)},
		{"UTC", "butaca-20261025-020500.sqlite3", time.Date(2026, 10, 25, 2, 5, 0, 0, time.UTC)},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, c.name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		snaps, err := ListSnapshots(dir, loc)
		if err != nil || len(snaps) != 1 || !snaps[0].Taken.Equal(c.want) {
			t.Errorf("%s in %s: %v, %v, want %v", c.name, c.zone, snaps, err, c.want)
		}
	}
}

func TestSnapshotJournalMode(t *testing.T) {
	db, _ := migrated(t)
	path, err := Snapshot(t.Context(), db, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	// Rollback-journal mode, so the file opens without -wal/-shm companions.
	if got := scalar[string](t, ro, "PRAGMA journal_mode"); got != "delete" {
		t.Errorf("journal_mode=%s", got)
	}
}

func TestSnapshotRefusesUnmigrated(t *testing.T) {
	db, _ := openTest(t)
	dir := t.TempDir()
	if _, err := Snapshot(t.Context(), db, dir, time.Now()); err == nil {
		t.Error("snapshot of a database without application_id verified")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("failed snapshot left %d files", len(entries))
	}
}

func TestVerifyCorrupt(t *testing.T) {
	db, _ := migrated(t)
	mustExec(t, db, `CREATE TABLE t(x)`)
	for i := range 200 {
		mustExec(t, db, `INSERT INTO t VALUES (?)`, strings.Repeat("x", i))
	}
	path, err := Snapshot(t.Context(), db, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Scribble over the second page (the table's b-tree).
	for i := 4096; i < 4096+200 && i < len(b); i++ {
		b[i] = 0xff
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(t.Context(), path); err == nil {
		t.Error("corrupt snapshot verified")
	}

	notDB := filepath.Join(t.TempDir(), "x.sqlite3")
	os.WriteFile(notDB, []byte("hello"), 0o644)
	if err := Verify(t.Context(), notDB); err == nil {
		t.Error("non-database verified")
	}
}

func TestKeep(t *testing.T) {
	loc := time.UTC
	var snaps []SnapshotFile
	// Nightly for 400 days, plus an extra one on the newest day.
	start := time.Date(2026, 10, 24, 3, 30, 0, 0, loc)
	snaps = append(snaps, SnapshotFile{Path: "extra", Taken: start.Add(time.Hour)})
	for d := range 400 {
		ts := start.AddDate(0, 0, -d)
		snaps = append(snaps, SnapshotFile{Path: SnapshotName(ts), Taken: ts})
	}

	keep := Keep(snaps, DefaultRetention)
	var kept []string
	for _, s := range snaps {
		if keep[s.Path] {
			kept = append(kept, s.Taken.Format("2006-01-02T15"))
		}
	}
	want := []string{
		// 14 days, newest per day (the extra one wins on the 24th).
		"2026-10-24T04", "2026-10-23T03", "2026-10-22T03", "2026-10-21T03",
		"2026-10-20T03", "2026-10-19T03", "2026-10-18T03", "2026-10-17T03",
		"2026-10-16T03", "2026-10-15T03", "2026-10-14T03", "2026-10-13T03",
		"2026-10-12T03", "2026-10-11T03",
		// 12 months, newest per month; October's is already kept.
		"2026-09-30T03", "2026-08-31T03", "2026-07-31T03", "2026-06-30T03",
		"2026-05-31T03", "2026-04-30T03", "2026-03-31T03", "2026-02-28T03",
		"2026-01-31T03", "2025-12-31T03", "2025-11-30T03",
	}
	if !slices.Equal(kept, want) {
		t.Errorf("kept\n%v\nwant\n%v", kept, want)
	}

	if got := Keep(snaps[:1], Retention{}); len(got) != 0 {
		t.Errorf("zero retention kept %v", got)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	loc := time.FixedZone("test", -5*3600)
	now := time.Date(2026, 10, 24, 3, 30, 0, 0, loc)
	touch := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, now.Add(-age), now.Add(-age))
		return p
	}
	var all []string
	for d := range 30 {
		all = append(all, touch(SnapshotName(now.AddDate(0, 0, -d)), 0))
	}
	unrelated := []string{
		touch("notes.txt", 0),
		touch("butaca-2026.sqlite3", 0),
		touch("butaca-20200101-000000.sqlite3.bak", 0),
	}
	freshTmp := touch(SnapshotName(now)+".tmp", time.Minute)
	staleTmp := touch(SnapshotName(now.AddDate(0, 0, -3))+".tmp", 48*time.Hour)

	removed, err := Prune(dir, DefaultRetention, now)
	if err != nil {
		t.Fatal(err)
	}
	// 30 nightly snapshots across September and October: keep 14 days plus
	// the newest of September.
	wantRemoved := append(slices.Clone(all[14:]), staleTmp)
	keptSept := filepath.Join(dir, SnapshotName(time.Date(2026, 9, 30, 3, 30, 0, 0, loc)))
	wantRemoved = slices.DeleteFunc(wantRemoved, func(p string) bool { return p == keptSept })
	slices.Sort(removed)
	slices.Sort(wantRemoved)
	if !slices.Equal(removed, wantRemoved) {
		t.Errorf("removed\n%v\nwant\n%v", removed, wantRemoved)
	}
	for _, p := range append(unrelated, freshTmp, keptSept, all[0], all[13]) {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed", filepath.Base(p))
		}
	}
}
