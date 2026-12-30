package match

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

func (s *setup) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.store.DB.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (s *setup) count(t *testing.T, query string, args ...any) (n int) {
	t.Helper()
	if err := s.store.DB.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Matches are pending only with their jobs: a job that can't be queued
// leaves the button that queues them.
func TestQueueAllTogether(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	s.exec(t, `CREATE TRIGGER full BEFORE INSERT ON jobs WHEN (SELECT count(*) FROM jobs) = 2 BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if _, err := s.m.QueueAll(ctx, s.user); err == nil {
		t.Fatal("the third job was queued")
	}
	if m, j := s.count(t, `SELECT count(*) FROM matches`), s.count(t, `SELECT count(*) FROM jobs`); m != 0 || j != 0 {
		t.Errorf("a failure left %d matches and %d jobs", m, j)
	}
	if n, err := s.store.UnqueuedImports(ctx, s.user); err != nil || n != 6 {
		t.Errorf("%d imports to queue, %v", n, err)
	}
	s.exec(t, `DROP TRIGGER full`)
	if n, err := s.m.QueueAll(ctx, s.user); err != nil || n != 6 {
		t.Errorf("queued %d, %v", n, err)
	}
}

// Pending matches without a job get one; those with one, or whose job
// gave up, don't.
func TestStuckMatches(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t,
		animeWork("movie", "paper-sky", "Paper Sky", nil, pass(0, "done", "2021")),
		animeWork("movie", "gone", "Nothing Like It", nil, pass(0, "done", "2021")),
		animeWork("movie", "batched", "Nothing Else", nil, pass(0, "done", "2021")))
	ctx := t.Context()
	if err := storetest.AddExample(ctx, s.store, s.user); err != nil {
		t.Fatal(err)
	}
	if err := storetest.AddExample(ctx, s.store, s.robin); err != nil {
		t.Fatal(err)
	}
	// As an import leaves them: pending, and nothing queued.
	for _, u := range []int64{s.user, s.robin} {
		if _, err := s.store.QueueImportMatches(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	ms := s.byTitle(t)
	waits, retries, gone, gaveUp, kept := ms["movie:northbound"], ms["movie:batched"], ms["movie:gone"], ms["show:iron-garden"], ms["book:the-long-orbit"]
	later := time.Now().Add(time.Hour)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.queue.Enqueue(ctx, Kind, "waits", job{s.user, waits.ID}, later))
	check(s.queue.Enqueue(ctx, KindAnime, "retries", animeJob{s.user, []int64{1 << 40, retries.ID}}, later))
	// Jobs that ended: two that gave up, one of them before the match was
	// put back to pending, and one that finished.
	end := func(key, at string, failed int, err any) {
		t.Helper()
		s.exec(t, `UPDATE jobs SET done_at = ?, failed = ?, last_error = ? WHERE key = ?`, at, failed, err, key)
	}
	const long, soon = "2020-01-01T00:00:00Z", "2100-01-01T00:00:00Z"
	check(s.queue.Enqueue(ctx, KindAnime, "gave up", animeJob{s.user, []int64{gone.ID}}, later))
	end("gave up", soon, 1, "anilist: HTTP 503")
	check(s.queue.Enqueue(ctx, Kind, "gave up silently", job{s.user, gaveUp.ID}, later))
	end("gave up silently", soon, 1, nil)
	check(s.queue.Enqueue(ctx, Kind, "gave up before", job{s.user, ms["book:salt-and-static"].ID}, later))
	end("gave up before", long, 1, "hardcover: HTTP 503")
	check(s.queue.Enqueue(ctx, Kind, "finished", job{s.user, ms["show:paper-moons"].ID}, later))
	end("finished", soon, 0, nil)
	check(s.store.KeepCustom(ctx, s.user, kept.ID))

	stuck, err := s.m.Shared.StuckMatches(ctx)
	check(err)
	got := map[int64][]int64{}
	for _, m := range stuck {
		got[m.UserID] = append(got[m.UserID], m.ID)
		if want := m.ID == ms["movie:paper-sky"].ID || m.ID == gone.ID; m.Anime != want {
			t.Errorf("match %d: anime %t", m.ID, m.Anime)
		}
		want := map[int64]string{gone.ID: "anilist: HTTP 503", gaveUp.ID: "gave up"}[m.ID]
		if m.GaveUp != want {
			t.Errorf("match %d: gave up %q, want %q", m.ID, m.GaveUp, want)
		}
	}
	want := []int64{ms["movie:paper-sky"].ID, gone.ID, gaveUp.ID, ms["book:salt-and-static"].ID, ms["show:paper-moons"].ID, ms["board_game:harbor-lights"].ID}
	slices.Sort(want)
	if !slices.Equal(got[s.user], want) || len(got[s.robin]) != 6 {
		t.Errorf("stuck: %v, want %v and 6 of robin's", got, want)
	}

	// The job queues them, and fails the ones that gave up.
	var logged strings.Builder
	s.m.Log = slog.New(slog.NewTextHandler(&logged, nil))
	check(QueueStuck(ctx, s.queue))
	check(QueueStuck(ctx, s.queue))
	if ran, err := s.runner.RunOne(ctx); err != nil || !ran {
		t.Fatalf("ran %t, %v", ran, err)
	}
	if stuck, err := s.m.Shared.StuckMatches(ctx); err != nil || len(stuck) != 0 {
		t.Errorf("still stuck: %v, %v", stuck, err)
	}
	if !strings.Contains(logged.String(), "matches=12") {
		t.Errorf("logged %q", logged.String())
	}
	logged.Reset()
	check(s.m.runStuck(ctx, nil))
	if logged.Len() != 0 {
		t.Errorf("nothing stuck, but logged %q", logged.String())
	}
	ms = s.byTitle(t)
	if m := ms["movie:gone"]; m.Status != store.MatchFailed || m.Error != "anilist: HTTP 503" {
		t.Errorf("gave up: %+v", m)
	}
	if m := ms["show:iron-garden"]; m.Status != store.MatchFailed {
		t.Errorf("gave up silently: %+v", m)
	}
	s.runAll(t)
	for key, m := range s.byTitle(t) {
		if pending := m.Status == store.MatchPending; pending != (m.ID == waits.ID || m.ID == retries.ID) {
			t.Errorf("%s: %s", key, m.Status)
		}
	}
	if n := s.count(t, `SELECT count(*) FROM matches WHERE user_id = ? AND status = 'pending'`, s.robin); n != 0 {
		t.Errorf("robin still has %d pending", n)
	}
	// Try again queues the failed ones, whose old jobs don't count.
	s.exec(t, `UPDATE jobs SET done_at = ? WHERE failed`, long)
	if n, err := s.m.QueueAll(ctx, s.user); err != nil || n != 4 {
		t.Errorf("tried again: %d, %v", n, err)
	}
	s.runAll(t)
	if m := s.byTitle(t)["show:iron-garden"]; m.Status != store.MatchReview {
		t.Errorf("tried again: %+v", m)
	}
}

// A look for stuck matches that fails changes nothing, and runs again.
func TestStuckMatchesFail(t *testing.T) {
	t.Parallel()
	s := newSetup(t)
	ctx := t.Context()
	pending, err := s.store.QueueImportMatches(ctx, s.user)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.queue.Enqueue(ctx, Kind, "gave up", job{s.user, pending[0].ID}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.exec(t, `UPDATE jobs SET done_at = '2100-01-01T00:00:00Z', failed = 1`)
	for _, broken := range []string{
		`CREATE TRIGGER broken BEFORE INSERT ON jobs BEGIN SELECT RAISE(ABORT, 'broken'); END`,
		`CREATE TRIGGER broken BEFORE UPDATE ON matches BEGIN SELECT RAISE(ABORT, 'broken'); END`,
	} {
		s.exec(t, broken)
		if err := s.m.runStuck(ctx, nil); err == nil {
			t.Errorf("%s: no error", broken)
		}
		s.exec(t, `DROP TRIGGER broken`)
		if n := s.count(t, `SELECT count(*) FROM jobs WHERE done_at IS NULL`); n != 0 || s.count(t, `SELECT count(*) FROM matches WHERE status = 'failed'`) != 0 {
			t.Errorf("%s: saved in part, %d jobs", broken, n)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.m.runStuck(cancelled, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if err := s.m.runStuck(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if n := s.count(t, `SELECT count(*) FROM jobs WHERE done_at IS NULL`); n != 5 {
		t.Errorf("%d queued", n)
	}
}

// A show whose picked entry's walk gave up is walked again when the user
// tries again, not searched for in vain, whether or not the lists marked
// it as anime. A pick made while a job waits its turn stands.
func TestUserPickTriedAgain(t *testing.T) {
	t.Parallel()
	plain := animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020"))
	plain.Hints.Anime = false
	for name, w := range map[string]storetest.ImportedWork{
		"anime": animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020")),
		"plain": plain,
	} {
		s := newAnimeSetup(t, w)
		ctx := t.Context()
		pending, err := s.store.QueueImportMatches(ctx, s.user)
		if err != nil || len(pending) != 1 {
			t.Fatal(pending, err)
		}
		id := pending[0].ID
		if err := s.m.PickAnimeShow(ctx, s.user, id, "9101", 0.7); err != nil {
			t.Fatal(err)
		}
		s.exec(t, `UPDATE jobs SET done_at = '2100-01-01T00:00:00Z', failed = 1, last_error = 'anilist: HTTP 503'`)
		if err := s.m.runStuck(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if m := s.byTitle(t)["show:star-garden"]; m.Status != store.MatchFailed {
			t.Fatalf("%s: its walk gave up: %+v", name, m)
		}
		if _, err := s.m.QueueAll(ctx, s.user); err != nil {
			t.Fatal(err)
		}
		if err := s.m.PickAnimeShow(ctx, s.user, id, "9102", 0.6); err != nil {
			t.Fatal(err)
		}
		s.exec(t, `DELETE FROM jobs WHERE kind = ?`, KindAnimeWalk)
		if ran, err := s.runner.RunOne(ctx); err != nil || !ran {
			t.Fatal(ran, err)
		}
		m := s.byTitle(t)["show:star-garden"]
		if walking, err := s.m.Walking(ctx, id, 9102); err != nil || !walking || m.Proposal == nil || m.Proposal.Seed != 9102 || m.Proposal.By != "user" || m.Proposal.Score != 0.6 {
			t.Errorf("%s: walking %t, %+v, %v", name, walking, m.Proposal, err)
		}
		s.runAll(t)
		if m := s.byTitle(t)["show:star-garden"]; m.Status != store.MatchReview || len(m.Proposal.Chain) == 0 {
			t.Errorf("%s: walked again: %+v", name, m)
		}
		if len(s.al.Batches) != 0 || len(s.tmdb.searches) != 0 {
			t.Errorf("%s: searched for a picked entry: %v, %v", name, s.al.Batches, s.tmdb.searches)
		}

		// Settled, or picked by nobody, meanwhile: nothing to walk.
		s.exec(t, `DELETE FROM jobs`)
		if err := s.m.walkPick(ctx, s.user, id); err != nil {
			t.Error(err)
		}
		s.exec(t, `UPDATE matches SET status = 'pending', proposal = NULL`)
		if err := s.m.walkPick(ctx, s.user, id); err != nil {
			t.Error(err)
		}
		if n := s.count(t, `SELECT count(*) FROM jobs`); n != 0 {
			t.Errorf("%s: %d walks queued for nothing", name, n)
		}
	}
}

// A batch goes on past a show whose entry the user picked, and is tried
// again when that one's walk can't be queued.
func TestUserPickInBatch(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020")),
		animeWork("movie", "nothing", "Nothing Like It", nil, pass(0, "done", "2021")))
	ctx := t.Context()
	if _, err := s.m.QueueAll(ctx, s.user); err != nil {
		t.Fatal(err)
	}
	ms := s.byTitle(t)
	picked, other := ms["show:star-garden"].ID, ms["movie:nothing"].ID
	if err := s.m.PickAnimeShow(ctx, s.user, picked, "9101", 0.7); err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"user_id":` + itoa(s.user) + `,"match_ids":[` + itoa(picked) + `,` + itoa(other) + `]}`)
	s.exec(t, `CREATE TRIGGER broken BEFORE UPDATE ON jobs BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if err := s.m.runAnime(ctx, payload); err == nil {
		t.Error("the walk wasn't queued, and nothing said so")
	}
	s.exec(t, `DROP TRIGGER broken`)
	if err := s.m.runAnime(ctx, payload); err != nil {
		t.Fatal(err)
	}
	if m := s.byTitle(t)["movie:nothing"]; m.Status != store.MatchReview {
		t.Errorf("the rest of the batch: %+v", m)
	}
}

// A pick is saved only with the walk it needs.
func TestPickWithItsWalk(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t, animeWork("show", "star-garden", "Star Garden", nil, pass(1, "done", "2020")))
	ctx := t.Context()
	pending, err := s.store.QueueImportMatches(ctx, s.user)
	if err != nil {
		t.Fatal(err)
	}
	s.exec(t, `CREATE TRIGGER broken BEFORE INSERT ON jobs BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if err := s.m.PickAnimeShow(ctx, s.user, pending[0].ID, "9101", 0.7); err == nil {
		t.Error("picked without a walk")
	}
	if n := s.count(t, `SELECT count(*) FROM matches WHERE proposal IS NOT NULL`); n != 0 {
		t.Error("the pick stayed")
	}
}
