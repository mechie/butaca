package web

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// reviewRig is a mergeRig whose app matches imports against sources, each
// job run by runAll.
type reviewRig struct {
	mergeRig
	m *match.Matcher
}

func newReviewRig(t *testing.T, sources ...provider.Source) reviewRig {
	t.Helper()
	r := reviewRig{mergeRig: newMergeRig(t)}
	d := r.st.DB
	q, shared, log := &jobs.Queue{DB: d}, &store.Shared{DB: d}, slog.New(slog.DiscardHandler)
	ref := &refresh.Refresher{Shared: shared, Queue: q, Log: log}
	r.m = &match.Matcher{Store: r.st, Shared: shared, Queue: q, Sources: sources, Log: log, Refresh: ref}
	r.client = newApp(t, d, withSources(sources...), func(c *Config) { c.Matcher, c.Refresh = r.m, ref })
	r.lang = "en"
	return r
}

func (r reviewRig) runAll() {
	r.t.Helper()
	runner := &jobs.Runner{Queue: r.m.Queue, Handlers: r.m.Handlers(), Log: r.m.Log}
	for {
		ran, err := runner.RunOne(r.t.Context())
		r.do(err)
		if !ran {
			return
		}
	}
}

// imported adds a title as an import does, in review, and returns its entry
// and its match.
func (r reviewRig) imported(w storetest.ImportedWork) (entry, id int64) {
	r.t.Helper()
	entry, err := storetest.Add(r.t.Context(), r.st, r.u, w)
	r.do(err)
	_, err = r.st.QueueImportMatches(r.t.Context(), r.u)
	r.do(err)
	id = matchID(r.t, r.st, r.u, w.Hints.Key)
	r.do(r.st.SetMatchReview(r.t.Context(), r.u, id, nil, ""))
	return entry, id
}

// reviewMerge is the page that merges an import under review into an entry.
func (r reviewRig) reviewMerge(into, from, matchID int64) string {
	return r.page(into, from) + "&match=1&review=" + r.id(matchID)
}

// A pick in Review matches that the user has already, of any type, opens the
// page that merges the two: nothing has changed until that's sent, and both
// ways off it lead back to the queue.
func TestReviewInLibrary(t *testing.T) {
	t.Parallel()
	ids := map[string]string{"movie": "tmdb", "book": "hardcover", "comic": "comicvine", "podcast": "podcastindex", "board_game": "bgg", "game": "igdb"}
	var sources []provider.Source
	for typ, id := range ids {
		sources = append(sources, &anySource{listSource{id: id, types: []string{typ}, cands: []provider.Candidate{{Source: id, ID: "2", Type: typ, Title: "Tidewater"}}}})
	}
	r := newReviewRig(t, sources...)
	_, plain := r.imported(storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "Plain"}, Hints: store.ImportHints{Key: "movie:plain"}})
	_, last := r.imported(storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "Last"}, Hints: store.ImportHints{Key: "movie:last"}})
	// One that isn't in the library is matched at once.
	if to := r.post("/review/"+r.id(plain)+"/pick", form("source", "tmdb", "work", "3")); to != "/review/"+r.id(last) {
		t.Errorf("picking one not in the library went to %s", to)
	}
	for typ, src := range ids {
		had := r.from(src, 2, typ, "Tidewater")
		from, id := r.imported(storetest.ImportedWork{NewEntry: store.NewEntry{Type: typ, Title: "Tide"}, Hints: store.ImportHints{Key: typ + ":tide"}})
		r.pass(from, store.PassInput{Status: "done", Finished: "2021", Score: 7})
		item := "/review/" + r.id(id)
		contains(t, typ, r.get(item+"?q=tide"), "Already in your library.")
		to := r.post(item+"/pick", form("source", src, "work", "2", "score", "0.5"))
		if to != r.reviewMerge(had, from, id) {
			t.Errorf("%s: picking went to %s", typ, to)
			continue
		}
		if _, err := r.st.Entry(t.Context(), r.u, from); err != nil {
			t.Errorf("%s: merged before asking: %v", typ, err)
		}
		if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchReview {
			t.Errorf("%s: before asking: %+v, %v", typ, m, err)
		}
		r.checkCatalan(to)
		page := r.get(to)
		contains(t, typ, page, `href="`+item+`" data-leave`, `<a class="back" href="`+item+`"`, "<span>Tide</span>", "be undone.")
		lacks(t, typ, page, mergeHome, "/match\"")
		w := r.req(http.MethodPost, "/entries/"+r.id(had)+"/merge", pageForm(page))
		if loc := w.Header().Get("Location"); loc != "/review/"+r.id(last) {
			t.Errorf("%s: merging went to %d %s", typ, w.Code, loc)
		}
		if v := toastValues(t, w); v.Get("m") != "toast.merged_twice" || v.Get("t") != "Tidewater" {
			t.Errorf("%s: toast %v", typ, v)
		}
		// Pressed twice, the second goes on as the first.
		if loc := r.post("/entries/"+r.id(had)+"/merge", pageForm(page)); loc != "/review/"+r.id(last) {
			t.Errorf("%s: merging again went to %s", typ, loc)
		}
		if ps, err := r.st.Passes(t.Context(), r.u, had); err != nil || len(ps) != 1 {
			t.Errorf("%s: passes %+v, %v", typ, ps, err)
		}
		if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchAccepted || m.DecidedBy != "user" || m.EntryID != had || m.Source != src || m.SourceID != "2" {
			t.Errorf("%s: %+v, %v", typ, m, err)
		}
		// Decided, it takes no more picks.
		if w := r.req(http.MethodPost, item+"/pick", form("source", src, "work", "2")); w.Code != http.StatusNotFound {
			t.Errorf("%s: picking again: %d %s", typ, w.Code, w.Header().Get("Location"))
		}
	}
}

// The queue a merge goes back to is the user's own.
func TestReviewMergeOthersMatch(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t, &anySource{listSource{id: "tmdb", types: []string{"movie"}}})
	had := r.from("tmdb", 2, "movie", "Tidewater")
	from, id := r.imported(storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "Tide"}, Hints: store.ImportHints{Key: "movie:tide"}})
	page := pageForm(r.get(r.reviewMerge(had, from, id)))
	for what, review := range map[string]string{"not there": r.id(id + 100), "not an ID": "7"} {
		if w := r.req(http.MethodGet, r.page(had, from)+"&match=1&review="+review, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", what, w.Code)
		}
		page.Set("review", review)
		if w := r.req(http.MethodPost, "/entries/"+r.id(had)+"/merge", page); w.Code != http.StatusNotFound {
			t.Errorf("%s: merging %d", what, w.Code)
		}
	}
	page.Set("review", r.id(id))
	page.Set("plan", "old")
	w := r.req(http.MethodPost, "/entries/"+r.id(had)+"/merge", page)
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("stale: %d", w.Code)
	}
	contains(t, "stale", w.Body.String(), `href="/review/`+r.id(id)+`" data-leave`, `name="review" value="`+r.id(id)+`"`)
	if loc := r.post("/entries/"+r.id(had)+"/merge", pageForm(w.Body.String())); loc != "/review" {
		t.Errorf("the last one went to %s", loc)
	}
}

// A film of TMDB's that the user has as AniList's, linked to it, merges into
// that one rather than being added beside it.
func TestReviewLinkedFilm(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t, &anySource{listSource{id: "tmdb", types: []string{"movie"}}})
	had := r.from("anilist", 70, "movie", "Northbound")
	e, err := r.st.Entry(t.Context(), r.u, had)
	r.do(err)
	r.do((&store.Shared{DB: r.st.DB}).SetLinks(t.Context(), e.Work.ID, store.Links{"tmdb": {"101"}}))
	from, id := r.imported(storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "north"}, Hints: store.ImportHints{Key: "movie:north"}})
	to := r.post("/review/"+r.id(id)+"/pick", form("source", "tmdb", "work", "101"))
	if to != r.reviewMerge(had, from, id) {
		t.Fatalf("picking went to %s", to)
	}
	if loc := r.post("/entries/"+r.id(had)+"/merge", pageForm(r.get(to))); loc != "/review" {
		t.Errorf("merging went to %s", loc)
	}
	films, err := r.st.EntriesOfType(t.Context(), r.u, "movie")
	if err != nil || len(films) != 1 || films[0].ID != had {
		t.Errorf("films %+v, %v", films, err)
	}
}

// A TMDB anime film on its way to AniList's, which the user has too, merges
// from the same page.
func TestReviewMoveInLibrary(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t, al.New(al.Entry(9101, "MOVIE", "Paper Sky", "Kami no Sora", "2019-04-01")))
	a, err := r.st.AddFromCatalog(t.Context(), r.u, store.CatalogWork{Type: "movie", Title: "Paper Sky", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 7001}, Metadata: json.RawMessage(`{"genres": [{"id": 16}], "original_language": "ja"}`)}, false)
	r.do(err)
	had := r.from("anilist", 9101, "movie", "Paper Sky")
	moves, err := (&store.Shared{DB: r.st.DB}).QueueAnimeMoves(t.Context(), 10)
	if err != nil || len(moves) != 1 || len(moves[0].Matches) != 1 {
		t.Fatalf("moves %+v, %v", moves, err)
	}
	id := moves[0].Matches[0].MatchID
	r.do(r.st.SetMatchReview(t.Context(), r.u, id, []store.MatchCandidate{{Source: "anilist", ID: "9101", Title: "Paper Sky"}}, ""))
	contains(t, "item", r.get("/review/"+r.id(id)), "Already in your library.")
	to := r.post("/review/"+r.id(id)+"/pick", form("source", "anilist", "work", "9101"))
	if to != r.reviewMerge(had, a.EntryID, id) {
		t.Fatalf("picking went to %s", to)
	}
	if loc := r.post("/entries/"+r.id(had)+"/merge", pageForm(r.get(to))); loc != "/review" {
		t.Errorf("merging went to %s", loc)
	}
	if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchAccepted || m.EntryID != had {
		t.Errorf("match %+v, %v", m, err)
	}
	if again, err := (&store.Shared{DB: r.st.DB}).QueueAnimeMoves(t.Context(), 10); err != nil || len(again) != 0 {
		t.Errorf("moved again: %+v, %v", again, err)
	}
}

// An AniList show picked first, whose walk is still to run, doesn't take the
// import while the user is asked about one they picked since; nor does the
// matching job.
func TestReviewPicksAgain(t *testing.T) {
	t.Parallel()
	for what, pick := range map[string]func(r reviewRig) (had int64, source string){
		"AniList's": func(r reviewRig) (int64, string) { return r.from("anilist", 9301, "show", "Long River"), "anilist" },
		"TMDB's":    func(r reviewRig) (int64, string) { return r.from("tmdb", 9301, "show", "Long River"), "tmdb" },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			r := newReviewRig(t, al.New(al.Entry(9101, "TV", "Star Garden", "Hoshi no Niwa", "2019-04-01")), &anySource{listSource{id: "tmdb", types: []string{"show"}}})
			had, source := pick(r)
			from, id := r.imported(animeShow("river", "river", true, nil, 0))
			item := "/review/" + r.id(id)
			r.post(item+"/pick", form("source", "anilist", "work", "9101"))
			if source == "anilist" { // stopped between storing its walk and accepting it
				ch, err := r.m.Sources[0].(*al.Fake).Walk(t.Context(), 9101)
				r.do(err)
				chain, err := json.Marshal(ch)
				r.do(err)
				_, err = r.st.SetAnimeWalk(t.Context(), r.u, id, store.AnimeProposal{Seed: 9101, Chain: chain})
				r.do(err)
			}
			to := r.post(item+"/pick", form("source", source, "work", "9301"))
			if to != r.reviewMerge(had, from, id) {
				t.Fatalf("picking went to %s", to)
			}
			r.runAll()
			if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchReview || m.EntryID != from || m.Proposal != nil {
				t.Errorf("match %+v, %v", m, err)
			}
			lacks(t, "item", r.get(item), "data-poll")
			if loc := r.post("/entries/"+r.id(had)+"/merge", pageForm(r.get(to))); loc != "/review" {
				t.Errorf("merging went to %s", loc)
			}
		})
	}
	t.Run("the job's", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t, &anySource{listSource{id: "tmdb", types: []string{"movie"}, cands: []provider.Candidate{{Source: "tmdb", ID: "3", Type: "movie", Title: "Tide"}}}})
		had := r.from("tmdb", 2, "movie", "Tidewater")
		from, err := storetest.Add(t.Context(), r.st, r.u, storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "Tide"}, Hints: store.ImportHints{Key: "movie:tide"}})
		r.do(err)
		_, err = r.m.QueueAll(t.Context(), r.u)
		r.do(err)
		id := matchID(t, r.st, r.u, "movie:tide")
		if to := r.post("/review/"+r.id(id)+"/pick", form("source", "tmdb", "work", "2")); to != r.reviewMerge(had, from, id) {
			t.Fatalf("picking went to %s", to)
		}
		r.runAll()
		if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchReview || m.EntryID != from {
			t.Errorf("match %+v, %v", m, err)
		}
	})
}

// gardens is an AniList with a show of two seasons and a film of it.
func gardens() *al.Fake {
	return al.New(
		al.Entry(9101, "TV", "Star Garden", "Hoshi no Niwa", "2019-04-01", al.Sequel(9102)),
		al.Entry(9102, "TV", "Star Garden: The Long Night", "Hoshi no Niwa: Nagai Yoru", "2020-10-01", al.Prequel(9101)),
	)
}

// Accepting an anime show's seasons when the user has the show opens the
// page that merges the two, with the seasons as they said, and those the
// library's lacks there by then.
func TestReviewAnimeInLibrary(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t, gardens())
	had := r.from("anilist", 9101, "show", "Star Garden", store.CatalogSeason{Number: 1, Title: "Star Garden", ExternalIDs: map[string]any{"anilist": 9101}})
	from, id := r.imported(animeShow("star-garden", "star garden", true, map[int]string{1: "The Long Night"}, 1, 2))
	item := "/review/" + r.id(id)
	if loc := r.post(item+"/pick", form("source", "anilist", "work", "9102", "score", "0.7")); loc != item {
		t.Fatalf("picking went to %s", loc)
	}
	r.runAll()
	m, err := r.st.Match(t.Context(), r.u, id)
	if err != nil || m.Status != store.MatchReview || m.Proposal == nil || len(m.Proposal.Seasons) != 2 {
		t.Fatalf("walked %+v, %v", m, err)
	}
	one, two := m.Proposal.Seasons[0].WorkID, m.Proposal.Seasons[1].WorkID
	both := r.post(item+"/seasons", form("seed", "9102", "season_"+r.id(one), "9102", "season_"+r.id(two), "9101"))
	contains(t, "both placed", both, "&season_"+r.id(one)+"=", "&season_"+r.id(two)+"=")
	to := r.post(item+"/seasons", form("seed", "9102", "season_"+r.id(one), "9102", "season_"+r.id(two), "0"))
	if !strings.HasPrefix(to, r.reviewMerge(had, from, id)+"&") {
		t.Fatalf("accepting went to %s", to)
	}
	if _, err := r.st.Entry(t.Context(), r.u, from); err != nil {
		t.Errorf("merged before asking: %v", err)
	}
	kept := r.seasons(had)
	if len(kept) != 2 {
		t.Fatalf("the show has %+v", kept)
	}
	if got := r.get(item); !strings.Contains(got, `action="`+item+`/seasons"`) {
		t.Error("the import's seasons aren't there to come back to")
	}
	// While the library's show looks for its own seasons, the page waits, and
	// keeps the ones picked.
	e, err := r.st.Entry(t.Context(), r.u, had)
	r.do(err)
	r.do(r.m.Refresh.Rewalk(t.Context(), e.Work.ID))
	contains(t, "waiting", r.get(to), `href="`+strings.ReplaceAll(to, "&", "&amp;")+`" data-fallback`)
	sent := form("from", r.id(from), "match", "1", "review", r.id(id), "season_"+r.id(one), r.id(kept[1].ID), "season_"+r.id(two), "0")
	if loc := r.post("/entries/"+r.id(had)+"/merge", sent); loc != to {
		t.Errorf("merging meanwhile went to %s, not %s", loc, to)
	}
	_, err = r.st.DB.ExecContext(t.Context(), `UPDATE jobs SET done_at = datetime('now')`)
	r.do(err)
	page := r.get(to)
	r.checkCatalan(to)
	f := pageForm(page)
	if f.Get("season_"+r.id(one)) != r.id(kept[1].ID) || f.Get("season_"+r.id(two)) != "0" {
		t.Errorf("seasons picked %v, of %+v", f, kept)
	}
	contains(t, "merge", page, `href="`+item+`" data-leave`, "be undone.")
	if loc := r.post("/entries/"+r.id(had)+"/merge", f); loc != "/review" {
		t.Errorf("merging went to %s", loc)
	}
	if on := r.on(had); !slices.Equal(on, []int{2, 3}) {
		t.Errorf("passes on seasons %v", on)
	}
	if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchAccepted || m.EntryID != had {
		t.Errorf("match %+v, %v", m, err)
	}
}

// One with no seasons to place has nothing to ask but that, so its pick opens
// the page at once; a season of the show that the library's doesn't say it
// has is found by the walk, which leaves the merge to the user.
func TestReviewAnimeWhole(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t, gardens())
	had := r.from("anilist", 9101, "show", "Star Garden", store.CatalogSeason{Number: 1, Title: "Star Garden", ExternalIDs: map[string]any{"anilist": 9101}})
	from, id := r.imported(animeShow("star-garden", "star garden", true, nil, 0))
	item := "/review/" + r.id(id)
	to := r.post(item+"/pick", form("source", "anilist", "work", "9101"))
	if to != r.reviewMerge(had, from, id) {
		t.Fatalf("picking went to %s", to)
	}
	if to := r.post(item+"/pick", form("source", "anilist", "work", "9102")); to != "/review" {
		t.Errorf("picking the season went to %s", to)
	}
	r.runAll()
	m, err := r.st.Match(t.Context(), r.u, id)
	if err != nil || m.Status != store.MatchReview || m.EntryID != from {
		t.Fatalf("walked %+v, %v", m, err)
	}
	page := r.get(item)
	contains(t, "walked", page, `action="`+item+`/seasons"`)
	if to = r.post(item+"/seasons", form("seed", "9102")); to != r.reviewMerge(had, from, id) {
		t.Fatalf("accepting went to %s", to)
	}
	if loc := r.post("/entries/"+r.id(had)+"/merge", pageForm(r.get(to))); loc != "/review" {
		t.Errorf("merging went to %s", loc)
	}
	if m, err := r.st.Match(t.Context(), r.u, id); err != nil || m.Status != store.MatchAccepted || m.EntryID != had {
		t.Errorf("match %+v, %v", m, err)
	}
}
