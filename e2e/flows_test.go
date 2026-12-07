package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// Selectors shared by the flows.
const (
	addForm  = `form[method=post][action="/add"]`
	saveForm = `main [data-hook=save]` // the one save button of a form page
)

// entryLink is a link to entry id itself (a row's or tile's title).
func entryLink(id string) string { return `a[href="/entries/` + id + `"]` }

// row is a library-style row linking to entry id.
func row(id string) string { return `li:has(` + entryLink(id) + `)` }

// addByHand adds a work through the add page's by-hand form and taps the
// "then" button (start, done, backlog or none). release is a year or "".
func (s *session) addByHand(typ, title, then, release string) {
	s.t.Helper()
	s.open("/add")
	// The type is picked at the top; the by-hand form waits behind its
	// summary, and asks for the type again only without JavaScript.
	s.tap(`.type-strip label:has(input[value=` + typ + `]) span`)
	s.tap(`details:has(> ` + addForm + `) > summary`)
	if s.count(addForm+` [data-type-hand]:not([hidden])`) == 1 {
		s.tap(addForm + ` label:has(input[value=` + typ + `]) span`)
	}
	s.typeIn(addForm+` input[name=title]`, title)
	if release != "" {
		s.typeIn(addForm+` input[name=release_y]`, release)
	}
	s.tapToLoad(addForm + ` button[name=then][value=` + then + `]`)
}

// scoreChip is the log sheet's score n.
func scoreChip(n int) string {
	return fmt.Sprintf(`label:has(input[name=score][value="%d"]) span`, n)
}

func TestHomeAndTabs(t *testing.T) {
	s := start(t)
	s.open("/")
	if n := s.count("main h2"); n < 2 {
		t.Errorf("home has %d section headings, want at least 2", n)
	}
	s.wantContains("main", "Nothing in progress")

	// app.js reports the device's zone and the service worker takes over.
	if v, ok := s.cookie("tz"); !ok || v != "UTC" {
		t.Errorf("tz cookie = %q (set: %v), want UTC", v, ok)
	}
	active := step(s, "service worker", chromedp.Evaluate[bool](
		`navigator.serviceWorker.ready.then(r => !!r.active)`, chromedp.EvalAwaitPromise))
	if !active {
		t.Error("service worker isn't active")
	}

	// Every tab and menu page renders, through the service worker.
	for _, tab := range []string{"/library", "/add", "/backlog", "/stats", "/"} {
		s.tapToLoad(`nav.tabs a[href="` + tab + `"]`)
		if got := s.attr(`nav.tabs a[href="`+tab+`"]`, "aria-current"); got != "page" {
			t.Errorf("tab %s: aria-current = %q", tab, got)
		}
	}
	if !step(s, "service worker control", chromedp.Evaluate[bool](`navigator.serviceWorker.controller !== null`)) {
		t.Error("the service worker doesn't control the page")
	}
	for _, p := range []string{"/people", "/trash", "/settings"} {
		s.tap(`[data-hook=more] > summary`)
		s.tapToLoad(`[data-hook=more] a[href="` + p + `"]`)
		if got := s.path(); got != p {
			t.Errorf("menu link %s went to %s", p, got)
		}
	}
	if p := s.takeProblems(); len(p) > 0 {
		t.Fatalf("browser problems on plain pages: %v", p)
	}

	// The watcher does catch a CSP violation: an inline script is refused.
	step(s, "inject inline script", chromedp.Evaluate[bool](
		`document.head.appendChild(Object.assign(document.createElement("script"), {textContent: "1"})), true`))
	s.eventually("the CSP violation to be reported", func(context.Context) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.ContainsFunc(s.problems, func(p string) bool { return strings.Contains(p, "Content Security Policy") })
	})
	s.takeProblems()
}

func TestAddByHandAndLogFinished(t *testing.T) {
	s := start(t)
	const title = "The Paper Lantern"
	s.addByHand("movie", title, "done", "2019")
	if p := s.path(); !strings.HasSuffix(p, "/log?status=done") {
		t.Fatalf("after adding: %s, want the log sheet", p)
	}
	if got := s.value(`input[name=status]:checked`); got != "done" {
		t.Errorf("log sheet status = %q, want done", got)
	}
	s.setDate("main", "finished", "2024", "3", "")
	s.tap(scoreChip(8))
	s.tapToLoad(saveForm)

	id := s.entryID()
	s.wantText("header.item h1", title)
	s.wantText("header.item .score", "8")
	s.wantContains("header.item .meta", "Movie · 2019")
	s.wantText("article.pass .dates", "Watched Mar 2024")

	s.tapToLoad(`nav.tabs a[href="/library"]`)
	s.wantText(row(id)+" .score", "8")
	s.wantContains(row(id)+" .meta", "Done")

	s.open("/library?year_from=2024&year_to=2024&sort=type")
	s.wantText(`h2.group`, "Movies · 1")
	s.wantText(row(id)+" .score", "8")
	s.open("/library?year_from=2023&year_to=2023")
	if s.count(row(id)) != 0 {
		t.Error("the movie shows in 2023 too")
	}
}

// The done sheet shows who it's with: a score keeps them, and taking
// one off takes them off the pass.
func TestDoneSheetCompanions(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Saltwater Static", "start", "")
	s.typeIn(`input[name=companions]`, "Alex\r")
	s.tapToLoad(saveForm)
	const chip = `.sheet .person-chip`
	first := `article.pass:first-of-type`

	s.tap(topDone)
	s.wantText(chip, "Alex")
	s.tapToLoad(`.sheet button[name=score][value="8"]`)
	s.wantContains(`[data-toast]`, "with Alex · 8")
	s.wantText(first+` .people`, "With Alex")

	s.tapToLoad(startLink)
	s.typeIn(`input[name=companions]`, "Alex\r")
	s.tapToLoad(saveForm)
	s.tap(topDone)
	s.wantText(chip, "Alex")
	s.tap(chip + ` button.x`)
	s.tapToLoad(`.sheet button[name=score][value="7"]`)
	if n := s.count(first + ` .people`); n != 0 {
		t.Errorf("the companion taken off on the done sheet is still on the pass")
	}
}

func TestHomeQuickDone(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Saltwater Static", "start", "")
	if got := s.value(`input[type=hidden][name=status]`); got != "in_progress" {
		t.Errorf("start sheet status = %q, want in_progress", got)
	}
	s.tapToLoad(saveForm)
	id := s.entryID()

	// Home: a tap shows the cover's title and its done button, which
	// opens the done sheet over home; a score saves it.
	s.open("/")
	tile := `li.tile:has(` + entryLink(id) + `)`
	before := s.taps
	s.tap(tile + ` ` + entryLink(id))
	s.tap(tile + ` a[href*="/finish"]`)
	s.tapToLoad(`.sheet button[name=score][value="9"]`)
	if taps := s.taps - before; taps > 3 {
		t.Errorf("marking done with a score took %d taps, want at most 3", taps)
	}
	if p := s.path(); p != "/" {
		t.Errorf("after the score: %s, want back home", p)
	}
	if s.count(tile) != 0 {
		t.Error("still in progress on home")
	}
	s.wantText(`ul.covers a[href="/entries/`+id+`"] .corner`, "9")

	// The toast's Undo puts it back in progress.
	s.tapToLoad(`[data-toast] form[action="/entries/` + id + `/undo"] button`)
	if s.count(tile) != 1 {
		t.Error("Undo didn't put it back in progress")
	}
	if s.count(`[data-toast]`) != 0 {
		t.Error("the toast came back after Undo")
	}
}

func TestPauseThenFinish(t *testing.T) {
	s := start(t)
	s.addByHand("book", "The Copper Atlas", "start", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	here := "/entries/" + id

	s.open(here)
	s.tapToLoad(`form[action$="/status"]:has(input[name=status][value=paused]) button`)
	s.open("/")
	if s.count(`li.tile:has(a[href="`+here+`"])`) != 0 {
		t.Error("a paused book is still in progress on home")
	}

	// The item page finishes it and comes back.
	s.open(here)
	s.wantText("header.item .tags-row .status", "Paused")
	// The top actions act on the current pass: resume it, or finish it.
	if s.count(`form[action$="/status"]:has(input[name=status][value=in_progress]) button`) != 1 {
		t.Error("a paused item offers no resume")
	}
	if n := s.count(`a[href$="/start"]`); n != 0 {
		t.Errorf("a paused item offers starting another pass (%d)", n)
	}
	s.tap(topDone)
	s.tapToLoad(`.sheet button[name=score][value="6"]`)
	if p := s.path(); p != here {
		t.Errorf("after finishing: %s, want %s", p, here)
	}
	s.wantText("header.item .tags-row .status", "Done")
	s.wantText("article.pass .score", "6")
}

func TestBacklogOrder(t *testing.T) {
	s := start(t)
	names := map[string]string{} // entry ID → title
	var ids []string
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit"} {
		s.addByHand("game", title, "backlog", "")
		id := s.entryID()
		s.wantContains("header.item .tags-row", "Backlog")
		names[id] = title
		ids = append(ids, id)
	}
	a, b, c := ids[0], ids[1], ids[2]
	order := func(want ...string) {
		t.Helper()
		var titles []string
		for _, id := range want {
			titles = append(titles, names[id])
		}
		if got := s.texts(`ol[data-reorder] li.row a.title`); !slices.Equal(got, titles) {
			t.Errorf("backlog on %s: %q, want %q", s.path(), got, titles)
		}
	}
	move := func(id, how string) {
		t.Helper()
		s.tap(`ol[data-reorder] ` + row(id) + ` [data-hook=row-menu] > summary`)
		s.tapToLoad(`ol[data-reorder] ` + row(id) + ` button[value=` + how + `]`)
		if p := s.path(); p != "/backlog?type=game" {
			t.Errorf("after moving: %s", p)
		}
	}

	s.open("/backlog?type=game")
	order(a, b, c)
	if s.count(row(a)+` button[value=top][disabled]`) != 1 {
		t.Error("the first item's top button isn't disabled")
	}
	move(c, "top")
	order(c, a, b)
	move(b, "up")
	order(c, b, a)
	move(c, "down")
	order(b, c, a)
	// The toast's Undo puts the last move back, on the same page.
	s.tapToLoad(`[data-toast] form[action="/entries/` + c + `/undo"] button`)
	if p := s.path(); p != "/backlog?type=game" {
		t.Errorf("after Undo: %s", p)
	}
	order(c, b, a)
	move(c, "down")
	order(b, c, a)

	// It persists: a fresh load, the all-types backlog and home's "up next".
	s.open("/backlog?type=game")
	order(b, c, a)
	s.tapToLoad(`nav.strip a[href="/backlog"]`)
	order(b, c, a)
	s.open("/")
	if got, want := s.texts(`main section:nth-of-type(2) li.row a.title`), []string{names[b], names[c], names[a]}; !slices.Equal(got, want) {
		t.Errorf("home's up next: %q, want %q", got, want)
	}
}

// dragRow drags a row of a reorderable list (the backlog, a year ranking)
// by its handle with a finger and drops it at frac (0 top, 1 bottom) of
// row onto's height.
func (s *session) dragRow(id, onto string, frac float64) {
	s.t.Helper()
	s.settle() // rows still gliding from the last drop aren't where they'll be
	handle := `ol[data-reorder] ` + row(id) + ` .handle`
	step(s, "wait for "+handle, chromedp.WaitVisible(chromedp.CSS(handle)))
	args, _ := json.Marshal([]any{handle, `ol[data-reorder] ` + row(onto), frac})
	at := step(s, "measure the drag", chromedp.Evaluate[[]float64](`(([h, onto, frac]) => {
		document.querySelector("ol[data-reorder]").scrollIntoView({block: "center"});
		const a = document.querySelector(h).getBoundingClientRect();
		const b = document.querySelector(onto).getBoundingClientRect();
		return [a.x + a.width / 2, a.y + a.height / 2, b.y + b.height * frac];
	})(`+string(args)+`)`))
	touch := func(typ input.DispatchTouchEventType, x, y float64) chromedp.Action[chromedp.Void] {
		return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			var points []*input.TouchPoint
			if typ != input.DispatchTouchEventTypeTouchEnd {
				points = []*input.TouchPoint{{X: x, Y: y}}
			}
			_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: typ, TouchPoints: points})
			return err
		})
	}
	x, y, to := at[0], at[1], at[2]
	s.taps++
	step(s, "drag "+id, chromedp.Steps(
		touch(input.DispatchTouchEventTypeTouchStart, x, y),
		touch(input.DispatchTouchEventTypeTouchMove, x, (y+to)/2),
		touch(input.DispatchTouchEventTypeTouchMove, x, to),
		touch(input.DispatchTouchEventTypeTouchEnd, 0, 0),
	))
}

func TestBacklogDrag(t *testing.T) {
	s := start(t)
	names := map[string]string{}
	var ids []string
	for _, title := range []string{"Fern Gully Run", "Brass Comet", "Low Tide Club"} {
		s.addByHand("game", title, "backlog", "")
		names[s.entryID()] = title
		ids = append(ids, s.entryID())
	}
	a, b, c := ids[0], ids[1], ids[2]
	order := func(want ...string) {
		t.Helper()
		var titles []string
		for _, id := range want {
			titles = append(titles, names[id])
		}
		if got := s.texts(`ol[data-reorder] li.row a.title`); !slices.Equal(got, titles) {
			t.Errorf("backlog: %q, want %q", got, titles)
		}
	}
	// app.js enables the first row's top and up buttons only once the
	// server has taken the move, so a new first row's disabled buttons
	// say the drop is saved.
	saved := func(first, was string) {
		t.Helper()
		step(s, "the move to be saved", chromedp.WaitReady(chromedp.CSS(row(first)+` button[value=up][disabled]`)))
		if s.count(row(was)+` button[value=top][disabled]`) != 0 {
			t.Errorf("the old first row's top button is still disabled")
		}
	}

	s.open("/backlog?type=game")
	if n := s.count(`ol[data-reorder] .handle`); n != 3 {
		t.Fatalf("%d drag handles, want 3", n)
	}
	s.dragRow(c, a, 0.25) // to the top
	order(c, a, b)
	saved(c, a)
	s.dragRow(c, b, 0.75) // to the bottom
	order(a, b, c)
	saved(a, c)
	s.dragRow(a, b, 0.75) // between two rows
	order(b, a, c)
	saved(b, a)

	s.open("/backlog?type=game")
	order(b, a, c)
}

func TestPeopleCompanionsAndAliases(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Harbor Lights", "done", "")
	s.typeIn(`input[name=companions]`, "Alex and Sam")
	s.tapToLoad(saveForm)
	first := s.entryID()
	s.wantText("article.pass .people", "With Alex Sam")

	s.tapToLoad(`#watches article a[href^="/people/"]`)
	s.wantText("header.top h1", "Alex")
	alex := s.path()
	s.wantText(`section:has(h2) `+row(first)+` a.title`, "Harbor Lights")

	// An alias, then a pass that names Alex only by it.
	s.tapToLoad(`a[href="` + alex + `?edit=1"]`)
	s.typeIn(`input[name=aliases]`, "Al")
	s.tapToLoad(`form[action="` + alex + `/edit"] [data-hook=save]`)
	s.wantContains("header.top p.meta", "Also Al")

	s.addByHand("movie", "Night Ferry", "done", "")
	s.typeIn(`input[name=companions]`, "Al")
	s.tapToLoad(saveForm)
	second := s.entryID()
	s.wantText("article.pass .people", "With Alex")
	if got := s.attr(`article.pass .people a`, "href"); got != alex {
		t.Errorf("alias went to %s, want %s", got, alex)
	}

	s.open(alex)
	for _, id := range []string{first, second} {
		if s.count(row(id)) != 1 {
			t.Errorf("entry %s missing from Alex's page", id)
		}
	}
	s.open("/people")
	if got := s.texts(`main li.row a.title`); !slices.Equal(got, []string{"Alex", "Sam"}) {
		t.Errorf("people: %q, want Alex and Sam (the alias isn't a person)", got)
	}
}

func TestEditDeleteRestore(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	id := s.entryID()
	here := "/entries/" + id
	s.tap(`[data-hook=item-menu] > summary`)
	if h := s.numbers(`[...document.querySelectorAll("[data-hook=item-menu] a")].map(a => a.getBoundingClientRect().height)`); len(h) == 0 || slices.Min(h) < 44 {
		s.t.Errorf("item menu links are %v px tall, want rows of at least 44", h)
	}
	s.tapToLoad(`[data-hook=item-menu] a[href="` + here + `/edit"]`)
	const renamed = "Glass Orchard (Extended)"
	s.set(`input[name=title]`, renamed)
	s.typeIn(`textarea[name=notes]`, "Watched the long cut with Sam.")
	s.tapToLoad(saveForm)
	s.wantText("header.item h1", renamed)
	s.wantText(".about .notes", "Watched the long cut with Sam.")

	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`a[href="` + here + `/delete"]`)
	s.wantContains("main form p", renamed)
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != "/library" {
		t.Errorf("after deleting: %s, want /library", p)
	}
	if s.count(row(id)) != 0 {
		t.Error("deleted entry still in the library")
	}

	s.open("/trash")
	item := `li.row:has(input[name=kind][value=entry]):has(input[name=id][value="` + id + `"])`
	s.wantText(item+" .title", renamed)
	s.tapToLoad(item + ` button`)
	s.open("/trash")
	if s.count(item) != 0 {
		t.Error("restored entry still in the trash")
	}
	s.open("/library")
	if s.count(row(id)) != 1 {
		t.Error("restored entry missing from the library")
	}
}

func TestFuzzyDates(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Lantern Season", "done", "1999")
	s.setDate("main", "started", "2020", "", "")
	s.setDate("main", "finished", "2021", "7", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	here := "/entries/" + id

	s.wantText("header.item .meta", "Movie · 1999")
	s.wantText("header.item .tags-row .status", "Done")
	s.wantText("article.pass .dates", "Watched 2020 – Jul 2021")

	// The edit form holds just the stored parts.
	s.tapToLoad(`article.pass a[href^="/passes/"][href$="/edit"]`)
	if got, want := s.date("main", "started"), [3]string{"2020", "", ""}; got != want {
		t.Errorf("started in the edit form: %q, want %q", got, want)
	}
	if got, want := s.date("main", "finished"), [3]string{"2021", "7", ""}; got != want {
		t.Errorf("finished in the edit form: %q, want %q", got, want)
	}

	// A day-precise date shows the day.
	s.open(here + "/log?status=done")
	s.setDate("main", "finished", "2022", "2", "5")
	s.tapToLoad(saveForm)
	if got := s.texts("article.pass .dates"); !slices.Contains(got, "Watched 5 Feb 2022") {
		t.Errorf("passes' dates: %q, want one finished 5 Feb 2022", got)
	}
}

func TestBoardGamePlays(t *testing.T) {
	s := start(t)
	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	id := s.entryID()
	s.wantContains("main", "No plays logged yet.")

	form := `form[action="/entries/` + id + `/plays"]`
	// toggle: player rows to tap; typed: anyone else; won: the Won
	// toggles to tap (won is the user's own).
	play := func(date, outcome string, toggle []string, typed string, won ...string) {
		t.Helper()
		s.tap(`details:has(` + form + `) summary`)
		s.set(form+` input[name=date]`, date)
		s.tap(form + ` label:has(input[value=` + outcome + `]) span`)
		for _, name := range toggle {
			s.tap(form + ` label:has(input[name=player][value="` + name + `"])`)
		}
		for _, w := range won {
			s.tap(form + ` label:has(input[name=` + w + `])`)
		}
		if typed != "" {
			s.typeIn(form+` input[name=players]`, typed)
		}
		s.tapToLoad(form + ` [data-hook=save]`)
	}
	play("2025-05-10", "competitive", nil, "Alex, Sam", "won")

	// Who played last time come back as rows, already in; Won is only
	// for competitive plays.
	shownWon := func() int {
		t.Helper()
		return len(s.numbers(`[...document.querySelectorAll('` + form + ` label.won')].filter(l => l.offsetParent).map(() => 1)`))
	}
	s.tap(`details:has(` + form + `) summary`)
	if got := s.count(form + ` input[name=player]:checked`); got != 2 {
		t.Errorf("%d player rows start included, want Alex and Sam", got)
	}
	s.tap(form + ` label:has(input[value=coop_loss]) span`)
	if n := shownWon(); n != 0 {
		t.Errorf("%d Won toggles shown for a co-op play", n)
	}
	s.tap(form + ` label:has(input[value=competitive]) span`)
	if n := shownWon(); n != 4 {
		t.Errorf("%d Won toggles shown for a competitive play, want 4 (me, two rows, someone else)", n)
	}
	s.open("/entries/" + id)
	play("2025-06-01", "coop_loss", []string{"Alex"}, "")

	won := `article.play:has(.pill.good)`
	s.wantContains(won+` .card-head`, "10 May 2025 · Competitive")
	s.wantText(won+` .person.winner`, "Me")
	if got := s.texts(won + ` .person:not(.winner)`); !slices.Equal(got, []string{"Alex", "Sam"}) {
		t.Errorf("the won play's other players: %q", got)
	}
	lost := `article.play:not(:has(.pill.good))`
	s.wantContains(lost+` .card-head`, "1 Jun 2025 · Co-op")
	if got := s.texts(lost + ` .person`); !slices.Equal(got, []string{"Me", "Sam"}) {
		t.Errorf("the lost play's players: %q", got)
	}

	// The year in review counts the plays and the win rate.
	played := `#numbers li:has(> .bar-head a[href="/entries/` + id + `"])`
	s.open("/stats/2025")
	s.wantText(played+" .n", "2 plays")
	s.wantText(played+" .meta", "won 50%")

	// Delete the lost play (it asks first): the win rate follows, and the
	// Trash brings the play back.
	here := "/entries/" + id
	s.open(here)
	del := lost + ` a[href^="/plays/"]`
	playID := strings.Split(s.attr(del, "href"), "/")[2]
	s.tapToLoad(del)
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != here {
		t.Errorf("after deleting the play: %s, want %s", p, here)
	}
	if n := s.count("article.play"); n != 1 {
		t.Errorf("%d plays after deleting one of 2", n)
	}
	s.open("/stats/2025")
	s.wantText(played+" .n", "1 play")
	s.wantText(played+" .meta", "won 100%")
	s.restore("play", playID)
	s.open("/stats/2025")
	s.wantText(played+" .n", "2 plays")
	s.wantText(played+" .meta", "won 50%")

	// A play logged by mistake goes with its toast's Undo.
	s.open(here)
	play("2025-07-01", "coop_win", nil, "")
	s.tapToLoad(`[data-toast] form[action="/entries/` + id + `/undo"] button`)
	if n := s.count("article.play"); n != 2 {
		t.Errorf("%d plays after undoing the third, want 2", n)
	}
}

func TestTimeZoneFollowsDevice(t *testing.T) {
	// 25 hours apart, so the two zones never share a date.
	const server, device = "Pacific/Pago_Pago", "Pacific/Kiritimati"
	s := start(t, zones(server, device))
	step(s, "open /", chromedp.Navigate(s.base+"/"))
	// The page was drawn in the server's zone; app.js stores the device's
	// and reloads it once.
	s.eventually("the page redrawn in "+device, func(ctx context.Context) bool {
		tz, err := chromedp.Run(ctx, chromedp.Evaluate[string](
			`document.readyState === "complete" ? document.documentElement.dataset.tz : ""`))
		return err == nil && tz == device
	})
	s.checkPage()
	if v, _ := s.cookie("tz"); v != url.QueryEscape(device) {
		t.Errorf("tz cookie = %q, want %q", v, url.QueryEscape(device))
	}

	devLoc, err := time.LoadLocation(device)
	if err != nil {
		t.Fatal(err)
	}
	srvLoc, err := time.LoadLocation(server)
	if err != nil {
		t.Fatal(err)
	}
	day := func(t time.Time) [3]string {
		return [3]string{strconv.Itoa(t.Year()), strconv.Itoa(int(t.Month())), strconv.Itoa(t.Day())}
	}

	// A play's date defaults to today on the device.
	s.addByHand("board_game", "Clockwork Tides", "none", "")
	before := time.Now()
	got := s.value(`form[action$="/plays"] input[name=date]`)
	after := time.Now()
	today := after.In(devLoc).Format(time.DateOnly)
	if got != before.In(devLoc).Format(time.DateOnly) && got != today {
		t.Errorf("play date default %q, want today in %s (%q)", got, device, today)
	}
	if got == after.In(srvLoc).Format(time.DateOnly) {
		t.Errorf("play date default %q is today in the server's zone", got)
	}

	// The log sheet's finish defaults to today on the device.
	s.addByHand("movie", "Dateline Drift", "done", "")
	before = time.Now()
	finished := s.date("main", "finished")
	after = time.Now()
	if finished != day(before.In(devLoc)) && finished != day(after.In(devLoc)) {
		t.Errorf("log sheet finished default %q, want today in %s (%q)", finished, device, day(after.In(devLoc)))
	}
}

func TestWorksWithoutJavaScript(t *testing.T) {
	s := start(t, withoutJS)
	s.addByHand("movie", "Silent Reel", "start", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	s.wantContains("header.item .tags-row", "In progress")

	// Without scripts a cover is a link to its page, and Done there is
	// the finish page.
	s.open("/")
	s.tapToLoad(`li.tile ` + entryLink(id))
	s.tapToLoad(topActions + ` a[href*="/finish"]`)
	s.tapToLoad(`button[name=score][value="7"]`)
	s.open("/library")
	s.wantText(row(id)+" .score", "7")

	if v, ok := s.cookie("tz"); ok {
		t.Errorf("tz cookie %q is set, so scripts ran", v)
	}
}

// An item opened from a list links back to that list, through the
// item's own steps (here, editing), so a list is worked through one tap
// per item.
func TestBackLink(t *testing.T) {
	s := start(t)
	s.addByHand("game", "Moss Garden", "backlog", "")
	id := s.entryID()
	s.open("/backlog?type=game")
	s.tapToLoad(row(id) + ` ` + entryLink(id))
	back := `a.back[href="/backlog?type=game"]`
	s.wantText(back, "Backlog")
	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href="/entries/` + id + `/history"]`)
	s.tapToLoad(`header a[href="/entries/` + id + `"]`)
	s.tapToLoad(back)
	if p := s.path(); p != "/backlog?type=game" {
		t.Errorf("back to %s", p)
	}
}
