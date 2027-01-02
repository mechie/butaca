package match

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// fake is a provider whose catalog is a list of works; no network.
type fake struct {
	id    string
	types []string
	works []provider.Work
	err   error

	mu       sync.Mutex
	searches []string
}

func (f *fake) ID() string              { return f.id }
func (f *fake) Types() []string         { return f.types }
func (f *fake) Status() provider.Status { return provider.Status{} }

func (f *fake) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	f.mu.Lock()
	f.searches = append(f.searches, query)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []provider.Candidate
	for _, w := range f.works {
		if w.Type == typ && strings.Contains(strings.ToLower(w.Title), strings.ToLower(query)) {
			out = append(out, w.Candidate)
		}
	}
	return out, nil
}

func (f *fake) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	if f.err != nil {
		return nil, f.err
	}
	for _, w := range f.works {
		if w.ID == id && w.Type == typ {
			return &w, nil
		}
	}
	return nil, provider.ErrNotFound
}

func work(source, id, typ, title, date, hint string, seasons ...int) provider.Work {
	w := provider.Work{
		Candidate:   provider.Candidate{Source: source, ID: id, Type: typ, Title: title, ReleaseDate: provider.Date(date), Hint: hint, CoverURL: "https://image.tmdb.org/t/p/w500/" + id + ".jpg"},
		ExternalIDs: map[string]any{source: id}, Raw: []byte(`{"id":"` + id + `"}`),
	}
	for _, n := range seasons {
		w.Seasons = append(w.Seasons, provider.Season{Number: n, Title: "Season " + string(rune('0'+n)), ExternalIDs: map[string]any{source: id + "-" + string(rune('0'+n))}})
	}
	return w
}

type setup struct {
	store  *store.Store
	queue  *jobs.Queue
	runner *jobs.Runner
	m      *Matcher
	user   int64
	tmdb   *fake
	hc, ol *fake
	bgg    *fake
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := storetest.AddExample(t.Context(), st, u.ID); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	s := &setup{store: st, queue: q, user: u.ID,
		tmdb: &fake{id: "tmdb", types: []string{"movie", "show"}, works: []provider.Work{
			work("tmdb", "101", "movie", "Northbound", "2024-03-08", ""),
			work("tmdb", "102", "movie", "Northbound Express", "2023", ""),
			// Two shows with the same title and nothing to tell them apart.
			work("tmdb", "201", "show", "Paper Moons", "2022", "", 1, 2, 3),
			work("tmdb", "202", "show", "Paper Moons", "1998", "", 1),
		}},
		hc: &fake{id: "hardcover", types: []string{"book"}, works: []provider.Work{
			work("hardcover", "501", "book", "The Long Orbit", "2019", "Ana Ruiz"),
		}},
		ol: &fake{id: "openlibrary", types: []string{"book"}, works: []provider.Work{
			work("openlibrary", "OL1W", "book", "The Long Orbit", "2019", "Ana Ruiz"),
			work("openlibrary", "OL2W", "book", "Salt and Static", "2021", "Sam Park"),
		}},
		bgg: &fake{id: "bgg", types: []string{"board_game"}, works: []provider.Work{
			work("bgg", "9001", "board_game", "Harbor Lights", "2019", "Mara Quill"),
			work("bgg", "9002", "board_game", "Harbor Lights: Tidewater", "2021", "Mara Quill"),
		}},
	}
	r := &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: q, Covers: covers.New(t.TempDir(), "test", log), Log: log}
	s.m = &Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: []provider.Source{s.tmdb, s.hc, s.ol, s.bgg}, Refresh: r, Log: log}
	s.runner = &jobs.Runner{Queue: q, Handlers: s.m.Handlers(), Log: log}
	return s
}

func (s *setup) runAll(t *testing.T) {
	t.Helper()
	for {
		ran, err := s.runner.RunOne(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			return
		}
	}
}

func (s *setup) byTitle(t *testing.T) map[string]store.Match {
	t.Helper()
	out := map[string]store.Match{}
	for _, st := range store.MatchStatuses {
		ms, err := s.store.Matches(t.Context(), s.user, st, store.Window{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			key := m.Hints.Key // the title changes when accepted
			out[key] = m
		}
	}
	return out
}

func TestMatchJobs(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	n, err := s.m.QueueAll(ctx, s.user)
	if err != nil || n != 6 {
		t.Fatalf("queued %d, %v", n, err)
	}
	s.runAll(t)
	ms := s.byTitle(t)

	// A clear title match is accepted, in place, and its cover queued.
	nb := ms["movie:northbound"]
	if nb.Status != store.MatchAccepted || nb.Source != "tmdb" || nb.SourceID != "101" || nb.DecidedBy != "auto" || nb.Title != "Northbound" {
		t.Errorf("Northbound %+v", nb)
	}
	if pending, _ := s.queue.Pending(ctx, refresh.KindCover, "work:"+itoa(nb.WorkID)); !pending {
		t.Error("no cover queued for Northbound")
	}
	// Two same-titled shows: review, both kept as candidates.
	pm := ms["show:paper-moons"]
	if pm.Status != store.MatchReview || len(pm.Candidates) != 2 || pm.Candidates[0].Score != pm.Candidates[1].Score {
		t.Errorf("Paper Moons %+v", pm)
	}
	// Nothing found: review, no candidates.
	if ig := ms["show:iron-garden"]; ig.Status != store.MatchReview || len(ig.Candidates) != 0 {
		t.Errorf("Iron Garden %+v", ig)
	}
	// Books: Hardcover first; Open Library only when Hardcover had
	// nothing decisive.
	if lo := ms["book:the-long-orbit"]; lo.Status != store.MatchAccepted || lo.Source != "hardcover" {
		t.Errorf("The Long Orbit %+v", lo)
	}
	if ss := ms["book:salt-and-static"]; ss.Status != store.MatchAccepted || ss.Source != "openlibrary" {
		t.Errorf("Salt and Static %+v", ss)
	}
	if !slices.Equal(s.ol.searches, []string{"Salt and Static"}) {
		t.Errorf("Open Library searched for %v", s.ol.searches)
	}
	// Board games: BoardGameGeek; the plays stay.
	if hl := ms["board_game:harbor-lights"]; hl.Status != store.MatchAccepted || hl.Source != "bgg" || hl.SourceID != "9001" {
		t.Errorf("Harbor Lights %+v", hl)
	} else if plays, err := s.store.Plays(ctx, s.user, hl.EntryID); err != nil || len(plays) != 2 {
		t.Errorf("Harbor Lights plays %d, %v", len(plays), err)
	}

	// The user picks the 2022 show from the review queue.
	res, err := s.m.Accept(ctx, s.user, pm.ID, "tmdb", "201", "user", pm.Candidates[0].Score)
	if err != nil || res.Merged {
		t.Fatalf("accept: %+v, %v", res, err)
	}
	e, err := s.store.Entry(ctx, s.user, pm.EntryID)
	if err != nil || e.Work.IsCustom || len(e.Seasons) != 3 {
		t.Errorf("Paper Moons after picking: %+v, %v", e, err)
	}
	// A source that can't provide the type is refused.
	ig := ms["show:iron-garden"]
	if _, err := s.m.Accept(ctx, s.user, ig.ID, "hardcover", "501", "user", 0); err == nil {
		t.Error("accepted a book for a show")
	}

	// Queueing again adds nothing to do.
	if n, err := s.m.QueueAll(ctx, s.user); err != nil || n != 0 {
		t.Errorf("queued again: %d, %v", n, err)
	}
}

// seriesFake is a fake whose works are all in one series.
type seriesFake struct{ *fake }

func (f seriesFake) Series(context.Context, string) (*provider.Series, error) {
	return &provider.Series{Name: "Orbit Cycle"}, nil
}

func TestAcceptQueuesFollowUps(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	s.hc.works[0].ExternalIDs["hardcover_series"] = 77
	hc := seriesFake{s.hc}
	s.m.Sources = []provider.Source{s.tmdb, hc, s.ol, s.bgg}
	s.m.Refresh.Sources = []provider.Source{hc}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if lo := s.byTitle(t)["book:the-long-orbit"]; lo.Status != store.MatchAccepted {
		t.Fatalf("The Long Orbit %+v", lo)
	}
	if _, queued, err := s.queue.Latest(ctx, refresh.KindSeries, "series:hardcover:77"); err != nil || !queued {
		t.Errorf("the accepted book's series wasn't queued: %v", err)
	}
}

func TestMatchJobRetries(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	s.tmdb.err = provider.ErrUnavailable
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	ms := s.byTitle(t)
	nb := ms["movie:northbound"]
	if err := s.m.run(ctx, []byte(`{"user_id":`+itoa(s.user)+`,"match_id":`+itoa(nb.ID)+`}`)); err == nil {
		t.Fatal("a provider outage didn't fail the job")
	}
	if m, _ := s.store.Match(ctx, s.user, nb.ID); m.Status != store.MatchPending {
		t.Errorf("after an outage: %s", m.Status)
	}
	// The user kept it meanwhile: the job leaves it alone.
	if err := s.store.KeepCustom(ctx, s.user, nb.ID); err != nil {
		t.Fatal(err)
	}
	s.tmdb.err = nil
	if err := s.m.run(ctx, []byte(`{"user_id":`+itoa(s.user)+`,"match_id":`+itoa(nb.ID)+`}`)); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.store.Match(ctx, s.user, nb.ID); m.Status != store.MatchKeptCustom {
		t.Errorf("kept custom, then: %s", m.Status)
	}
	// Another user's job can't touch it.
	if err := s.m.run(ctx, []byte(`{"user_id":999,"match_id":`+itoa(nb.ID)+`}`)); err == nil {
		t.Error("a job for another user ran")
	}
}

func TestNoProvider(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	s.m.Sources = nil
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	for key, m := range s.byTitle(t) {
		if m.Status != store.MatchReview || m.Error != NoProvider {
			t.Errorf("%s: %+v", key, m)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestAutoAccept(t *testing.T) {
	t.Parallel()
	clear := []store.MatchCandidate{{Source: "tmdb", ID: "1", Score: 1}, {Source: "tmdb", ID: "2", Score: 0.5}}
	if !autoAccept("movie", false, clear) {
		t.Error("a clear movie match went to review")
	}
	if autoAccept("movie", true, clear) {
		t.Error("an unsure line was accepted")
	}
	if autoAccept("show", false, clear) {
		t.Error("a show was accepted without review")
	}
}

// feedMatch imports one podcast and matches it, returning the review
// queue. stale, if set, first changes the database to what an older
// import would have left.
func feedMatch(t *testing.T, s *setup, pi *fake, title, feed string, stale func(d *sql.DB)) []store.Match {
	t.Helper()
	ctx := t.Context()
	s.m.Sources = append(s.m.Sources, pi)
	plan := antennapod.Assemble([]antennapod.Feed{{URL: feed, Title: title, Listens: []time.Time{time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)}}}, time.UTC)
	if _, err := s.store.ImportAntennaPod(ctx, s.user, plan, false); err != nil {
		t.Fatal(err)
	}
	if stale != nil {
		stale(s.store.DB)
	}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms, err := s.store.Matches(ctx, s.user, store.MatchReview, store.Window{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// podcastFake's works are id, title, feed URL triples.
func podcastFake(works ...[3]string) *fake {
	f := &fake{id: "podcastindex", types: []string{"podcast"}}
	for _, w := range works {
		pw := work("podcastindex", w[0], "podcast", w[1], "", "Night Owl Audio")
		pw.FeedURLs = []string{w[2]}
		f.works = append(f.works, pw)
	}
	return f
}

func TestMatchBySameFeed(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	// Two shows with one title would go to review, but one is the feed.
	pi := podcastFake(
		[3]string{"5001", "Small Hours", "https://feeds.example.com/other.rss"},
		[3]string{"5002", "Small Hours", "https://www.feeds.example.org/small-hours.rss/"},
	)
	feedMatch(t, s, pi, "Small Hours", "http://feeds.example.org/small-hours.rss", nil)
	ms, err := s.store.Matches(t.Context(), s.user, store.MatchAccepted, store.Window{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(ms, func(m store.Match) bool { return m.Source == "podcastindex" }); i < 0 || ms[i].SourceID != "5002" {
		t.Errorf("accepted %+v", ms)
	}
}

func TestFeedURLStaysHome(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	const private = "https://api.substack.com/feed/podcast/1234567/private/9f3Kq7ZxP2mL8vT1bN6cR4wY.rss"
	pi := podcastFake([3]string{"5001", "Harbor Tales", "https://feeds.example.com/harbor.rss"})
	review := feedMatch(t, s, pi, "Harbor Tales (private feed for someone@example.com)", private, func(d *sql.DB) {
		if _, err := d.Exec(`UPDATE works SET title = ? WHERE title = 'Harbor Tales'`, "Harbor Tales (private feed for someone@example.com)"); err != nil {
			t.Fatal(err)
		}
	})
	if !slices.Equal(pi.searches, []string{"Harbor Tales"}) {
		t.Errorf("searched for %q", pi.searches)
	}
	if !slices.ContainsFunc(review, func(m store.Match) bool { return m.Type == "podcast" }) {
		t.Errorf("a decisive hit on a scrubbed title wasn't reviewed: %+v", review)
	}
}

func TestSameFeedWithEmailTitleGoesToReview(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	const feed = "https://feeds.example.com/harbor.rss"
	pi := podcastFake([3]string{"5001", "Harbor Tales", feed})
	review := feedMatch(t, s, pi, "Harbor Tales (private feed for someone@example.com)", feed, nil)
	if !slices.ContainsFunc(review, func(m store.Match) bool { return m.Type == "podcast" && !strings.Contains(m.Title, "@") }) {
		t.Errorf("not in review: %+v", review)
	}
}

func TestEmailOnlyTitleSearchesNothingPrivate(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	pi := podcastFake([3]string{"5001", "Harbor Tales", "https://feeds.example.com/harbor.rss"})
	review := feedMatch(t, s, pi, "someone@example.com", "https://feeds.example.org/unlisted.rss", nil)
	for _, q := range pi.searches {
		if strings.Contains(q, "@") {
			t.Errorf("sent %q", q)
		}
	}
	if !slices.ContainsFunc(review, func(m store.Match) bool { return m.Type == "podcast" }) {
		t.Errorf("not in review: %+v", review)
	}
}

func TestRejectedSearchGoesToReview(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	s.ol.err = &provider.StatusError{Provider: "openlibrary", Status: http.StatusUnprocessableEntity}
	s.hc.err = provider.ErrNotFound
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	assertNoJobsLeft(t, s)
	review, err := s.store.Matches(t.Context(), s.user, store.MatchReview, store.Window{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(review, func(m store.Match) bool { return m.Type == "book" }) {
		t.Errorf("no book in review: %+v", review)
	}
}

func assertNoJobsLeft(t *testing.T, s *setup) {
	t.Helper()
	var n int
	if err := s.store.DB.QueryRow(`SELECT count(*) FROM jobs WHERE kind = ? AND (done_at IS NULL OR failed = 1)`, Kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d match jobs waiting to retry", n)
	}
}

// importWork adds an imported work for the user and queues its match,
// without running it.
func importWork(t *testing.T, s *setup, typ, key, title string, hints store.ImportHints) {
	t.Helper()
	hints.Key = typ + ":" + key
	if _, err := storetest.Add(t.Context(), s.store, s.user, storetest.ImportedWork{NewEntry: store.NewEntry{Type: typ, Title: title}, Hints: hints}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
}

func TestComicSourcesAllSearched(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	anilist := &fake{id: "anilist", types: []string{"comic"}, works: []provider.Work{work("anilist", "11", "comic", "Iron Garden", "2015", "")}}
	comicvine := &fake{id: "comicvine", types: []string{"comic"}, works: []provider.Work{work("comicvine", "22", "comic", "Iron Garden", "2015", "")}}
	s.m.Sources = append(s.m.Sources, anilist, comicvine)
	importWork(t, s, "comic", "iron-garden", "Iron Garden", store.ImportHints{})
	s.runAll(t)
	if !slices.Equal(comicvine.searches, []string{"Iron Garden"}) {
		t.Errorf("ComicVine searched for %q after AniList found it", comicvine.searches)
	}
	if m := s.byTitle(t)["comic:iron-garden"]; m.Status != store.MatchAccepted || m.Source != "anilist" {
		t.Errorf("Iron Garden %+v", m)
	}
}

func TestAltTitleSearchedOnlyWhenNeeded(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	s.tmdb.works = append(s.tmdb.works,
		work("tmdb", "301", "movie", "Quiet Harbor", "2020", ""),
		work("tmdb", "302", "movie", "Ember Coast", "2021", ""))
	importWork(t, s, "movie", "silent-port", "Silent Port", store.ImportHints{AltTitles: []string{"Quiet Harbor"}})
	importWork(t, s, "movie", "ember-coast", "Ember Coast", store.ImportHints{AltTitles: []string{"Fire Shore"}})
	s.runAll(t)
	if !slices.Contains(s.tmdb.searches, "Quiet Harbor") {
		t.Errorf("the other title wasn't searched when the title found nothing: %q", s.tmdb.searches)
	}
	if slices.Contains(s.tmdb.searches, "Fire Shore") {
		t.Errorf("the other title was searched after the title was decisive: %q", s.tmdb.searches)
	}
	ms := s.byTitle(t)
	if m := ms["movie:silent-port"]; m.Status != store.MatchAccepted || m.SourceID != "301" {
		t.Errorf("Silent Port %+v", m)
	}
	if m := ms["movie:ember-coast"]; m.Status != store.MatchAccepted || m.SourceID != "302" {
		t.Errorf("Ember Coast %+v", m)
	}
}

func TestSearchable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mt     store.Match
		want   []string
		unsure bool // an address was taken out
	}{
		{"title and other title", store.Match{Title: "Silent Port", Hints: store.ImportHints{AltTitles: []string{"Quiet Harbor", "Third"}}},
			[]string{"Silent Port", "Quiet Harbor"}, false},
		{"other title with only an address", store.Match{Title: "Silent Port", Hints: store.ImportHints{AltTitles: []string{"someone@example.com"}}},
			[]string{"Silent Port"}, true},
		{"other title with an address", store.Match{Title: "Silent Port", Hints: store.ImportHints{AltTitles: []string{"Quiet Harbor (someone@example.com)"}}},
			[]string{"Silent Port", "Quiet Harbor"}, true},
		{"empty other title", store.Match{Title: "Silent Port", Hints: store.ImportHints{AltTitles: []string{""}}}, []string{"Silent Port"}, false},
		{"title with only an address", store.Match{Title: "someone@example.com", Hints: store.ImportHints{AltTitles: []string{"Quiet Harbor"}}},
			[]string{"Quiet Harbor"}, true},
	}
	for _, c := range cases {
		if got := searchable(&c.mt); !slices.Equal(got, c.want) || c.mt.Hints.Uncertain != c.unsure {
			t.Errorf("%s: %q, unsure %v, want %q, %v", c.name, got, c.mt.Hints.Uncertain, c.want, c.unsure)
		}
	}
}

func TestMatchBySameFeedFirstResult(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	// Its title is far from the imported one: only the feed makes it sure.
	pi := podcastFake([3]string{"5001", "Small Hours Weekly Extended Edition", "https://feeds.example.org/small-hours.rss"})
	feedMatch(t, s, pi, "Small Hours", "https://feeds.example.org/small-hours.rss", nil)
	ms, err := s.store.Matches(t.Context(), s.user, store.MatchAccepted, store.Window{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ms, func(m store.Match) bool { return m.Source == "podcastindex" && m.SourceID == "5001" }) {
		t.Errorf("accepted %+v", ms)
	}
}

// lostOnFetch finds works but can't fetch them.
type lostOnFetch struct{ *fake }

func (lostOnFetch) Fetch(context.Context, string, string) (*provider.Work, error) {
	return nil, provider.ErrNotFound
}

func TestAcceptedWorkLostBeforeFetchGoesToReview(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	s.m.Sources = []provider.Source{lostOnFetch{s.tmdb}}
	s.tmdb.works = append(s.tmdb.works, work("tmdb", "303", "movie", "Lost Reel", "2020", ""))
	importWork(t, s, "movie", "lost-reel", "Lost Reel", store.ImportHints{})
	s.runAll(t)
	assertNoJobsLeft(t, s)
	if m := s.byTitle(t)["movie:lost-reel"]; m.Status != store.MatchReview || len(m.Candidates) == 0 {
		t.Errorf("Lost Reel %+v", m)
	}
}

func TestCandidateOverviewCut(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		runes int
		want  int
		cut   bool
	}{{279, 279, false}, {280, 280, false}, {281, 280, true}} {
		got := candidate(provider.Candidate{Overview: strings.Repeat("ñ", c.runes)}).Overview
		if n := len([]rune(got)); n != c.want || strings.HasSuffix(got, "…") != c.cut {
			t.Errorf("%d runes became %d, cut %v", c.runes, n, strings.HasSuffix(got, "…"))
		}
	}
}

func TestAccept(t *testing.T) {
	t.Parallel()
	pending := func(t *testing.T, s *setup, key string) store.Match {
		t.Helper()
		if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
			t.Fatal(err)
		}
		mt, ok := s.byTitle(t)[key]
		if !ok {
			t.Fatalf("no match %s", key)
		}
		return mt
	}
	jobs := func(t *testing.T, s *setup, kind, key string) bool {
		t.Helper()
		pending, err := s.queue.Pending(t.Context(), kind, key)
		if err != nil {
			t.Fatal(err)
		}
		return pending
	}

	t.Run("a source that isn't there", func(t *testing.T) {
		t.Parallel()
		s := newSetup(t)
		mt := pending(t, s, "movie:northbound")
		for _, src := range []string{"nowhere", "hardcover"} {
			if _, err := s.m.Accept(t.Context(), s.user, mt.ID, src, "101", "user", 1); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: %v", src, err)
			}
		}
	})

	t.Run("without a refresher", func(t *testing.T) {
		t.Parallel()
		s := newSetup(t)
		s.m.Refresh = nil
		mt := pending(t, s, "movie:northbound")
		if res, err := s.m.Accept(t.Context(), s.user, mt.ID, "tmdb", "101", "user", 1); err != nil || res.Merged {
			t.Fatalf("%+v, %v", res, err)
		}
	})

	t.Run("a work without a cover", func(t *testing.T) {
		t.Parallel()
		s := newSetup(t)
		s.tmdb.works[0].CoverURL = ""
		mt := pending(t, s, "movie:northbound")
		res, err := s.m.Accept(t.Context(), s.user, mt.ID, "tmdb", "101", "user", 1)
		if err != nil || !res.NeedsCover {
			t.Fatalf("%+v, %v", res, err)
		}
		if jobs(t, s, refresh.KindCover, "work:"+itoa(res.WorkID)) {
			t.Error("a cover without a URL was queued")
		}
	})

	t.Run("a work already in the catalog", func(t *testing.T) {
		t.Parallel()
		s := newSetup(t)
		s.hc.works[0].ExternalIDs["hardcover_series"] = 77
		hc := seriesFake{s.hc}
		s.m.Sources = []provider.Source{s.tmdb, hc, s.ol, s.bgg}
		s.m.Refresh.Sources = []provider.Source{hc}
		first := pending(t, s, "book:the-long-orbit")
		res, err := s.m.Accept(t.Context(), s.user, first.ID, "hardcover", "501", "user", 1)
		if err != nil || res.Merged || !res.NeedsCover {
			t.Fatalf("%+v, %v", res, err)
		}
		if !jobs(t, s, refresh.KindCover, "work:"+itoa(res.WorkID)) || !jobs(t, s, refresh.KindSeries, "series:hardcover:77") {
			t.Fatal("a new work's cover and series weren't queued")
		}
		if _, err := s.store.DB.Exec(`UPDATE jobs SET done_at = datetime('now')`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.store.DB.Exec(`UPDATE works SET cover_path = 'covers/a.jpg' WHERE id = ?`, res.WorkID); err != nil {
			t.Fatal(err)
		}
		// The user is asked before theirs merge; the job isn't.
		for _, by := range []string{"user", "auto"} {
			importWork(t, s, "book", "long-orbit-"+by, "The Long Orbit", store.ImportHints{})
			again := pending(t, s, "book:long-orbit-"+by)
			res, err = s.m.Accept(t.Context(), s.user, again.ID, "hardcover", "501", by, 1)
			if err != nil || res.Merged != (by == "auto") || res.Into != map[string]int64{"user": first.EntryID}[by] {
				t.Fatalf("%s: %+v, %v", by, res, err)
			}
			if jobs(t, s, refresh.KindCover, "work:"+itoa(res.WorkID)) || jobs(t, s, refresh.KindSeries, "series:hardcover:77") {
				t.Errorf("%s: a work that was there already got a cover or a series queued again: %+v", by, res)
			}
		}
	})
}

// untitled is a fake whose works lose their title when fetched.
type untitled struct{ *fake }

func (f untitled) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	w, err := f.fake.Fetch(ctx, typ, id)
	if w != nil {
		w.Title = ""
	}
	return w, err
}

// A provider work that comes without a title can't be accepted: the
// match goes to review, rather than being tried again and again.
func TestMatchUntitledWork(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	s.m.Sources = []provider.Source{untitled{s.tmdb}, s.hc, s.ol, s.bgg}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if nb := s.byTitle(t)["movie:northbound"]; nb.Status != store.MatchReview || len(nb.Candidates) == 0 {
		t.Errorf("Northbound %+v", nb)
	}
}

// A podcast named for its feed's host isn't searched for: the host is
// part of the feed URL, which never goes to a provider. It goes to
// review, even when an older import left it without the uncertain hint.
func TestMatchFeedHostNotSearched(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	pi := &fake{id: "podcastindex", types: []string{"podcast"}, works: []provider.Work{
		work("podcastindex", "1", "podcast", "private.example.com", "2020", ""),
	}}
	s.m.Sources = []provider.Source{everything{pi}}
	if _, err := storetest.Add(ctx, s.store, s.user, storetest.ImportedWork{
		NewEntry: store.NewEntry{Type: "podcast", Title: "private.example.com"},
		Hints:    store.ImportHints{Key: "podcast:private", FeedURL: "https://private.example.com/rss?auth=1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	if len(pi.searches) != 0 {
		t.Errorf("searched for %q", pi.searches)
	}
	if mt := s.byTitle(t)["podcast:private"]; mt.Status != store.MatchReview || len(mt.Candidates) != 0 {
		t.Errorf("%+v", mt)
	}
}

func TestFeedHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		title, feed string
		want        bool
	}{
		{"private.example.com", "https://private.example.com/rss?auth=1", true},
		{" Private.Example.com ", "https://private.example.com/rss", true},
		{"private.example.com:8443", "https://private.example.com:8443/rss", true},
		{"private.example.com:8443", "https://private.example.com.:8443/rss", true},
		{"www.example.com.:8443", "https://www.example.com.:8443/rss", true}, // the title an untitled feed gets
		{"private.example.com:443", "https://private.example.com:8443/rss", false},
		{"private.example.com", "https://private.example.com:8443/rss", true},
		{"example.com", "https://www.example.com./rss", true},
		{"www.example.com.", "https://example.com/rss", true},
		{"Harbor Talk", "https://private.example.com/rss", false},
		{"example.com", "https://feeds.example.com/rss", false},
		{"über.example", "https://xn--ber-goa.example/rss", true},
		{"example.com", "", false},
		{"", "antennapod_local:content://folder", false},
		{"folder", "antennapod_local:content://folder", false},
	} {
		if got := feedHost(store.Match{Title: tc.title, Hints: store.ImportHints{FeedURL: tc.feed}}); got != tc.want {
			t.Errorf("feedHost(%q, %q) = %v", tc.title, tc.feed, got)
		}
	}
}

// A title holding a feed's address isn't searched with it, and what it
// finds is for the user to check.
func TestAddressNotSearched(t *testing.T) {
	t.Parallel()
	s, ctx := newSetup(t), t.Context()
	pi := &fake{id: "podcastindex", types: []string{"podcast"}, works: []provider.Work{work("podcastindex", "1", "podcast", "Harbor Talk", "2020", "")}}
	s.m.Sources = []provider.Source{everything{pi}}
	const feed = "https://private.example.com/rss/a-token"
	for key, in := range map[string]struct{ title, alt string }{
		"podcast:url":   {feed, ""},
		"podcast:named": {"Harbor Talk " + feed, ""},
		"podcast:alt":   {"Night Harbor", "Harbor Nights private.example.com/rss/a-token"},
	} {
		hints := store.ImportHints{Key: key, FeedURL: feed}
		if in.alt != "" {
			hints.AltTitles = []string{in.alt}
		}
		if _, err := storetest.Add(ctx, s.store, s.user, storetest.ImportedWork{
			NewEntry: store.NewEntry{Type: "podcast", Title: in.title}, Hints: hints}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	slices.Sort(pi.searches)
	if want := []string{"Harbor Nights", "Harbor Talk", "Night Harbor"}; !slices.Equal(pi.searches, want) {
		t.Errorf("searched for %q, want %q", pi.searches, want)
	}
	for key, mt := range s.byTitle(t) {
		if mt.Status != store.MatchReview {
			t.Errorf("%s: %s, want it in review", key, mt.Status)
		}
	}
}

// SearchTitle leaves out of a title what never goes to a provider.
func TestSearchTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ title, feed, want string }{
		{"Harbor Talk", "https://private.example.com/rss", "Harbor Talk"},
		{"Harbor Talk (private feed for someone@example.com)", "", "Harbor Talk"},
		{"someone@example.com", "", ""},
		{"private.example.com", "https://private.example.com/rss?auth=1", ""},
		{"https://private.example.com/rss/a-token", "", ""},
		{"https://someone:secret@example.com/rss", "", ""},
		{"Harbor Talk https://private.example.com/rss/a-token", "https://private.example.com/rss/a-token", "Harbor Talk"},
		{"private.example.com (https://private.example.com/rss)", "https://private.example.com/rss", ""},
		{"private.example.com - https://private.example.com/rss", "https://private.example.com/rss", ""},
		{"private.example.com/rss/a-token", "https://private.example.com/rss/a-token", ""},
		{"Harbor Talk (WWW.Private.example.com?auth=1)", "https://private.example.com/?auth=1", "Harbor Talk"},
		{"Harbor Talk feed:private.example.com:8443/rss", "https://private.example.com:8443/rss", "Harbor Talk"},
		{"Harbor Talk (2020) [feed: https://example.com/a b]", "", "Harbor Talk (2020)"},
		{"港の話https://example.com/rss", "", "港の話"},
		{"https://example.com/rss Harbor Talk someone@example.com", "", "Harbor Talk"},
		{"Harbor Talk (feed: private.example.com/rss/a-token)", "https://private.example.com/rss/a-token", "Harbor Talk"},
		{"Harbor Talk (private feed for a@example.com: private.example.com./rss)", "https://private.example.com/rss", "Harbor Talk"},
		{"Harbor (Talk (https://example.com/rss))", "", "Harbor (Talk)"},
		{"https://example.com/rss - Harbor Talk", "", "Harbor Talk"},
		// Any space ends an address, and a word before it.
		{"Night https://example.com/rss\u00a0Harbor Talk", "", "Night\u00a0Harbor Talk"},
		{"Night\u00a0feeds.example.com/rss\u2003Harbor Talk", "https://feeds.example.com/rss", "Night\u2003Harbor Talk"},
		{"Night Harbor\u00a0sam:a-token@feeds.example.com\u00a0Talk", "https://feeds.example.com/rss", "Night Harbor\u00a0Talk"},
		{"Night Harbor\u00a0sam:a-token@localhost\u00a0Talk", "http://localhost/rss", "Night Harbor\u00a0Talk"},
		{"Night Harbor\u00a0someone@example.com\u00a0Talk", "", "Night Harbor\u00a0Talk"},
		{"Harbor Talk\u00a0(private\u00a0feed for\u00a0someone@example.com)", "", "Harbor Talk"},
		{"Harbor Talk\u00a0– private\u00a0feed\u00a0for\u00a0someone@example.com", "", "Harbor Talk"},
		{"Harbor Talk (\u00a0https://example.com/rss", "", "Harbor Talk"},
		// What's right against the address goes too, as it can't be told from it.
		{"Harbor Talk-feeds.example.com/a-token", "https://feeds.example.com/a-token", "Harbor"},
		{"Harbor feeds.example.com./rss Talk", "https://feeds.example.com/rss", "Harbor Talk"},
		{"Harbor Talk feeds.example.com:443/rss", "https://feeds.example.com/rss", "Harbor Talk"},
		{"港の話 (フィードfeeds.example.com/rss)", "https://feeds.example.com/rss", "港の話"},
		{"Night 港の話feeds.example.com/rss", "https://feeds.example.com/rss", "Night"},
		{"Harbor Talk über.example/rss", "https://über.example/rss", "Harbor Talk"},
		{"Harbor Talk (l'über.example?auth=1)", "https://über.example/?auth=1", "Harbor Talk"},
		// A query or fragment, whatever it starts with, and an empty port.
		{"Harbor Talk (feeds.example?~a-token)", "https://feeds.example/?~a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example?-a-token", "https://feeds.example/?-a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example:8443?%7Ea-token", "https://feeds.example:8443/?%7Ea-token", "Harbor Talk"},
		{"Harbor Talk (feeds.example?[auth]=a-token)", "https://feeds.example/?[auth]=a-token", "Harbor Talk"},
		{"Harbor Talk (feeds.example?auth[a]=a-token)", "https://feeds.example/?auth[a]=a-token", "Harbor Talk"},
		{"Harbor Talk (feed: feeds.example?[auth]=a-token)", "https://feeds.example/?[auth]=a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example?[]=a-token", "https://feeds.example?[]=a-token", "Harbor Talk"},
		{"Harbor (feed: feeds.example?[]=a-token) Talk", "https://feeds.example?[]=a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example#(){}<>a-token", "https://feeds.example/#(){}<>a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example?[[]]=a-token", "https://feeds.example/?[[]]=a-token", "Harbor Talk"},
		{"Harbor (feed: feeds.example?[auth]=a-token) Talk", "https://feeds.example/?[auth]=a-token", "Harbor Talk"},
		{"Harbor (feed: https://feeds.example/?a[]=a-token, mine) Talk", "https://feeds.example/?a[]=a-token", "Harbor Talk"},
		{"Harbor (feed: feeds.example?x=[a-token) Talk", "https://feeds.example/?x=[a-token", "Harbor Talk"},
		{"Harbor [new] (I <3 [this] feeds.example/a-token) Talk (live)", "https://feeds.example/a-token", "Harbor [new] Talk (live)"},
		{"Harbor (live) feeds.example/a-token Talk (weekly)", "https://feeds.example/a-token", "Harbor (live) Talk (weekly)"},
		{"Harbor Talk (feed: feeds.example?[auth]=1)a-token", "https://feeds.example/?[auth]=1", "Harbor Talk"},
		{"[Harbor Talk]feeds.example/a-token", "https://feeds.example/a-token", "[Harbor"},
		{"Harbor Talk feeds.example?[auth=a-token", "https://feeds.example/?[auth=a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example?][=()a-token", "https://feeds.example/?][=()a-token", "Harbor Talk"},
		{"Harbor feeds.example?[auth=a-token Talk", "https://feeds.example/?[auth=a-token", "Harbor Talk"},
		{"Harbor (feeds.example?[auth=a-token) Talk", "https://feeds.example/?[auth=a-token", "Harbor Talk"},
		{"Harbor (feed: feeds.example?]a-token) Talk", "https://feeds.example/?]a-token", "Harbor Talk"},
		{"Harbor (feed: https://feeds.example/?a]=a-token) Talk", "https://feeds.example/?a]=a-token", "Harbor Talk"},
		{"Harbor Talk (https://feeds.example/)a-token", "https://feeds.example/", "Harbor Talk"},
		{"Harbor Talk (https://feeds.example/)1234", "https://feeds.example/", "Harbor Talk"},
		{"Harbor (https://feeds.example/a-token), Talk", "https://feeds.example/", "Harbor, Talk"},
		{"Harbor Talk feeds.example/a-token(feeds.example?)A Story", "https://feeds.example/a-token", "Harbor Talk Story"},
		{"Harbor Talk (feeds.example?)A/feeds.example/a-token", "https://feeds.example/a-token", "Harbor Talk (feeds.example?)"},
		{"Harbor (weekly [https://feeds.example/1] and https://feeds.example/2) Talk", "", "Harbor Talk"},
		{"Harbor (weekly https://feeds.example/1 and [https://feeds.example/2]) Talk", "", "Harbor Talk"},
		{"Harbor (feeds.example https://feeds.example/1)feeds.example?a=1 Talk", "https://feeds.example/", "Harbor Talk"},
		{"Harbor(feeds.example https://feeds.example/1)feeds.example?a=1 Talk", "https://feeds.example/", "Harbor Talk"},
		{"Harbor Talk sam:a-token@feeds.example?(Part 2)", "https://feeds.example/", "Harbor Talk 2)"},
		{"Harbor feed:(feeds.example/?a[]=1 a-token) Talk", "https://feeds.example/?a[]=1", "Harbor Talk"},
		{"Harbor Talk feeds.example?(a-token)", "https://feeds.example/?(a-token)", "Harbor Talk"},
		{"Harbor (feeds.example/?a[]=1 or feed a-token) Talk", "https://feeds.example/?a[]=1", "Harbor Talk"},
		{"Harbor Talk (feeds.example?[auth]=a-token, mine)", "https://feeds.example/?[auth]=a-token", "Harbor Talk"},
		{"Harbor (weekly (feeds.example/?a[]=a-token mine) edition) Talk", "https://feeds.example/?a[]=a-token", "Harbor (weekly edition) Talk"},
		{"Harbor (weekly (sam:a[]b@feeds.example mine) edition) Talk", "https://feeds.example/", "Harbor (weekly edition) Talk"},
		{"Harbor Talk (weekly (feeds.example/a-token) edition)", "https://feeds.example/a-token", "Harbor Talk (weekly edition)"},
		{"Harbor ((live) feeds.example/a-token) Talk", "https://feeds.example/a-token", "Harbor Talk"},
		{"Harbor (at [x] https://feeds.example/1 or [this {y} https://feeds.example/2 now] only) Talk", "", "Harbor Talk"},
		{"Harbor Talk über.example/rss/a-token", "https://xn--ber-goa.example/rss/a-token", "Harbor Talk"},
		{"Harbor Talk (feed: XN--BER-GOA.example/rss/a-token)", "https://über.example/rss/a-token", "Harbor Talk"},
		{"Harbor Talk über.example/a-token", "https://xn--ber-goa.example:8443/a-token", "Harbor Talk"},
		{"Harbor Talk ÜBER.example:8443/a-token", "https://www.xn--ber-goa.example:8443/a-token", "Harbor Talk"},
		{"Harbor feeds.example#a-token Talk", "https://feeds.example/#a-token", "Harbor Talk"},
		{"Harbor Talk feeds.example:/rss/a-token", "https://feeds.example/rss/a-token", "Harbor Talk"},
		{"Harbor Talk [::1]/rss/a-token", "http://[::1]:8080/rss/a-token", "Harbor Talk"},
		// A login, with a path or none.
		{"Harbor Talk sam:se$c!ret@feeds.example/rss", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk sam:se$c!ret@feeds.example", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk (feed: sam:a-secret@feeds.example)", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk (feed: sam:a-secret@www.feeds.example)", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk a-token:@www.feeds.example", "https://www.feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk a,to(ke)n@feeds.example", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk a(tok)en@feeds.example", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk (feed a-token@x@feeds.example)", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk a-token@x@feeds.example", "https://feeds.example/rss", "Harbor Talk"},
		{"Harbor Talk sam:a-secret@[::1]", "http://[::1]:8080/rss", "Harbor Talk"},
		{"Harbor Talk sam:a-secret@nas:8080", "http://nas:8080/rss", "Harbor Talk"},
		{"Harbor Talk ~a-token~@nas", "http://nas/rss", "Harbor Talk"},
		{"Harbor Talk (feed ~a-token~@nas)", "http://nas/rss", "Harbor Talk"},
		{"Harbor Talk - private feed for someone@example.com", "https://example.com/rss", "Harbor Talk"},
		// Nothing to leave out: as it is, a show named for its site too.
		{"Example.com Talk - ", "https://example.com/rss", "Example.com Talk - "},
		{"Either/Or: A Life?", "https://example.com/rss", "Either/Or: A Life?"},
		{"Who Owns Example.com? A Story", "https://example.com/rss", "Who Owns Example.com? A Story"},
		{"Bananas/Pears", "http://nas/rss", "Bananas/Pears"},
		{"What If...?", "https://example.com/rss", "What If...?"},
		{"Who Owns Example.com?", "https://example.com/rss", "Who Owns Example.com?"},
		{"Who Owns Example.com?! A Story", "https://example.com/rss", "Who Owns Example.com?! A Story"},
		{"Who Owns Example.com?—A Story", "https://example.com/rss", "Who Owns Example.com?—A Story"},
		{"“Who Owns Example.com?”A Story", "https://example.com/rss", "“Who Owns Example.com?”A Story"},
		{"(Who Owns Example.com?)A Story", "https://example.com/rss", "(Who Owns Example.com?)A Story"},
		{"[Who Owns Example.com?]A Story", "https://example.com/rss", "[Who Owns Example.com?]A Story"},
		{"{Who Owns Example.com?}A Story", "https://example.com/rss", "{Who Owns Example.com?}A Story"},
		{"<Who Owns Example.com?>A Story", "https://example.com/rss", "<Who Owns Example.com?>A Story"},
		{"(Who Owns Example.com?)(A Story)", "https://example.com/rss", "(Who Owns Example.com?)(A Story)"},
		{"Who Owns Example.com?(A Story)", "https://example.com/rss", "Who Owns Example.com?(A Story)"},
		{"Who Owns Example.com?(Part 2)", "https://example.com/rss", "Who Owns Example.com?(Part 2)"},
		{"Who Owns Example.com?() A Story", "https://example.com/rss", "Who Owns Example.com?() A Story"},
		{"[Example.com?]A Story", "https://example.com/rss", "[Example.com?]A Story"},
		{"「Example.com?」の話", "https://example.com/rss", "「Example.com?」の話"},
		{"Example.com (Night: Live @Example.com) Night", "https://example.com/rss", "Example.com (Night: Live @Example.com) Night"},
		{"Live @Nas (at the club @Nas) Tour", "http://nas/rss", "Live @Nas (at the club @Nas) Tour"},
	} {
		if got := SearchTitle(store.Match{Title: tc.title, Hints: store.ImportHints{FeedURL: tc.feed}}); got != tc.want {
			t.Errorf("SearchTitle(%q, feed %q) = %q, want %q", tc.title, tc.feed, got, tc.want)
		}
	}
}
