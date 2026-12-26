package store

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

var unlockDay = time.Date(2026, 3, 10, 20, 0, 0, 0, time.UTC)

// steamed is a store with played games on Steam: app 1, all 3 unlocked;
// 2, 4 of 5; 3, 1 of 5, and 4, all 2, both the game of IGDB's 700; and 5,
// all of 2, in nobody's library.
func steamed(t *testing.T) (*Store, *Shared, int64) {
	t.Helper()
	s := newStore(t)
	u := user(t, s, "alex@example.com")
	sh := &Shared{DB: s.DB}
	ctx := t.Context()
	var owned []SteamOwned
	for app := range int64(5) {
		owned = append(owned, SteamOwned{AppID: app + 1, Name: "App", Minutes: 60, LastPlayed: unlockDay})
	}
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ok(s.SaveSteamGames(ctx, u, owned, unlockDay))
	ok(s.SetSteamMatches(ctx, u, []int64{3, 4, 5}, map[int64]SteamMatch{3: {Game: 700}, 4: {Game: 700}, 5: {Game: 900}}, unlockDay))
	ok(s.SaveSteamProgress(ctx, u, "", []SteamProgress{{1, 3, 3}, {2, 4, 5}, {3, 1, 5}, {4, 2, 2}, {5, 2, 2}}))
	describe := func(app int64, list ...SteamAchievement) {
		t.Helper()
		_, err := sh.SaveSteamAchievements(ctx, app, list, unlockDay)
		ok(err)
	}
	describe(1, SteamAchievement{Key: "A", Name: "Common", Rarity: 50, Icon: "a.jpg"}, SteamAchievement{Key: "B", Name: "Rare", Rarity: 9.9, Icon: "b.jpg"},
		SteamAchievement{Key: "C", Name: "Rarest", Rarity: 0.9, Hidden: true, Icon: "c.jpg"})
	describe(2, SteamAchievement{Key: "A", Name: "One", Rarity: 80}, SteamAchievement{Key: "B", Name: "Two", Rarity: 70},
		SteamAchievement{Key: "C", Name: "Three", Rarity: 60}, SteamAchievement{Key: "D", Name: "Four", Rarity: -1},
		SteamAchievement{Key: "E", Name: "Five", Rarity: 6.3})
	ok(s.SaveSteamUnlocks(ctx, u, 1, "", []SteamUnlock{{"A", unlockDay}, {"B", unlockDay.AddDate(0, 0, 2)}, {"C", unlockDay.AddDate(0, 0, 1)}}))
	ok(s.SaveSteamUnlocks(ctx, u, 2, "", []SteamUnlock{{"A", unlockDay.AddDate(-1, 0, 0)}, {"B", unlockDay.AddDate(-1, 0, 0)}, {"C", unlockDay}, {"D", time.Time{}}}))
	ok(s.SaveSteamUnlocks(ctx, u, 4, "", []SteamUnlock{{"X", unlockDay}, {"Y", unlockDay.AddDate(0, 1, 0)}}))
	ok(s.SaveSteamUnlocks(ctx, u, 5, "", []SteamUnlock{{"X", unlockDay}, {"Y", unlockDay}}))
	return s, sh, u
}

func addGame(t *testing.T, s *Store, u int64, title string, ids map[string]any) int64 {
	t.Helper()
	id, err := s.AddEntry(t.Context(), u, NewEntry{Type: "game", Title: title, ExternalIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addDone(t *testing.T, s *Store, u, entry int64, finished fuzzy.Date, completion string) int64 {
	t.Helper()
	id, err := s.AddPass(t.Context(), u, entry, PassInput{Status: "done", Finished: finished, Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEntryProgress(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	full := addGame(t, s, u, "Full", map[string]any{"steam": "1"})
	twice := addGame(t, s, u, "Two editions", map[string]any{"igdb": 700})
	none := addGame(t, s, u, "By hand", nil)
	for entry, want := range map[int64]SteamProgress{full: {1, 3, 3}, twice: {4, 2, 2}, none: {}} {
		if p, err := s.EntryProgress(ctx, u, entry); err != nil || p != want {
			t.Errorf("entry %d: %+v, %v; want %+v", entry, p, err, want)
		}
		if p, _ := s.EntryProgress(ctx, u+1, entry); p != (SteamProgress{}) {
			t.Errorf("another user sees %+v", p)
		}
	}
	// Neither complete: the one with more unlocked.
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{3, 3, 9}, {4, 1, 2}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.EntryProgress(ctx, u, twice); p != (SteamProgress{3, 3, 9}) {
		t.Errorf("two editions under way: %+v", p)
	}
}

func TestAchievementsOrder(t *testing.T) {
	t.Parallel()
	s, sh, u := steamed(t)
	ctx := t.Context()
	if _, err := sh.SaveSteamAchievements(ctx, 2, []SteamAchievement{
		{Key: "A", Name: "Old", Rarity: 80}, {Key: "B", Name: "Old, rarer", Rarity: 70}, {Key: "C", Name: "New", Rarity: 60, Hidden: true},
		{Key: "D", Name: "Undated", Rarity: 5}, {Key: "E", Name: "Locked, rare", Rarity: 6.3}, {Key: "F", Name: "Locked, common", Rarity: 20},
		{Key: "G", Name: "Secret", Rarity: 3, Hidden: true}, {Key: "H", Name: "Locked, unknown", Rarity: -1},
	}, unlockDay); err != nil {
		t.Fatal(err)
	}
	names := func(list []Achievement) []string {
		var out []string
		for _, a := range list {
			out = append(out, a.Name)
		}
		return out
	}
	list, n, err := s.Achievements(ctx, u, 2, Window{})
	want := []string{"New", "Old, rarer", "Old", "Undated", "Locked, common", "Locked, rare", "Locked, unknown"}
	if err != nil || n != (AchievementCounts{4, 3, 1}) || !slices.Equal(names(list), want) {
		t.Errorf("%v, %+v, %v", names(list), n, err)
	}
	if list, _, _ = s.Achievements(ctx, u, 2, Window{Offset: 3, Limit: 2}); !slices.Equal(names(list), want[3:5]) {
		t.Errorf("window %v", names(list))
	}
	if hidden, err := s.HiddenAchievements(ctx, u, 2); err != nil || !slices.Equal(names(hidden), []string{"Secret"}) {
		t.Errorf("hidden %v, %v", names(hidden), err)
	}
	if first, err := s.FirstUnlock(ctx, u, 1); err != nil || !first.Equal(unlockDay) {
		t.Errorf("first unlock %v, %v", first, err)
	}
	for _, app := range []int64{2, 3} { // one undated; none read
		if first, err := s.FirstUnlock(ctx, u, app); err != nil || !first.IsZero() {
			t.Errorf("app %d first unlock %v, %v", app, first, err)
		}
	}
}

func TestRare(t *testing.T) {
	t.Parallel()
	for rarity, want := range map[float64]string{-1: "", 0: "rarest", 0.9: "rarest", 1: "rare", 9.9: "rare", 10: "", 99: ""} {
		if got := (Achievement{SteamAchievement: SteamAchievement{Rarity: rarity}}).Rare(); got != want {
			t.Errorf("%v%%: %q, want %q", rarity, got, want)
		}
	}
}

func TestMedals(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	full := addGame(t, s, u, "Full", map[string]any{"steam": "1"})
	part := addGame(t, s, u, "Part", map[string]any{"steam": "2"})
	hand := addGame(t, s, u, "By hand", nil)
	addDone(t, s, u, hand, "2024-05", "100%")
	beaten := addGame(t, s, u, "Beaten", nil)
	addDone(t, s, u, beaten, "2024-06", "beaten")
	book, err := s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Book", ExternalIDs: map[string]any{"steam": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.Library(ctx, u, Filter{Sort: "title"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if want := r.EntryID == full || r.EntryID == hand; r.Medal != want {
			t.Errorf("%s: medal %t", r.Title, r.Medal)
		}
	}
	rows, err = s.Library(ctx, u, Filter{Completion: "100%", Sort: "title"})
	if err != nil || len(rows) != 2 || rows[0].EntryID != hand || rows[1].EntryID != full {
		t.Errorf("filtered %+v, %v", rows, err)
	}
	if rows, _ = s.Library(ctx, u, Filter{Completion: "beaten"}); len(rows) != 1 || rows[0].EntryID != beaten {
		t.Errorf("beaten %+v", rows)
	}
	// No completion leaves out what Steam alone says is at 100%.
	addDone(t, s, u, full, "2026-03", "")
	addDone(t, s, u, part, "2026-03", "")
	if rows, _ = s.Library(ctx, u, Filter{Completion: None}); len(rows) != 1 || rows[0].EntryID != part {
		t.Errorf("no completion %+v", rows)
	}
	m, err := s.Medals(ctx, u)
	if err != nil || !reflect.DeepEqual(m, Medals{Entries: map[int64]bool{full: true, hand: true}, IGDB: map[int64]bool{700: true, 900: true}}) {
		t.Errorf("medals %+v, %v (part %d, book %d)", m, err, part, book)
	}
	if err := s.TrashEntry(ctx, u, full); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Medals(ctx, u); m.Entries[full] {
		t.Error("a deleted entry has a medal")
	}
}

func TestAchievementStats(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	full := addGame(t, s, u, "Full", map[string]any{"steam": "1"})
	part := addGame(t, s, u, "Part", map[string]any{"steam": "2"})
	twice := addGame(t, s, u, "Two editions", map[string]any{"igdb": 700})
	year := Period{time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	got, err := s.UnlocksByGame(ctx, u, Period{})
	if want := []GameUnlocks{{part, "Part", 4, 0, 0}, {full, "Full", 3, 1, 1}, {twice, "Two editions", 2, 0, 0}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("all time %+v, %v", got, err)
	}
	got, err = s.UnlocksByGame(ctx, u, year)
	if want := []GameUnlocks{{full, "Full", 3, 1, 1}, {twice, "Two editions", 2, 0, 0}, {part, "Part", 1, 0, 0}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("2026 %+v, %v", got, err)
	}
	// Up to the period's end, not through it.
	if got, _ = s.UnlocksByGame(ctx, u, Period{unlockDay, unlockDay.AddDate(0, 0, 1)}); len(got) != 3 || got[0].N != 1 {
		t.Errorf("a day %+v", got)
	}

	rare, err := s.RarestUnlocks(ctx, u, year, 2)
	if err != nil || len(rare) != 2 || rare[0].Name != "Rarest" || rare[0].EntryID != full || rare[0].Game != "Full" || rare[1].Name != "Rare" {
		t.Errorf("rarest %+v, %v", rare, err)
	}
	if rare, _ = s.RarestUnlocks(ctx, u, Period{}, 9); len(rare) != 6 {
		t.Errorf("%d with a known rarity, want 6", len(rare))
	}

	closest, err := s.ClosestToPerfect(ctx, u, 3)
	if err != nil || len(closest) != 1 || closest[0].EntryID != part || closest[0].Last != "Five" || closest[0].LastRarity != 6.3 {
		t.Errorf("closest %+v, %v", closest, err)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{2, 79, 100}}); err != nil {
		t.Fatal(err)
	}
	if closest, _ = s.ClosestToPerfect(ctx, u, 3); len(closest) != 0 {
		t.Errorf("79%% is close: %+v", closest)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{2, 80, 100}}); err != nil {
		t.Fatal(err)
	}
	if closest, _ = s.ClosestToPerfect(ctx, u, 3); len(closest) != 1 || closest[0].Last != "" {
		t.Errorf("80%%: %+v", closest)
	}
	addDone(t, s, u, part, "", "100%")
	if closest, _ = s.ClosestToPerfect(ctx, u, 3); len(closest) != 0 {
		t.Errorf("marked 100%%: %+v", closest)
	}
}

// The last one left isn't named when it's hidden.
func TestClosestHidden(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	addGame(t, s, u, "Part", map[string]any{"steam": "2"})
	if _, err := s.DB.ExecContext(t.Context(), `UPDATE steam_achievements SET hidden = 1 WHERE key = 'E'`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ClosestToPerfect(t.Context(), u, 3); err != nil || len(got) != 1 || got[0].Last != "" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestPerfectGames(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	full := addGame(t, s, u, "Full", map[string]any{"steam": "1"})
	addGame(t, s, u, "Part", map[string]any{"steam": "2"})
	twice := addGame(t, s, u, "Two editions", map[string]any{"igdb": 700})
	hand := addGame(t, s, u, "By hand", nil)
	addDone(t, s, u, hand, "2025", "100%")
	addDone(t, s, u, hand, "2024-05", "100%")
	addDone(t, s, u, hand, "2023", "beaten")
	east := time.FixedZone("", 5*3600)
	got, err := s.PerfectGames(ctx, u, east)
	want := []PerfectGame{{EntryID: hand, Title: "By hand", Day: "2024-05"},
		{EntryID: twice, Title: "Two editions", Achievements: 2, Day: "2026-04-11"}, {EntryID: full, Title: "Full", Achievements: 3, Day: "2026-03-13"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	day := func(entry int64) fuzzy.Date {
		t.Helper()
		got, err := s.PerfectGames(ctx, u, east)
		i := slices.IndexFunc(got, func(g PerfectGame) bool { return g.EntryID == entry })
		if err != nil || i < 0 {
			t.Fatalf("%+v, %v", got, err)
		}
		return got[i].Day
	}
	// Any of them without a date may be the last.
	for name, unlocks := range map[string][]SteamUnlock{
		"undated":  {{"A", unlockDay}, {"B", unlockDay}, {"C", time.Time{}}},
		"not read": {{"A", unlockDay}, {"B", unlockDay}},
	} {
		check(t, s.SaveSteamUnlocks(ctx, u, 1, "", unlocks))
		if got := day(full); got != "" {
			t.Errorf("one %s: %q", name, got)
		}
	}
	// Marked, its finish says when.
	addDone(t, s, u, full, "2026-02-01", "100%")
	got, _ = s.PerfectGames(ctx, u, east)
	if i := slices.IndexFunc(got, func(g PerfectGame) bool { return g.EntryID == full }); got[i].Day != "2026-02-01" {
		t.Errorf("marked %+v", got[i])
	}
}

// A game added by hand and again from the catalog has its achievements
// once, in the first.
func TestSteamAppTwice(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	first := addGame(t, s, u, "By hand", map[string]any{"steam": "1"})
	second := addGame(t, s, u, "From the catalog", map[string]any{"steam": "1", "igdb": 55})
	// Neither of these names the app, only its IGDB game.
	third := addGame(t, s, u, "By hand, from IGDB", map[string]any{"igdb": 55})
	fourth := addGame(t, s, u, "Again", map[string]any{"igdb": 55})
	check(t, s.SetSteamMatches(ctx, u, []int64{1}, map[int64]SteamMatch{1: {Game: 55}}, time.Now()))
	owner := func(want int64) {
		t.Helper()
		got, err := s.UnlocksByGame(ctx, u, Period{})
		if err != nil || len(got) != 1 || got[0].EntryID != want || got[0].N != 3 {
			t.Errorf("%+v, %v, want entry %d's", got, err, want)
		}
	}
	owner(first)
	check(t, s.TrashEntry(ctx, u, first))
	owner(second)
	check(t, s.TrashEntry(ctx, u, second))
	owner(third)
	check(t, s.TrashEntry(ctx, u, third))
	owner(fourth)
}

func TestUnmarkedGames(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	full := addGame(t, s, u, "Full", map[string]any{"steam": "1"})
	open := func() []UnmarkedGame {
		t.Helper()
		list, _, err := s.UnmarkedGames(ctx, u, false, Window{})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if got := open(); len(got) != 0 {
		t.Errorf("never logged: %+v", got)
	}
	playing, err := s.AddPass(ctx, u, full, PassInput{Status: "in_progress", Started: "2025-12"})
	if err != nil {
		t.Fatal(err)
	}
	if got := open(); len(got) != 1 || got[0].Finished != 0 || got[0].Status != "in_progress" {
		t.Errorf("under way: %+v", got)
	}
	if err := s.TrashPass(ctx, u, playing); err != nil {
		t.Fatal(err)
	}
	addDone(t, s, u, full, "2026-01", "beaten")
	pass := addDone(t, s, u, full, "2026-03", "")
	if got := open(); len(got) != 1 || got[0].ID != full || got[0].Work.Title != "Full" || got[0].Achievements != 3 || got[0].Finished != 2 || got[0].LastFinished != "2026-03" {
		t.Fatalf("open %+v", got)
	}
	about, err := s.DismissHealth(ctx, u, "2026-04-01", HealthUnmarked, full, 0)
	if err != nil || !slices.Equal(about, []string{"Full"}) {
		t.Fatalf("dismissed %v, %v", about, err)
	}
	gone, n, err := s.UnmarkedGames(ctx, u, true, Window{})
	if err != nil || n != (HealthCount{0, 1}) || len(gone) != 1 {
		t.Errorf("dismissed %+v, %+v, %v", gone, n, err)
	}
	if m, _ := s.Medals(ctx, u); !m.Entries[full] {
		t.Error("dismissing took the medal")
	}
	// More achievements: a problem again only once they're unlocked too.
	for _, p := range []struct {
		SteamProgress
		open int
	}{{SteamProgress{1, 3, 5}, 0}, {SteamProgress{1, 5, 5}, 1}, {SteamProgress{1, 3, 3}, 0}} {
		if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{p.SteamProgress}); err != nil {
			t.Fatal(err)
		}
		if got := open(); len(got) != p.open {
			t.Errorf("at %+v: %d open, want %d", p.SteamProgress, len(got), p.open)
		}
	}
	if _, err := s.RestoreHealth(ctx, u, "2026-04-01", HealthUnmarked, full, 0); err != nil || len(open()) != 1 {
		t.Errorf("shown again: %v, %d open", err, len(open()))
	}
	// Marked 100%: nothing to say, or to dismiss.
	if err := s.UpdatePass(ctx, u, pass, PassInput{Status: "done", Finished: "2026-03", Completion: "100%"}); err != nil {
		t.Fatal(err)
	}
	if got := open(); len(got) != 0 {
		t.Errorf("marked: %+v", got)
	}
	if _, err := s.DismissHealth(ctx, u, "2026-04-01", HealthUnmarked, full, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismissing nothing: %v", err)
	}
}

func TestSteamIcons(t *testing.T) {
	t.Parallel()
	s, sh, u := steamed(t)
	ctx := t.Context()
	todo, err := sh.SteamIconsToFetch(ctx, 1, 2)
	if err != nil || !slices.Equal(todo, []string{"a.jpg", "b.jpg"}) {
		t.Fatalf("to fetch %v, %v", todo, err)
	}
	for icon, file := range map[string]string{"a.jpg": "fa.jpg", "b.jpg": ""} {
		if err := sh.SetSteamIcon(ctx, 1, icon, file); err != nil {
			t.Fatal(err)
		}
	}
	if err := sh.SetSteamIcon(ctx, 1, "a.jpg", "again.jpg"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an icon already had: %v", err)
	}
	if todo, _ = sh.SteamIconsToFetch(ctx, 1, 9); !slices.Equal(todo, []string{"c.jpg"}) {
		t.Errorf("left %v", todo)
	}
	for file, want := range map[string]bool{"fa.jpg": true, "other.jpg": false, "": false} {
		if ok, err := s.CoverVisible(ctx, u, file); err != nil || ok != want {
			t.Errorf("%q visible %t, %v", file, ok, err)
		}
	}
	if ok, _ := s.CoverVisible(ctx, u+1, "fa.jpg"); ok {
		t.Error("someone without the game sees its icon")
	}
	unused, err := sh.SaveSteamAchievements(ctx, 1, []SteamAchievement{{Key: "A", Name: "A", Icon: "new.jpg", Rarity: 101}, {Key: "Z", Name: "Z", Rarity: 100}, {Key: "0", Name: "0"}}, unlockDay)
	if err != nil || !slices.Equal(unused, []string{"fa.jpg"}) {
		t.Errorf("unused %v, %v", unused, err)
	}
	list, err := sh.SteamAchievements(ctx, 1)
	if err != nil || len(list) != 3 || list[0].Rarity != -1 || list[1].Rarity != 100 || list[2].Rarity != 0 {
		t.Errorf("described %+v, %v", list, err)
	}
}

func TestSteamAppsToDescribe(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	for _, app := range []string{"1", "2", "4"} {
		addGame(t, s, u, app, map[string]any{"steam": app})
	}
	ask := func(stale, changed time.Time) []int64 {
		t.Helper()
		got, err := s.SteamAppsToDescribe(ctx, u, 0, stale, changed)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before, after := unlockDay.Add(-time.Hour), unlockDay.Add(time.Hour)
	if got := ask(before, before); !slices.Equal(got, []int64{4}) {
		t.Errorf("never read: %v", got)
	}
	if got := ask(after, before); !slices.Equal(got, []int64{1, 2, 4}) {
		t.Errorf("a month on: %v", got)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{1, 3, 4}}); err != nil {
		t.Fatal(err)
	}
	if got := ask(before, before); !slices.Equal(got, []int64{4}) {
		t.Errorf("one more, just read: %v", got)
	}
	if got := ask(before, after); !slices.Equal(got, []int64{1, 4}) {
		t.Errorf("one more, a week on: %v", got)
	}
}

func TestComplete(t *testing.T) {
	t.Parallel()
	for p, want := range map[SteamProgress]bool{{Unlocked: 3, Total: 3}: true, {Unlocked: 4, Total: 3}: true, {Unlocked: 2, Total: 3}: false, {}: false} {
		if p.Complete() != want {
			t.Errorf("%+v: complete %t", p, !want)
		}
	}
}

// Another account starts with nothing unlocked, and what was read for the
// one before isn't saved.
func TestSteamAccountChange(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	const old, now = "76561190000000001", "76561190000000002"
	entry := addGame(t, s, u, "Game", map[string]any{"steam": 1})
	set := func(id string) {
		t.Helper()
		if err := s.SetSteamID(ctx, u, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetSteamID(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	if p, err := s.EntryProgress(ctx, u, entry); err != nil || !p.Complete() {
		t.Errorf("clearing the ID: %+v, %v", p, err)
	}
	set(old)
	if err := s.SaveSteamProgress(ctx, u, old, []SteamProgress{{1, 1, 3}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSteamUnlocks(ctx, u, 1, old, []SteamUnlock{{"A", unlockDay}}); err != nil {
		t.Fatal(err)
	}
	set(old)
	if first, err := s.FirstUnlock(ctx, u, 1); err != nil || !first.Equal(unlockDay) {
		t.Errorf("the same ID again: %v, %v", first, err)
	}
	set(now)
	for name, err := range map[string]error{
		"progress": s.SaveSteamProgress(ctx, u, old, []SteamProgress{{1, 1, 3}}),
		"unlocks":  s.SaveSteamUnlocks(ctx, u, 1, old, []SteamUnlock{{"A", unlockDay}}),
		"undated":  s.AddSteamUnlocks(ctx, u, 1, old, []SteamUnlock{{Key: "A"}}, unlockDay),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("the old account's %s: %v", name, err)
		}
	}
	var unlocks int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM steam_unlocks WHERE user_id = ?`, u).Scan(&unlocks); err != nil || unlocks != 0 {
		t.Errorf("%d unlocks left, %v", unlocks, err)
	}
	if p, err := s.EntryProgress(ctx, u, entry); err != nil || p != (SteamProgress{}) {
		t.Errorf("progress left: %+v, %v", p, err)
	}
}

// A count of none clears a game's unlocks, which are read again once the
// count is back; one of 0 achievements is no answer.
func TestSteamProgressNone(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	before, err := s.SteamGame(ctx, u, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{1, 0, 3}, {2, 0, 0}, {4, 1, 2}}); err != nil {
		t.Fatal(err)
	}
	for app, want := range map[int64]int{1: 0, 2: 4, 4: 2} {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM steam_unlocks WHERE app_id = ?`, app).Scan(&n); err != nil || n != want {
			t.Errorf("app %d has %d unlocks, want %d (%v)", app, n, want, err)
		}
	}
	if g, err := s.SteamGame(ctx, u, 2); err != nil || g.Progress != before.Progress || g.Progress.Total == 0 {
		t.Errorf("a game with no answer: %+v, want %+v (%v)", g.Progress, before.Progress, err)
	}
	if g, err := s.SteamGame(ctx, u, 4); err != nil || g.Progress.Unlocked != 1 {
		t.Errorf("a game after it: %+v, %v", g.Progress, err)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{1, 3, 3}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SteamUnlocksToFetch(ctx, u, 0, unlockDay); err != nil || !slices.Contains(got, 1) {
		t.Errorf("to fetch %v, %v", got, err)
	}
}

// A game Steam gave no dates for is asked about again later, or as soon
// as more is unlocked.
func TestSteamUnlocksUndated(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	third := addGame(t, s, u, "Third", map[string]any{"steam": 3})
	fetch := func(entry int64, undated time.Time) []int64 {
		t.Helper()
		got, err := s.SteamUnlocksToFetch(ctx, u, entry, undated)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	later := unlockDay.Add(time.Second)
	if err := s.AddSteamUnlocks(ctx, u, 3, "", []SteamUnlock{{Key: "A"}}, unlockDay); err != nil {
		t.Fatal(err)
	}
	var keys int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM steam_unlocks WHERE app_id = 3`).Scan(&keys); err != nil || keys != 1 {
		t.Errorf("%d unlocks, %v", keys, err)
	}
	if got := fetch(0, unlockDay); len(got) != 0 {
		t.Errorf("at once: %v", got)
	}
	if got := fetch(0, later); !slices.Equal(got, []int64{3}) {
		t.Errorf("later: %v", got)
	}
	if got := fetch(third, later); !slices.Equal(got, []int64{3}) {
		t.Errorf("for its entry: %v", got)
	}
	if got := fetch(third+1, later); len(got) != 0 {
		t.Errorf("for another entry: %v", got)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{3, 2, 5}}); err != nil {
		t.Fatal(err)
	}
	if got := fetch(0, unlockDay); !slices.Equal(got, []int64{3}) {
		t.Errorf("with one more: %v", got)
	}
	if err := s.SaveSteamUnlocks(ctx, u, 3, "", []SteamUnlock{{"A", unlockDay}, {"B", unlockDay}}); err != nil {
		t.Fatal(err)
	}
	if got := fetch(0, later); len(got) != 0 {
		t.Errorf("once dated: %v", got)
	}
}

// A game entered twice, once by its Steam app and once by IGDB's game,
// has its achievements on the first alone.
func TestSteamAppCountsOnce(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	byApp := addGame(t, s, u, "By app", map[string]any{"steam": 5})
	byIGDB := addGame(t, s, u, "By IGDB", map[string]any{"igdb": 900})
	games, err := s.UnlocksByGame(ctx, u, Period{})
	if err != nil || len(games) != 1 || games[0].EntryID != byApp {
		t.Errorf("games %+v, %v", games, err)
	}
	if err := s.TrashEntry(ctx, u, byApp); err != nil {
		t.Fatal(err)
	}
	if games, err = s.UnlocksByGame(ctx, u, Period{}); err != nil || len(games) != 1 || games[0].EntryID != byIGDB {
		t.Errorf("with the first deleted: %+v, %v", games, err)
	}
}

// Quick rating's card and Stats' stalled games have the medal too.
func TestMedalOnCards(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	ctx := t.Context()
	for app, want := range map[int64]bool{1: true, 2: false} {
		e := addGame(t, s, u, "Game", map[string]any{"steam": app})
		done := addDone(t, s, u, e, "2020-05-01", "")
		if c, err := s.RateCard(ctx, u, "p", done); err != nil || c.Medal != want {
			t.Errorf("app %d's card %+v, %v", app, c, err)
		}
		if q, err := s.RateQueue(ctx, u, RateFilter{}); err != nil || q.Card == nil || q.Card.EntryID == e && q.Card.Medal != want {
			t.Errorf("app %d's queue %+v, %v", app, q, err)
		}
		if _, err := s.AddPass(ctx, u, e, PassInput{Status: "paused", Started: "2021-05-01"}); err != nil {
			t.Fatal(err)
		}
		list, err := s.Stalled(ctx, u, stalledNow.AddDate(5, 0, 0))
		i := slices.IndexFunc(list, func(x StalledPass) bool { return x.EntryID == e })
		if err != nil || i < 0 || list[i].Medal != want {
			t.Errorf("app %d stalled %+v, %v", app, list, err)
		}
	}
}

// Without the planner's statistics, as on a new server, each entry still
// looks its games up by index.
func TestSteamProgressIndexed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	plan, err := queryList(t.Context(), s.DB, func(r scanner) (string, error) {
		var id, parent, x int
		var detail string
		return detail, r.Scan(&id, &parent, &x, &detail)
	}, `EXPLAIN QUERY PLAN SELECT * FROM v_steam_progress WHERE user_id = 1 AND entry_id = 1`)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, "\n")
	for _, want := range []string{"user_id=? AND app_id=?", "steam_games_igdb", "works_steam"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %s in\n%s", want, all)
		}
	}
	if strings.Contains(all, "SCAN g") || strings.Contains(all, "SCAN e") {
		t.Errorf("a scan in\n%s", all)
	}
}

func TestUnloggedGames(t *testing.T) {
	t.Parallel()
	s, _, u := steamed(t)
	other := user(t, s, "robin@example.com")
	ctx := t.Context()
	owned := []SteamOwned{{AppID: 6, Name: "Never played"}, {AppID: 7, Name: "Only a date", LastPlayed: unlockDay}, {AppID: 8, Name: "Only an achievement"}}
	if err := s.SaveSteamGames(ctx, u, owned, unlockDay); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{8, 1, 4}}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for title, ext := range map[string]map[string]any{"Dated": {"steam": 7}, "Editions": {"igdb": 700}, "Never": {"steam": 6},
		"Some": {"steam": 2}, "Unlocked": {"steam": 8}, "Elsewhere": nil} {
		ids[title] = addGame(t, s, u, title, ext)
	}
	list := func(user int64, dismissed bool) (string, HealthCount, []UnloggedGame) {
		t.Helper()
		got, n, err := s.UnloggedGames(ctx, user, dismissed, Window{})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, g := range got {
			names = append(names, g.Work.Title)
		}
		return strings.Join(names, ","), n, got
	}
	names, n, got := list(u, false)
	if names != "Dated,Editions,Some,Unlocked" || n != (HealthCount{Open: 4}) {
		t.Fatalf("open %s, %+v", names, n)
	}
	if g := got[1]; g.Minutes != 120 || !g.LastPlayed.Equal(unlockDay) || !g.Progress.Complete() {
		t.Errorf("two editions %+v", g)
	}
	if names, _, _ := list(other, false); names != "" {
		t.Errorf("another user's %s", names)
	}
	// Any playthrough will do, but one in the Trash.
	pass, err := s.AddPass(ctx, u, ids["Dated"], PassInput{Status: "dropped"})
	if err != nil {
		t.Fatal(err)
	}
	if names, _, _ := list(u, false); names != "Editions,Some,Unlocked" {
		t.Errorf("with one given up %s", names)
	}
	if err := s.TrashPass(ctx, u, pass); err != nil {
		t.Fatal(err)
	}
	if names, _, _ := list(u, false); names != "Dated,Editions,Some,Unlocked" {
		t.Errorf("with it in the Trash %s", names)
	}
	// Dismissed, it's back only once it's at 100%.
	about, err := s.DismissHealth(ctx, u, "2026-04-01", HealthUnlogged, ids["Some"], 0)
	if err != nil || !slices.Equal(about, []string{"Some"}) {
		t.Fatalf("dismissed %v, %v", about, err)
	}
	for _, p := range []struct {
		unlocked int
		gone     string
	}{{4, "Some"}, {5, ""}} {
		if err := s.SaveSteamProgress(ctx, u, "", []SteamProgress{{2, p.unlocked, 5}}); err != nil {
			t.Fatal(err)
		}
		if names, _, _ := list(u, true); names != p.gone {
			t.Errorf("with %d of 5, dismissed %q", p.unlocked, names)
		}
	}
	for _, id := range []int64{ids["Never"], ids["Elsewhere"]} {
		if _, err := s.DismissHealth(ctx, u, "2026-04-01", HealthUnlogged, id, 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("dismissing what isn't a problem: %v", err)
		}
	}
}
