package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/keep"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

func animeShow(key, title string, uncertain bool, titles map[int]string, seasons ...int) keep.PlanWork {
	w := keep.PlanWork{Key: "show:" + key, Type: "show", Title: title, Anime: true, Uncertain: uncertain, SeasonTitles: titles,
		Refs: []string{"keep:watch:2020:" + key}}
	for i, n := range seasons {
		year := strconv.Itoa(2010 + n)
		w.Seasons = max(w.Seasons, n)
		w.Passes = append(w.Passes, keep.PlanPass{Season: n, Status: "done", Started: year, Finished: year,
			Seen: []keep.Sighting{}, Ref: "keep:watch:" + year + ":" + key, Order: i})
	}
	return w
}

func TestReviewAnimeShow(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	plan := keep.Plan{Works: []keep.PlanWork{
		// Its third season's name is like nothing on AniList: review.
		animeShow("long-river", "Long River", false, map[int]string{2: "Kaigan Arc", 3: "Epilogue"}, 1, 2, 3),
		// The list wasn't sure: review, with nothing walked.
		animeShow("star-garden", "Star Garden", true, nil, 1, 2),
		// Logged as a whole: once picked, there's nothing left to ask.
		animeShow("sky-garden", "Sky Garden", true, nil, 0),
	}}
	if _, err := st.ImportKeep(ctx, u.ID, plan, nil, false); err != nil {
		t.Fatal(err)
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
	m := &match.Matcher{Store: st, Queue: q, Sources: sources, Log: log}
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
	h := New(Config{
		DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex, "robin@example.com"}, Version: "test", Log: log,
		Now:     func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) },
		Sources: sources, Matcher: m,
	})
	alexC := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}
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
	contains(t, "Long River", page, "marked this as anime", "Picked: Long River.", `action="`+lrPath+`/seasons"`,
		`name="seed" value="9301"`, `name="`+season(0)+`"`, `name="`+season(2)+`"`, `<option value="9302" selected>2. Long River: Kaigan Arc (2012)</option>`,
		"Your season 3: Epilogue", "Done 2013", `value="anilist"`)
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
	contains(t, "walked", page, "Picked: Star Garden Season 2.", `<option value="9101" selected>`, `<option value="9102" selected>`)
	if loc := alexC.post(sgPath+"/seasons", form("seed", "9102")); loc != lrPath {
		t.Errorf("after accepting Star Garden: %s", loc)
	}
	if mt, _ := st.Match(ctx, u.ID, sg); mt.Status != store.MatchAccepted || mt.SourceID != "9102" {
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
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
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
	m := &match.Matcher{Store: st, Queue: q, Sources: sources, Log: log}
	if err := q.Enqueue(ctx, refresh.KindAnimeMoves, "tmdb", struct{}{}, time.Time{}); err != nil {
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
	ms, err := st.Matches(ctx, u.ID, store.MatchReview, 10)
	if err != nil || len(ms) != 1 || !ms[0].Hints.FromTMDB {
		t.Fatalf("in review: %+v, %v", ms, err)
	}
	h := New(Config{
		DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex}, Version: "test", Log: log,
		Now:     func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) },
		Sources: sources, Matcher: m,
	})
	alexC := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}
	path := "/review/" + alexC.id(ms[0].ID)
	page := alexC.get(path)
	contains(t, "move", page, "anime come from AniList", "Keep it on TMDB", "Search again")
	lacks(t, "move", page, `name="src"`, "Keep as entered") // AniList only
	ca := *alexC
	ca.lang = "ca"
	contains(t, "move in Catalan", ca.get(path), "Deixa-la a TMDB")

	if loc := alexC.post(path+"/keep", form()); loc != "/review" {
		t.Errorf("after keeping: %s", loc)
	}
	if again, err := st.QueueAnimeMoves(ctx, 10); err != nil || len(again) != 0 {
		t.Errorf("proposed again: %+v, %v", again, err)
	}
}
