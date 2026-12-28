package demo

import (
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// A library seeded as of a day over a year ago, as the tests with a fixed
// date will be one day: the assistant's connection has ended by the real
// clock, and what it did is there all the same.
func TestSeedLongAgo(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	now := time.Now().UTC().AddDate(-2, 0, 0)
	if err := Seed(t.Context(), s, u, now, ""); err != nil {
		t.Fatal(err)
	}
	var actions int
	var end string
	if err := s.DB.QueryRowContext(t.Context(), `SELECT count(*), max(g.expires_at) FROM agent_actions a JOIN oauth_grants g ON g.id = a.grant_id
		WHERE g.client_id = 'demo-assistant'`).Scan(&actions, &end); err != nil {
		t.Fatal(err)
	}
	if want := db.Time(now.AddDate(0, 0, 325)); actions != 5 || end != want {
		t.Errorf("%d actions by a connection until %s, want 5 until %s", actions, end, want)
	}
}
