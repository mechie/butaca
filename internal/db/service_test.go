package db

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

// 0041 marks the playthroughs whose hours are Steam's.
func TestMigrateService(t *testing.T) {
	t.Parallel()
	db, _ := openTest(t)
	before := fstest.MapFS{}
	names, err := fs.Glob(Migrations, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		b, err := fs.ReadFile(Migrations, n)
		if err != nil {
			t.Fatal(err)
		}
		if n < "0041" {
			before[n] = &fstest.MapFile{Data: b}
		}
	}
	if _, err := Migrate(t.Context(), db, before); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, auth_subject, display_name) VALUES (1, 'alex@example.com', 'Alex'), (2, 'robin@example.com', 'Robin')`); err != nil {
		t.Fatal(err)
	}
	// Each game's Steam total is 10 hours, but for user 2, who has none.
	type pass struct {
		status, platform, more string
		hours                  any
		want                   string
	}
	games := []struct {
		name, ids string
		user      int
		passes    []pass
	}{
		{"the same hours", `{"steam":"%d"}`, 1, []pass{{"done", "PC", "", 10, "steam"}}},
		{"known by its IGDB game", `{"igdb":%d}`, 1, []pass{{"done", "", "", 10, "steam"}}},
		{"just under an hour less", `{"steam":"%d"}`, 1, []pass{{"done", "pc", "", 9.1, "steam"}}},
		{"an hour less", `{"steam":"%d"}`, 1, []pass{{"done", "PC", "", 9, ""}}},
		{"an hour more, under way", `{"steam":"%d"}`, 1, []pass{{"in_progress", "PC", "", 11, ""}}},
		{"behind, under way", `{"steam":"%d"}`, 1, []pass{{"in_progress", "PC", "", 2, "steam"}}},
		{"no hours, under way", `{"steam":"%d"}`, 1, []pass{{"in_progress", "", "", nil, "steam"}}},
		{"no hours, under way again", `{"steam":"%d"}`, 1, []pass{{"in_progress", "", "repeat", nil, ""}}},
		{"no hours, finished", `{"steam":"%d"}`, 1, []pass{{"done", "PC", "", nil, ""}}},
		{"two that add up", `{"steam":"%d"}`, 1, []pass{{"done", "PC", "", 6, "steam"}, {"done", "PC", "", 4, "steam"}}},
		{"two that add up, one without hours", `{"steam":"%d"}`, 1, []pass{{"done", "PC", "", 10, "steam"}, {"in_progress", "PC", "", nil, ""}}},
		{"one deleted", `{"steam":"%d"}`, 1, []pass{{"done", "PC", "", 10, "steam"}, {"done", "PC", "deleted", 10, ""}}},
		{"on a Steam Deck", `{"steam":"%d"}`, 1, []pass{{"in_progress", "Steam Deck", "", 2, "steam"}}},
		{"on another platform", `{"steam":"%d"}`, 1, []pass{{"done", "Switch", "", 10, ""}}},
		{"partly on another platform", `{"steam":"%d"}`, 1, []pass{{"done", "Switch", "", 5, ""}, {"done", "PC", "", 5, ""}}},
		{"someone else's", `{"steam":"%d"}`, 2, []pass{{"done", "PC", "", 10, ""}}},
	}
	for i, g := range games {
		id := i + 1
		exec := func(q string, args ...any) {
			t.Helper()
			if _, err := db.Exec(q, args...); err != nil {
				t.Fatalf("%s: %v", g.name, err)
			}
		}
		exec(`INSERT INTO works (id, type, title, external_ids) VALUES (?, 'game', ?, printf(?, ?))`, id, g.name, g.ids, 1000+id)
		exec(`INSERT INTO library_entries (id, user_id, work_id) VALUES (?, ?, ?)`, id, g.user, id)
		if g.user == 1 {
			app, igdb := 1000+id, any(nil)
			if g.ids == `{"igdb":%d}` {
				app, igdb = 5000+id, 1000+id
			}
			exec(`INSERT INTO steam_games (user_id, app_id, name, minutes, igdb_id, synced_at) VALUES (1, ?, ?, 600, ?, '2026-12-01T00:00:00Z')`, app, g.name, igdb)
		}
		for j, p := range g.passes {
			exec(`INSERT INTO passes (id, entry_id, status, platform, hours, is_repeat, deleted_at)
				VALUES (?, ?, ?, nullif(?, ''), ?, ?, iif(?, '2026-12-01T00:00:00Z', NULL))`,
				id*10+j, id, p.status, p.platform, p.hours, p.more == "repeat", p.more == "deleted")
		}
	}
	if _, err := Migrate(t.Context(), db, Migrations); err != nil {
		t.Fatal(err)
	}
	for i, g := range games {
		for j, p := range g.passes {
			if got := scalar[string](t, db, `SELECT coalesce(service, '') FROM passes WHERE id = ?`, (i+1)*10+j); got != p.want {
				t.Errorf("%s, playthrough %d: %q, want %q", g.name, j+1, got, p.want)
			}
		}
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM change_log WHERE table_name = 'passes' AND op = 'update'`); n != 0 {
		t.Errorf("logged as %d changes by the user", n)
	}
}
