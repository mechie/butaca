package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"
)

// storeGate decides how the demo stores' syncs go: each waits until its
// store has an answer, a status code (demostores' goOn).
type storeGate struct {
	mu   sync.Mutex
	code map[string]int
	set  chan struct{} // closed when an answer is set
}

func gateStores(t *testing.T) (*storeGate, option) {
	t.Helper()
	g := &storeGate{code: map[string]int{}, set: make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for {
			g.mu.Lock()
			code, set := g.code[strings.TrimPrefix(r.URL.Path, "/")], g.set
			g.mu.Unlock()
			if code != 0 {
				w.WriteHeader(code)
				return
			}
			select {
			case <-set:
			case <-r.Context().Done():
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return g, withEnv("BUTACA_DEMO_STORES=" + srv.URL)
}

// answer has the store's syncs end with code from now on; 0 holds them.
func (g *storeGate) answer(store string, code int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.code[store] = code
	close(g.set)
	g.set = make(chan struct{})
}

const (
	gogPage = "/settings/stores/gog"
	wishBox = `input[name=wishlist]`
	syncNow = `form[action$="/sync"] button`
)

// connectGOG connects an account whose first sync is held.
func (s *session) connectGOG() {
	s.t.Helper()
	s.open(gogPage)
	s.typeIn(`input[name=input]`, "orbit-gardener")
	s.tapToLoad(`form[action="` + gogPage + `"] button`)
}

// polled waits for the page to have asked how the sync is doing, and drawn
// the answer, twice.
func (s *session) polled() {
	s.t.Helper()
	const asked = `performance.getEntriesByName(location.href).length`
	before := s.numbers(`[` + asked + `]`)[0]
	s.eventually("two polls", func(ctx context.Context) bool {
		// A third has begun: the second is drawn.
		n, err := chromedp.Run(ctx, chromedp.Evaluate[float64](asked))
		return err == nil && n >= before+3
	})
}

// box says whether the wishlist's box is ticked, and whether a Save button
// is in view.
func (s *session) box(what string, ticked bool) {
	s.t.Helper()
	got := step(s, "the box", chromedp.Evaluate[[]bool](`[document.querySelector("`+wishBox+`").checked,
		[...document.querySelectorAll("[data-save]")].some(b => b.checkVisibility())]`))
	if got[0] != ticked {
		s.t.Errorf("%s: ticked = %v, want %v", what, got[0], ticked)
	}
	if got[1] {
		s.t.Errorf("%s: a Save button", what)
	}
}

// toSave changes a setting and waits until what its form sends is answered.
func (s *session) toSave(form string, change func()) {
	s.t.Helper()
	sent := `[performance.getEntriesByName(location.origin + "` + form + `").length]`
	before := s.numbers(sent)[0]
	change()
	s.eventually("it to be saved", func(context.Context) bool {
		return s.numbers(sent)[0] > before && s.count(`form[action="`+form+`"]:not([data-sent])`) == 1
	})
}

// samePage marks the page, and what it returns checks it wasn't loaded
// again since.
func (s *session) samePage() (check func()) {
	s.t.Helper()
	step(s, "mark the page", chromedp.Evaluate[bool](`window.same = true`))
	return func() {
		s.t.Helper()
		if !step(s, "the mark", chromedp.Evaluate[bool](`window.same === true`)) {
			s.t.Error("the page was loaded again")
		}
	}
}

func (s *session) tapWish() {
	s.t.Helper()
	s.toSave(gogPage+"/wishlist", func() { s.tap(wishBox) })
}

// While a store syncs its page redraws itself: a setting changed there is
// saved, stays as it was put, keeps the focus, and no Save button shows.
func TestWishlistDuringSync(t *testing.T) {
	gate, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	same := s.samePage()
	s.box("connected", false)
	s.polled()
	s.box("polled", false)
	s.tapWish()
	s.polled()
	s.box("ticked, and polled", true)
	if f := s.focused(); f != "wishlist" {
		t.Errorf("the focus went to %q", f)
	}

	gate.answer("gog", http.StatusOK)
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 && s.count("[data-poll]") == 0 })
	s.box("synced", true)
	same()
	s.open(gogPage)
	s.box("opened again", true)

	// The page still saves by itself once it has been redrawn.
	gate.answer("gog", 0)
	s.tapToLoad(syncNow)
	s.polled()
	gate.answer("gog", http.StatusOK)
	s.eventually("the next sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	s.tapWish()
	s.box("off", false)
	s.open(gogPage)
	s.box("off, opened again", false)
}

// Polls go on while a change is being saved on a slow connection.
func TestWishlistSavedSlowly(t *testing.T) {
	_, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	release := s.hold(func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/wishlist") })
	s.tap(wishBox)
	s.polled()
	s.box("being saved", true)
	s.tap(wishBox)
	s.tap(wishBox)
	s.tap(wishBox) // off, in the end
	s.toSave(gogPage+"/wishlist", release)
	s.eventually("the last one", func(context.Context) bool { return s.count("form[data-sent]") == 0 })
	s.polled()
	s.box("saved", false)
	s.open(gogPage)
	s.box("opened again", false)
}

// A change that wasn't saved says so and goes back; one whose answer alone
// was lost is as it was put.
func TestWishlistNotSaved(t *testing.T) {
	gate, gated := gateStores(t)
	gate.answer("gog", http.StatusOK)
	s := start(t, gated)
	s.connectGOG()
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	const toast = `[data-hook=toast][role=alert]`

	s.answerWith(502, "text/html")
	s.tap(wishBox)
	s.eventually("the message", func(context.Context) bool { return s.count(toast) == 1 })
	s.box("not saved", false)
	s.answerAgain()
	s.eventually("the page to be read again", func(context.Context) bool { return s.count("html.polling") == 0 })
	step(s, "put the message away", chromedp.Evaluate[bool](`(document.querySelector("`+toast+`").remove(), true)`))

	back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.tapWish()
	back()
	s.box("saved, the answer lost", true)
	if s.count(toast) != 0 {
		t.Errorf("saved, and it says %q", s.text(toast))
	}

	back = s.loseAnswers(func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, gogPage) })
	s.tap(wishBox)
	s.eventually("the message", func(context.Context) bool { return s.count(toast) == 1 })
	s.box("no answer at all", true)
	back()
	s.eventually("the page to be read again", func(context.Context) bool { return s.count("html.polling") == 0 })
	s.box("it had been saved", false)
	s.tapWish()

	// Ticked back while a save that gets no answer is under way.
	back = s.loseAnswers(func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, gogPage) })
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.tap(wishBox)
	s.eventually("the save", func(context.Context) bool { return s.count("form[data-sent]") == 1 })
	s.tap(wishBox)
	release()
	s.eventually("both saves, and the page being read", func(context.Context) bool { return s.count("html.polling") == 1 })
	back()
	s.eventually("the page to be read again", func(context.Context) bool { return s.count("html.polling") == 0 })
	s.box("ticked back", true)
	s.takeProblems() // the answers lost
	s.open(gogPage)
	s.box("opened again", true)
}

// wishPosts has hold keep back the wishlist changes sent that keep picks,
// by how many came before, and lists what each sent, in order.
func (s *session) wishPosts(keep func(n int) bool) (posts func() []string, release func()) {
	s.t.Helper()
	var mu sync.Mutex
	var sent []string
	release = s.hold(func(r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != gogPage+"/wishlist" {
			return false
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, string(body))
		return keep(len(sent) - 1)
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}, release
}

// elsewhere returns what asks the app for a page outside the browser, past
// what's held.
func (s *session) elsewhere(path string) (page func() string) {
	s.t.Helper()
	at := s.app.proxy(s.t, s.c.login(), "E2E Tester", &holds{}) + path
	return func() string {
		res, err := http.Get(at)
		if err != nil {
			s.t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			s.t.Fatalf("%s: HTTP %d, %v", path, res.StatusCode, err)
		}
		return string(body)
	}
}

// A page loaded again while a change is being saved shows it once it is,
// and the sync it starts.
func TestWishlistSavedAfterReload(t *testing.T) {
	gate, gated := gateStores(t)
	gate.answer("gog", http.StatusOK)
	s := start(t, gated)
	s.connectGOG()
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	gate.answer("gog", 0)
	posts, release := s.wishPosts(func(int) bool { return true })
	s.tap(wishBox)
	s.eventually("the save", func(context.Context) bool { return len(posts()) == 1 })
	s.open(gogPage)
	s.polled()
	s.box("loaded again before it's saved", false)
	release()
	s.eventually("the box to say so", func(context.Context) bool { return s.count(wishBox+":checked") == 1 })
	s.eventually("the sync", func(context.Context) bool { return s.count("[data-poll]") == 1 })
	gate.answer("gog", http.StatusOK)
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	s.box("saved", true)
	if got := posts(); len(got) != 1 {
		t.Errorf("sent again: %q", got)
	}
}

// So does Settings, whose theme changes the whole page, also while a store
// syncs.
func TestThemeSavedAfterReload(t *testing.T) {
	_, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	s.open("/settings")
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.tap(theme("dark"))
	s.eventually("the save", func(context.Context) bool { return s.count("form[data-sent]") == 1 })
	s.open("/settings")
	if s.count(`input[name=theme][value=dark]:checked`) != 0 {
		t.Error("shown before it's saved")
	}
	release()
	s.savedTheme("dark")
}

// A change that waited for the one before to be saved is sent as the page
// is left.
func TestWishlistLeftWhileChanging(t *testing.T) {
	gate, gated := gateStores(t)
	gate.answer("gog", http.StatusOK)
	s := start(t, gated)
	s.connectGOG()
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	posts, release := s.wishPosts(func(n int) bool { return n == 0 })
	s.tap(wishBox)
	s.eventually("the save", func(context.Context) bool { return len(posts()) == 1 })
	s.tap(wishBox)
	s.tap(wishBox)
	s.tap(wishBox)
	s.eventually("the last tap", func(context.Context) bool { return s.count(wishBox+":not(:checked)") == 1 })
	s.tapToLoad(`a[href="/library"]`)
	s.eventually("the last change", func(context.Context) bool { return slices.Equal(posts(), []string{"wishlist=1", ""}) })
	release()
}

// A change made while a save fails is sent, though the server may still say
// it has nothing new: what failed may yet arrive.
func TestWishlistChangedWhileFailing(t *testing.T) {
	gate, gated := gateStores(t)
	gate.answer("gog", http.StatusOK)
	s := start(t, gated)
	s.connectGOG()
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	posts, _ := s.wishPosts(func(int) bool { return false })
	step(s, "lose the first save", chromedp.Evaluate[bool](`(was => {
		window.fetch = (u, o) => o && o.method === "POST" ? new Promise((_, fail) => window.fail = () => {
			window.fetch = was;
			fail(new TypeError("offline"));
		}) : was(u, o);
		return true;
	})(window.fetch)`))
	s.tap(wishBox)
	s.eventually("the save", func(context.Context) bool { return s.count("form[data-sent]") == 1 })
	s.tap(wishBox)
	step(s, "it fails", chromedp.Evaluate[bool](`(window.fail(), true)`))
	s.eventually("the last change", func(context.Context) bool { return slices.Equal(posts(), []string{""}) })
	s.box("off again", false)
}

// What a poll asked for before a change was saved says is out of date once
// it is: it doesn't undo it.
func TestPollFromBeforeSaving(t *testing.T) {
	_, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	step(s, "hold what the page reads", chromedp.Evaluate[bool](`(was => {
		window.held = [];
		window.landed = 0;
		window.fetch = (u, o) => o && o.method === "POST" ? was(u, o) : was(u, o).then(r => new Promise(done => window.held.push(() => {
			r.text = () => Response.prototype.text.call(r).then(t => (setTimeout(() => window.landed++), t));
			done(r);
		})));
		return true;
	})(window.fetch)`))
	reads := func(n float64) {
		t.Helper()
		s.eventually("a read", func(context.Context) bool { return s.numbers(`[window.held.length]`)[0] == n })
	}
	reads(1)
	s.tapWish()
	reads(2)
	for i, what := range []string{"read before it was saved", "read after"} {
		step(s, what, chromedp.Evaluate[bool](fmt.Sprintf(`(window.held[%d](), true)`, i)))
		s.eventually(what, func(context.Context) bool { return s.numbers(`[window.landed]`)[0] == float64(i+1) })
		s.box(what, true)
	}
}

// A store that no longer takes the sign-in, found out by the sync a change
// starts: the page asks for it again.
func TestSignedOutBySaving(t *testing.T) {
	gate, gated := gateStores(t)
	gate.answer("gog", http.StatusOK)
	s := start(t, gated)
	s.connectGOG()
	const connectAction = `action="` + gogPage + `"`
	const connect = `form[` + connectAction + `]`
	s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 })
	gate.answer("gog", http.StatusUnauthorized)
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodGet && r.URL.Path == gogPage })
	s.tapWish()
	page := s.elsewhere(gogPage)
	s.eventually("the sync to end, before the page asks", func(context.Context) bool { return strings.Contains(page(), connectAction) })
	release()
	s.eventually("the sign-in", func(context.Context) bool { return s.count(connect) == 1 })
	s.wantContains("#store-connect", "GOG")
	s.box("signed out", true)
}

// Going back to a store's page shows what's saved, not what the box was
// when the page was left.
func TestWishlistGoingBack(t *testing.T) {
	gate, gated := gateStores(t)
	gate.answer("gog", http.StatusOK)
	s := start(t, gated)
	s.connectGOG()
	settled := func() {
		t.Helper()
		s.eventually("the sync to end", func(context.Context) bool { return s.count(syncNow) == 1 && s.count("html.polling") == 0 })
	}
	settled()
	s.tapWish()
	settled()
	s.open("/library")
	s.open(gogPage)
	s.tapWish()
	settled()
	s.history("back", "/library")
	s.history("back", gogPage)
	s.box("gone back", false)
}

// Disconnecting takes a while when the sign-in is ended at the store, and
// the account is gone meanwhile: a poll leaves the page to the answer.
func TestDisconnectDuringSync(t *testing.T) {
	_, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	step(s, "a slow answer", chromedp.Evaluate[bool](`(was => (window.fetch = (u, o) => String(u).endsWith("/disconnect") ?
		was(u, o).then(r => new Promise(done => setTimeout(done, 3000, r))) : was(u, o), true))(window.fetch)`))
	s.tap(`form[action$="/disconnect"] button`)
	s.eventually("Settings", func(context.Context) bool { return s.path() == "/settings" })
	s.wantContains(`[data-hook=stores] li:has(a[href="`+gogPage+`"])`, "Connect")
}

// A Steam ID sent with Enter, and the field emptied to type another while
// it's being saved: the first is saved and the second still to be typed.
func TestSteamIDTypedOverAfterEnter(t *testing.T) {
	steam := fakeWishlist(t, 2030)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))
	const field = `input[name=steam_id]`
	s.open("/settings/stores/steam")
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.typeIn(field, steamID+"\r")
	s.eventually("the save", func(context.Context) bool { return s.count("form[data-sent]") == 1 })
	step(s, "empty the field", chromedp.Evaluate[bool](`(document.querySelector("`+field+`").value = "", true)`))
	release()
	s.eventually("the sync to end", func(ctx context.Context) bool { return strings.Contains(s.textNow(ctx, "#steam-status"), "Synced ") })
	if v := s.value(field); v != "" || s.count(wishBox) != 1 {
		t.Errorf("it holds %q, and the account's %d wishlists", v, s.count(wishBox))
	}
	s.open("/settings/stores/steam")
	if v := s.value(field); v != steamID {
		t.Errorf("saved %q", v)
	}
}

// One the server refuses while another is being typed: a message says so,
// and what's typed stays.
func TestSteamIDRefusedWhileTyping(t *testing.T) {
	steam := fakeWishlist(t, 2030)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))
	const field = `input[name=steam_id]`
	s.open("/settings/stores/steam")
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.typeIn(field, "https://steamcommunity.com/profiles/12345678901234567\r")
	s.eventually("the save", func(context.Context) bool { return s.count("form[data-sent]") == 1 })
	step(s, "type another", chromedp.Evaluate[bool](`(document.querySelector("`+field+`").value = "7656", true)`))
	release()
	s.eventually("what's wrong", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	s.wantRejected()
	if v := s.value(field); v != "7656" {
		t.Errorf("it holds %q", v)
	}
	if s.count("form[data-sent]") != 0 {
		t.Error("it can't be sent again")
	}
}

// A Steam ID the server refuses, on the page that says so: the ID typed
// stays until one is saved, and then what was wrong with it goes.
func TestSteamIDRefused(t *testing.T) {
	steam := fakeWishlist(t, 2030)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))
	const page, field, wrong = "/settings/steam", `input[name=steam_id]`, "https://steamcommunity.com/profiles/12345678901234567"
	s.open("/settings/stores/steam")
	s.toSave(page, func() { s.set(field, steamID) })
	s.eventually("the wishlist", func(context.Context) bool { return s.count(wishBox) == 1 })
	holds := func(what, want string, marked int) {
		t.Helper()
		if v, n := s.value(field), s.count("label.invalid"); v != want || n != marked {
			t.Errorf("%s: %q, marked %d", what, v, n)
		}
	}
	s.set(field, wrong)
	s.eventually("what's wrong", func(context.Context) bool { return s.count("main > .error[role=alert]") == 1 })
	s.wantRejected()
	s.toSave(page+"/wishlist", func() { s.tap(wishBox) })
	s.polled()
	holds("the wishlist saved", wrong, 1)

	other := steamID[:len(steamID)-1] + "2"
	s.answerWith(502, "text/html")
	s.set(field, other)
	s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	holds("not saved", other, 1)
	s.answerAgain()
	s.toSave(page, func() { s.set(field, steamID) })
	holds("saved", steamID, 0)
	if s.count("main > .error[role=alert]") != 0 {
		t.Error("saved, and what was wrong before is still there")
	}

	// Changed again while it's being saved: an ID that isn't one says so.
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Path == page })
	s.set(field, other)
	s.set(field, "12345")
	s.toSave(page, release)
	if !step(s, "the field", chromedp.Evaluate[bool](`document.activeElement === document.querySelector("`+field+`") && !document.activeElement.validity.valid`)) {
		t.Error("nothing says it isn't an ID")
	}
}

// A sync that can't be asked about for a moment is asked about again.
func TestPollGoesOnAfterFailing(t *testing.T) {
	gate, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	step(s, "the connection drops", chromedp.Evaluate[bool](`(window.failed = 0, window.answered = window.fetch, window.fetch = () => (window.failed++, Promise.reject(new TypeError("offline"))), true)`))
	s.eventually("two failed polls", func(context.Context) bool { return s.numbers(`[window.failed]`)[0] >= 2 })
	s.answerAgain()
	gate.answer("gog", http.StatusForbidden)
	s.eventually("how it ended", func(context.Context) bool { return s.count(syncNow) == 1 })
	s.wantContains("#store-status", "Private profile")
}

// Settings says how each store's sync ends without being loaded again, or
// the focus being lost.
func TestStoreListUpdates(t *testing.T) {
	gate, gated := gateStores(t)
	s := start(t, gated)
	s.connectGOG()
	s.open("/settings")
	const row = `[data-hook=stores] li:has(a[href="` + gogPage + `"])`
	s.wantContains(row, "Syncing…")
	const other = `document.querySelector('[data-hook=stores] a.title[href$="/epic"]')`
	step(s, "focus another store", chromedp.Evaluate[bool](`(`+other+`.focus(), true)`))
	gate.answer("gog", http.StatusOK)
	s.eventually("the games", func(ctx context.Context) bool { return strings.Contains(s.textNow(ctx, row), "7 games") })
	if !step(s, "the focus", chromedp.Evaluate[bool](`document.activeElement === `+other)) {
		t.Error("the focus is lost")
	}
}

// Without JavaScript a Save button saves the setting, and the page is
// loaded again by hand.
func TestWishlistWithoutJS(t *testing.T) {
	gate, gated := gateStores(t)
	s := start(t, gated, withoutJS)
	s.connectGOG()
	s.tap(wishBox)
	s.tapToLoad(`form[action="` + gogPage + `/wishlist"] [data-save]`)
	if s.count(wishBox+`[checked]`) != 1 {
		t.Error("not saved")
	}
	gate.answer("gog", http.StatusOK)
	s.reloadUntil("the sync to end", gogPage, func() bool { return s.count(syncNow) == 1 })
}

// Steam's two settings are saved side by side, neither undoing the other,
// and its page says by itself how the sync went.
func TestSteamSettingsSaveInPlace(t *testing.T) {
	steam := fakeWishlist(t, 2030)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))
	const page, field = "/settings/steam", `input[name=steam_id]`
	s.open("/settings/stores/steam")
	if s.count(wishBox) != 0 {
		t.Fatal("a wishlist with no account")
	}
	same := s.samePage()
	s.set(field, "https://steamcommunity.com/profiles/"+steamID+"/")
	s.eventually("the sync to end", func(ctx context.Context) bool {
		return strings.Contains(s.textNow(ctx, "#steam-status"), "Synced ")
	})
	if v := s.value(field); v != steamID {
		t.Errorf("saved as %q", v)
	}

	// A link whose save's answer is lost is saved all the same.
	other := steamID[:len(steamID)-1] + "2"
	back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.toSave(page, func() { s.set(field, "https://steamcommunity.com/profiles/"+other) })
	back()
	if v := s.value(field); v != other || s.count("label.invalid, [data-hook=toast]") != 0 {
		t.Errorf("the answer lost: %q, %d messages", v, s.count("label.invalid, [data-hook=toast]"))
	}
	s.toSave(page, func() { s.set(field, steamID) })
	back = s.loseAnswers(func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/settings/") })
	s.set(field, other)
	s.eventually("the message", func(context.Context) bool { return s.count("label.invalid") == 1 })
	back()
	s.eventually("the page to be read again", func(context.Context) bool { return s.count("html.polling, label.invalid") == 0 })
	if v := s.value(field); v != other {
		t.Errorf("no answer at all, then %q", v)
	}
	// Nor is the one before it taken for one that wasn't saved.
	third := steamID[:len(steamID)-1] + "3"
	back = s.loseAnswers(func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/settings/") })
	s.set(field, steamID)
	s.eventually("the message", func(context.Context) bool { return s.count("label.invalid") == 1 })
	s.answerWith(502, "text/html")
	s.set(field, third)
	s.eventually("it to fail", func(context.Context) bool { return s.count("form[data-sent]") == 0 })
	s.answerAgain()
	back()
	s.eventually("the page to be read again", func(context.Context) bool { return s.count("html.polling") == 0 })
	if v := s.value(field); v != third || s.count("label.invalid") != 1 {
		t.Errorf("not saved after one that was: %q, marked %d", v, s.count("label.invalid"))
	}
	s.toSave(page, func() { s.set(field, other) })
	step(s, "put the message away", chromedp.Evaluate[bool](`(document.querySelectorAll("[data-hook=toast]").forEach(e => e.remove()), true)`))
	s.takeProblems()

	// More is typed while one is saved: that one's sync shows, and what's
	// typed stays.
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Path == "/settings/steam" })
	s.set(field, "")
	step(s, "type more", chromedp.Evaluate[bool](`(document.querySelector("`+field+`").value = "7", true)`))
	s.toSave(page, release)
	s.eventually("no account", func(context.Context) bool { return s.count(wishBox) == 0 })
	if v := s.value(field); v != "7" {
		t.Errorf("what was typed is now %q", v)
	}

	s.toSave(page, func() { s.set(field, steamID) })
	s.eventually("the wishlist", func(context.Context) bool { return s.count(wishBox) == 1 })
	release = s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Path == "/settings/steam" })
	s.set(field, other)
	s.toSave(page+"/wishlist", func() { s.tap(wishBox) })
	s.box("the ID still being saved", true)
	s.toSave(page, release)
	s.eventually("the sync to end", func(ctx context.Context) bool { return s.count("[data-poll]") == 0 })
	s.box("both saved", true)
	if v := s.value(field); v != other {
		t.Errorf("the ID is %q", v)
	}

	// An ID that isn't saved stays, marked, and is sent when it's left again.
	s.answerWith(502, "text/html")
	s.set(field, steamID)
	s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	if v := s.value(field); v != steamID || s.count("label.invalid "+field) != 1 {
		t.Errorf("not saved: it holds %q, marked %d", v, s.count("label.invalid "+field))
	}
	s.answerAgain()
	s.toSave(page, func() {
		step(s, "leave the field again", chromedp.Evaluate[bool](`(e => (e.focus(), e.blur(), true))(document.querySelector("`+field+`"))`))
	})
	if s.count("label.invalid") != 0 {
		t.Error("saved, and still marked")
	}
	same()
	s.open("/settings/stores/steam")
	s.box("opened again", true)
	if v := s.value(field); v != steamID {
		t.Errorf("opened again, the ID is %q", v)
	}
}
