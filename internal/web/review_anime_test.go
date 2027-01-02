package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

func animeShow(key, title string, uncertain bool, titles map[int]string, seasons ...int) storetest.ImportedWork {
	w := storetest.ImportedWork{NewEntry: store.NewEntry{Type: "show", Title: title},
		Hints: store.ImportHints{Key: "show:" + key, Anime: true, Uncertain: uncertain, SeasonTitles: titles}}
	for _, n := range seasons {
		year := fuzzy.Date(strconv.Itoa(2010 + n))
		w.Seasons = max(w.Seasons, n)
		w.Passes = append(w.Passes, storetest.ImportedPass{Season: n, PassInput: store.PassInput{Status: "done", Started: year, Finished: year}})
	}
	return w
}

func TestReviewAnimeShow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []storetest.ImportedWork{
		// Its third season's name is like nothing on AniList: review.
		animeShow("long-river", "Long River", false, map[int]string{2: "Kaigan Arc", 3: "Epilogue"}, 1, 2, 3),
		// The list wasn't sure: review, with nothing walked.
		animeShow("star-garden", "Star Garden", true, nil, 1, 2),
		// Logged as a whole: once picked, there's nothing left to ask.
		animeShow("sky-garden", "Sky Garden", true, nil, 0),
	} {
		if _, err := storetest.Add(ctx, st, u.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	fake := al.New(
		al.Entry(9101, "TV", "Star Garden", "Hoshi no Niwa", "2019-04-01", al.Sequel(9102)),
		al.Entry(9102, "TV", "Star Garden Season 2", "Hoshi no Niwa 2", "2020-10-01", al.Prequel(9101)),
		al.Entry(9301, "TV", "Long River", "Nagai Kawa", "2010-04-01", al.Sequel(9302)),
		al.Entry(9302, "TV", "Long River: Kaigan Arc", "Nagai Kawa: Kaigan-hen", "2012-04-01", al.Prequel(9301)),
	)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	sources := []provider.Source{&fakeSource{}, fake}
	m := &match.Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: sources, Log: log}
	runner := &jobs.Runner{Queue: q, Handlers: m.Handlers(), Log: log}
	runAll := func() {
		t.Helper()
		for {
			ran, err := runner.RunOne(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ran {
				return
			}
		}
	}
	if _, err := m.QueueAll(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	runAll()
	alexC := newApp(t, d, withSources(sources...), func(c *Config) { c.Matcher = m })
	robin := alexC.as("robin@example.com")

	// Long River: the proposed seasons, as a form.
	lr := matchID(t, st, u.ID, "show:long-river")
	lrPath := "/review/" + alexC.id(lr)
	mt, err := st.Match(ctx, u.ID, lr)
	if err != nil || mt.Proposal == nil || len(mt.Proposal.Seasons) != 3 {
		t.Fatalf("Long River %+v, %v", mt, err)
	}
	ws := mt.Proposal.Seasons
	season := func(i int) string { return "season_" + alexC.id(ws[i].WorkID) }
	page := alexC.get(lrPath)
	contains(t, "Long River", page, "marked this as anime", `data-hook="picked"`, "Long River", `action="`+lrPath+`/seasons"`,
		`name="seed" value="9301"`, `name="`+season(0)+`"`, `name="`+season(2)+`"`, `<option value="9302" selected>S2 · Long River: Kaigan Arc (2012)</option>`,
		"Your S3 · Epilogue", "Done 2013", `value="anilist"`)
	if w := robin.req(http.MethodGet, lrPath, nil); w.Code != http.StatusNotFound {
		t.Errorf("robin saw alex's anime match: %d", w.Code)
	}
	accept := form("seed", "9301", season(0), "9301", season(1), "9302", season(2), "9302")
	if w := robin.req(http.MethodPost, lrPath+"/seasons", accept); w.Code != http.StatusNotFound {
		t.Errorf("robin accepted alex's seasons: %d", w.Code)
	}
	// A stale form is shown again.
	stale := form("seed", "9101", season(2), "9302")
	if w := alexC.req(http.MethodPost, lrPath+"/seasons", stale); w.Code != http.StatusConflict {
		t.Errorf("stale seasons: %d", w.Code)
	} else {
		contains(t, "stale", w.Body.String(), "changed meanwhile")
	}
	// A proposal saved before the walk noted an untitled first season
	// shows the note, and its seasons can't be accepted.
	var ch anilist.Chain
	if err := json.Unmarshal(mt.Proposal.Chain, &ch); err != nil {
		t.Fatal(err)
	}
	ch.Seasons[0].English, ch.Seasons[0].Romaji, ch.Seasons[0].Native = " ", "", ""
	untitled := *mt.Proposal
	if untitled.Chain, err = json.Marshal(ch); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetAnimeWalk(ctx, u.ID, lr, untitled); err != nil {
		t.Fatal(err)
	}
	page = alexC.get(lrPath)
	contains(t, "untitled", page, "AniList has no title for the picked entry")
	lacks(t, "untitled", page, `action="`+lrPath+`/seasons"`)
	if w := alexC.req(http.MethodPost, lrPath+"/seasons", accept); w.Code != http.StatusConflict {
		t.Errorf("untitled seasons: %d", w.Code)
	}
	if _, err := st.SetAnimeWalk(ctx, u.ID, lr, *mt.Proposal); err != nil {
		t.Fatal(err)
	}

	// Sky Garden has no seasons to map: the pick moves on, and the walk
	// accepts it.
	sky := matchID(t, st, u.ID, "show:sky-garden")
	if loc := alexC.post("/review/"+alexC.id(sky)+"/pick", form("source", "anilist", "work", "9101", "score", "0.6")); loc != lrPath {
		t.Errorf("after picking Sky Garden: %s", loc)
	}
	runAll()
	if mt, _ := st.Match(ctx, u.ID, sky); mt.Status != store.MatchAccepted || mt.SourceID != "9101" {
		t.Errorf("Sky Garden %+v", mt)
	}

	// Star Garden: no proposal; the user picks season 2's entry, and the
	// page waits for the walk.
	sg := matchID(t, st, u.ID, "show:star-garden")
	sgPath := "/review/" + alexC.id(sg)
	page = alexC.get(sgPath)
	lacks(t, "Star Garden", page, "/seasons\"")
	contains(t, "Star Garden", page, `name="work" value="9101"`)
	if w := robin.req(http.MethodPost, sgPath+"/pick", form("source", "anilist", "work", "9102")); w.Code != http.StatusNotFound {
		t.Errorf("robin picked for alex: %d", w.Code)
	}
	if loc := alexC.post(sgPath+"/pick", form("source", "anilist", "work", "9102", "score", "0.7")); loc != sgPath {
		t.Errorf("after picking: %s", loc)
	}
	contains(t, "walking", alexC.get(sgPath), "Finding the seasons on AniList", `href="`+sgPath+`"`)
	runAll()
	page = alexC.get(sgPath)
	contains(t, "walked", page, `data-hook="picked"`, "Star Garden Season 2", `<option value="9101" selected>`, `<option value="9102" selected>`)
	// Sky Garden is that show in the library, so the two merge.
	merge := alexC.post(sgPath+"/seasons", form("seed", "9102"))
	into, _, ok := strings.Cut(merge, "?from=")
	if !ok {
		t.Fatalf("after accepting Star Garden: %s", merge)
	}
	if loc := alexC.post(into, pageForm(alexC.get(merge))); loc != lrPath {
		t.Errorf("after merging Star Garden: %s", loc)
	}
	if mt, _ := st.Match(ctx, u.ID, sg); mt.Status != store.MatchAccepted || mt.SourceID != "9101" {
		t.Errorf("Star Garden %+v", mt)
	}

	// Long River: the epilogue was part of the Kaigan Arc.
	if loc := alexC.post(lrPath+"/seasons", accept); loc != "/review" {
		t.Errorf("after accepting Long River: %s", loc)
	}
	mt, _ = st.Match(ctx, u.ID, lr)
	if mt.Status != store.MatchAccepted || mt.DecidedBy != "user" {
		t.Fatalf("Long River %+v", mt)
	}
	e, err := st.Entry(ctx, u.ID, mt.EntryID)
	if err != nil || e.Work.IsCustom || len(e.Seasons) != 2 {
		t.Errorf("Long River entry %+v, %v", e, err)
	}
}

// TestReviewAnimeOnTMDB: a TMDB film that is anime, which AniList's
// search doesn't settle, waits in review offering AniList only, or
// keeping it on TMDB.
func TestReviewAnimeOnTMDB(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "movie", Title: "Paper Sky", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 7001}, Metadata: json.RawMessage(`{"genres": [{"id": 16}], "original_language": "ja"}`)}, false); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	sources := []provider.Source{&fakeSource{}, al.New(al.Entry(9101, "TV", "Star Garden", "Hoshi no Niwa", "2019-04-01"))}
	m := &match.Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: sources, Log: log}
	if err := q.Enqueue(ctx, match.KindAnimeMoves, "tmdb", struct{}{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	runner := &jobs.Runner{Queue: q, Handlers: m.Handlers(), Log: log}
	for {
		ran, err := runner.RunOne(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			break
		}
	}
	ms, err := st.Matches(ctx, u.ID, store.MatchReview, store.Window{Limit: 10})
	if err != nil || len(ms) != 1 || !ms[0].Hints.FromTMDB {
		t.Fatalf("in review: %+v, %v", ms, err)
	}
	alexC := newApp(t, d, withSources(sources...), func(c *Config) { c.Matcher = m })
	path := "/review/" + alexC.id(ms[0].ID)
	page := alexC.get(path)
	contains(t, "move", page, "anime come from AniList", "Keep it on TMDB")
	lacks(t, "move", page, `name="src"`, "Keep as entered") // AniList only
	ca := *alexC
	ca.lang = "ca"
	contains(t, "move in Catalan", ca.get(path), "Deixa-la a TMDB")

	if loc := alexC.post(path+"/keep", form()); loc != "/review" {
		t.Errorf("after keeping: %s", loc)
	}
	if again, err := (&store.Shared{DB: st.DB}).QueueAnimeMoves(ctx, 10); err != nil || len(again) != 0 {
		t.Errorf("proposed again: %+v, %v", again, err)
	}
}
