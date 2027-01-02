package match

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// An invented AniList: Star Garden (two seasons, a film, a third
// season), Moon Tales (arcs), Long River (two seasons), and a film of
// its own.
func fakeAniList() *al.Fake {
	return al.New(
		al.Entry(9101, "TV", "Star Garden", "Hoshi no Niwa", "2019-04-01", al.Sequel(9102)),
		al.Entry(9102, "TV", "Star Garden Season 2", "Hoshi no Niwa 2", "2020-10-01", al.Prequel(9101), al.Sequel(9103)),
		al.Entry(9103, "MOVIE", "Star Garden: The Movie", "Hoshi no Niwa Movie", "2021-05-01", al.Prequel(9102), al.Sequel(9104)),
		al.Entry(9104, "TV", "Star Garden Season 3", "Hoshi no Niwa 3", "2022-07-01", al.Prequel(9103)),

		al.Entry(9201, "TV", "Moon Tales", "Tsuki Monogatari", "2015-01-01", al.Sequel(9202)),
		al.Entry(9202, "TV", "", "Tsuki Monogatari: Second Arc", "2017-01-01", al.Prequel(9201), al.Sequel(9203)),
		al.Entry(9203, "TV", "", "Tsuki Monogatari: Final Arc", "2019-01-01", al.Prequel(9202)),

		al.Entry(9301, "TV", "Long River", "Nagai Kawa", "2010-04-01", al.Sequel(9302)),
		al.Entry(9302, "TV", "Long River: Kaigan Arc", "Nagai Kawa: Kaigan-hen", "2012-04-01", al.Prequel(9301)),

		al.Entry(9401, "MOVIE", "Paper Sky", "Kami no Sora", "2016-08-01"),
	)
}

func pass(season int, status, year string) storetest.ImportedPass {
	p := storetest.ImportedPass{Season: season, PassInput: store.PassInput{Status: status, Started: fuzzy.Date(year)}}
	if status == "done" {
		p.Finished = p.Started
	}
	return p
}

func animeWork(typ, key, title string, titles map[int]string, passes ...storetest.ImportedPass) storetest.ImportedWork {
	w := storetest.ImportedWork{NewEntry: store.NewEntry{Type: typ, Title: title},
		Hints: store.ImportHints{Key: typ + ":" + key, Anime: true, SeasonTitles: titles}, Passes: passes}
	for _, p := range passes {
		w.Seasons = max(w.Seasons, p.Season)
	}
	return w
}

type animeSetup struct {
	*setup
	al    *al.Fake
	robin int64
}

func newAnimeSetup(t *testing.T, works ...storetest.ImportedWork) *animeSetup {
	t.Helper()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	alex, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	robin, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "robin@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range works {
		if _, err := storetest.Add(ctx, st, alex.ID, w); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	s := &animeSetup{setup: &setup{store: st, queue: q, user: alex.ID}, al: fakeAniList(), robin: robin.ID}
	s.tmdb = &fake{id: "tmdb", types: []string{"movie", "show"}}
	r := &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: q, Covers: covers.New(t.TempDir(), "test", log), Log: log}
	s.m = &Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: []provider.Source{s.tmdb, s.al}, Refresh: r, Log: log}
	s.runner = &jobs.Runner{Queue: q, Handlers: s.m.Handlers(), Log: log}
	return s
}

// seasonsOf returns a show's live seasons: AniList ID (0 if none) by
// number, and the passes on each (by their status and start year).
func (s *animeSetup) seasonsOf(t *testing.T, showID int64) (map[int]int64, map[int64][]string) {
	t.Helper()
	type row struct {
		id, anilist int64
		n           int
	}
	rows, err := s.store.DB.QueryContext(t.Context(), `SELECT id, coalesce(external_ids ->> '$.anilist', 0), sort_index FROM works
		WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index`, showID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	byNumber := map[int]int64{}
	passes := map[int64][]string{}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.anilist, &r.n); err != nil {
			t.Fatal(err)
		}
		byNumber[r.n] = r.anilist
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		prs, err := s.store.DB.QueryContext(t.Context(), `SELECT p.status || ' ' || coalesce(p.started, '') FROM passes p
			WHERE p.season_work_id = ? AND p.deleted_at IS NULL ORDER BY p.started, p.id`, r.id)
		if err != nil {
			t.Fatal(err)
		}
		for prs.Next() {
			var p string
			prs.Scan(&p)
			passes[r.anilist] = append(passes[r.anilist], p)
		}
		if err := prs.Err(); err != nil {
			t.Fatal(err)
		}
		prs.Close()
	}
	return byNumber, passes
}

func TestAnimeBatches(t *testing.T) {
	t.Parallel()
	var works []storetest.ImportedWork
	for i := range 12 {
		works = append(works, animeWork("show", fmt.Sprintf("nothing-%d", i), fmt.Sprintf("Nothing %d", i), nil, pass(1, "done", "2020")))
	}
	works = append(works, animeWork("movie", "paper-sky", "Paper Sky", nil, pass(0, "done", "2021")))
	s := newAnimeSetup(t, works...)
	n, err := s.m.QueueAll(t.Context(), s.user)
	if err != nil || n != 13 {
		t.Fatalf("queued %d, %v", n, err)
	}
	s.runAll(t)
	// 13 works: two jobs, one search request each (nothing had another
	// title to try).
	if len(s.al.Batches) != 2 || len(s.al.Batches[0]) != 10 || len(s.al.Batches[1]) != 3 {
		t.Errorf("batches %v", s.al.Batches)
	}
	if len(s.tmdb.searches) != 0 {
		t.Errorf("anime searched on TMDB: %v", s.tmdb.searches)
	}
	ms := s.byTitle(t)
	if m := ms["movie:paper-sky"]; m.Status != store.MatchAccepted || m.Source != "anilist" || m.SourceID != "9401" {
		t.Errorf("Paper Sky %+v", m)
	}
	if m := ms["show:nothing-3"]; m.Status != store.MatchReview || len(m.Candidates) != 0 {
		t.Errorf("Nothing 3 %+v", m)
	}
}

func TestAnimeShowAutoAccepted(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t,
		// Numbered as AniList numbers it: by number.
		animeWork("show", "star-garden", "Star Garden", nil,
			pass(1, "done", "2020"), pass(2, "done", "2021"), pass(3, "in_progress", "2023")),
		// Arcs named: by title (the second and third have no English title).
		animeWork("show", "moon-tales", "Moon Tales", map[int]string{2: "Second Arc", 3: "Final Arc"},
			pass(1, "done", "2016"), pass(2, "done", "2018"), pass(3, "dropped", "2020")),
	)
	ctx := t.Context()
	if _, err := s.store.DB.ExecContext(ctx, `UPDATE works SET custom_genres = '["drama"]' WHERE is_custom = 1 AND parent_id IS NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms := s.byTitle(t)
	sg := ms["show:star-garden"]
	if sg.Status != store.MatchAccepted || sg.DecidedBy != "auto" || sg.Source != "anilist" || sg.SourceID != "9101" || sg.IntoWorkID != sg.WorkID {
		t.Fatalf("Star Garden %+v", sg)
	}
	if !slices.Equal(s.al.Walks, []int64{9101, 9201}) {
		t.Errorf("walks %v", s.al.Walks)
	}
	seasons, passes := s.seasonsOf(t, sg.WorkID)
	if seasons[1] != 9101 || seasons[2] != 9102 || seasons[3] != 9104 || len(seasons) != 3 {
		t.Errorf("Star Garden seasons %v", seasons)
	}
	if !slices.Equal(passes[9101], []string{"done 2020"}) || !slices.Equal(passes[9102], []string{"done 2021"}) ||
		!slices.Equal(passes[9104], []string{"in_progress 2023"}) {
		t.Errorf("Star Garden passes %v", passes)
	}
	e, err := s.store.Entry(ctx, s.user, sg.EntryID)
	if err != nil || e.Work.IsCustom || e.Work.Title != "Star Garden" || e.Work.ExternalIDs["anilist"] != 9101.0 {
		t.Errorf("Star Garden entry %+v, %v", e.Work, err)
	}
	var custom sql.NullString
	if err := s.store.DB.QueryRowContext(ctx, `SELECT custom_genres FROM works WHERE id = ?`, sg.WorkID).Scan(&custom); err != nil || custom.Valid {
		t.Errorf("Star Garden's custom genres %v, %v", custom, err)
	}
	// The film between the seasons is a movie work now, in the show's
	// collection; the show's cover and a fetch of the film are queued.
	var film int64
	if err := s.store.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE type = 'movie' AND external_ids ->> '$.anilist' = 9103`).Scan(&film); err != nil {
		t.Errorf("no film: %v", err)
	}
	if pending, _ := s.queue.Pending(ctx, refresh.KindCover, "work:"+itoa(sg.WorkID)); !pending {
		t.Error("no cover queued for the show")
	}
	var fetches int
	s.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND key = ?`, refresh.KindRefresh, "work:"+itoa(film)).Scan(&fetches)
	if fetches != 1 {
		t.Error("no fetch queued for the film")
	}

	mt := ms["show:moon-tales"]
	if mt.Status != store.MatchAccepted || mt.Proposal == nil || !mt.Proposal.Sure {
		t.Fatalf("Moon Tales %+v", mt)
	}
	if hows := []string{mt.Proposal.Seasons[0].How, mt.Proposal.Seasons[1].How, mt.Proposal.Seasons[2].How}; !slices.Equal(hows, []string{"number", "title", "title"}) {
		t.Errorf("Moon Tales mapped by %v", hows)
	}
	seasons, passes = s.seasonsOf(t, mt.WorkID)
	if seasons[1] != 9201 || seasons[2] != 9202 || seasons[3] != 9203 || !slices.Equal(passes[9203], []string{"dropped 2020"}) {
		t.Errorf("Moon Tales seasons %v, passes %v", seasons, passes)
	}
}

func TestAnimeShowToReview(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t,
		// Season 3 has a title nothing in the chain is like, and AniList
		// has two seasons: review, with a proposal.
		animeWork("show", "long-river", "Long River", map[int]string{2: "Kaigan Arc", 3: "Epilogue"},
			pass(1, "done", "2011"), pass(2, "done", "2013"), pass(3, "done", "2014")),
		// The list wasn't sure: review, unwalked.
		func() storetest.ImportedWork {
			w := animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"))
			w.Hints.Uncertain = true
			return w
		}(),
	)
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms := s.byTitle(t)
	if sg := ms["show:star-garden"]; sg.Status != store.MatchReview || sg.Proposal != nil {
		t.Errorf("unsure Star Garden %+v", sg)
	}
	lr := ms["show:long-river"]
	if lr.Status != store.MatchReview || lr.Proposal == nil || lr.Proposal.Sure || lr.Proposal.Seed != 9301 || len(lr.Candidates) == 0 {
		t.Fatalf("Long River %+v", lr)
	}
	p := lr.Proposal.Seasons
	if len(p) != 3 || p[0].AniList != 9301 || p[0].How != "number" || p[1].AniList != 9302 || p[1].How != "title" || !p[1].Sure || p[2].Sure {
		t.Errorf("Long River proposal %+v", p)
	}

	// Robin can't accept or pick alex's.
	seasons := map[int64]int64{p[2].WorkID: 9302}
	if _, err := s.m.AcceptAnimeSeasons(ctx, s.robin, lr.ID, 9301, seasons); err == nil {
		t.Error("robin accepted alex's seasons")
	}
	if err := s.m.PickAnimeShow(ctx, s.robin, lr.ID, "9301", 1); err == nil {
		t.Error("robin picked for alex")
	}
	// A stale proposal or a season the chain doesn't have is refused.
	if _, err := s.m.AcceptAnimeSeasons(ctx, s.user, lr.ID, 9201, seasons); err != ErrStale {
		t.Errorf("stale seed: %v", err)
	}
	if _, err := s.m.AcceptAnimeSeasons(ctx, s.user, lr.ID, 9301, map[int64]int64{p[2].WorkID: 9201}); err != ErrStale {
		t.Errorf("a season of another chain: %v", err)
	}
	// A cover alex uploaded for the show is theirs alone: the accepted
	// show drops it and its file goes.
	upload := strings.Repeat("a", 26) + ".jpg"
	for _, f := range []string{upload, covers.Thumb(upload)} {
		if err := os.WriteFile(filepath.Join(s.m.Refresh.Covers.Dir, f), []byte("\xff\xd8\xff"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.DB.ExecContext(ctx, `UPDATE works SET cover_path = ? WHERE id = ?`, upload, lr.WorkID); err != nil {
		t.Fatal(err)
	}
	// The user maps the epilogue to the Kaigan Arc too: the two seasons
	// become one, with both passes.
	res, err := s.m.AcceptAnimeSeasons(ctx, s.user, lr.ID, 9301, seasons)
	if err != nil || res.Merged || res.DroppedCover != upload {
		t.Fatalf("accept: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(s.m.Refresh.Covers.Dir, upload)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("uploaded cover still there: %v", err)
	}
	var cover sql.NullString
	if err := s.store.DB.QueryRowContext(ctx, `SELECT cover_path FROM works WHERE id = ?`, lr.WorkID).Scan(&cover); err != nil || cover.Valid {
		t.Errorf("show's cover %v, %v", cover, err)
	}
	got, passes := s.seasonsOf(t, lr.WorkID)
	if len(got) != 2 || got[1] != 9301 || got[2] != 9302 {
		t.Errorf("Long River seasons %v", got)
	}
	if !slices.Equal(passes[9302], []string{"done 2013", "done 2014"}) || !slices.Equal(passes[9301], []string{"done 2011"}) {
		t.Errorf("Long River passes %v", passes)
	}
	if m, _ := s.store.Match(ctx, s.user, lr.ID); m.Status != store.MatchAccepted || m.DecidedBy != "user" {
		t.Errorf("after accepting %+v", m)
	}
}

func TestAnimePickInReview(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t, func() storetest.ImportedWork {
		w := animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021"))
		w.Hints.Uncertain = true
		return w
	}())
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	sg := s.byTitle(t)["show:star-garden"]
	if sg.Status != store.MatchReview {
		t.Fatalf("Star Garden %+v", sg)
	}
	// An AniList show can't be accepted like a TMDB one.
	if _, err := s.m.Accept(ctx, s.user, sg.ID, "anilist", "9102", "user", 1); err == nil {
		t.Error("accepted an AniList show without its seasons")
	}
	// The user picks season 2's entry: its walk is queued, and finds the
	// chain from the first season.
	if err := s.m.PickAnimeShow(ctx, s.user, sg.ID, "9102", 0.8); err != nil {
		t.Fatal(err)
	}
	if walking, _ := s.m.Walking(ctx, sg.ID, 9102); !walking {
		t.Error("no walk queued")
	}
	s.runAll(t)
	if walking, _ := s.m.Walking(ctx, sg.ID, 9102); walking {
		t.Error("still walking")
	}
	m, _ := s.store.Match(ctx, s.user, sg.ID)
	if m.Status != store.MatchReview || m.Proposal == nil || len(m.Proposal.Chain) == 0 || m.Proposal.By != "user" ||
		len(m.Proposal.Seasons) != 2 || m.Proposal.Seasons[1].AniList != 9102 {
		t.Fatalf("after the walk %+v", m.Proposal)
	}
	// Accepted as proposed, with its links to look up soon.
	s.m.Refresh.Wikidata = wikidataKnows(t)
	if _, err := s.m.AcceptAnimeSeasons(ctx, s.user, sg.ID, 9102, nil); err != nil {
		t.Fatal(err)
	}
	if linking, _ := s.queue.Pending(ctx, refresh.KindLinks, "anime"); !linking {
		t.Error("no Wikidata links queued")
	}
	m, _ = s.store.Match(ctx, s.user, sg.ID)
	if m.Status != store.MatchAccepted || m.SourceID != "9102" || m.Score != 0.8 {
		t.Errorf("accepted %+v", m)
	}
	got, _ := s.seasonsOf(t, sg.WorkID)
	if len(got) != 3 || got[1] != 9101 || got[2] != 9102 || got[3] != 9104 {
		t.Errorf("seasons %v", got)
	}

	// A show the lists didn't split into seasons: once walked, the pick
	// is all there was to decide.
	s3 := newAnimeSetup(t, func() storetest.ImportedWork {
		w := animeWork("show", "whole", "Star Garden", nil, pass(0, "done", "2020"))
		w.Hints.Uncertain = true
		return w
	}())
	if _, err := s3.m.QueueAll(ctx, s3.user); err != nil {
		t.Fatal(err)
	}
	s3.runAll(t)
	whole := s3.byTitle(t)["show:whole"]
	if seasons, _ := s3.store.KeepSeasons(ctx, s3.user, whole.ID); whole.Status != store.MatchReview || len(seasons) != 0 {
		t.Fatalf("whole show %+v, seasons %v", whole, seasons)
	}
	if err := s3.m.PickAnimeShow(ctx, s3.user, whole.ID, "9101", 0.6); err != nil {
		t.Fatal(err)
	}
	s3.runAll(t)
	if m, _ := s3.store.Match(ctx, s3.user, whole.ID); m.Status != store.MatchAccepted || m.SourceID != "9101" || m.DecidedBy != "user" {
		t.Errorf("whole show after its walk %+v", m)
	}

	// A pick AniList no longer has: the proposal says so.
	s2 := newAnimeSetup(t, animeWork("show", "x", "Nothing Here", nil, pass(1, "done", "2020")))
	if _, err := s2.m.QueueAll(ctx, s2.user); err != nil {
		t.Fatal(err)
	}
	s2.runAll(t)
	x := s2.byTitle(t)["show:x"]
	if err := s2.m.PickAnimeShow(ctx, s2.user, x.ID, "999", 0); err != nil {
		t.Fatal(err)
	}
	s2.runAll(t)
	if m, _ := s2.store.Match(ctx, s2.user, x.ID); m.Status != store.MatchReview || m.Proposal == nil || m.Proposal.Error != NotFound {
		t.Errorf("lost entry %+v", m.Proposal)
	}
}

// A show the user picked an entry for while its matching was still
// queued keeps the pick: matching it again doesn't replace it.
func TestAnimePickBeatsMatching(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021")))
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	sg := s.byTitle(t)["show:star-garden"]
	if sg.Status != store.MatchPending {
		t.Fatalf("Star Garden %+v", sg)
	}
	if err := s.m.PickAnimeShow(ctx, s.user, sg.ID, "9102", 0.8); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	m, _ := s.store.Match(ctx, s.user, sg.ID)
	if m.Status != store.MatchReview || m.Proposal == nil || m.Proposal.By != "user" || m.Proposal.Seed != 9102 || len(m.Proposal.Chain) == 0 {
		t.Errorf("after matching %+v, proposal %+v", m, m.Proposal)
	}

	// The user picks the entry whose automatic walk is running: that
	// walk's result is the user's pick's.
	s2 := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021")))
	if _, err := s2.m.QueueAll(ctx, s2.user); err != nil {
		t.Fatal(err)
	}
	sg = s2.byTitle(t)["show:star-garden"]
	if err := s2.m.propose(ctx, s2.user, sg.ID, "9101", 1, "auto"); err != nil {
		t.Fatal(err)
	}
	running, _ := s2.store.Match(ctx, s2.user, sg.ID)
	if err := s2.m.PickAnimeShow(ctx, s2.user, sg.ID, "9101", 0.9); err != nil {
		t.Fatal(err)
	}
	ch, _ := s2.al.Walk(ctx, 9101)
	chain, _ := json.Marshal(ch)
	walked := *running.Proposal
	walked.Chain, walked.Sure = chain, true
	keep, _ := s2.store.KeepSeasons(ctx, s2.user, sg.ID)
	walked.Seasons, _ = MapSeasons(running.Title, keep, ch)
	if err := s2.m.proposed(ctx, s2.user, running, walked); err != nil {
		t.Fatal(err)
	}
	m, _ = s2.store.Match(ctx, s2.user, sg.ID)
	if m.Status == store.MatchAccepted || m.Proposal == nil || m.Proposal.By != "user" || m.Proposal.Score != 0.9 || len(m.Proposal.Chain) == 0 {
		t.Errorf("after the running walk %+v, proposal %+v", m, m.Proposal)
	}

	// The user picks another entry between the automatic walk and its
	// acceptance: the walked proposal isn't accepted.
	s3 := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021")))
	if _, err := s3.m.QueueAll(ctx, s3.user); err != nil {
		t.Fatal(err)
	}
	sg = s3.byTitle(t)["show:star-garden"]
	stale := walked
	stale.By, stale.Score = "auto", 1
	keep, _ = s3.store.KeepSeasons(ctx, s3.user, sg.ID)
	stale.Seasons, _ = MapSeasons(sg.Title, keep, ch)
	if err := s3.m.PickAnimeShow(ctx, s3.user, sg.ID, "9102", 0.8); err != nil {
		t.Fatal(err)
	}
	if _, err := s3.m.acceptAnime(ctx, s3.user, sg.ID, stale, "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("accepting a stale pick: %v", err)
	}
	if m, _ := s3.store.Match(ctx, s3.user, sg.ID); m.Status == store.MatchAccepted || m.Proposal == nil || m.Proposal.Seed != 9102 {
		t.Errorf("after a stale acceptance %+v", m)
	}

	// The user picks the same entry between the automatic walk and its
	// acceptance: the acceptance is refused, and the walk, stored again,
	// is the user's.
	s4 := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021")))
	if _, err := s4.m.QueueAll(ctx, s4.user); err != nil {
		t.Fatal(err)
	}
	sg = s4.byTitle(t)["show:star-garden"]
	if err := s4.m.propose(ctx, s4.user, sg.ID, "9101", 1, "auto"); err != nil {
		t.Fatal(err)
	}
	auto := walked
	auto.By, auto.Score, auto.Sure = "auto", 1, true
	keep, _ = s4.store.KeepSeasons(ctx, s4.user, sg.ID)
	auto.Seasons, _ = MapSeasons(sg.Title, keep, ch)
	if _, err := s4.store.SetAnimeWalk(ctx, s4.user, sg.ID, auto); err != nil {
		t.Fatal(err)
	}
	if err := s4.m.PickAnimeShow(ctx, s4.user, sg.ID, "9101", 0.7); err != nil {
		t.Fatal(err)
	}
	if _, err := s4.m.acceptAnime(ctx, s4.user, sg.ID, auto, "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("accepting over the user's pick: %v", err)
	}
	if err := s4.m.proposed(ctx, s4.user, sg, auto); err != nil {
		t.Fatal(err)
	}
	m, _ = s4.store.Match(ctx, s4.user, sg.ID)
	if m.Status != store.MatchReview || m.Proposal == nil || m.Proposal.By != "user" || m.Proposal.Score != 0.7 || len(m.Proposal.Chain) == 0 {
		t.Errorf("after a stale acceptance of the same entry %+v, proposal %+v", m, m.Proposal)
	}

	// A walk whose proposal was saved but whose outcome wasn't walks
	// again when retried, mapping the seasons as they are now (here the
	// saved proposal is stale: no seasons mapped).
	s5 := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021")))
	if _, err := s5.m.QueueAll(ctx, s5.user); err != nil {
		t.Fatal(err)
	}
	sg = s5.byTitle(t)["show:star-garden"]
	if err := s5.m.PickAnimeShow(ctx, s5.user, sg.ID, "9101", 0.9); err != nil {
		t.Fatal(err)
	}
	saved := walked
	saved.By, saved.Score, saved.Sure, saved.Seasons, saved.Error = "user", 0.9, false, nil, NoSeasons
	if _, err := s5.store.SetAnimeWalk(ctx, s5.user, sg.ID, saved); err != nil {
		t.Fatal(err)
	}
	s5.runAll(t)
	if m, _ := s5.store.Match(ctx, s5.user, sg.ID); m.Status != store.MatchReview || m.Proposal == nil || len(m.Proposal.Seasons) == 0 || m.Proposal.Error != "" {
		t.Errorf("after a retried walk %+v, proposal %+v", m, m.Proposal)
	}

	// So is the user's pick on a match in review whose acceptance failed.
	s6 := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil))
	if _, err := s6.m.QueueAll(ctx, s6.user); err != nil {
		t.Fatal(err)
	}
	sg = s6.byTitle(t)["show:star-garden"]
	if err := s6.store.SetMatchReview(ctx, s6.user, sg.ID, sg.Candidates, ""); err != nil {
		t.Fatal(err)
	}
	if err := s6.m.PickAnimeShow(ctx, s6.user, sg.ID, "9101", 0.9); err != nil {
		t.Fatal(err)
	}
	saved.Error = ""
	if _, err := s6.store.SetAnimeWalk(ctx, s6.user, sg.ID, saved); err != nil {
		t.Fatal(err)
	}
	s6.runAll(t)
	if m, _ := s6.store.Match(ctx, s6.user, sg.ID); m.Status != store.MatchAccepted {
		t.Errorf("after a retried acceptance %+v", m)
	}
}

func TestAnimeMergesIntoCatalog(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t,
		animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"), pass(2, "in_progress", "2021")),
		animeWork("movie", "star-garden-movie", "Star Garden: The Movie", nil, pass(0, "done", "2021")),
	)
	ctx := t.Context()
	// Robin added the show already, and its walk made the film.
	a, err := s.store.AddFromCatalog(ctx, s.robin, store.CatalogWork{Type: "show", Title: "Star Garden", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 9101}, Seasons: []store.CatalogSeason{{Number: 1, Title: "Star Garden",
			ExternalIDs: map[string]any{"anilist": 9101}}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := s.al.Walk(ctx, 9101)
	s.al.Walks = nil
	ac, err := store.AnimeChainFrom(ch)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := (&store.Shared{DB: s.store.DB}).ApplyAnimeChain(ctx, a.WorkID, ac)
	if err != nil || applied.ShowID != a.WorkID {
		t.Fatalf("robin's walk: %+v, %v", applied, err)
	}
	robinSeasons, _ := s.seasonsOf(t, a.WorkID)

	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms := s.byTitle(t)
	sg := ms["show:star-garden"]
	if sg.Status != store.MatchAccepted || sg.IntoWorkID != a.WorkID {
		t.Fatalf("Star Garden %+v (robin's show is %d)", sg, a.WorkID)
	}
	if sg.EntryID == 0 {
		t.Fatal("alex's entry is gone")
	}
	e, err := s.store.Entry(ctx, s.user, sg.EntryID)
	if err != nil || e.Work.ID != a.WorkID {
		t.Fatalf("alex's entry %+v, %v", e.Work, err)
	}
	seasons, passes := s.seasonsOf(t, a.WorkID)
	if len(seasons) != len(robinSeasons) || seasons[1] != 9101 || seasons[2] != 9102 {
		t.Errorf("seasons %v, were %v", seasons, robinSeasons)
	}
	if !slices.Equal(passes[9101], []string{"done 2020"}) || !slices.Equal(passes[9102], []string{"in_progress 2021"}) {
		t.Errorf("passes %v", passes)
	}
	var mergedInto int64
	if err := s.store.DB.QueryRowContext(ctx, `SELECT coalesce(merged_into, 0) FROM works WHERE id = ?`, sg.WorkID).Scan(&mergedInto); err != nil || mergedInto != a.WorkID {
		t.Errorf("alex's show merged into %d, %v", mergedInto, err)
	}

	// The film merged into the one robin's walk made.
	fm := ms["movie:star-garden-movie"]
	var film int64
	s.store.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE type = 'movie' AND deleted_at IS NULL AND external_ids ->> '$.anilist' = 9103`).Scan(&film)
	if fm.Status != store.MatchAccepted || fm.IntoWorkID != film || fm.IntoWorkID == fm.WorkID {
		t.Errorf("film %+v, walk's film %d", fm, film)
	}
}

func TestMapSeasons(t *testing.T) {
	t.Parallel()
	ch := anilist.Build(fakeAniList().Entries, 9201, false)
	keepSeason := func(id int64, n int, title string, passes int) store.KeepSeason {
		k := store.KeepSeason{WorkID: id, Number: n, Title: title}
		for range passes {
			k.Passes = append(k.Passes, store.PassBrief{Status: "done"})
		}
		return k
	}
	cases := []struct {
		name    string
		seasons []store.KeepSeason
		want    []int64
		sure    bool
	}{
		{"by number", []store.KeepSeason{keepSeason(1, 1, "", 1), keepSeason(2, 2, "", 1)}, []int64{9201, 9202}, true},
		{"by title, against the numbers", []store.KeepSeason{keepSeason(1, 1, "Final Arc", 1), keepSeason(2, 2, "Second Arc", 1)},
			[]int64{9203, 9202}, true},
		{"several to one", []store.KeepSeason{keepSeason(1, 1, "Second Arc", 1), keepSeason(2, 2, "Second Arc", 1)},
			[]int64{9202, 9202}, true},
		{"beyond the chain, with passes", []store.KeepSeason{keepSeason(1, 1, "", 1), keepSeason(4, 4, "", 1)}, []int64{9201, 0}, false},
		{"beyond the chain, never watched", []store.KeepSeason{keepSeason(1, 1, "", 1), keepSeason(4, 4, "", 0)}, []int64{9201, 0}, true},
		{"a title like nothing", []store.KeepSeason{keepSeason(2, 2, "Something Else Entirely", 1)}, []int64{9202}, false},
		{"no seasons", nil, nil, true},
	}
	for _, c := range cases {
		got, sure := MapSeasons("Moon Tales", c.seasons, ch)
		var ids []int64
		for _, sm := range got {
			ids = append(ids, sm.AniList)
		}
		if !slices.Equal(ids, c.want) || sure != c.sure {
			t.Errorf("%s: %v sure %v, want %v sure %v (%+v)", c.name, ids, sure, c.want, c.sure, got)
		}
	}
	// Two chain seasons alike: not sure.
	twin := anilist.Build(al.New(
		al.Entry(1, "TV", "Twin Peaks Part 1", "", "2020-01-01", al.Sequel(2)),
		al.Entry(2, "TV", "Twin Peaks Part 2", "", "2021-01-01", al.Prequel(1)),
	).Entries, 1, false)
	if got, sure := MapSeasons("Twin Peaks", []store.KeepSeason{keepSeason(1, 2, "Part", 1)}, twin); sure {
		t.Errorf("ambiguous title sure: %+v", got)
	}
}

// A merge's seasons go to the kept show's by name, whatever each has of the
// show's in it, then by number: one called as the show, or entered by hand,
// has no name to go by, and one only near isn't gone by.
func TestMapMerged(t *testing.T) {
	t.Parallel()
	seasons := func(id int64, titles ...string) (out []store.Work) {
		for i, title := range titles {
			title, original, _ := strings.Cut(title, "|")
			out = append(out, store.Work{ID: id + int64(i), SortIndex: i + 1, Title: title, OriginalTitle: original})
		}
		return out
	}
	const river, saga = "The Long Quiet River", "Lamp Saga: The First Winter"
	for _, c := range []struct {
		show       string
		keep, from []string
		want       []int64 // the kept season each goes to
	}{
		{"Moon Tales", []string{"Moon Tales", "Moon Tales II|Moon Tales: Second Arc", "Moon Tales: Final Arc"},
			[]string{"Season 1", "Final Arc", "Second Arc", "Season 4", "Season 2 Final Arc"}, []int64{1, 3, 2, 0, 0}},
		{river, []string{river, river + " Season 2", river + " Season 3"}, []string{"Season One", "Harbour", "Part 3", "Winter Arc"}, []int64{1, 2, 3, 0}},
		{river, []string{river, river + " Part 2"}, []string{"Part 1", "Part 2", "Part 3"}, []int64{1, 2, 0}},
		{river, []string{river, river + " Part 2", river + " Season 2", river + " Season 3"}, []string{"Season 1", "Season 2", "Season 3"}, []int64{1, 3, 4}},
		{river, []string{"Season 1", "Diamonds", "Golden Winds"}, []string{river, river + ": Golden Winds", river + " - Diamonds"}, []int64{1, 3, 2}},
		{saga, []string{saga, saga + ": After the Storm"}, []string{"The First Winter", saga + ": After the Storm"}, []int64{1, 2}},
		{"Lamp", []string{"Lamp", "Lamplight"}, []string{"Light", "Lamplight"}, []int64{1, 2}},
		{"Lamp", []string{"Lamp", "Twice", "Twice"}, []string{"Lamp", "Season 2", "Twice", "Twice"}, []int64{1, 2, 3, 0}},
	} {
		var m store.EntriesMerge
		m.Keep.Work.Title, m.From.Work.Title = c.show, c.show
		m.Keep.Seasons = seasons(1, c.keep...)
		for _, w := range seasons(11, c.from...) {
			m.Seasons = append(m.Seasons, store.MergeSeason{Work: w})
		}
		got := MapMerged(m)
		for i, want := range c.want {
			if to := got[int64(11+i)]; to != want {
				t.Errorf("%s: %q goes to %d, want %d", c.show, c.from[i], to, want)
			}
		}
	}
	// Each may have the show by another name: the longest that fits is it.
	var other store.EntriesMerge
	other.Keep.Work.Title, other.From.Work.Title = "Lamp", "Lamp Saga"
	other.Keep.Seasons = seasons(1, "Lamp Saga", "Lamp Saga: Dusk")
	other.Seasons = []store.MergeSeason{{Work: seasons(11, "Dusk")[0]}}
	if got := MapMerged(other); got[11] != 2 {
		t.Errorf("by a longer name to %v", got)
	}
	// By its other title too, but for a show with none; and by hand, the
	// title says nothing.
	var m store.EntriesMerge
	m.Keep.Work, m.From.Work = store.Work{Title: "Moon Tales", OriginalTitle: "Tsuki"}, store.Work{Title: "Tales of the Moon"}
	m.Keep.Seasons = seasons(1, "Moon Tales|Tsuki", "Tsuki: Owari|Moon Tales: The End")
	custom := store.Work{ID: 12, SortIndex: 1, Title: "The End", IsCustom: true}
	m.Seasons = []store.MergeSeason{{Work: store.Work{ID: 11, SortIndex: 1, Title: "Tales of the Moon: The End"}}, {Work: custom}}
	if got := MapMerged(m); got[11] != 2 || got[12] != 1 {
		t.Errorf("with other titles to %v", got)
	}
}

// Between AniList and another provider, a season no name places goes to the
// one it aired as or in, as one splits what the other has as one, rather
// than to its number; elsewhere dates say nothing.
func TestMapMergedByDate(t *testing.T) {
	t.Parallel()
	seasons := func(id int64, dates ...fuzzy.Date) (out []store.Work) {
		for i, d := range dates {
			out = append(out, store.Work{ID: id + int64(i), SortIndex: i + 1, Title: "Season " + strconv.Itoa(int(id)+i), ReleaseDate: d})
		}
		return out
	}
	split, whole := []fuzzy.Date{"2022-04-09", "2022-10-08", "2024-01-08"}, []fuzzy.Date{"2022-04-08", "2024-01-07"}
	for _, c := range []struct {
		name       string
		keep, from []fuzzy.Date
		same       bool // both from one provider
		want       []int64
	}{
		{"one split", split, whole, false, []int64{1, 3}},
		{"several as one", whole, split, false, []int64{1, 1, 2}},
		{"of one provider", split, whole, true, []int64{1, 2}},
		{"some weeks apart", []fuzzy.Date{"2022-04-09", "2023-02-14"}, []fuzzy.Date{"2022-04-09", "2022-10-01", "2022-12-31", "2022-12-30"}, false, []int64{1, 1, 2, 1}},
		{"another soon after", []fuzzy.Date{"2022-04-09", "2022-05-10", "2024-01-08"}, []fuzzy.Date{"2022-04-09", "2022-05-01", "2023-11-25"}, false, []int64{1, 2, 3}},
		{"between two", []fuzzy.Date{"2022-04-09", "2022-04-29"}, []fuzzy.Date{"2022-04-19"}, false, []int64{1}},
		{"years after them all", []fuzzy.Date{"2019-04-01", "2020-04-01"}, []fuzzy.Date{"2019-04-01", "2020-04-01", "2021-05-16", "2021-05-17"}, false, []int64{1, 2, 2, 0}},
		{"years into one", []fuzzy.Date{"2019-04-01", "2026-01-10"}, []fuzzy.Date{"2019-04-01", "2026-01-10", "2025-01-10"}, false, []int64{1, 2, 1}},
		{"one without end", []fuzzy.Date{"1999-10-20"}, []fuzzy.Date{"1999-10-20", "2001-03-21", "2024-01-07"}, false, []int64{1, 1, 1}},
		{"the last undated", []fuzzy.Date{"2019-04-01", ""}, []fuzzy.Date{"2019-04-01", "2024-01-07"}, false, []int64{1, 2}},
		{"the last by year", []fuzzy.Date{"2019-04-01", "2024"}, []fuzzy.Date{"2019-04-01", "2024-01-07"}, false, []int64{1, 2}},
		{"years after, by number", []fuzzy.Date{"2019-04-01", "2020-04-01"}, []fuzzy.Date{"2025-01-10"}, false, []int64{1}},
		{"before them all", []fuzzy.Date{"2022-04", "2023-04"}, []fuzzy.Date{"2022-04", "2020-01-01"}, false, []int64{1, 2}},
		{"by month", []fuzzy.Date{"2022-04-20", "2022-10"}, []fuzzy.Date{"2022-04", "2023", "", "2022-10-30"}, false, []int64{1, 2, 0, 2}},
		{"out of order", []fuzzy.Date{"2024-01-08", "2022-04-09", "2023"}, []fuzzy.Date{"2024-02-01", "2022-05-01"}, false, []int64{1, 2}},
	} {
		var m store.EntriesMerge
		m.Keep.Work.ExternalIDs = map[string]any{"anilist": 1.0}
		if c.same {
			m.From.Work.ExternalIDs = m.Keep.Work.ExternalIDs
		}
		m.Keep.Seasons = seasons(1, c.keep...)
		for _, w := range seasons(11, c.from...) {
			m.Seasons = append(m.Seasons, store.MergeSeason{Work: w})
		}
		got := MapMerged(m)
		for i, want := range c.want {
			if to := got[int64(11+i)]; to != want {
				t.Errorf("%s: season %d goes to %d, want %d", c.name, i+1, to, want)
			}
		}
	}
}

// A title AniList doesn't know is searched again by the list's other
// title, in one more request for all such works.
func TestAnimeAltTitle(t *testing.T) {
	t.Parallel()
	w := animeWork("movie", "paper-sky", "Sky of Paper", nil, pass(0, "done", "2021"))
	w.Hints.AltTitles = []string{"Kami no Sora"}
	s := newAnimeSetup(t, w, animeWork("movie", "nothing", "Nothing Here", nil, pass(0, "done", "2021")))
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if len(s.al.Batches) != 2 || len(s.al.Batches[1]) != 1 || s.al.Batches[1][0].Text != "Kami no Sora" {
		t.Errorf("batches %v", s.al.Batches)
	}
	if m := s.byTitle(t)["movie:paper-sky"]; m.Status != store.MatchAccepted || m.SourceID != "9401" {
		t.Errorf("Sky of Paper %+v", m)
	}
}

// Anime titles go to AniList with email addresses taken out, as other
// searches' do, and a title that held one goes to review.
func TestAnimeEmailTitle(t *testing.T) {
	t.Parallel()
	private := animeWork("movie", "paper-sky", "Paper Sky (private feed for someone@example.com)", nil, pass(0, "done", "2021"))
	alt := animeWork("movie", "alt", "someone@example.com", nil, pass(0, "done", "2021"))
	alt.Hints.AltTitles = []string{"Kami no Sora"}
	s := newAnimeSetup(t, private, alt, animeWork("movie", "only", "someone@example.com", nil, pass(0, "done", "2021")))
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	var sent []string
	for _, b := range s.al.Batches {
		for _, q := range b {
			sent = append(sent, q.Text)
		}
	}
	if slices.Sort(sent); !slices.Equal(sent, []string{"Kami no Sora", "Paper Sky"}) {
		t.Errorf("searched for %q", sent)
	}
	ms := s.byTitle(t)
	for _, key := range []string{"movie:paper-sky", "movie:alt", "movie:only"} {
		if m := ms[key]; m.Status != store.MatchReview {
			t.Errorf("%s: %+v", key, m)
		}
	}
	if m := ms["movie:only"]; len(m.Candidates) != 0 {
		t.Errorf("an address alone found %+v", m.Candidates)
	}
	if m := ms["movie:paper-sky"]; len(m.Candidates) == 0 || m.Candidates[0].ID != "9401" {
		t.Errorf("Paper Sky's candidates: %+v", m.Candidates)
	}
}

// A match whose entry went to the Trash before it ran fails, saying so,
// and AniList isn't asked.
func TestAnimeEntryTrashed(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t)
	ctx := t.Context()
	entry, err := storetest.Add(ctx, s.store, s.user, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	if err := s.store.TrashEntry(ctx, s.user, entry); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if m := s.byTitle(t)["show:star-garden"]; m.Status != store.MatchFailed || m.Error == "" {
		t.Errorf("trashed entry's match %+v", m)
	}
	if len(s.al.Batches) != 0 {
		t.Errorf("searched %v", s.al.Batches)
	}
}

// Without AniList, anime goes to review saying no provider could match
// it, rather than to TMDB or nowhere.
func TestAnimeWithoutAniList(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020")))
	s.m.Sources = []provider.Source{s.tmdb}
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if m := s.byTitle(t)["show:star-garden"]; m.Status != store.MatchReview || m.Error != NoProvider {
		t.Errorf("Star Garden %+v", m)
	}
	if len(s.tmdb.searches) != 0 {
		t.Errorf("anime searched on TMDB: %v", s.tmdb.searches)
	}
}

// PickAnimeShow takes its ID from a form: a pick for a film, for a match
// already decided, or of an ID that isn't one is refused as not found
// and queues nothing.
func TestAnimePickRefused(t *testing.T) {
	t.Parallel()
	unsure := func(w storetest.ImportedWork) storetest.ImportedWork { w.Hints.Uncertain = true; return w }
	s := newAnimeSetup(t,
		unsure(animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"))),
		unsure(animeWork("movie", "paper-sky", "Paper Sky", nil, pass(0, "done", "2021"))),
		animeWork("show", "moon-tales", "Moon Tales", nil, pass(1, "done", "2016")),
	)
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms := s.byTitle(t)
	sg, film, accepted := ms["show:star-garden"], ms["movie:paper-sky"], ms["show:moon-tales"]
	if sg.Status != store.MatchReview || film.Status != store.MatchReview || accepted.Status != store.MatchAccepted {
		t.Fatalf("Star Garden %s, Paper Sky %s, Moon Tales %s", sg.Status, film.Status, accepted.Status)
	}
	for _, c := range []struct {
		name    string
		matchID int64
		id      string
	}{
		{"a film", film.ID, "9401"},
		{"an accepted show", accepted.ID, "9201"},
		{"a word", sg.ID, "abc"},
		{"zero", sg.ID, "0"},
		{"a negative ID", sg.ID, "-9101"},
		{"an empty ID", sg.ID, ""},
	} {
		if err := s.m.PickAnimeShow(ctx, s.user, c.matchID, c.id, 1); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	var walks int
	s.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL`, KindAnimeWalk).Scan(&walks)
	if walks != 0 {
		t.Errorf("%d walks queued", walks)
	}
	for _, id := range []int64{sg.ID, film.ID} {
		if m, _ := s.store.Match(ctx, s.user, id); m.Proposal != nil {
			t.Errorf("%s: proposal %+v", m.Title, m.Proposal)
		}
	}
}

// A pick whose chain is all films proposes nothing: the review says the
// entry has no seasons.
func TestAnimePickNoSeasons(t *testing.T) {
	t.Parallel()
	w := animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"))
	w.Hints.Uncertain = true
	s := newAnimeSetup(t, w)
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	sg := s.byTitle(t)["show:star-garden"]
	if err := s.m.PickAnimeShow(ctx, s.user, sg.ID, "9401", 0.5); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	m, _ := s.store.Match(ctx, s.user, sg.ID)
	if m.Status != store.MatchReview || m.Proposal == nil || m.Proposal.Error != NoSeasons {
		t.Errorf("films-only pick %+v, proposal %+v", m, m.Proposal)
	}
}

// A chain whose first season AniList sends with no title at all proposes
// nothing, and a film sent so is left out of the chain: the match is
// decided, never left waiting.
func TestAnimePickNoTitle(t *testing.T) {
	t.Parallel()
	w := animeWork("show", "umi", "Umi 2", nil, pass(1, "done", "2020"))
	s := newAnimeSetup(t, w)
	s.al = al.New(
		al.Entry(9501, "TV", " ", "", "2019-04-01", al.Sequel(9502)),
		al.Entry(9502, "TV", "Umi 2", "", "2020-10-01", al.Prequel(9501), al.Sequel(9503)),
		al.Entry(9503, "MOVIE", "", " ", "2021-05-01", al.Prequel(9502)),
	)
	s.m.Sources = []provider.Source{s.tmdb, s.al}
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	umi := s.byTitle(t)["show:umi"]
	if umi.Status != store.MatchReview || umi.Proposal == nil || umi.Proposal.Error != NoTitle {
		t.Errorf("untitled first season %+v, proposal %+v", umi, umi.Proposal)
	}
	// The same chain saved without the note (before there was one) can't
	// be accepted either: the show would have no title.
	old := *umi.Proposal
	old.Error = ""
	if _, err := s.store.SetAnimeWalk(ctx, s.user, umi.ID, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.AcceptAnimeSeasons(ctx, s.user, umi.ID, old.Seed, nil); !errors.Is(err, ErrStale) {
		t.Errorf("accepting an untitled chain: %v", err)
	}
	// Named now, the film still not: the chain is applied without it.
	s.al.Entries[9501].English = "Umi"
	if err := s.m.PickAnimeShow(ctx, s.user, umi.ID, "9502", 0.5); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if m, _ := s.store.Match(ctx, s.user, umi.ID); m.Status == store.MatchPending || m.Proposal == nil || m.Proposal.Error != "" {
		t.Errorf("named first season %+v, proposal %+v", m, m.Proposal)
	}
	if _, err := s.m.AcceptAnimeSeasons(ctx, s.user, umi.ID, 9502, nil); err != nil {
		t.Fatal(err)
	}
	var films int
	if err := s.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE type = 'movie'`).Scan(&films); err != nil || films != 0 {
		t.Errorf("%d films, %v", films, err)
	}
}

// The store refuses a chain for a match that isn't a show, or a season
// mapped to an entry outside the chain, whatever the matcher checked
// first; and a refusal leaves the show as it was, custom and in review.
func TestAcceptAnimeMatchRefuses(t *testing.T) {
	t.Parallel()
	unsure := func(w storetest.ImportedWork) storetest.ImportedWork { w.Hints.Uncertain = true; return w }
	s := newAnimeSetup(t,
		animeWork("show", "long-river", "Long River", map[int]string{2: "Kaigan Arc", 3: "Epilogue"},
			pass(1, "done", "2011"), pass(2, "done", "2013"), pass(3, "done", "2014")),
		unsure(animeWork("movie", "paper-sky", "Paper Sky", nil, pass(0, "done", "2021"))),
	)
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms := s.byTitle(t)
	lr, film := ms["show:long-river"], ms["movie:paper-sky"]
	if lr.Status != store.MatchReview || lr.Proposal == nil || film.Status != store.MatchReview {
		t.Fatalf("Long River %+v, Paper Sky %+v", lr, film)
	}
	ch, err := s.al.Walk(ctx, 9301)
	if err != nil {
		t.Fatal(err)
	}
	ac, err := store.AnimeChainFrom(ch)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.store.AcceptAnimeMatch(ctx, s.user, film.ID, ac, nil, 9301, "user", 1); err == nil {
		t.Error("a film accepted as an anime show")
	}
	foreign := map[int64]int64{lr.Proposal.Seasons[2].WorkID: 9201}
	if _, _, err := s.store.AcceptAnimeMatch(ctx, s.user, lr.ID, ac, foreign, 9301, "user", 1); err == nil {
		t.Error("a season of another chain accepted")
	}
	for _, mt := range []store.Match{lr, film} {
		var custom bool
		s.store.DB.QueryRowContext(ctx, `SELECT is_custom FROM works WHERE id = ?`, mt.WorkID).Scan(&custom)
		if m, _ := s.store.Match(ctx, s.user, mt.ID); m.Status != store.MatchReview || !custom {
			t.Errorf("%s after a refused accept: %s, custom %v", mt.Title, m.Status, custom)
		}
	}
	if seasons, _ := s.seasonsOf(t, lr.WorkID); seasons[1] != 0 || seasons[2] != 0 || seasons[3] != 0 {
		t.Errorf("Long River seasons keyed %v", seasons)
	}
}

func TestIsAnime(t *testing.T) {
	t.Parallel()
	cases := []struct {
		typ   string
		anime bool
		want  bool
	}{
		{"show", true, true},
		{"movie", true, true},
		{"book", true, false},
		{"game", true, false},
		{"show", false, false},
		{"movie", false, false},
	}
	for _, c := range cases {
		if got := IsAnime(store.Match{Type: c.typ, Hints: store.ImportHints{Anime: c.anime}}); got != c.want {
			t.Errorf("%s, marked anime %v: %v", c.typ, c.anime, got)
		}
	}
}

// Seasons are matched by title at the edges of what counts: the title's
// similarity is pinned by words one letter or so apart, and the chain's
// titles are single words so it is the number of letters changed that
// decides.
func TestMapSeasonsTitleEdges(t *testing.T) {
	t.Parallel()
	chain := func(titles ...string) *anilist.Chain {
		ch := &anilist.Chain{}
		for i, title := range titles {
			ch.Seasons = append(ch.Seasons, anilist.Entry{ID: int64(10 * (i + 1)), English: title})
		}
		return ch
	}
	const title = "abcdefghij"
	sureTitle := "abcdefghijklmnopqrst"
	if got := TitleSimilarity(title, "abcdefwxyz"); got != SeasonTitleMin {
		t.Fatalf("setup: similarity %v is not the least a title counts for", got)
	}
	if got := TitleSimilarity(sureTitle, "abcdefghijklmnopqxyz"); got != SeasonTitleSure {
		t.Fatalf("setup: similarity %v is not the least that is sure", got)
	}
	if got := TitleSimilarity(title, "abcdefghix"); got != 0.9 {
		t.Fatalf("setup: similarity %v", got)
	}
	cases := []struct {
		name   string
		season store.KeepSeason
		chain  *anilist.Chain
		want   store.SeasonMapping
	}{
		{"the first chain season, by its title, against the number",
			store.KeepSeason{WorkID: 1, Number: 2, Title: "Crimson Tide"}, chain("Crimson Tide", "Other Thing"),
			store.SeasonMapping{WorkID: 1, AniList: 10, How: "title", Score: 1, Sure: true}},
		{"alike titles: the first",
			store.KeepSeason{WorkID: 1, Number: 2, Title: "Crimson Tide"}, chain("Crimson Tide", "Crimson Tide"),
			store.SeasonMapping{WorkID: 1, AniList: 10, How: "title", Score: 1}},
		{"the least similarity that counts",
			store.KeepSeason{WorkID: 1, Number: 1, Title: title}, chain("abcdefwxyz"),
			store.SeasonMapping{WorkID: 1, AniList: 10, How: "title", Score: 0.6}},
		{"just below it falls back to the number",
			store.KeepSeason{WorkID: 1, Number: 1, Title: title}, chain("abcdefvwxyz"),
			store.SeasonMapping{WorkID: 1, AniList: 10, How: "number"}},
		{"the least similarity that is sure",
			store.KeepSeason{WorkID: 1, Number: 1, Title: sureTitle}, chain("abcdefghijklmnopqxyz"),
			store.SeasonMapping{WorkID: 1, AniList: 10, How: "title", Score: 0.85, Sure: true}},
		{"a runner-up a tenth behind is no rival",
			store.KeepSeason{WorkID: 1, Number: 1, Title: title}, chain("abcdefghix", title),
			store.SeasonMapping{WorkID: 1, AniList: 20, How: "title", Score: 1, Sure: true}},
		{"a runner-up less than a tenth behind is",
			store.KeepSeason{WorkID: 1, Number: 1, Title: title}, chain("abcdefghix", title, "abcdefghijk"),
			store.SeasonMapping{WorkID: 1, AniList: 20, How: "title", Score: 1}},
	}
	for _, c := range cases {
		got, _ := MapSeasons("Moon Tales", []store.KeepSeason{c.season}, c.chain)
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func sourceIDs(srcs []provider.Source) []string {
	var ids []string
	for _, src := range srcs {
		ids = append(ids, src.ID())
	}
	return ids
}

func TestReviewSources(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t)
	withoutAniList := &Matcher{Sources: []provider.Source{s.tmdb}}
	anime := store.ImportHints{Anime: true}
	cases := []struct {
		name string
		m    *Matcher
		mt   store.Match
		want []string
	}{
		{"a show", s.m, store.Match{Type: "show"}, []string{"tmdb", "anilist"}},
		{"an anime show: AniList first", s.m, store.Match{Type: "show", Hints: anime}, []string{"anilist", "tmdb"}},
		{"an anime film", s.m, store.Match{Type: "movie", Hints: anime}, []string{"anilist", "tmdb"}},
		{"an anime of TMDB's: only AniList", s.m, store.Match{Type: "show", Hints: store.ImportHints{FromTMDB: true}}, []string{"anilist"}},
		{"a book has no AniList", s.m, store.Match{Type: "book", Hints: anime}, nil},
		{"AniList not configured", withoutAniList, store.Match{Type: "show", Hints: anime}, []string{"tmdb"}},
	}
	for _, c := range cases {
		if got := sourceIDs(c.m.ReviewSources(c.mt)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// reviewShow is an anime show that went to review with no pick yet.
func reviewShow(t *testing.T) (*animeSetup, store.Match) {
	t.Helper()
	w := animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"))
	w.Hints.Uncertain = true
	s := newAnimeSetup(t, w)
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	mt := s.byTitle(t)["show:star-garden"]
	if mt.Status != store.MatchReview {
		t.Fatalf("Star Garden %+v", mt)
	}
	return s, mt
}

func TestProposeErrors(t *testing.T) {
	t.Parallel()
	s, mt := reviewShow(t)
	ctx := t.Context()
	const gone = 987654
	if err := s.m.propose(ctx, s.user, gone, "9101", 1, "user"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a user's pick of a match that isn't there: %v", err)
	}
	if err := s.m.propose(ctx, s.user, gone, "9101", 1, "auto"); err != nil {
		t.Errorf("a pick by the job of a match dealt with meanwhile: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.m.propose(cancelled, s.user, mt.ID, "9101", 1, "auto"); err == nil {
		t.Error("a pick the database refused went unnoticed")
	}
	if m, _ := s.store.Match(ctx, s.user, mt.ID); m.Proposal != nil {
		t.Errorf("proposal %+v", m.Proposal)
	}
}

// A pick by the user runs its walk now, even if one is waiting; the
// matching job's own pick waits its turn.
func TestProposeRunsUserPickNow(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"user", "auto"} {
		s, mt := reviewShow(t)
		ctx := t.Context()
		later := time.Now().Add(time.Hour)
		if err := s.queue.Enqueue(ctx, KindAnimeWalk, walkKey(mt.ID, 9101), walkJob{UserID: s.user, MatchID: mt.ID, Seed: 9101}, later); err != nil {
			t.Fatal(err)
		}
		if err := s.m.propose(ctx, s.user, mt.ID, "9101", 1, by); err != nil {
			t.Fatal(err)
		}
		ran, err := s.runner.RunOne(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if want := by == "user"; ran != want {
			t.Errorf("picked by %s: walk ran %v, want %v", by, ran, want)
		}
	}
}

// A walk job does nothing for an entry that is no longer the pick, or a
// match no longer open to the one who picked it.
func TestRunWalkLeavesStaleJobs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		by     string // who picked; "" for nobody
		status string
		seed   int64
		walks  int
	}{
		{"nothing picked", "", store.MatchReview, 9101, 0},
		{"another entry picked", "user", store.MatchReview, 9201, 0},
		{"the user's pick, in review", "user", store.MatchReview, 9101, 1},
		{"the user's pick, failed", "user", store.MatchFailed, 9101, 1},
		{"the job's pick, still pending", "auto", store.MatchPending, 9101, 1},
		{"the job's pick, already in review", "auto", store.MatchReview, 9101, 0},
		{"the job's pick, failed", "auto", store.MatchFailed, 9101, 0},
		{"the user's pick, accepted", "user", store.MatchAccepted, 9101, 0},
		{"the job's pick, accepted", "auto", store.MatchAccepted, 9101, 0},
		{"the user's pick, kept custom", "user", store.MatchKeptCustom, 9101, 0},
	}
	for _, c := range cases {
		s, mt := reviewShow(t)
		ctx := t.Context()
		if c.by != "" {
			if err := s.store.PickAnime(ctx, s.user, mt.ID, 9101, 1, c.by); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.store.DB.ExecContext(ctx, `UPDATE matches SET status = ? WHERE id = ?`, c.status, mt.ID); err != nil {
			t.Fatal(err)
		}
		payload := fmt.Sprintf(`{"user_id":%d,"match_id":%d,"seed":%d}`, s.user, mt.ID, c.seed)
		if err := s.m.runWalk(ctx, json.RawMessage(payload)); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if len(s.al.Walks) != c.walks {
			t.Errorf("%s: %d walks, want %d", c.name, len(s.al.Walks), c.walks)
		}
	}
}

// picky is an AniList that turns down a search for a title with "!" in
// it, and answers every other with an untitled entry as well.
type picky struct{ *al.Fake }

func (p picky) SearchBatch(ctx context.Context, qs []anilist.Query) ([][]provider.Candidate, error) {
	for _, q := range qs {
		if strings.Contains(q.Text, "!") {
			p.Fake.Batches = append(p.Fake.Batches, slices.Clone(qs))
			return nil, &provider.StatusError{Provider: "anilist", Status: 400}
		}
	}
	out, err := p.Fake.SearchBatch(ctx, qs)
	for i := range out {
		out[i] = append(out[i], provider.Candidate{Source: "anilist", ID: "9999", Type: qs[i].Type, Title: " "})
	}
	return out, err
}

// A search AniList turns down finds nothing for that title alone, and an
// untitled result is never kept: every match is decided.
func TestMatchAnimeRejectedAndUntitled(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t, animeWork("movie", "sky", "Paper Sky", nil, pass(0, "done", "2017")),
		animeWork("movie", "bang", "Paper Sky!", nil, pass(0, "done", "2017")),
		animeWork("movie", "none", "Glass Harbor", nil, pass(0, "done", "2017")))
	s.m.Sources = []provider.Source{s.tmdb, picky{s.al}}
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms := s.byTitle(t)
	sky, bang := ms["movie:sky"], ms["movie:bang"]
	if sky.Status != store.MatchAccepted || sky.SourceID != "9401" {
		t.Errorf("Paper Sky %+v", sky)
	}
	if bang.Status != store.MatchReview || len(bang.Candidates) != 0 {
		t.Errorf("Paper Sky! %+v", bang)
	}
	if none := ms["movie:none"]; none.Status != store.MatchReview || len(none.Candidates) != 0 {
		t.Errorf("Glass Harbor %+v", none)
	}
	if n := len(s.al.Batches); n != 4 {
		t.Errorf("%d searches, want the batch and each title alone: %v", n, s.al.Batches)
	}
}
