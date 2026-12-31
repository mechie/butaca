package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// ownedText is where an entry is owned, with what says so.
func ownedText(t *testing.T, s *Store, u, entry int64) string {
	t.Helper()
	var out []string
	for _, o := range must[[]Owned](t)(s.OwnedOn(t.Context(), u, entry)) {
		v := o.Service
		if o.Platform != "" {
			v += "/" + o.Platform
		}
		for _, x := range []struct {
			on   bool
			mark string
		}{{o.Synced, "s"}, {o.Played, "p"}, {o.ByHand, "h"}} {
			if x.on {
				v += " " + x.mark
			}
		}
		out = append(out, v)
	}
	return strings.Join(out, ", ")
}

func ownGame(t *testing.T, s *Store, u int64, title, app string) int64 {
	t.Helper()
	n := NewEntry{Type: "game", Title: title}
	if app != "" {
		n.ExternalIDs = map[string]any{"steam": app}
	}
	return must[int64](t)(s.AddEntry(t.Context(), u, n))
}

func TestOwned(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	id := ownGame(t, s, u, "Lantern Keep", "7")
	is := func(what, want string) {
		t.Helper()
		if got := ownedText(t, s, u, id); got != want {
			t.Errorf("%s: owned on %q, want %q", what, got, want)
		}
	}
	set := func(add, remove []string, platform string) {
		t.Helper()
		check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: add, Remove: remove, Platform: &platform}))
	}
	is("new", "")
	set([]string{"physical", "gog"}, nil, " Switch ")
	is("said by hand", "gog h, physical/Switch h")
	set(nil, nil, "PS5")
	is("another console", "gog h, physical/PS5 h")
	check(t, s.SetOwned(ctx, u, id, OwnedEdit{Remove: []string{"gog"}}))
	is("taken back, the console left alone", "physical/PS5 h")
	set(nil, []string{"physical"}, "PS5")
	is("nothing", "")

	// A playthrough says it's owned where it was played.
	pass := must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Service: "epic"}))
	is("played", "epic p")
	set([]string{"epic"}, nil, "")
	is("already so", "epic p")
	set(nil, []string{"epic"}, "")
	is("sold", "")
	set([]string{"epic"}, nil, "")
	is("owned after all", "epic p")
	set(nil, []string{"epic"}, "")
	in := must[Pass](t)(s.Pass(ctx, u, pass)).Input()
	in.Notes = "Good"
	check(t, s.UpdatePass(ctx, u, pass, in))
	is("sold, its playthrough edited", "")
	in.Service = "itch"
	check(t, s.UpdatePass(ctx, u, pass, in))
	is("its playthrough moved", "itch p")
	in.Service = "epic"
	check(t, s.UpdatePass(ctx, u, pass, in))
	is("moved back to the store it was sold on", "epic p")
	set(nil, []string{"epic"}, "")
	again := must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Service: "epic"}))
	is("played there again", "epic p")
	check(t, s.TrashPass(ctx, u, again))
	check(t, s.TrashPass(ctx, u, pass))
	is("never played there", "")
	cart := must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Service: "physical", Platform: "Switch"}))
	is("played on a cartridge", "physical/Switch p")
	set(nil, nil, "Switch 2")
	is("on another console", "physical/Switch 2 p h")
	set(nil, []string{"physical"}, "Switch 2")
	is("sold", "")
	check(t, s.TrashPass(ctx, u, cart))
	set([]string{"physical"}, nil, "")

	// What Steam says can't be taken back, until it stops.
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 7, Name: "Lantern Keep"}, {AppID: 8, Name: "Tidebound"}}, at))
	is("synced", "steam s, physical h")
	check(t, s.SetSteamID(ctx, u, ""))
	is("disconnected", "physical h")
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	is("connected again, before a sync", "physical h")
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 7, Name: "Lantern Keep"}, {AppID: 8, Name: "Tidebound"}}, at))
	is("and after", "steam s, physical h")
	set(nil, []string{"steam"}, "")
	is("synced still", "steam s, physical h")
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 8, Name: "Tidebound"}}, at.Add(time.Hour)))
	is("gone from Steam", "physical h")

	if got := must[[]Owned](t)(s.OwnedOn(ctx, other, id)); len(got) != 0 {
		t.Errorf("someone else owns %v", got)
	}
	if err := s.SetOwned(ctx, other, id, OwnedEdit{Add: []string{"gog"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's: %v", err)
	}
	var v *ValidationError
	for _, edit := range []OwnedEdit{{Add: []string{"corner shop"}}, {Remove: []string{"corner shop"}}} {
		if err := s.SetOwned(ctx, u, id, edit); !errors.As(err, &v) || v.Field != "store" {
			t.Errorf("an unknown store: %v", err)
		}
	}
	film := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	if err := s.SetOwned(ctx, u, film, OwnedEdit{Add: []string{"gog"}}); !errors.As(err, &v) {
		t.Errorf("a film: %v", err)
	}
	check(t, s.TrashEntry(ctx, u, id))
	is("in the Trash", "")
}

func TestOwnedOf(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	a, b, c, d := ownGame(t, s, u, "A", ""), ownGame(t, s, u, "B", ""), ownGame(t, s, u, "C", ""), ownGame(t, s, u, "D", "")
	film := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	theirs := ownGame(t, s, other, "A", "")
	for id, on := range map[int64][]string{a: {"xbox", "gog"}, b: {"gog"}, c: {"other"}} {
		check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: on}))
	}
	check(t, s.SetOwned(ctx, other, theirs, OwnedEdit{Add: []string{"epic"}}))

	got := must[map[int64][]Owned](t)(s.OwnedOf(ctx, u, []int64{a, c, d, theirs}))
	if ids := slices.Sorted(maps.Keys(got)); !slices.Equal(ids, []int64{a, c}) || !slices.Equal(Stores(got[a]), []string{"gog", "xbox"}) {
		t.Errorf("owned %v", got)
	}
	if got := must[[]string](t)(s.OwnedServices(ctx, u)); !slices.Equal(got, []string{"gog", "xbox", "other"}) {
		t.Errorf("services %v", got)
	}
	for _, x := range []struct {
		on   []string
		want []int64
	}{
		{nil, []int64{a, b, c, d, film}}, {[]string{"corner shop"}, []int64{a, b, c, d, film}},
		{[]string{"gog"}, []int64{a, b}}, {[]string{"xbox", "other"}, []int64{a, c}}, {[]string{"epic"}, nil},
		{[]string{None}, []int64{d}}, {[]string{"xbox", None}, []int64{a, d}},
	} {
		var ids []int64
		for _, r := range must[[]Row](t)(s.Library(ctx, u, Filter{Owned: x.on, Sort: "added"})) {
			ids = append(ids, r.EntryID)
		}
		if slices.Sort(ids); !slices.Equal(ids, x.want) {
			t.Errorf("owned on %v: entries %v, want %v", x.on, ids, x.want)
		}
	}
}

// What the user said is undone as a tap and change by change, replaced
// since or not.
func TestOwnedUndo(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	id := ownGame(t, s, u, "Lantern Keep", "")
	platform := func(p string) {
		t.Helper()
		check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: []string{"physical"}, Platform: &p}))
	}
	platform("Switch")
	first := must[int64](t)(s.LastChange(ctx, u, id))
	platform("PS5")
	var said, taken Change // the first row, and its replacing
	for _, c := range must[[]Change](t)(s.History(ctx, u, id)) {
		switch {
		case c.ID == first:
			said = c
		case c.ID > first && c.Op == "delete":
			taken = c
		}
	}
	if !said.Superseded || !taken.Superseded || said.Label != "physical" {
		t.Errorf("replaced since: %+v and %+v", said, taken)
	}
	for _, c := range []Change{said, taken} {
		var v *ValidationError
		if err := s.UndoChange(ctx, u, id, c.ID); !errors.As(err, &v) || v.Msg != "error.undo_changed" {
			t.Errorf("undoing %+v: %v", c, err)
		}
	}
	check(t, s.UndoChanges(ctx, u, id, first+1, must[int64](t)(s.LastChange(ctx, u, id))))
	if got := ownedText(t, s, u, id); got != "physical/Switch h" {
		t.Errorf("undone: %q", got)
	}
}

func TestOwnedMerge(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	into, from := ownGame(t, s, u, "Lantern Keep", ""), ownGame(t, s, u, "Lantern Keep: Remastered", "")
	pass := func(id int64, on ...string) {
		t.Helper()
		for _, v := range on {
			must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Service: v}))
		}
	}
	set := func(id int64, platform string, remove []string, add ...string) {
		t.Helper()
		check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: add, Remove: remove, Platform: &platform}))
	}
	// Sold on into's Epic and from's Xbox, each owned by the other; sold on
	// GOG by both, and on itch.io by from alone.
	pass(into, "epic", "gog", "xbox")
	pass(from, "epic", "gog", "xbox", "itch")
	set(into, "", []string{"epic", "gog"}, "physical")
	set(from, "Switch", []string{"xbox", "gog", "itch"}, "physical", "humble")
	check(t, withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error { return mergeEntry(ctx, tx, into, from) }))
	if got := ownedText(t, s, u, into); got != "epic p, xbox p, humble h, physical/Switch h" {
		t.Errorf("owned on %q", got)
	}
	var left int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM entry_owned WHERE entry_id = ?`, from).Scan(&left))
	if left != 0 {
		t.Errorf("%d rows left behind", left)
	}
}

func TestMayBeOn(t *testing.T) {
	t.Parallel()
	for _, x := range []struct {
		service, platform string
		want              bool
	}{
		{"steam", "", true}, {"steam", "PC", true}, {"gog", "Mac", true}, {"steam", "PC (Microsoft Windows)", true}, {"steam", "Steam Deck", true},
		{"gog", "Switch", false}, {"steam", "Quest 3", false}, {"steam", "Valve Index", true},
		{"nintendo", "", true}, {"nintendo", "Switch", true}, {"nintendo", "Nintendo Switch 2", true}, {"nintendo", "3DS", true},
		{"nintendo", "pc", false}, {"nintendo", "PlayStation 5", false}, {"nintendo", "PS5", false},
		{"playstation", "PS5", true}, {"playstation", "PlayStation 4", true}, {"playstation", "PS Vita", true}, {"playstation", "PSP", true},
		{"playstation", "Switch", false}, {"playstation", "Xbox Series X|S", false},
		{"xbox", "PC", true}, {"xbox", "Xbox One", true}, {"xbox", "PS5", false}, {"xbox", "Switch", false},
		{"googleplay", "Android", true}, {"googleplay", "iOS", false}, {"googleplay", "PC", false},
		{"appstore", "iPad", true}, {"appstore", "macOS", true}, {"appstore", "PC", false}, {"appstore", "Android", false},
		{"quest", "Meta Quest 2", true}, {"quest", "Pico 4", false}, {"pico", "PICO 4", true}, {"pico", "Quest", false},
		{"sidequest", "Oculus Quest", true}, {"sidequest", "PSVR2", false}, {"viveport", "HTC Vive", true}, {"viveport", "Switch", false},
		{"physical", "PC", true}, {"physical", "Switch", true}, {"other", "Vita", true},
		{"xbox", "X360", true}, {"xbox", "XONE", true}, {"xbox", "Series X|S", true}, {"playstation", "PSX", true}, {"appstore", "MacBook", true},
		{"gog", "MacBook", true}, {"nintendo", "WiiU", true}, {"nintendo", "NDS", true}, {"nintendo", "NGC", true},
		{"itch", "Android", true}, {"gog", "Android", false}, {"steam", "SteamDeck", true}, {"steam", "Deck", true}, {"nintendo", "2DS", true}, {"nintendo", "GBC", true},
		{"steam", "Tabletop cabinet", false}, {"nintendo", "Tabletop cabinet", false}, {"physical", "Tabletop cabinet", true},
	} {
		if got := mayBeOn(Owned{Service: x.service}, x.platform); got != x.want {
			t.Errorf("%s on %q: %v", x.service, x.platform, got)
		}
	}
}

func TestStorelessPasses(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	game := func(u int64, title, service, platform string, on ...string) (pass int64) {
		t.Helper()
		id := ownGame(t, s, u, title, "")
		pass = must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Finished: "2024", Service: service, Platform: platform}))
		check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: on}))
		return pass
	}
	one := game(u, "A", "", "", "gog")
	two := game(u, "B", "", "", "gog", "epic")
	disc := game(u, "C", "", "Switch", "gog", "physical")
	no := game(u, "D", "", "", "itch")
	game(u, "E", "other", "", "gog") // says where: somewhere else
	game(u, "F", "", "Switch", "gog")
	game(u, "G", "", "")
	game(u, "H", "gog", "")
	theirs := game(other, "A", "", "", "gog")

	today := fuzzy.Date("2026-03-01")
	if names := must[[]string](t)(s.DismissHealth(ctx, u, today, HealthNoStore, no, 0)); !slices.Equal(names, []string{"D"}) {
		t.Errorf("dismissed %q", names)
	}
	list, n, fill, err := s.StorelessPasses(ctx, u, false, Window{})
	check(t, err)
	var got []string
	for _, p := range list {
		got = append(got, p.Title+" "+strings.Join(p.Stores, "+"))
	}
	if want := []string{"A gog", "B gog+epic", "C physical"}; !slices.Equal(got, want) || n != (HealthCount{Open: 3, Dismissed: 1}) || fill != 2 {
		t.Errorf("found %v, %+v, %d to fill in", got, n, fill)
	}
	if list[0].Finished != "2024" || list[0].Status != "done" {
		t.Errorf("the first is %+v", list[0])
	}
	gone, _, _, err := s.StorelessPasses(ctx, u, true, Window{})
	check(t, err)
	if len(gone) != 1 || gone[0].PassID != no {
		t.Errorf("dismissed %+v", gone)
	}

	for _, x := range []struct {
		pass    int64
		service string
	}{{theirs, "gog"}, {two, "xbox"}, {disc, "gog"}, {0, "gog"}} {
		if err := s.FillStore(ctx, u, x.pass, x.service); !errors.Is(err, ErrNotFound) {
			t.Errorf("%d on %s: %v", x.pass, x.service, err)
		}
	}
	var before int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log`).Scan(&before))
	done := must[Changed](t)(s.FillStores(ctx, u))
	if done.From != before+1 || done.To <= before {
		t.Errorf("changes %d to %d, after %d", done.From, done.To, before)
	}
	service := func(pass int64) string { return must[Pass](t)(s.Pass(ctx, u, pass)).Service }
	if done.Entries != 2 || service(one) != "gog" || service(disc) != "physical" || service(two) != "" || service(no) != "" {
		t.Errorf("filled in %+v: %q, %q, %q, %q", done, service(one), service(disc), service(two), service(no))
	}
	if again := must[Changed](t)(s.FillStores(ctx, u)); again != (Changed{}) {
		t.Errorf("filled in again: %+v", again)
	}
	check(t, s.UndoRange(ctx, u, done.From, done.To))
	if service(one) != "" || service(disc) != "" {
		t.Error("not undone")
	}
	check(t, s.FillStore(ctx, u, one, "gog"))
	check(t, s.FillStore(ctx, u, two, "epic"))
	if service(one) != "gog" || service(two) != "epic" {
		t.Errorf("filled in %q and %q", service(one), service(two))
	}
}

// A physical copy's console is the one the user said, else a
// playthrough's.
func TestOwnedConsole(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	id := ownGame(t, s, u, "A", "")
	must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Service: ServicePhysical, Platform: "Switch"}))
	console := func(want string) {
		t.Helper()
		if o := must[[]Owned](t)(s.OwnedOn(ctx, u, id)); len(o) != 1 || o[0].Platform != want {
			t.Errorf("owned %+v, want on %s", o, want)
		}
	}
	console("Switch")
	ps5 := "PS5"
	check(t, s.SetOwned(ctx, u, id, OwnedEdit{Add: []string{ServicePhysical}, Platform: &ps5}))
	console("PS5")

	// Ticked without one, the playthrough's shows.
	none := ""
	check(t, s.SetOwned(ctx, u, id, OwnedEdit{Platform: &none}))
	console("Switch")

	// Cleared again, nothing the user said is left to change.
	var before, after int
	count := `SELECT count(*) FROM change_log WHERE table_name = 'entry_owned'`
	check(t, s.DB.QueryRowContext(ctx, count).Scan(&before))
	check(t, s.SetOwned(ctx, u, id, OwnedEdit{Platform: &none}))
	check(t, s.DB.QueryRowContext(ctx, count).Scan(&after))
	if after != before {
		t.Errorf("%d changes from clearing nothing", after-before)
	}
	console("Switch")

	// Ticked with one, it's one change.
	other := ownGame(t, s, u, "B", "")
	check(t, s.DB.QueryRowContext(ctx, count).Scan(&before))
	check(t, s.SetOwned(ctx, u, other, OwnedEdit{Add: []string{ServicePhysical, "gog"}, Platform: &ps5}))
	check(t, s.DB.QueryRowContext(ctx, count).Scan(&after))
	o := must[[]Owned](t)(s.OwnedOn(ctx, u, other))
	if after-before != 2 || len(o) != 2 || o[0].Platform != "" || o[1].Platform != "PS5" {
		t.Errorf("%d changes, owned %+v", after-before, o)
	}
}

// Once a playthrough is on Steam, the play that waited goes to it.
func TestFillStoreTakesPlay(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	p := c.log(PassInput{Status: "in_progress", Hours: 5})
	c.plays(45, time.Hour)
	c.want("on no store", "mark 45", map[int64]int64{p: 300})
	check(t, c.onClock(func() error { return c.s.FillStore(c.ctx, c.u, p, ServiceSteam) }))
	c.want("on Steam", "", map[int64]int64{p: 345})
}

// Whatever puts a playthrough on a store takes back that the game isn't
// owned there.
func TestFillsTakeBackNotOwned(t *testing.T) {
	t.Parallel()
	for name, fill := range map[string]func(c *playClock, p int64) error{
		"one store":  func(c *playClock, p int64) error { return c.s.FillStore(c.ctx, c.u, p, ServiceSteam) },
		"all stores": func(c *playClock, _ int64) error { _, err := c.s.FillStores(c.ctx, c.u); return err },
		"hours":      func(c *playClock, _ int64) error { _, err := c.s.FillSteamHours(c.ctx, c.u); return err },
		"play": func(c *playClock, p int64) error {
			c.plays(45, time.Hour)
			return c.s.AddSteamPlay(c.ctx, c.u, c.entry, p, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newPlayClock(t, 6000)
			p := c.log(PassInput{Status: "paused"})
			if _, err := c.s.DB.ExecContext(c.ctx, `INSERT INTO entry_owned (entry_id, service, state) VALUES (?, 'steam', 'not_owned')`, c.entry); err != nil {
				t.Fatal(err)
			}
			check(t, c.onClock(func() error { return fill(c, p) }))
			var left int
			check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT count(*) FROM entry_owned`).Scan(&left))
			if ps := must[Pass](t)(c.s.Pass(c.ctx, c.u, p)); left != 0 || ps.Service != ServiceSteam {
				t.Errorf("on %q, and %d rows say it isn't owned", ps.Service, left)
			}
		})
	}
}

// Steam's hours for a playthrough already there aren't playing it again:
// it stays not owned.
func TestHoursKeepNotOwned(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		status string
		fill   func(c *playClock) error
	}{
		"a sync": {"in_progress", func(c *playClock) error { _, err := c.s.SettleSteamPlay(c.ctx, c.u); return err }},
		"health": {"done", func(c *playClock) error { _, err := c.s.FillSteamHours(c.ctx, c.u); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newPlayClock(t, 6000)
			p := c.log(PassInput{Status: x.status, Service: ServiceSteam})
			if _, err := c.s.DB.ExecContext(c.ctx, `INSERT INTO entry_owned (entry_id, service, state) VALUES (?, 'steam', 'not_owned')`, c.entry); err != nil {
				t.Fatal(err)
			}
			check(t, x.fill(c))
			var left int
			check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT count(*) FROM entry_owned`).Scan(&left))
			if ps := must[Pass](t)(c.s.Pass(c.ctx, c.u, p)); left != 1 || ps.Hours != 100 {
				t.Errorf("%v hours, and %d rows say it isn't owned", ps.Hours, left)
			}
		})
	}
}

func TestStoreKinds(t *testing.T) {
	t.Parallel()
	for v, kinds := range storeKinds {
		if !slices.Contains(Services, v) {
			t.Errorf("%s is no service", v)
		}
		for _, k := range kinds {
			if platformKinds[k] == nil {
				t.Errorf("%s sells for %s, which is no kind", v, k)
			}
		}
	}
	for _, v := range Services {
		if _, bound := storeKinds[v]; !bound && v != ServicePhysical && v != "other" {
			t.Errorf("%s: say in storeKinds what it sells for", v)
		}
	}
}

// A physical copy plays on the consoles it's known for, and Other is no
// answer to which store.
func TestFillStoresPhysical(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(entry int64, service, platform string) int64 {
		t.Helper()
		return must[int64](t)(s.AddPass(ctx, u, entry, PassInput{Status: "done", Service: service, Platform: platform}))
	}
	want := map[int64]string{}
	ticked := ownGame(t, s, u, "A", "")
	sw := "Switch"
	check(t, s.SetOwned(ctx, u, ticked, OwnedEdit{Add: []string{ServicePhysical}, Platform: &sw}))
	pc := add(ticked, "", "PC") // can't be
	want[pc] = ""
	want[add(ticked, "", "switch")] = ServicePhysical
	want[add(ticked, "", "")] = ServicePhysical

	played := ownGame(t, s, u, "B", "")
	add(played, ServicePhysical, "PS4")
	add(played, ServicePhysical, "Tabletop cabinet")
	want[add(played, "", "PC")] = ""
	want[add(played, "", "ps4")] = ServicePhysical
	newer := add(played, "", "PlayStation 5") // may be, so it's asked
	want[newer] = ""
	want[add(played, "", "tabletop cabinet")] = ServicePhysical

	unsaid := ownGame(t, s, u, "D", "")
	check(t, s.SetOwned(ctx, u, unsaid, OwnedEdit{Add: []string{ServicePhysical}}))
	want[add(unsaid, "", "Wii U")] = ServicePhysical

	other := ownGame(t, s, u, "C", "")
	add(other, "other", "PC")
	want[add(other, "", "Switch")] = ""

	if done := must[Changed](t)(s.FillStores(ctx, u)); done.Entries != 5 {
		t.Errorf("filled in %d", done.Entries)
	}
	for id, service := range want {
		if p := must[Pass](t)(s.Pass(ctx, u, id)); p.Service != service {
			t.Errorf("pass %d on %q: filled in %q, want %q", id, p.Platform, p.Service, service)
		}
	}
	list, _, _, err := s.StorelessPasses(ctx, u, false, Window{})
	check(t, err)
	if i := slices.IndexFunc(list, func(p StorelessPass) bool { return p.PassID == newer }); i < 0 || !slices.Equal(list[i].Stores, []string{ServicePhysical}) {
		t.Errorf("a PS5's playthrough isn't asked about: %+v", list)
	}
	if slices.ContainsFunc(list, func(p StorelessPass) bool { return p.PassID == pc }) {
		t.Error("a PC's playthrough may have been on a Switch cartridge")
	}
	if o := must[[]Owned](t)(s.OwnedOn(ctx, u, played)); len(o) != 1 || o[0].Platform != "PS4" {
		t.Errorf("owned %+v", o)
	}
}

// Without statistics, as on a server that has only just been filled, the
// planner still starts from the user's entries.
func TestOwnedPlan(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	rows := must[[]string](t)(queryList(t.Context(), s.DB, func(r scanner) (string, error) {
		var id, parent, x int
		var detail string
		return detail, r.Scan(&id, &parent, &x, &detail)
	}, `EXPLAIN QUERY PLAN SELECT DISTINCT service FROM v_owned WHERE user_id = 1`))
	for _, d := range rows {
		if strings.HasPrefix(d, "SCAN steam_games") || strings.HasPrefix(d, "SEARCH s ") && !strings.Contains(d, "app_id=?") {
			t.Errorf("plan reads Steam's list whole:\n%s", strings.Join(rows, "\n"))
		}
	}
}

// Where a game was owned isn't put back on an entry that's another type by
// now.
func TestUndoOwnedAfterTypeChange(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := ownGame(t, s, u, "Tidebreaker", "")
	check(t, s.SetOwned(ctx, u, e, OwnedEdit{Add: []string{"gog"}}))
	check(t, s.SetOwned(ctx, u, e, OwnedEdit{Remove: []string{"gog"}}))
	gone := must[int64](t)(s.LastChange(ctx, u, e))
	retype := func(typ, notes string) {
		t.Helper()
		must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, e, EntryEdit{Title: "Tidebreaker", Type: typ, Notes: notes}))
	}
	retype("book", "slow start")
	noted := must[int64](t)(s.LastChange(ctx, u, e))
	var verr *ValidationError
	if err := s.UndoChange(ctx, u, e, gone); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("owned again, as a book: %v", err)
	}
	check(t, s.UndoChange(ctx, u, e, noted))
	retype("game", "")
	check(t, s.UndoChange(ctx, u, e, gone))
	if o := must[[]Owned](t)(s.OwnedOn(ctx, u, e)); len(o) != 1 {
		t.Errorf("a game again, owned %+v", o)
	}
}
