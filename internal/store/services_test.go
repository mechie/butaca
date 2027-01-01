package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestService(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	game := func(title string, services ...string) (id int64) {
		t.Helper()
		id = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title}))
		for _, v := range services {
			must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Service: v}))
		}
		return id
	}
	lantern := game("Lantern Keep", "gog", "steam")
	game("Tidebound", "steam", "")

	if got := must[[]string](t)(s.UsedServices(ctx, u)); !slices.Equal(got, []string{"steam", "gog"}) {
		t.Errorf("used %q", got)
	}
	if got := must[[]string](t)(s.UsedServices(ctx, other)); len(got) != 0 {
		t.Errorf("someone else used %q", got)
	}
	rows := must[[]Row](t)(s.Library(ctx, u, Filter{Service: "gog"}))
	if len(rows) != 1 || rows[0].EntryID != lantern {
		t.Errorf("on GOG: %v", rows)
	}

	p := must[[]Pass](t)(s.Passes(ctx, u, lantern))[0]
	in := p.Input()
	in.Service = "epic"
	check(t, s.UpdatePass(ctx, u, p.ID, in))
	if got := must[Pass](t)(s.Pass(ctx, u, p.ID)).Service; got != "epic" {
		t.Errorf("changed to %q", got)
	}
	in.Service = "corner shop"
	var v *ValidationError
	if err := s.UpdatePass(ctx, u, p.ID, in); !errors.As(err, &v) || v.Field != "service" {
		t.Errorf("an unknown service: %v", err)
	}
}

func TestOwnedOnSteam(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	add := func(u int64, app string) int64 {
		t.Helper()
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Game " + app, ExternalIDs: map[string]any{"steam": app}}))
	}
	owned, not, theirs := add(u, "1"), add(u, "2"), add(other, "1")
	onSteam := func(u, entry int64) bool {
		t.Helper()
		return slices.Contains(Stores(must[[]Owned](t)(s.OwnedOn(ctx, u, entry))), ServiceSteam)
	}
	if onSteam(u, owned) {
		t.Error("on Steam before any sync")
	}
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 1, Name: "Game 1"}}, time.Now()))
	for _, c := range []struct {
		name        string
		user, entry int64
		want        bool
	}{{"owned, never played", u, owned, true}, {"not owned", u, not, false}, {"another user's", other, theirs, false}} {
		if got := onSteam(c.user, c.entry); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 2, Name: "Game 2"}}, time.Now().Add(time.Hour)))
	if onSteam(u, owned) || !onSteam(u, not) {
		t.Error("a game gone from the library counts, or a new one doesn't")
	}
}
