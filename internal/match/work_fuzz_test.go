package match

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// A title of any type, with any hints, imported beside the example
// library, whatever its providers answer to any search: every match ends
// accepted or in review, no email address is searched for, an uncertain
// title is never accepted, review keeps its best few titled candidates,
// best first, an accept is the decisive best of its own type, and the
// user's passes keep their statuses.
func FuzzMatchWork(f *testing.F) {
	f.Add(byte(0), "Northbound", "", int16(2024), "", "Northbound/2024-03-08/|Northbound Express/2023/", byte(0), byte(0))
	f.Add(byte(1), "Paper Moons", "", int16(0), "", "Paper Moons/2022/|Paper Moons/1998/", byte(0), byte(0))
	f.Add(byte(2), "The Long Orbit", "", int16(2019), "Ana Ruiz", "The Long Orbit/2019/Ana Ruiz|The Long Orbit/2019/Ana Ruiz", byte(0), byte(0))
	f.Add(byte(3), "Harbor Lights", "", int16(2019), "Mara Quill", "Harbor Lights/2019/Mara Quill|Harbor Lights: Tidewater/2021/Mara Quill", byte(1), byte(0))
	f.Add(byte(2), "Salt and Static (a@b.co)", "", int16(-1), "a@b.co", "/x/|Salt and Static/2021/Sam Park", byte(0), byte(0))
	f.Add(byte(2), "Salt and Static", "Sal (a@b.co)", int16(2021), "", "Salt and Static/2021/", byte(0), byte(0))
	f.Add(byte(0), "La nit clara", "The Clear Night", int16(2020), "", "The Clear Night/2020/", byte(0), byte(0))
	// Searched with a title, fetched with only spaces for one.
	f.Add(byte(3), "Quartz Lantern", "", int16(2020), "", " /2020/|a|b|Quartz Lantern/2020/", byte(0), byte(0))
	// Kept apart from an entry the user has, and a provider that loses
	// what it found.
	f.Add(byte(2), "The Long Orbit", "", int16(2019), "Ana Ruiz", "", byte(2), byte(0))
	f.Add(byte(2), "The Long Orbit", "", int16(2019), "Ana Ruiz", "", byte(0), byte(0b1111))
	// Providers that find nothing, turn the search down or are down.
	f.Add(byte(2), "The Long Orbit", "", int16(2019), "", "The Long Orbit/2019/", byte(4), byte(0b01_10_01_10))
	// A show accepted from review whose provider names a season with
	// nothing, or only spaces.
	f.Add(byte(1), "Harbor Lights", "", int16(0), "", "Harbor Lights/2019//;The Storm|Harbor Lights/2002// ;", byte(0), byte(0))
	f.Fuzz(func(t *testing.T, kind byte, title, alt string, year int16, creator, cands string, flags, fails byte) {
		uncertain, keepApart, down := flags&1 != 0, flags&2 != 0, flags&4 != 0
		if strings.TrimSpace(title) == "" {
			return // an import never makes a work with no title
		}
		typ := []string{"movie", "show", "book", "board_game"}[kind%4]
		s := newSetup(t)
		w := storetest.ImportedWork{NewEntry: store.NewEntry{Type: typ, Title: title},
			Hints: store.ImportHints{Key: typ + ":fuzz", Year: int(year), Creator: creator, Uncertain: uncertain, KeepApart: keepApart}}
		if alt != "" {
			w.Hints.AltTitles = []string{alt}
		}
		w.Passes = []storetest.ImportedPass{pass(0, "done", "2021")}
		if typ == "show" {
			w.Seasons = 2 // seasons of its own, which a provider's take over
		}
		_, err := storetest.Add(t.Context(), s.store, s.user, w)
		if err != nil {
			t.Fatalf("import: %v", err)
		}
		// Every source finds every work, the example library's included.
		var srcs []provider.Source
		var fakes []*fake
		for n, fk := range []*fake{s.tmdb, s.hc, s.ol, s.bgg} {
			fk = &fake{id: fk.id, types: fk.types, works: slices.Clone(fk.works)}
			for i, c := range strings.Split(cands, "|") {
				if i >= 8 {
					break
				}
				// title/date/creator/season names, the last ;-separated.
				parts := append(strings.SplitN(c, "/", 4), "", "", "")
				for _, t := range fk.types {
					// IDs repeat, as a provider's do across pages.
					pw := work(fk.id, fmt.Sprint("f", i%3, t), t, parts[0], parts[1], parts[2], 1, 2)
					if parts[3] != "" {
						for n, name := range strings.Split(parts[3], ";") {
							if n < len(pw.Seasons) {
								pw.Seasons[n].Title = name
							}
						}
					}
					fk.works = append(fk.works, pw)
				}
			}
			fakes = append(fakes, fk)
			src := failing{everything: everything{fk}}
			switch (fails >> (2 * n)) & 3 {
			case 1:
				src.search = provider.ErrNotFound
			case 2:
				src.search = &provider.StatusError{Provider: fk.id, Status: 400}
			case 3:
				src.fetch = provider.ErrNotFound
			}
			if down && n == 0 {
				src.search = &provider.StatusError{Provider: fk.id, Status: 503}
			}
			srcs = append(srcs, src)
		}
		s.m.Sources = srcs
		before, entries := livePasses(t, s.store, s.user), liveEntries(t, s)
		if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
			t.Fatal(err)
		}
		s.runAll(t)
		for _, fk := range fakes {
			for _, q := range fk.searches {
				if provider.HasEmail(q) {
					t.Fatalf("searched for %q", q)
				}
			}
		}
		ms := s.byTitle(t)
		if _, ok := ms[typ+":fuzz"]; !ok {
			t.Fatalf("no match for the title: %v", ms)
		}
		for key, mt := range ms {
			switch mt.Status {
			case store.MatchAccepted:
				if key != typ+":fuzz" {
					break // the example library's own
				}
				_, scrubbed := provider.ScrubEmail(title)
				_, altScrubbed := provider.ScrubEmail(alt)
				if uncertain || scrubbed || altScrubbed || typ == "show" || mt.DecidedBy != "auto" || mt.Score < AutoAccept {
					t.Fatalf("%s: accepted: %+v", key, mt)
				}
				into := mt.WorkID
				if mt.IntoWorkID != 0 {
					into = mt.IntoWorkID
				}
				var got, gotType string
				if err := s.store.DB.QueryRowContext(t.Context(), `SELECT title, type FROM works WHERE id = ?`, into).Scan(&got, &gotType); err != nil {
					t.Fatal(err)
				}
				if strings.TrimSpace(got) == "" || gotType != typ {
					t.Fatalf("%s: accepted %q, a %s: %+v", key, got, gotType, mt)
				}
			case store.MatchReview:
				if len(mt.Candidates) > keepCandidates {
					t.Fatalf("%s: %d candidates kept", key, len(mt.Candidates))
				}
				for i, c := range mt.Candidates {
					if strings.TrimSpace(c.Title) == "" || i > 0 && c.Score > mt.Candidates[i-1].Score {
						t.Fatalf("%s: candidates %+v", key, mt.Candidates)
					}
				}
			case store.MatchPending, store.MatchFailed:
				// TMDB is down: its works wait.
				if !down || mt.Type != "movie" && mt.Type != "show" {
					t.Fatalf("%s: match ended %q: %+v", key, mt.Status, mt)
				}
			default:
				t.Fatalf("%s: match ended %q: %+v", key, mt.Status, mt)
			}
		}
		// A show in review is accepted as the user would: its first
		// candidate, which may lose its seasons' names on the way.
		if mt := ms[typ+":fuzz"]; mt.Status == store.MatchReview && typ == "show" && len(mt.Candidates) > 0 {
			c := mt.Candidates[0]
			_, err := s.m.Accept(t.Context(), s.user, mt.ID, c.Source, c.ID, "user", c.Score)
			if err != nil && !errors.Is(err, provider.ErrNotFound) && !errors.Is(err, store.ErrIncomplete) &&
				!errors.Is(err, store.ErrWouldMerge) && !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("accepting %+v: %v", c, err)
			}
		}
		untitledWorks(t, s.store)
		if n := liveEntries(t, s); keepApart && n != entries {
			t.Fatalf("an import kept apart was merged: %d entries, then %d: %+v", entries, n, ms[typ+":fuzz"])
		}
		if after := livePasses(t, s.store, s.user); !slices.Equal(before, after) {
			t.Fatalf("passes %v, then %v", before, after)
		}
	})
}

// livePasses is a user's live passes' statuses and starts, sorted.
func livePasses(t *testing.T, st *store.Store, userID int64) []string {
	t.Helper()
	rows, err := st.DB.QueryContext(t.Context(), `SELECT p.status || ' ' || coalesce(p.started, '') FROM passes p
		JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.deleted_at IS NULL
		ORDER BY 1`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// failing is a fake provider whose search or fetch fails.
type failing struct {
	everything
	search, fetch error
}

func (f failing) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	out, err := f.everything.Search(ctx, typ, query)
	if f.search != nil {
		return nil, f.search
	}
	return out, err
}

func (f failing) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	if f.fetch != nil {
		return nil, f.fetch
	}
	return f.everything.Fetch(ctx, typ, id)
}

// untitledWorks fails on a live work whose title is only white space.
func untitledWorks(t *testing.T, st *store.Store) {
	t.Helper()
	rows, err := st.DB.QueryContext(t.Context(), `SELECT id, title FROM works WHERE deleted_at IS NULL`)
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
}

// liveEntries counts the user's live entries.
func liveEntries(t *testing.T, s *setup) int {
	t.Helper()
	var n int
	if err := s.store.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM library_entries WHERE user_id = ? AND deleted_at IS NULL AND merged_into IS NULL`,
		s.user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
