package demo

import (
	"net/url"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/store"
)

// The long library's saved views still find what they were saved for,
// and a database with someone else in it is left as it is.
func TestLengthen(t *testing.T) {
	s, u := newStore(t)
	if err := Seed(t.Context(), s, u, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	if err := Lengthen(t.Context(), s.DB, u); err != nil {
		t.Fatal(err)
	}
	var query string
	if err := s.DB.QueryRowContext(t.Context(), `SELECT query FROM saved_views WHERE query LIKE '%city=%'`).Scan(&query); err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Get("city")) < 100 {
		t.Errorf("the gigs view's city %q wasn't made long", q.Get("city"))
	}
	rows, err := s.Library(t.Context(), u, store.Filter{City: q.Get("city"), Types: q["type"]})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Errorf("the gigs view (%s) finds nothing", query)
	}

	if _, err := (&store.Shared{DB: s.DB}).EnsureUser(t.Context(), "other@example.com", "Other"); err != nil {
		t.Fatal(err)
	}
	var before string
	if err := s.DB.QueryRowContext(t.Context(), `SELECT group_concat(display_name) FROM users`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := Lengthen(t.Context(), s.DB, u); err == nil {
		t.Error("lengthened a database with another user in it")
	}
	var after string
	if err := s.DB.QueryRowContext(t.Context(), `SELECT group_concat(display_name) FROM users`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("users went from %q to %q", before, after)
	}
}
