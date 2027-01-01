package export

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
)

// importSeed adds to seed what only the import reads: a person merged
// into one exported after them, a saved view filtering by tag and person,
// a shared series with a provider ID, a Steam game with a cover, a pending
// match, settings, a merged work and a work with a cover.
const importSeed = `
UPDATE users SET locale = 'ca', theme = 'dark', steam_id = '76561197960287930', steam_wishlist = 1 WHERE id = 1;
INSERT INTO people (id, user_id, name) VALUES (25, 1, 'Jo');
INSERT INTO people (id, user_id, name, merged_into, deleted_at, photo_path) VALUES (19, 1, 'Joanna', 25, '2026-10-05T00:00:00Z', 'p/jo.jpg');
INSERT INTO collections (id, user_id, name, kind, external_ids, synced_at) VALUES (93, NULL, 'Harbor Books', 'series', '{"hardcover_series": 77}', '2026-10-01T00:00:00Z');
INSERT INTO collection_works (collection_id, work_id, position, number) VALUES (93, 16, 2, '2');
INSERT INTO steam_games (user_id, app_id, name, minutes, cover_url, cover_path) VALUES (1, 620, 'Portal Two', 90, 'https://example.com/c.jpg', 's/620.jpg');
INSERT INTO store_accounts (user_id, service, name, secret, synced_at) VALUES (1, 'gog', 'sam-account', 'sam-refresh-token', '2026-10-01T00:00:00Z');
INSERT INTO store_games (user_id, service, game_id, name, igdb_uids, igdb_id, matched_at, igdb_cover, cover_path, cover_from, ignored_at)
	VALUES (1, 'gog', '11', 'Portal Two', '["a","b"]', 72, '2026-10-01T00:00:00Z', 'https://example.com/c.jpg', 's/11.jpg', 'https://example.com/c.jpg', '2026-10-02T00:00:00Z');
INSERT INTO store_wishes (user_id, service, game_id, name, seen_at, synced_at, igdb_uids, igdb_id, asked_at, igdb_cover, cover_path, cover_from, skipped_at)
	VALUES (1, 'gog', '12', 'Portal Three', '2026-10-01T00:00:00Z', '2026-10-01T00:00:00Z', '["c"]', 73, '2026-10-01T00:00:00Z', 'https://example.com/w.jpg', 's/12.jpg', 'https://example.com/w.jpg', '2026-10-02T00:00:00Z');
INSERT INTO steam_unlocks (user_id, app_id, key, unlocked_at) VALUES (1, 620, 'ACH_1', '2026-03-01T20:00:00Z'), (1, 620, 'ACH_2', NULL);
UPDATE passes SET notes = 'Playthrough played' WHERE id = (SELECT max(p.id) FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = 1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL);
INSERT INTO steam_playtime (user_id, steam_id, app_id, minutes, since, seen_at, state, added, entry_id, pass_id)
	SELECT 1, '76561197960287930', 620, 90, '2026-03-01T12:00:00Z', '2026-03-01T18:00:00Z', 'added', 90, p.entry_id, p.id FROM passes p WHERE p.notes = 'Playthrough played';
INSERT INTO steam_months (user_id, steam_id, app_id, month, minutes) VALUES (1, '76561197960287930', 620, '2026-03', 90);
INSERT INTO matches (user_id, work_id, hints) VALUES (1, 13, '{"creator": "A. Maker"}');
INSERT INTO works (id, type, title, external_ids, is_custom, cover_path) VALUES (18, 'movie', 'Cover Movie', '{"tmdb": 555}', 0, 'w/555.jpg');
INSERT INTO works (id, type, title, external_ids, is_custom, merged_into, deleted_at) VALUES (8, 'movie', 'Old Cover Movie', '{"tmdb": 555}', 0, 18, '2026-10-06T00:00:00Z');
INSERT INTO library_entries (id, user_id, work_id) VALUES (45, 1, 18);
INSERT INTO library_entries (id, user_id, work_id, merged_into, deleted_at) VALUES (39, 1, 8, 45, '2026-10-06T00:00:00Z');
INSERT INTO year_ranks (user_id, year, entry_id, rank) VALUES (1, 2025, 40, 'a0');
INSERT INTO series_follows (user_id, collection_id, muted_at) VALUES (1, 93, '2026-10-07T00:00:00Z');
UPDATE works SET custom_genres = '["drama","mystery"]' WHERE is_custom = 1 AND parent_id IS NULL;
`

func importSource(t testing.TB) (*sql.DB, *pid.Codec) {
	t.Helper()
	d, _ := testDB(t)
	if _, err := d.ExecContext(t.Context(), importSeed); err != nil {
		t.Fatal(err)
	}
	ids, err := pid.Load(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	q := fmt.Sprintf("q=harbor&tag=%s&companion=%s&companion=%s", ids.Encode(30), ids.Encode(20), ids.Encode(25))
	if _, err := d.ExecContext(t.Context(), `INSERT INTO saved_views (user_id, name, query) VALUES (1, 'Cozy with Sam', ?)`, q); err != nil {
		t.Fatal(err)
	}
	return d, ids
}

func newUser(t *testing.T, d *sql.DB, login string) int64 {
	t.Helper()
	res, err := d.ExecContext(t.Context(), `INSERT INTO users (display_name, auth_subject) VALUES ('New', ?)`, login)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func readBytes(b []byte) (*Data, error) { return Read(bytes.NewReader(b), int64(len(b))) }

func exportBytes(t testing.TB, d *sql.DB, user int64, csv bool) []byte {
	t.Helper()
	write := JSON
	if csv {
		write = CSV
	}
	var buf bytes.Buffer
	if err := write(t.Context(), d, user, now, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func importBytes(t *testing.T, d *sql.DB, user int64, b []byte, ids *pid.Codec) Report {
	t.Helper()
	data, err := readBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Import(t.Context(), d, user, data, ids, false)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// fingerprints describes an export's rows table by table, sorted, with
// every ID replaced by what the row it names holds, so two exports of the
// same library on different servers compare equal. Columns an import
// doesn't carry are left out.
func fingerprints(t *testing.T, d *sql.DB, b []byte) map[string][]string {
	t.Helper()
	var doc document
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	refs := map[string]map[string]string{} // table → column → table it names
	for _, tb := range tables {
		rows, err := d.QueryContext(t.Context(), `SELECT "from", "table" FROM pragma_foreign_key_list(?)`, tb.name)
		if err != nil {
			t.Fatal(err)
		}
		refs[tb.name] = map[string]string{}
		for rows.Next() {
			var from, to string
			if err := rows.Scan(&from, &to); err != nil {
				t.Fatal(err)
			}
			refs[tb.name][from] = to
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	byID := map[string]map[float64]map[string]any{}
	for name, rows := range doc.Tables {
		byID[name] = map[float64]map[string]any{}
		for _, r := range rows {
			if id, ok := r["id"].(float64); ok {
				byID[name][id] = r
			}
		}
	}
	var print func(table string, r map[string]any, depth int) string
	print = func(table string, r map[string]any, depth int) string {
		var keys []string
		for k := range r {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var parts []string
		for _, k := range keys {
			v := r[k]
			switch {
			case k == "id" || importOmit[table][k] || table == "saved_views" && k == "query":
				continue
			case refs[table][k] == "users" && v != nil:
				v = "user"
			case refs[table][k] != "" && v != nil:
				if depth > 2 {
					v = "→" + refs[table][k]
				} else {
					v = "→" + print(refs[table][k], byID[refs[table][k]][v.(float64)], depth+1)
				}
			}
			b, _ := json.Marshal(v)
			parts = append(parts, k+"="+string(b))
		}
		return "{" + strings.Join(parts, " ") + "}"
	}
	out := map[string][]string{}
	for name, rows := range doc.Tables {
		if name == "users" {
			continue
		}
		for _, r := range rows {
			out[name] = append(out[name], print(name, r, 0))
		}
		slices.Sort(out[name])
	}
	return out
}

func sameLibrary(t *testing.T, want, got map[string][]string) {
	t.Helper()
	for name := range want {
		if !slices.Equal(want[name], got[name]) {
			t.Errorf("%s differs:\nwant %s\n got %s", name, strings.Join(want[name], "\n     "), strings.Join(got[name], "\n     "))
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected table %s", name)
		}
	}
}

// An import writes every play, then every player: the history still tells
// each play with who was there, and an edit since as one of its own.
func TestImportedPlaysHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	src, dst := dbtest.Migrated(t), dbtest.Migrated(t)
	from, to := newUser(t, src, "alex@example.com"), newUser(t, dst, "alex@example.com")
	game, err := (&store.Store{DB: src}).AddEntry(ctx, from, store.NewEntry{Type: "board_game", Title: "Harbor Lights"})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []store.PlayInput{
		{Date: "2026-10-01", Outcome: "competitive", Played: true, Others: []string{"Sam"}, Winners: []string{"Sam"}},
		{Date: "2026-10-02", Outcome: "coop_win", Others: []string{"Kai", "Sam"}},
		{Date: "2026-10-03", Outcome: "coop_loss"},
	} {
		if _, err := (&store.Store{DB: src}).AddPlay(ctx, from, game, in); err != nil {
			t.Fatal(err)
		}
	}
	run := func(d *sql.DB, q string) {
		t.Helper()
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run(src, `UPDATE plays SET created_at = '2020-10-04T10:00:00Z'`)
	ids, err := pid.Load(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	importBytes(t, dst, to, exportBytes(t, src, from, false), ids)
	run(dst, `UPDATE change_log SET at = strftime('%Y-%m-%dT%H:%M:%SZ', at, '-10 seconds')`)

	s := &store.Store{DB: dst}
	told := func() (out []string) {
		t.Helper()
		var entry int64
		if err := dst.QueryRowContext(ctx, `SELECT id FROM library_entries`).Scan(&entry); err != nil {
			t.Fatal(err)
		}
		changes, err := s.History(ctx, to, entry)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			if c.Table != "plays" {
				continue
			}
			line := c.Op
			for _, f := range c.Fields {
				if f.Field == "date" || f.Field == "players" || f.Field == "winners" {
					line += " " + f.After
				}
			}
			out = append(out, line)
		}
		return out
	}
	want := []string{"insert 2026-10-03", `insert 2026-10-02 ["Kai","Sam"]`, `insert 2026-10-01 ["","Sam"] ["Sam"]`}
	if got := told(); !slices.Equal(got, want) {
		t.Errorf("imported plays told as %q, want %q", got, want)
	}
	var last int64
	if err := dst.QueryRowContext(ctx, `SELECT id FROM plays WHERE date = '2026-10-03'`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePlay(ctx, to, last, store.PlayInput{Date: "2026-10-03", Outcome: "coop_loss", Others: []string{"Kai"}}); err != nil {
		t.Fatal(err)
	}
	if got, want := told(), slices.Insert(want, 0, `update ["Kai"]`); !slices.Equal(got, want) {
		t.Errorf("edited since, told as %q, want %q", got, want)
	}
}

// An export imported into another server, as JSON or CSV, exports again as
// the same library.
func TestImportRoundTrip(t *testing.T) {
	t.Parallel()
	for _, csv := range []bool{false, true} {
		t.Run(fmt.Sprint("csv=", csv), func(t *testing.T) {
			t.Parallel()
			src, _ := importSource(t)
			dst := dbtest.Migrated(t)
			user := newUser(t, dst, "alex@example.com")
			// Another server: another key for the IDs in URLs.
			ids, err := pid.New(bytes.Repeat([]byte{7}, 32))
			if err != nil {
				t.Fatal(err)
			}
			rep := importBytes(t, dst, user, exportBytes(t, src, 1, csv), ids)
			want := fingerprints(t, src, exportBytes(t, src, 1, false))
			got := fingerprints(t, dst, exportBytes(t, dst, user, false))
			sameLibrary(t, want, got)

			if rep.Entries() != 5 || rep.Rows["passes"] != 2 || rep.WorksReused != 0 || rep.CollectionsReused != 0 {
				t.Errorf("report %+v", rep)
			}
			var custom int
			dst.QueryRowContext(t.Context(), `SELECT count(*) FROM works WHERE is_custom = 1 AND created_by = ?`, user).Scan(&custom)
			if custom == 0 || rep.CustomWorks != custom {
				t.Errorf("%d custom works, report says %d", custom, rep.CustomWorks)
			}
			// A custom work's picked genres come along, and what's kept
			// from them follows.
			var genres, counts string
			dst.QueryRowContext(t.Context(), `SELECT
				(SELECT group_concat(DISTINCT genres) FROM works WHERE is_custom = 1 AND parent_id IS NULL),
				(SELECT group_concat(genre || ' ' || entries, ', ') FROM genre_counts WHERE user_id = ?1 AND entries > 0)`, user).Scan(&genres, &counts)
			if genres != `["drama","mystery"]` || counts == "" {
				t.Errorf("custom works' genres %q, counts %q", genres, counts)
			}
			if !slices.Equal(rep.Settings, []string{"locale", "theme", "steam_id", "steam_wishlist"}) || rep.PendingMatches != 1 {
				t.Errorf("settings %v, pending %d", rep.Settings, rep.PendingMatches)
			}
			// Another server's key: the view keeps its search, loses its filters.
			if rep.FiltersDropped != 3 {
				t.Errorf("dropped %d filters", rep.FiltersDropped)
			}
			var q string
			dst.QueryRowContext(t.Context(), `SELECT query FROM saved_views WHERE user_id = ? AND name = 'Cozy with Sam'`, user).Scan(&q)
			if q != "q=harbor" {
				t.Errorf("view query %q", q)
			}
			var unlocks, dated int
			dst.QueryRowContext(t.Context(), `SELECT count(*), count(unlocked_at) FROM steam_unlocks WHERE user_id = ? AND app_id = 620`, user).Scan(&unlocks, &dated)
			if unlocks != 2 || dated != 1 {
				t.Errorf("%d unlocks, %d dated, want 2 and 1", unlocks, dated)
			}
			var played int
			dst.QueryRowContext(t.Context(), `SELECT coalesce(sum(minutes), 0) + (SELECT coalesce(sum(minutes), 0) FROM steam_months WHERE user_id = ?1)
				FROM steam_playtime WHERE user_id = ?1`, user).Scan(&played)
			if played != 180 {
				t.Errorf("%d minutes played, want 180", played)
			}
			var on int
			dst.QueryRowContext(t.Context(), `SELECT count(*) FROM steam_playtime s JOIN passes p ON p.id = s.pass_id AND p.entry_id = s.entry_id
				WHERE s.user_id = ? AND s.state = 'added' AND p.notes = 'Playthrough played'`, user).Scan(&on)
			if on != 1 {
				t.Errorf("%d stretches of play on their playthrough, want 1", on)
			}
			var game string
			if err := dst.QueryRowContext(t.Context(), `SELECT name || igdb_uids || igdb_id || ignored_at || coalesce(matched_at, igdb_cover, cover_path, cover_from, '') FROM store_games WHERE user_id = ?`, user).Scan(&game); err != nil ||
				game != `Portal Two["a","b"]722026-10-02T00:00:00Z` {
				t.Errorf("store game %q, %v", game, err)
			}
			var wish string
			if err := dst.QueryRowContext(t.Context(), `SELECT name || igdb_uids || igdb_id || skipped_at || coalesce(asked_at, igdb_cover, cover_path, cover_from, '') FROM store_wishes WHERE user_id = ?`, user).Scan(&wish); err != nil ||
				wish != `Portal Three["c"]732026-10-02T00:00:00Z` {
				t.Errorf("store wish %q, %v", wish, err)
			}
			var account string
			if err := dst.QueryRowContext(t.Context(), `SELECT service || name || connected || (synced_at IS NOT NULL) FROM store_accounts WHERE user_id = ?`, user).Scan(&account); err != nil || account != "gog01" {
				t.Errorf("store account %q, %v", account, err)
			}
			// What the export doesn't carry is left for the server to fetch.
			var covers, photos, synced, steam, createdBy int
			dst.QueryRowContext(t.Context(), `SELECT
				(SELECT count(*) FROM works WHERE cover_path IS NOT NULL),
				(SELECT count(*) FROM people WHERE photo_path IS NOT NULL),
				(SELECT count(*) FROM collections WHERE synced_at IS NOT NULL),
				(SELECT count(*) FROM steam_games WHERE cover_url IS NOT NULL OR cover_path IS NOT NULL),
				(SELECT count(*) FROM works WHERE is_custom = 1 AND created_by IS NOT ?)`, user).
				Scan(&covers, &photos, &synced, &steam, &createdBy)
			if covers+photos+synced+steam+createdBy != 0 {
				t.Errorf("covers %d, photos %d, synced %d, steam %d, custom works not the user's %d", covers, photos, synced, steam, createdBy)
			}
		})
	}
}

// On the same server, the catalog is shared: the export's live provider
// works and series are the server's own, and saved views keep their
// filters, pointing at the new rows.
func TestImportSameServer(t *testing.T) {
	t.Parallel()
	d, ids := importSource(t)
	b := exportBytes(t, d, 1, false)
	var works int
	d.QueryRowContext(t.Context(), `SELECT count(*) FROM works`).Scan(&works)
	user := newUser(t, d, "copy@example.com")
	rep := importBytes(t, d, user, b, ids)

	// Harbor Lights and its two seasons, and Cover Movie; the merged-away
	// work is added, like custom works. Both shared collections are the
	// server's: one by its provider ID, one (with none) by its name.
	if rep.WorksReused != 4 || rep.CollectionsReused != 2 {
		t.Errorf("reused %d works, %d collections", rep.WorksReused, rep.CollectionsReused)
	}
	var after int
	d.QueryRowContext(t.Context(), `SELECT count(*) FROM works`).Scan(&after)
	if added := after - works; added != rep.Rows["works"] || added != 4 {
		t.Errorf("%d works added, report says %d", added, rep.Rows["works"])
	}
	// The pass names the server's own season.
	var season int64
	d.QueryRowContext(t.Context(), `SELECT p.season_work_id FROM passes p JOIN library_entries e ON e.id = p.entry_id
		WHERE e.user_id = ? AND p.season_work_id IS NOT NULL`, user).Scan(&season)
	if season != 11 {
		t.Errorf("season %d", season)
	}
	// The server's own series keeps its works; the user follows it.
	var inSeries, follows int
	d.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM collection_works WHERE collection_id = 93),
		(SELECT count(*) FROM series_follows WHERE user_id = ? AND collection_id = 93)`, user).Scan(&inSeries, &follows)
	if inSeries != 1 || follows != 1 {
		t.Errorf("series has %d works, followed %d", inSeries, follows)
	}
	// Filters follow the tags and people to their new rows.
	if rep.FiltersDropped != 0 {
		t.Errorf("dropped %d filters", rep.FiltersDropped)
	}
	var q string
	d.QueryRowContext(t.Context(), `SELECT query FROM saved_views WHERE user_id = ? AND name = 'Cozy with Sam'`, user).Scan(&q)
	var tag, sam, jo int64
	d.QueryRowContext(t.Context(), `SELECT (SELECT id FROM tags WHERE user_id = ?1 AND name = 'cozy'),
		(SELECT id FROM people WHERE user_id = ?1 AND name = 'Sam'), (SELECT id FROM people WHERE user_id = ?1 AND name = 'Jo')`, user).
		Scan(&tag, &sam, &jo)
	if want := fmt.Sprintf("companion=%s&companion=%s&q=harbor&tag=%s", ids.Encode(sam), ids.Encode(jo), ids.Encode(tag)); q != want {
		t.Errorf("view query %q, want %q", q, want)
	}
	// Merged rows point at their new survivors.
	var merged int
	d.QueryRowContext(t.Context(), `SELECT count(*) FROM people a JOIN people b ON b.id = a.merged_into
		WHERE a.user_id = ?1 AND b.user_id = ?1 AND a.name = 'Joanna' AND b.name = 'Jo'`, user).Scan(&merged)
	if merged != 1 {
		t.Error("merged person lost its survivor")
	}
	// Alex's library is as it was.
	want := fingerprints(t, d, b)
	got := fingerprints(t, d, exportBytes(t, d, 1, false))
	sameLibrary(t, want, got)
}

func TestImportRefuses(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	good := exportBytes(t, src, 1, false)
	edit := func(f func(doc map[string]any)) []byte { return editExport(t, good, f) }
	for _, c := range []struct {
		name, code string
		file       []byte
	}{
		{"not JSON", CodeNotExport, []byte("hello")},
		{"another format", CodeNotExport, edit(func(d map[string]any) { d["format"] = "other" })},
		{"another version", CodeVersion, edit(func(d map[string]any) { d["version"] = 2 })},
		{"newer schema", CodeNewer, edit(func(d map[string]any) { d["schema_version"] = 9999 })},
		{"unknown table", CodeNotExport, edit(func(d map[string]any) { tablesOf(d)["jobs"] = []any{} })},
		{"unknown column", CodeInvalid, edit(func(d map[string]any) { firstRow(d, "tags")["colour"] = "red" })},
		{"bad value", CodeInvalid, edit(func(d map[string]any) { firstRow(d, "passes")["score"] = 11 })},
		{"text for a number", CodeInvalid, edit(func(d map[string]any) { firstRow(d, "passes")["score"] = "8" })},
		{"missing reference", CodeInvalid, edit(func(d map[string]any) { firstRow(d, "passes")["entry_id"] = 12345 })},
		{"repeated id", CodeInvalid, edit(func(d map[string]any) {
			tablesOf(d)["tags"] = append(tablesOf(d)["tags"].([]any), firstRow(d, "tags"))
		})},
		{"data after the document", CodeNotExport, slices.Concat(good, []byte(` {}`))},
		{"no tables", CodeNotExport, edit(func(d map[string]any) { delete(d, "tables") })},
		{"two users", CodeInvalid, edit(func(d map[string]any) {
			other := maps.Clone(firstRow(d, "users"))
			other["id"] = 2
			tablesOf(d)["users"] = append(tablesOf(d)["users"].([]any), other)
		})},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dst := dbtest.Migrated(t)
			user := newUser(t, dst, "alex@example.com")
			data, err := readBytes(c.file)
			if err == nil {
				_, err = Import(t.Context(), dst, user, data, ids, false)
			}
			var ie *Error
			if !errors.As(err, &ie) || ie.Code != c.code {
				t.Fatalf("err %v, want code %s", err, c.code)
			}
			if empty, _ := Empty(t.Context(), dst, user); !empty {
				t.Error("a refused import wrote rows")
			}
		})
	}

	t.Run("not empty", func(t *testing.T) {
		t.Parallel()
		d, _ := importSource(t)
		data, err := readBytes(good)
		if err != nil {
			t.Fatal(err)
		}
		// Robin has a library; so has a user with only a trashed tag.
		user := newUser(t, d, "trash@example.com")
		d.ExecContext(t.Context(), `INSERT INTO tags (user_id, name, deleted_at) VALUES (?, 'old', '2026-01-01T00:00:00Z')`, user)
		for _, u := range []int64{2, user} {
			_, err := Import(t.Context(), d, u, data, ids, false)
			var ie *Error
			if !errors.As(err, &ie) || ie.Code != CodeNotEmpty {
				t.Errorf("user %d: %v", u, err)
			}
		}
	})
}

func TestImportDryRun(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	dst := dbtest.Migrated(t)
	user := newUser(t, dst, "alex@example.com")
	data, err := readBytes(exportBytes(t, src, 1, true))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Import(t.Context(), dst, user, data, ids, true)
	if err != nil || rep.Entries() != 5 {
		t.Fatalf("%+v, %v", rep, err)
	}
	if empty, _ := Empty(t.Context(), dst, user); !empty {
		t.Error("a dry run wrote rows")
	}
	var locale sql.NullString
	dst.QueryRowContext(t.Context(), `SELECT locale FROM users WHERE id = ?`, user).Scan(&locale)
	if locale.Valid {
		t.Error("a dry run changed settings")
	}
	// In a transaction already open, it's refused, so that this rolls back.
	err = db.InTx(t.Context(), dst, func(ctx context.Context, _ *sql.Tx) error {
		_, err := Import(ctx, dst, user, data, ids, true)
		return err
	})
	if empty, _ := Empty(t.Context(), dst, user); !errors.Is(err, errDry) || !empty {
		t.Errorf("a dry run in a transaction: %v", err)
	}
}

// Settings the user already has stay theirs.
func TestImportKeepsSettings(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	dst := dbtest.Migrated(t)
	user := newUser(t, dst, "alex@example.com")
	dst.ExecContext(t.Context(), `UPDATE users SET theme = 'light' WHERE id = ?`, user)
	rep := importBytes(t, dst, user, exportBytes(t, src, 1, false), ids)
	var theme, locale string
	dst.QueryRowContext(t.Context(), `SELECT theme, locale FROM users WHERE id = ?`, user).Scan(&theme, &locale)
	if theme != "light" || locale != "ca" || slices.Contains(rep.Settings, "theme") {
		t.Errorf("theme %s, locale %s, filled %v", theme, locale, rep.Settings)
	}
}

// Playtime and achievements are a Steam account's: another's stay behind,
// its games don't, nor when their play wasn't on record.
func TestImportOtherSteam(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	if _, err := src.ExecContext(t.Context(), `UPDATE steam_games SET achievements = 4, unlocked = 2, unlocks_for = 2, counted = 90, unrecorded_at = '2026-03-01T18:00:00Z' WHERE app_id = 620`); err != nil {
		t.Fatal(err)
	}
	same := exportBytes(t, src, 1, false)
	// Cleared, it leaves what was read for it.
	if _, err := src.ExecContext(t.Context(), `UPDATE users SET steam_id = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	cleared := exportBytes(t, src, 1, false)
	unnamed := editExport(t, same, func(d map[string]any) { delete(tablesOf(d), "users") })
	const all, none = "1 4 2 2 90 90 1 | 2", "1 0 0 0 0 0 1 | 0"
	for name, c := range map[string]struct {
		export  []byte
		steamID any
		want    string
	}{
		"the same":                 {same, "76561197960287930", all},
		"another":                  {same, "76561197960287931", none},
		"one, from a cleared one":  {cleared, "76561197960287931", none},
		"none, from a cleared one": {cleared, nil, all},
		"one, from no user":        {unnamed, "76561197960287930", none},
	} {
		dst := dbtest.Migrated(t)
		user := newUser(t, dst, "alex@example.com")
		if _, err := dst.ExecContext(t.Context(), `UPDATE users SET steam_id = ? WHERE id = ?`, c.steamID, user); err != nil {
			t.Fatal(err)
		}
		importBytes(t, dst, user, c.export, ids)
		var got string
		if err := dst.QueryRowContext(t.Context(), `SELECT (SELECT count(*) || ' ' || achievements || ' ' || unlocked || ' ' || coalesce(unlocks_for, 0) || ' ' || minutes || ' ' || coalesce(counted, 0) || ' ' || (unrecorded_at IS NOT NULL)
			FROM steam_games WHERE app_id = 620) || ' | ' || (SELECT count(*) FROM steam_unlocks)`).Scan(&got); err != nil || got != c.want {
			t.Errorf("into %s: %q, want %q (%v)", name, got, c.want, err)
		}
	}
}

// An export from before play was recorded: what was played by then isn't
// new to the next sync, but a total of 0 of a game that was played is a
// bad answer.
func TestImportBeforePlaytime(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	if _, err := src.ExecContext(t.Context(), `UPDATE steam_games SET synced_at = '2026-03-01T18:00:00Z';
		INSERT INTO steam_games (user_id, app_id, name, minutes, last_played, synced_at) VALUES
			(1, 621, 'Dated', 60, '2026-02-01T00:00:00Z', '2026-03-01T18:00:00Z'), (1, 622, 'Bad answer', 0, '2026-02-01T00:00:00Z', '2026-03-01T18:00:00Z'),
			(1, 623, 'Never played', 0, NULL, '2026-03-01T18:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	export := func(schema int, columns bool) []byte {
		return editExport(t, exportBytes(t, src, 1, false), func(d map[string]any) {
			d["schema_version"] = schema
			for _, r := range tablesOf(d)["steam_games"].([]any) {
				if !columns {
					delete(r.(map[string]any), "counted")
					delete(r.(map[string]any), "counted_at")
				}
			}
		})
	}
	for name, c := range map[string]struct {
		export  []byte
		steamID string
		want    string
	}{
		"before":                    {export(39, false), "76561197960287930", "620 90 2026-03-01T18:00:00Z, 621 60 2026-03-01T18:00:00Z, 622 - -, 623 0 2026-03-01T18:00:00Z"},
		"before, another account's": {export(39, false), "76561197960287931", "620 - -, 621 - -, 622 - -, 623 - -"},
		"since, not counted yet":    {export(40, true), "76561197960287930", "620 - -, 621 - -, 622 - -, 623 - -"},
		"since, without them":       {export(40, false), "76561197960287930", "620 - -, 621 - -, 622 - -, 623 - -"},
	} {
		dst := dbtest.Migrated(t)
		user := newUser(t, dst, "alex@example.com")
		if _, err := dst.ExecContext(t.Context(), `UPDATE users SET steam_id = ? WHERE id = ?`, c.steamID, user); err != nil {
			t.Fatal(err)
		}
		importBytes(t, dst, user, c.export, ids)
		var got string
		if err := dst.QueryRowContext(t.Context(), `SELECT group_concat(app_id || ' ' || coalesce(counted, '-') || ' ' || coalesce(counted_at, '-'), ', ' ORDER BY app_id) FROM steam_games`).Scan(&got); err != nil || got != c.want {
			t.Errorf("%s: %q, want %q (%v)", name, got, c.want, err)
		}
	}
}

func TestReadZipLimits(t *testing.T) {
	t.Parallel()
	if _, err := readBytes(make([]byte, MaxSize+1)); err == nil {
		t.Error("over MaxSize read")
	}
	if _, err := readBytes([]byte("PK\x03\x04broken")); err == nil {
		t.Error("broken zip read")
	}
}

// How the user signs in to a store stays on the server.
func TestExportLeavesOutStoreSecrets(t *testing.T) {
	t.Parallel()
	d, _ := importSource(t)
	for _, name := range []string{"sam-refresh-token", "sam-account"} {
		if bytes.Contains(exportBytes(t, d, 1, false), []byte(name)) {
			t.Errorf("the export holds %s", name)
		}
	}
}

// A work merged into one the user has no entry for keeps what it became,
// through an export and its import.
func TestImportMergedIntoUnowned(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	if _, err := src.ExecContext(t.Context(), `UPDATE library_entries SET merged_into = NULL WHERE id = 39; DELETE FROM library_entries WHERE id = 45`); err != nil {
		t.Fatal(err)
	}
	dst := dbtest.Migrated(t)
	importBytes(t, dst, newUser(t, dst, "alex@example.com"), exportBytes(t, src, 1, false), ids)
	var into sql.NullString
	if err := dst.QueryRowContext(t.Context(), `SELECT (SELECT title FROM works WHERE id = w.merged_into) FROM works w WHERE title = 'Old Cover Movie'`).Scan(&into); err != nil {
		t.Fatal(err)
	}
	if into.String != "Cover Movie" {
		t.Errorf("Old Cover Movie was merged into %q", into.String)
	}
}

// What a JSON column holds comes back as it was, an object or a list or
// not.
func TestImportJSONColumns(t *testing.T) {
	t.Parallel()
	for _, want := range []string{`["1020"]`, ` ["1020"]`, `{"id": 1020}`, `"1020-a"`, `1020`, `true`, `null`} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			src, ids := importSource(t)
			if _, err := src.ExecContext(t.Context(), `UPDATE store_games SET igdb_uids = ?`, want); err != nil {
				t.Fatal(err)
			}
			for _, csv := range []bool{false, true} {
				dst := dbtest.Migrated(t)
				importBytes(t, dst, newUser(t, dst, "alex@example.com"), exportBytes(t, src, 1, csv), ids)
				var got string
				if err := dst.QueryRowContext(t.Context(), `SELECT igdb_uids FROM store_games`).Scan(&got); err != nil {
					t.Fatal(err)
				}
				// Embedded, an object or list loses the spaces between.
				if strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(want, " ", "") {
					t.Errorf("csv %v: %s came back as %s", csv, want, got)
				}
			}
		})
	}
}

// Notes that read as a JSON list stay text, spaces and all.
func TestImportNotesLikeJSON(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	if _, err := src.ExecContext(t.Context(), `UPDATE passes SET notes = '[1, 2]'`); err != nil {
		t.Fatal(err)
	}
	dst := dbtest.Migrated(t)
	importBytes(t, dst, newUser(t, dst, "alex@example.com"), exportBytes(t, src, 1, false), ids)
	var got string
	if err := dst.QueryRowContext(t.Context(), `SELECT DISTINCT notes FROM passes`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "[1, 2]" {
		t.Errorf("notes came back as %q", got)
	}
}
