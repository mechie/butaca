package demostores

import (
	"errors"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
)

func TestConnectors(t *testing.T) {
	accounts, files := Connectors()
	if len(accounts)+len(files) != len(All) || len(files) == 0 {
		t.Fatalf("%d accounts and %d files for %d stores", len(accounts), len(files), len(All))
	}
	owned := map[string]int{}
	for _, s := range All {
		owned[s.Service] = len(s.Games)
		if store.ServiceSteam == s.Service {
			t.Error("Steam has its own sync")
		}
	}
	for _, a := range accounts {
		var c storesync.Credentials
		var err error
		switch a := a.(type) {
		case storesync.SignIn:
			if to := a.SignInURL("https://butaca.example", "s", "c"); a.Service() != "itch" || to != "/settings/stores/itch/callback?code=demo&state=s" {
				t.Errorf("%s signs in at %s", a.Service(), to)
			}
			c, err = a.SignedIn(t.Context(), Secret, "v")
		case storesync.Typed:
			if _, err := a.Connect(t.Context(), " ? "); !errors.Is(err, storesync.ErrInput) {
				t.Errorf("%s took nothing at all: %v", a.Service(), err)
			}
			c, err = a.Connect(t.Context(), "what a visitor typed")
		}
		if err != nil || c.Secret != Secret || c.Name == "" {
			t.Errorf("%s: %+v, %v", a.Service(), c, err)
		}
		if games, err := a.Games(t.Context(), c.Secret, nil); err != nil || len(games) != owned[a.Service()] {
			t.Errorf("%s has %d games, %v", a.Service(), len(games), err)
		}
	}
	for _, f := range files {
		if _, err := f.Read([]byte("--")); !errors.Is(err, storesync.ErrInput) {
			t.Errorf("%s read nothing at all: %v", f.Service(), err)
		}
		if games, err := f.Read([]byte("[1]")); err != nil || len(games) != owned[f.Service()] {
			t.Errorf("%s has %d games, %v", f.Service(), len(games), err)
		}
	}
}

func TestWished(t *testing.T) {
	now := time.Date(2026, 11, 3, 9, 30, 20, 0, time.UTC)
	s := Store{Wishes: []Wish{{ID: "a", Days: 6}, {ID: "b", Days: -5}, {ID: "c", Undated: true}}}
	for ago, want := range map[int][]bool{0: {false, true, true}, 21: {true, true, true}, 6: {false, true, true}} {
		for i, w := range s.Wished(now, ago) {
			if w.Coming != want[i] || w.Release.IsZero() != (w.ID == "c") {
				t.Errorf("%d days ago: %+v", ago, w)
			}
		}
	}
	accounts, _ := Connectors()
	for _, a := range accounts {
		if w, ok := a.(storesync.Wisher); ok != (a.Service() == "gog" || a.Service() == "epic") {
			t.Errorf("%s has a wishlist: %v", a.Service(), ok)
		} else if ok {
			if l, err := w.Wishes(t.Context(), Secret, nil); err != nil || len(l) == 0 {
				t.Errorf("%s wishes for %v, %v", a.Service(), l, err)
			}
		}
	}
}

func TestOwned(t *testing.T) {
	now := time.Date(2026, 11, 3, 9, 30, 20, 0, time.UTC)
	got := Store{Games: []Game{{ID: "a", Played: 2}, {ID: "b"}}}.Owned(now)
	if len(got) != 2 || !got[0].LastPlayed.Equal(time.Date(2026, 11, 1, 9, 30, 0, 0, time.UTC)) || !got[1].LastPlayed.IsZero() {
		t.Errorf("played two days ago and never: %+v", got)
	}
}
