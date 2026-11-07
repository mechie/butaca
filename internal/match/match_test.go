package match

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/keep"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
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

func (f *fake) ID() string      { return f.id }
func (f *fake) Types() []string { return f.types }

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
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportKeep(ctx, u.ID, examplePlan(t), nil, false); err != nil {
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
	r := &refresh.Refresher{Store: st, Queue: q, Covers: covers.New(t.TempDir(), "test", log), Log: log}
	s.m = &Matcher{Store: st, Queue: q, Sources: []provider.Source{s.tmdb, s.hc, s.ol, s.bgg}, Refresh: r, Log: log}
	s.runner = &jobs.Runner{Queue: q, Handlers: s.m.Handlers(), Log: log}
	return s
}

func examplePlan(t *testing.T) keep.Plan {
	t.Helper()
	f, err := os.Open("../keep/testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	notes, err := keep.ReadNotes(f)
	if err != nil {
		t.Fatal(err)
	}
	g, err := os.Open("../keep/testdata/export.extracted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	recs, err := keep.ReadExtracted(g)
	if err != nil {
		t.Fatal(err)
	}
	return keep.Assemble(keep.Parse(notes).Lines, recs)
}

// runAll runs every due job.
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
		ms, err := s.store.Matches(t.Context(), s.user, st, 100)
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

func TestMatchJobRetries(t *testing.T) {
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

// feedFake is a podcast source that also looks feeds up by URL.
type feedFake struct {
	*fake
	urls   map[string]string // feed URL → ID
	lookup []string          // URLs asked about
	reject bool              // answer lookups with HTTP 400
}

func (f *feedFake) ByFeedURL(ctx context.Context, feedURL string) (provider.Candidate, error) {
	f.lookup = append(f.lookup, feedURL)
	if f.reject {
		return provider.Candidate{}, &provider.StatusError{Provider: f.id, Status: http.StatusBadRequest}
	}
	if id, ok := f.urls[feedURL]; ok {
		for _, w := range f.works {
			if w.ID == id {
				return w.Candidate, nil
			}
		}
	}
	return provider.Candidate{}, provider.ErrNotFound
}

func TestMatchByFeedURL(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	pi := &feedFake{
		fake: &fake{id: "podcastindex", types: []string{"podcast"}, works: []provider.Work{
			work("podcastindex", "5001", "podcast", "Small Hours", "", "Night Owl Audio"),
		}},
		urls: map[string]string{"https://feeds.example.com/small-hours.rss": "5001"},
	}
	s.m.Sources = append(s.m.Sources, pi)
	pod := func(title, feed string) antennapod.Podcast {
		return antennapod.Podcast{Feed: antennapod.Feed{URL: feed, Title: title}, Status: "paused", Started: "2025-01-01", Years: []int{2025}}
	}
	plan := antennapod.Plan{Podcasts: []antennapod.Podcast{
		// A title the search wouldn't settle, but a known feed.
		pod("Small Hours (after midnight)", "https://feeds.example.com/small-hours.rss"),
		pod("Unlisted Show", "https://feeds.example.com/unlisted.rss"),
	}}
	if _, err := s.store.ImportAntennaPod(ctx, s.user, plan, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	ms, err := s.store.Matches(ctx, s.user, store.MatchAccepted, 100)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(ms, func(m store.Match) bool { return m.Source == "podcastindex" }); i < 0 || ms[i].SourceID != "5001" || ms[i].Title != "Small Hours" {
		t.Errorf("accepted %+v", ms)
	}
	if !slices.Equal(pi.searches, []string{"Unlisted Show"}) {
		t.Errorf("searched for %v (the known feed needs no search)", pi.searches)
	}
	review, err := s.store.Matches(ctx, s.user, store.MatchReview, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(review, func(m store.Match) bool { return m.Title == "Unlisted Show" }) {
		t.Errorf("review %+v", review)
	}
}

// feedMatch imports one podcast and matches it, returning the review
// queue. stale, if set, first changes the database to what an older
// import would have left.
func feedMatch(t *testing.T, s *setup, pi *feedFake, title, feed string, stale func(d *sql.DB)) []store.Match {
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
	ms, err := s.store.Matches(ctx, s.user, store.MatchReview, 100)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func podcastFake(title string) *feedFake {
	return &feedFake{fake: &fake{id: "podcastindex", types: []string{"podcast"}, works: []provider.Work{
		work("podcastindex", "5001", "podcast", title, "", "Night Owl Audio"),
	}}}
}

func TestStoredPrivateHintsAreNotSent(t *testing.T) {
	s := newSetup(t)
	pi := podcastFake("Harbor Tales")
	const private = "https://api.substack.com/feed/podcast/1234567/private/9f3Kq7ZxP2mL8vT1bN6cR4wY.rss"
	const email = "someone@example.com"
	feedMatch(t, s, pi, "Harbor Tales", private, func(d *sql.DB) {
		if _, err := d.Exec(`UPDATE works SET title = ?, metadata = json_set(metadata, '$.antennapod.feed_url', ?) WHERE title = 'Harbor Tales'`,
			"Harbor Tales (private feed for "+email+")", private); err != nil {
			t.Fatal(err)
		}
	})
	if len(pi.lookup) != 0 {
		t.Errorf("sent the private URL: %v", pi.lookup)
	}
	if !slices.Equal(pi.searches, []string{"Harbor Tales"}) {
		t.Errorf("searched for %q", pi.searches)
	}
	review, err := s.store.Matches(t.Context(), s.user, store.MatchReview, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(review, func(m store.Match) bool { return strings.Contains(m.Title, "Harbor Tales") }) {
		t.Errorf("a decisive title hit from a scrubbed title wasn't reviewed: %+v", review)
	}
}

func TestEmailTitleGoesToReview(t *testing.T) {
	for name, title := range map[string]string{
		"with a show's name": "Harbor Tales (private feed for someone@example.com)",
		"nothing else":       "someone@example.com",
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			pi := podcastFake("Harbor Tales")
			review := feedMatch(t, s, pi, title, "https://feeds.example.com/harbor.rss", nil)
			for _, q := range pi.searches {
				if strings.Contains(q, "@") {
					t.Errorf("sent %q", q)
				}
			}
			if !slices.ContainsFunc(review, func(m store.Match) bool { return !strings.Contains(m.Title, "@") && m.Type == "podcast" }) {
				t.Errorf("not in review: %+v", review)
			}
		})
	}
}

func TestRejectedFeedLookupFallsBackToSearch(t *testing.T) {
	s := newSetup(t)
	pi := podcastFake("Harbor Tales")
	pi.reject = true
	feedMatch(t, s, pi, "Harbor Tales", "https://feeds.example.com/harbor.rss", nil)
	if len(pi.lookup) != 1 || !slices.Equal(pi.searches, []string{"Harbor Tales"}) {
		t.Errorf("lookups %v, searches %v", pi.lookup, pi.searches)
	}
	assertNoJobsLeft(t, s)
}

func TestRejectedSearchGoesToReview(t *testing.T) {
	s := newSetup(t)
	s.ol.err = &provider.StatusError{Provider: "openlibrary", Status: http.StatusUnprocessableEntity}
	s.hc.err = provider.ErrNotFound
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	assertNoJobsLeft(t, s)
	review, err := s.store.Matches(t.Context(), s.user, store.MatchReview, 100)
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
