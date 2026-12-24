package match

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

// A TMDB anime show or film in two libraries, moved to AniList against
// any chain, with Wikidata naming any entry or none: every match ends
// accepted or in review, no work is left untitled, both users' passes
// are all still there, and the move isn't proposed again. With seed's
// bit 0x40, a third user moves their entry to a drama by Fix match,
// after the move or before it (0x20), and with 0x80 undoes that: it
// touches no one else's, and never leaves them on a deleted work.
func FuzzMoveAnime(f *testing.F) {
	f.Add(true, "Star Garden", "Season 1|Season 2", "Star Garden/Hoshi no Niwa|Star Garden Season 2/Hoshi no Niwa 2", []byte{0, 0}, byte(1))
	f.Add(true, "Long River", "Kaigan Arc|Season 2", "Long River/Nagai Kawa|Long River: Kaigan Arc/", []byte{0, 0}, byte(0))
	f.Add(false, "Paper Sky", "", "Paper Sky/Kami no Sora", []byte{1}, byte(1))
	f.Add(false, "Paper Sky", "", "Paper Sky/Kami no Sora", []byte{1}, byte(9))
	f.Add(false, "Gone Film", "", " /", []byte{1}, byte(1))
	f.Add(true, "Hoshi no Umi", "Season 1", " / |Hoshi no Umi 2/", []byte{0, 0}, byte(2))
	f.Add(true, "Star Garden", "Season 1|Season 2|Season 3", "Star Garden/|Star Garden: Eclipse/|Star Garden 2/", []byte{0, 1, 0}, byte(2))
	// A third user moves to a drama by hand, and undoes it.
	f.Add(true, "Long River", "Kaigan Arc|Season 2", "Long River/Nagai Kawa|Long River: Kaigan Arc/", []byte{0, 0}, byte(0x40))
	f.Add(false, "Paper Sky", "", "Paper Sky/Kami no Sora", []byte{1}, byte(0xc1))
	f.Add(true, "Star Garden", "Season 1|Season 2|Season 3", "Star Garden/|Star Garden 2/", []byte{0, 0}, byte(0xe1))
	// Robin has the AniList film too, with notes that only fit apart.
	f.Add(false, "Paper Sky", "", "Paper Sky/Kami no Sora", []byte{0x81}, byte(1))
	f.Add(false, "Paper Sky", "", "Paper Sky/Kami no Sora|Paper Sky 2/", []byte{0x81, 1}, byte(2))
	f.Fuzz(func(t *testing.T, show bool, title, seasons, chain string, formats []byte, seed byte) {
		if strings.TrimSpace(title) == "" {
			return // a TMDB work always has a title
		}
		ctx := t.Context()
		s := newAnimeSetup(t)
		names := strings.Split(chain, "|")
		n := min(len(names), 6)
		var entries []anilist.Entry
		for i, name := range names[:n] {
			en, ro, _ := strings.Cut(name, "/")
			format := "TV"
			if i < len(formats) {
				format = []string{"TV", "MOVIE", "ONA", "SPECIAL"}[formats[i]%4]
			}
			var edges []anilist.Edge
			if i > 0 {
				edges = append(edges, al.Prequel(int64(9000+i-1)))
			}
			if i+1 < n {
				edges = append(edges, al.Sequel(int64(9000+i+1)))
			}
			entries = append(entries, al.Entry(int64(9000+i), format, en, ro, fmt.Sprintf("%d-04-01", 2015+i), edges...))
		}
		s.al = al.New(entries...)
		s.m.Sources = []provider.Source{s.tmdb, s.al}
		// Wikidata names entry seed-1 of the chain, one AniList doesn't
		// have, or none.
		named := ""
		switch {
		case seed&0x1f == 0:
		case int(seed&0x1f) <= n:
			named = fmt.Sprint(9000 + int(seed&0x1f) - 1)
		default:
			named = "9999"
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			rows := ""
			if named != "" {
				rows = `{"al": {"type": "literal", "value": "` + named + `"}}`
			}
			_, _ = w.Write([]byte(`{"results": {"bindings": [` + rows + `]}}`))
		}))
		t.Cleanup(srv.Close)
		s.m.Wikidata = wikidata.New(provider.NewClient("wikidata", "test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
		s.m.Wikidata.Endpoint = srv.URL

		var w store.CatalogWork
		if show {
			var ss []string
			for i, st := range strings.Split(seasons, "|") {
				if i < 4 {
					ss = append(ss, st)
				}
			}
			w = tmdbShow(5001, title, animeSnapshot, ss...)
		} else {
			w = store.CatalogWork{Type: "movie", Title: title, Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7001}, Metadata: animeSnapshot}
		}
		users := map[int64]string{s.user: "done", s.robin: "dropped"}
		var carol int64
		if seed&0x40 != 0 {
			u, err := (&store.Shared{DB: s.store.DB}).EnsureUser(ctx, "carol@example.com", "")
			if err != nil {
				t.Fatal(err)
			}
			carol = u.ID
			users[carol] = "paused"
		}
		for u, status := range users {
			a, err := s.store.AddFromCatalog(ctx, u, w, false)
			if err != nil {
				t.Fatal(err)
			}
			for i := range max(len(a.Seasons), 1) {
				in := store.PassInput{Status: status, Started: fuzzy.Date(fmt.Sprint(2018 + i))}
				if len(a.Seasons) > 0 {
					in.SeasonID = a.Seasons[i]
				}
				if _, err := s.store.AddPass(ctx, u, a.EntryID, in); err != nil {
					t.Fatal(err)
				}
			}
		}
		// The live works and entries Alex and Robin end with: one work.
		wantWorks, wantEntries := 1, 2
		if i := int(seed&0x1f) - 1; !show && i >= 0 && i < n && i < len(formats) && formats[i]%4 == 1 && formats[0]&0x80 != 0 {
			// Robin has the AniList film the move lands on already, and
			// notes on both that only fit apart: Alex's move can't be
			// held up by them.
			_, err := s.store.AddFromCatalog(ctx, s.robin, store.CatalogWork{Type: "movie", Title: "On AniList", Source: "anilist",
				ExternalIDs: map[string]any{"anilist": 9000 + i}}, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.store.DB.ExecContext(ctx, `UPDATE library_entries SET notes = printf('%.*c', 6000, char(97 + id % 3))
				WHERE user_id = ?`, s.robin); err != nil {
				t.Fatal(err)
			}
			if en, ro, _ := strings.Cut(names[i], "/"); strings.TrimSpace(en) == "" && strings.TrimSpace(ro) == "" {
				// AniList sends it untitled, so the move doesn't land on
				// it, and Robin's entry there stays one of its own.
				wantWorks, wantEntries = 2, 3
			}
		}
		before := map[int64][]string{s.user: livePasses(t, s.store, s.user), s.robin: livePasses(t, s.store, s.robin), carol: livePasses(t, s.store, carol)}

		// Carol's Fix match comes before the move (0x20) or after it,
		// and the Undo after.
		var carolEntry, carolLast int64
		fix := func() {
			if err := s.store.DB.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL`,
				carol).Scan(&carolEntry); err != nil {
				t.Fatal(err)
			}
			var err error
			if carolLast, err = s.store.LastChange(ctx, carol, carolEntry); err != nil {
				t.Fatal(err)
			}
			to := w
			to.Title, to.Metadata, to.ExternalIDs = "Drama", drama, map[string]any{"tmdb": 8001}
			to.Seasons = slices.Clone(w.Seasons)
			for i := range to.Seasons {
				to.Seasons[i].ExternalIDs = map[string]any{"tmdb": 80010 + i}
			}
			if _, err := s.store.RematchEntry(ctx, carol, carolEntry, to); err != nil && !errors.Is(err, store.ErrSeasonMissing) {
				t.Fatalf("carol's Fix match: %v", err)
			}
		}
		if carol != 0 && seed&0x20 != 0 {
			fix()
		}
		if err := s.queue.Enqueue(ctx, KindAnimeMoves, "tmdb", struct{}{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		s.runAll(t)
		if carol != 0 {
			if seed&0x20 == 0 {
				fix()
			}
			if seed&0x80 != 0 {
				// Refused if the work or a season it was on has gone since.
				var verr *store.ValidationError
				now, err := s.store.LastChange(ctx, carol, carolEntry)
				if err == nil && now > carolLast {
					err = s.store.UndoChanges(ctx, carol, carolEntry, carolLast+1, now)
				}
				if err != nil && !errors.As(err, &verr) {
					t.Fatal(err)
				}
			}
			if after := livePasses(t, s.store, carol); !slices.Equal(before[carol], after) {
				t.Fatalf("carol's passes %v, then %v", before[carol], after)
			}
			var gone int
			if err := s.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM library_entries e JOIN works w ON w.id = e.work_id
				WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.deleted_at IS NOT NULL`, carol).Scan(&gone); err != nil || gone != 0 {
				t.Fatalf("carol has %d entries on deleted works (%v)", gone, err)
			}
		}

		for _, u := range []int64{s.user, s.robin, carol} {
			if u == 0 {
				continue
			}
			if after := livePasses(t, s.store, u); !slices.Equal(before[u], after) {
				t.Fatalf("user %d's passes %v, then %v", u, before[u], after)
			}
			for _, st := range []string{store.MatchPending, store.MatchFailed} {
				if ms, err := s.store.Matches(ctx, u, st, store.Window{Limit: 10}); err != nil || len(ms) > 0 {
					t.Fatalf("user %d has %s matches %+v (%v)", u, st, ms, err)
				}
			}
		}
		// Both users are on one live work, each with one entry (and Robin
		// on the AniList film the move couldn't land on), and every pass on
		// a season is on a live season of it.
		var works, libEntries, off int
		if err := s.store.DB.QueryRowContext(ctx, `SELECT count(DISTINCT e.work_id), count(*) FROM library_entries e
			JOIN works w ON w.id = e.work_id AND w.deleted_at IS NULL
			WHERE e.deleted_at IS NULL AND e.merged_into IS NULL AND e.user_id IN (?, ?)`, s.user, s.robin).Scan(&works, &libEntries); err != nil || works != wantWorks || libEntries != wantEntries {
			t.Fatalf("%d works for %d entries (%v)", works, libEntries, err)
		}
		if err := s.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM passes p JOIN library_entries e ON e.id = p.entry_id
			LEFT JOIN works sw ON sw.id = p.season_work_id AND sw.parent_id = e.work_id AND sw.deleted_at IS NULL
			WHERE e.deleted_at IS NULL AND p.deleted_at IS NULL AND p.season_work_id IS NOT NULL AND sw.id IS NULL`).Scan(&off); err != nil || off != 0 {
			t.Fatalf("%d passes off their show's seasons (%v)", off, err)
		}
		rows, err := s.store.DB.QueryContext(ctx, `SELECT id, title FROM works WHERE deleted_at IS NULL`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var title string
			if err := rows.Scan(&id, &title); err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(title) == "" {
				t.Fatalf("work %d is titled %q", id, title)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if moves, err := (&store.Shared{DB: s.store.DB}).QueueAnimeMoves(ctx, 10); err != nil || len(moves) != 0 {
			t.Fatalf("moves again: %+v, %v", moves, err)
		}
	})
}
