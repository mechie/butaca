package store

import (
	"errors"
	"testing"
)

// The user's entry that an import of a show of the chain goes into: one on
// any of its seasons, but not the import's own.
func TestChainEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	second := anime(t, s, alex, 2).EntryID
	other := anime(t, s, alex, 9).EntryID
	for _, c := range []struct {
		user, entry, want int64
		seasons           []int64
	}{
		{alex, other, second, []int64{1, 2, 3}},
		{alex, other, second, []int64{2}},
		{alex, second, 0, []int64{1, 2, 3}},
		{alex, other, 0, []int64{1, 3}},
		{robin, other, 0, []int64{1, 2, 3}},
	} {
		if got := must[int64](t)(s.ChainEntry(t.Context(), c.user, c.entry, chain(c.seasons))); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

// A match held for the user is in review and keeps the proposal they can come
// back to, or are asked about (AniList's entry 2): not another pick whose walk
// would accept it.
func TestHoldMatch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	must[int64](t)(s.AddToMatch(t.Context(), alex, NewEntry{Type: "show", Title: "Garden"}, ImportHints{Key: "show:garden"}))
	id := must[[]Match](t)(s.Matches(t.Context(), alex, MatchPending, Window{Limit: 1}))[0].ID
	for _, c := range []struct {
		status, proposal string
		want             string
		open, kept       bool
	}{
		{MatchPending, `{"seed": 1, "by": "auto"}`, MatchReview, true, false},
		{MatchReview, `{"seed": 1, "by": "user"}`, MatchReview, true, false},
		{MatchReview, `{"seed": 1, "by": "user", "chain": {}}`, MatchReview, true, false},
		{MatchReview, `{"seed": 2, "by": "user", "chain": {}}`, MatchReview, true, true},
		{MatchFailed, `{"seed": 1, "by": "user", "chain": {}, "seasons": [{"work_id": 1}]}`, MatchReview, true, true},
		{MatchReview, `{"seed": 1, "by": "auto", "chain": {}}`, MatchReview, true, true},
		{MatchReview, `{"seed": 1, "by": "user", "error": "not_found"}`, MatchReview, true, true},
		{MatchAccepted, `{"seed": 1, "by": "user"}`, MatchAccepted, false, true},
		{MatchKeptCustom, `{"seed": 1, "by": "user"}`, MatchKeptCustom, false, true},
	} {
		_, err := s.DB.ExecContext(t.Context(), `UPDATE matches SET status = ?, error = iif(?1 = 'failed', 'igdb: HTTP 503', NULL), proposal = ? WHERE id = ?`, c.status, c.proposal, id)
		check(t, err)
		if err := s.HoldMatch(t.Context(), robin, id, 2); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: held by another user: %v", c.status, err)
		}
		m := must[Match](t)(s.Match(t.Context(), alex, id))
		if m.Status != c.status || m.Proposal == nil || m.Open() != c.open {
			t.Errorf("%s, %s: held by another user: %+v", c.status, c.proposal, m)
		}
		if err := s.HoldMatch(t.Context(), alex, id, 2); c.open != (err == nil) || err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: held: %v", c.status, err)
		}
		m = must[Match](t)(s.Match(t.Context(), alex, id))
		if m.Status != c.want || m.Error != "" || (m.Proposal != nil) != c.kept {
			t.Errorf("%s, %s: held as %s, %+v", c.status, c.proposal, m.Status, m.Proposal)
		}
	}
}
