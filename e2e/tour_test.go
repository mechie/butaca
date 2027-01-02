package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// strictTapTargets turns the tap-target report into failures: every
// control is at least minTarget square, or has an invisible hit area
// that is (app.css, "Tap targets").
const strictTapTargets = true

// minTarget is the smallest comfortable tap target, in CSS pixels.
const minTarget = 44

// tourSkip are GET routes the crawl doesn't look for: files rather than
// pages, OAuth's consent, which needs a registered client (the tour opens
// it as a hosted assistant connects; see connectAssistant), and a token
// just made, which only its form leads to (makeToken), as to which season
// is which in Fix match (matchSteps). Wrapped's
// pictures are files too, reached through its share forms, and so is
// its stylesheet, which its page links.
var tourSkip = []string{
	"/manifest.webmanifest", "/sw.js", "/covers/{name}", "/photos/{name}", "/export/{format}",
	"/stats/{year}/wrapped/{card}", "/stats/{year}/wrapped.zip", "/stats/{year}/wrapped.css",
	"/oauth/authorize", "/add/thumb", "/settings/tokens/{id}",
	"/settings/stores/{service}/sign-in", "/settings/stores/{service}/callback",
	"/entries/{id}/match/seasons",
}

// tourExtra are pages the crawl wouldn't reach from links alone. It
// visits them last, so the entries' back links show a list the crawl
// came from rather than one of these.
var tourExtra = []string{
	"/add?type=movie&q=Lighthouse",                    // results, one in the library, and more to fetch
	"/add?type=movie&q=" + url.QueryEscape(slowQuery), // a provider still searching
	"/share?text=Night%20Ferry",
	"/library?status=done&type=game",       // the demo's saved view, with its delete link
	"/library?q=zzzz",                      // nothing matches: its illustration
	"/library?sort=title",                  // longer than a batch: it grows as it's scrolled
	"/collections?q=glass",                 // a long list's search
	"/people?q=zzzz",                       // a long list's search that finds nothing: a line
	"/backlog?type=live_event",             // an empty backlog: its illustration
	"/backlog?fits=30&type=movie",          // nothing that short: its illustration
	"/backlog/surprise?type=comic&fits=30", // nothing to pick: its illustration
	"/offline",                             // the service worker's fallback
	"/add/local?type=movie&q=night",        // app.js asks it as a title is typed
	"/import",                              // only Home's notice in a brand-new library links it: here, why not
	"/stats/2025/wrapped#people",           // Wrapped plays from its first card: the people card, with photos
}

// tourEvery are routes the tour visits at every URL it finds, not only
// the first: each of the demo's review items is a different case, and so
// is each collection (the user's own, or shared from a provider), each
// store, and each pair to merge.
var tourEvery = []string{"/review/{id}", "/collections/{id}", "/entries/{id}/merge", "/settings/stores/{service}"}

// tourStates are the other states of a route the tour visits too, as
// queries: the first URL of the route a link leads to whose query holds
// one (whatever else it holds). An empty value stands for any.
var tourStates = map[string][]string{
	"/inbox":              {"show=seasons", "show=coming", "show=played", "show=unplayed&store=gog", "show=unplayed", "show=wishlist", "show=ignored"},
	"/health":             {"dismissed=1"},
	"/library":            {"dir=desc&sort=type"},
	"/stats/all":          {"stalled=all"},
	"/backlog":            {"fits=120"},
	"/entries/{id}":       {"plays=all", "rate="},
	"/passes/{id}/finish": {"status=dropped"},
}

// tourKnown are pages, or folds on them (by setup, path prefix and fold
// name), known to scroll sideways: the tour reports them without failing
// until they're fixed. Each is a bug to fix, not a design.
var tourKnown = []struct{ setup, path, fold, why string }{}

// known says why the page or fold is in tourKnown, or "".
func (tr *tour) known(path, fold string) string {
	for _, k := range tourKnown {
		if k.setup == tr.setup.name && strings.HasPrefix(path, k.path) && k.fold == fold {
			return k.why
		}
	}
	return ""
}

// tourEntries are demo titles whose entry pages the tour visits, one per
// kind of entry page (internal/demo): each provider's, custom ones,
// imported ones, and the states they can be in.
var tourEntries = []string{
	"Night Ferry", "The Borrowed Kitchen", "The Tidewater Inn", "Starlight Courier", "Salt and Static", "Village Quiz Night",
	"The Lighthouse Keeper", "Atlas of Rain", "Second Breakfast Club", "Midnight Tram",
	"Letters from the Lowlands", "A Field Guide to Fog", "Ninety Lanterns",
	"Starfall Saga, Vol. 1", "Ga to Rantan", "Orbit Gardener", "Lantern Market", "Field Notes Radio",
	"The Tidepool Hour", "Paper Kites in Spring", "Harbour Masters", "Harbour Masters: Storm Season",
	"Velvet Tide", "Small Hours", "Museum of Small Things", "The Unfinished Map", "Winter in the Valley", "Clockwork Moon",
	"Moonlit Relay", "Endless Pastures", "Midnight Freight", "Salt Road",
}

// tourDone are demo titles under way whose done sheet the tour visits
// too: the crawl's first is a bare one, and this one shows a companion,
// a score and a game's details.
var tourDone = []string{"Lantern Market"}

// doneSheets finds the done sheet of each of tourDone, from its entry.
func (s *session) doneSheets() []string {
	s.t.Helper()
	var out []string
	for _, title := range tourDone {
		entry := s.entryOf(title)
		if entry == "" {
			continue
		}
		s.open(entry)
		if done := s.attr(topDone, "href"); done != "" {
			out = append(out, done)
		}
	}
	return out
}

// matchSteps is Fix match's second step, for the demo's show picked on
// AniList (internal/demo's rematching).
func (s *session) matchSteps() []string {
	s.t.Helper()
	if entry := s.entryOf("Lighthouse Club"); entry != "" {
		return []string{entry + "/match/seasons?source=anilist&work=965001"}
	}
	return nil
}

// entryOf is the page of the library's first entry by this title.
func (s *session) entryOf(title string) string {
	s.t.Helper()
	s.open("/library?q=" + url.QueryEscape(title))
	entry := step(s, "entry of "+title, chromedp.Evaluate[string](`[...document.querySelectorAll("a[href^='/entries/']")]
		.map(a => a.getAttribute("href")).find(h => /^\/entries\/[a-z2-7]+$/.test(h)) || ""`))
	if entry == "" {
		s.t.Errorf("tour: no entry for %s", title)
	}
	return entry
}

type tourSetup struct {
	name          string
	width, height int64
	mobile        bool
	dark          bool
	locale        string
	// serverError tours the 500 page too: one page, so one setup.
	serverError bool
	// long tours the demo library with every name, title and note long.
	long bool
}

// emptyLogin is every setup's second user, with nothing in their
// library.
const emptyLogin = "empty@example.com"

// tour is one setup's run: where its screenshots and findings go.
type tour struct {
	s     *session
	setup tourSetup
	shots string
	rep   *report
	// checked are the folds already opened, by kind (see openEach).
	checked map[string]bool
}

// The tour visits every page with the demo library in several setups,
// and every sheet, menu and fold on each, and checks what a person would
// trip over: errors, sideways scrolling, unlabelled fields, images
// without alt text, pages without a heading, and controls too small to
// tap. With BUTACA_QA_SHOTS=DIR it also saves screenshots and a report
// there (make qa).
//
// Each setup is a test of its own rather than a subtest: Go starts a
// test's parallel subtests only after every test already waiting for a
// turn, which left the longest tests for last.

func TestTourPhoneLight(t *testing.T) {
	tourIn(t, tourSetup{name: "phone-light-en", width: screenW, height: screenH, mobile: true, locale: "en", serverError: true})
}

func TestTourPhoneDark(t *testing.T) {
	tourIn(t, tourSetup{name: "phone-dark-ca", width: screenW, height: screenH, mobile: true, dark: true, locale: "ca"})
}

func TestTourSmallPhone(t *testing.T) {
	tourIn(t, tourSetup{name: "small-phone-ca", width: 320, height: 640, mobile: true, locale: "ca"})
}

// The demo library with every name, title and note long, on the
// narrowest phone.
func TestTourLongText(t *testing.T) {
	tourIn(t, tourSetup{name: "small-phone-long", width: 320, height: 640, mobile: true, locale: "en", long: true})
}

func TestTourDesktop(t *testing.T) {
	tourIn(t, tourSetup{name: "desktop-en", width: 1280, height: 800, locale: "en"})
}

// tourFindings are every setup's, for report.txt.
var tourFindings report

func tourIn(t *testing.T, setup tourSetup) {
	shots := os.Getenv("BUTACA_QA_SHOTS")
	routes := getRoutes(t)
	mcp, mcpEnv := tourMCP(t)
	library := seeded
	if setup.long {
		library = seededLong
	}
	s := start(t, library, withEnv(append(mcpEnv,
		"BUTACA_ALLOWED_LOGINS="+config{long: setup.long}.login()+","+emptyLogin,
		"TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+tourTMDB(t),
		"STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+tourSteam(t),
		"BUTACA_WIKIDATA_API_BASE="+tourWikidata(t))...))
	if shots != "" {
		t.Cleanup(func() {
			if err := tourFindings.save(filepath.Join(shots, "report.txt")); err != nil {
				t.Error(err)
			}
			t.Logf("screenshots and report.txt in %s", shots)
		})
	}
	tr := &tour{s: s, setup: setup, shots: shots, rep: &tourFindings, checked: map[string]bool{}}
	tr.prepare(s)
	tr.connectAssistant(mcp)
	tr.makeToken()
	s.crawl(routes, tr.visit)
	for _, p := range append(s.doneSheets(), s.matchSteps()...) {
		s.open(p)
		tr.visit(p)
	}
	// A missing entry is the 404 page, toured like any other.
	tr.errorPage(s, "/entries/999999", "/entries/999999", http.StatusNotFound)
	tr.empty()
	if setup.serverError {
		tr.serverError()
	}
}

// prepare sets a tab up for the setup: its screen and language.
func (tr *tour) prepare(s *session) {
	s.emulate(tr.setup)
	s.open("/offline")
	if mouse := step(s, "pointer", chromedp.Evaluate[bool](`matchMedia("(hover: hover) and (pointer: fine)").matches`)); mouse == tr.setup.mobile {
		s.t.Errorf("%s: a mouse = %v", tr.setup.name, mouse)
	}
	if tr.setup.locale != "en" {
		s.open("/settings")
		s.tapToLoad("input[name=locale][value=" + tr.setup.locale + "] + span")
	}
}

// connectAssistant connects the remote MCP client as a hosted assistant does, touring
// the consent page on the way, so Settings lists the connection.
func (tr *tour) connectAssistant(c *assistant) {
	s := tr.s
	path, verifier := c.authorize(s.t)
	s.open(path)
	tr.visit("/oauth/authorize")
	s.tapToLoad(`button[name=decision][value=allow]`)
	c.exchange(s.t, path, verifier)
	s.history("back", "/oauth/authorize")
	s.waitText(`main a[href="/settings#connections"]`, "")
	tr.audit(s, "/oauth/authorize (allowed)", "", nil)
}

// makeToken makes a token as Settings' form does and tours the page that
// shows it, then that page drawn again, when it no longer does.
func (tr *tour) makeToken() {
	s := tr.s
	s.open("/settings/tokens/new")
	s.typeIn(`form[action="/settings/tokens"] input[name=name]`, "Tour laptop")
	s.tapToLoad(`form[action="/settings/tokens"] button.primary`)
	shown := s.path()
	tr.audit(s, "/settings/tokens/{id}", "", nil)
	s.open(shown)
	tr.audit(s, "/settings/tokens/{id} (shown before)", "", nil)
}

// errorPage opens a page that answers with an error status, and tours it
// as label.
func (tr *tour) errorPage(s *session, path, label string, status int64) {
	s.t.Helper()
	res := step(s, "open "+path, chromedp.NavigateResponse(s.base+path))
	if res.Status != status {
		s.t.Errorf("%s: HTTP %d, want %d", path, res.Status, status)
	}
	s.settle()
	s.wantStatus(status)
	tr.audit(s, label, "", nil)
}

// empty tours a second user's library, with nothing in it: each page's
// empty state.
func (tr *tour) empty() {
	s := tr.s.as(emptyLogin)
	tr.prepare(s)
	for _, p := range []string{"/", "/library", "/backlog", "/people", "/collections", "/inbox", "/health", "/trash", "/review", "/rate", "/stats", "/settings", "/settings/stores/epic", "/settings/stores/itch", "/settings/stores/gog", "/settings/stores/battlenet", "/import"} {
		s.open(p)
		tr.audit(s, "empty:"+p, "", nil)
	}
}

// serverError tours the 500 page: a photo that can't be saved, as the
// covers folder has turned into a file.
func (tr *tour) serverError() {
	s := tr.s
	s.open("/people")
	person := step(s, "a person", chromedp.Evaluate[string](`[...document.querySelectorAll('main a[href^="/people/"]')]
		.map(a => a.getAttribute("href")).find(h => /^\/people\/[a-z2-7]+$/.test(h)) || ""`))
	if person == "" {
		s.t.Fatal("no person on People")
	}
	s.open(person + "?edit=1")
	step(s, "pick a photo", chromedp.SetUploadFiles(imageInput, []string{picture(s.t, 900, 600)}))
	s.reach(`[data-hook=framer] canvas`)
	s.tap(framerDone)
	dir := filepath.Join(s.app.data, "covers")
	if err := os.Rename(dir, dir+".away"); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		s.t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(os.Remove(dir), os.Rename(dir+".away", dir)); err != nil {
			s.t.Error(err)
		}
	}()
	// As without JavaScript, the browser sending the photo: app.js would
	// keep the form.
	step(s, "send the form", chromedp.Evaluate[bool](`(() => {
		const field = document.querySelector("[data-image-field]"), files = new DataTransfer();
		files.items.add(field.picked);
		field.querySelector("input[type=file]").files = files.files;
		document.querySelector('`+editSave+`').form.submit();
		return true;
	})()`))
	s.eventually("the error page", func(context.Context) bool { return s.count("[data-hook=error-page]") == 1 })
	s.settle()
	s.wantStatus(http.StatusInternalServerError)
	tr.audit(s, "/error/500", "", nil)
}

// The tour's Add has a type picked, which hides Add by hand's type
// chips; a fresh one shows them, at their narrowest: in a sheet, on the
// smallest phone, picked (in bold).
func TestTypeChipsFit(t *testing.T) {
	for _, locale := range []string{"en", "ca"} {
		t.Run(locale, func(t *testing.T) {
			s := start(t)
			s.emulate(tourSetup{name: "small-phone-" + locale, width: 320, height: 640, mobile: true, locale: locale})
			if locale != "en" {
				s.open("/settings")
				s.tapToLoad("input[name=locale][value=" + locale + "] + span")
			}
			s.open("/add")
			s.tap("#by-hand > summary")
			types := step(s, "the types", chromedp.Evaluate[[]string](`[...document.querySelectorAll("#by-hand input[name=type]")].map(i => i.value)`))
			if len(types) == 0 {
				t.Fatal("Add by hand has no type chips")
			}
			for _, typ := range types {
				s.tap("#by-hand input[name=type][value=" + typ + "] + span")
				if got := step(s, "measure "+typ, chromedp.Evaluate[[]string](spillsScript)); len(got) > 0 {
					t.Errorf("%s picked: text out of its box: %v", typ, got)
				}
			}
		})
	}
}

// getRoutes reads the GET page routes from the app's route table, so a
// new page joins the tour (or tourSkip) without anyone remembering to.
func getRoutes(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("../internal/web/routes.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`"GET (/[^"]*)"`).FindAllStringSubmatch(string(src), -1) {
		if !slices.Contains(tourSkip, m[1]) {
			out = append(out, m[1])
		}
	}
	if len(out) < 20 {
		t.Fatalf("found only %d GET routes in routes.go: has its format changed?", len(out))
	}
	return out
}

// routeRegexp turns a route pattern into a regexp for paths.
func routeRegexp(route string) *regexp.Regexp {
	if route == "/{$}" {
		return regexp.MustCompile(`^/$`)
	}
	return regexp.MustCompile("^" + regexp.MustCompile(`\\\{[a-z]+\\\}`).ReplaceAllString(regexp.QuoteMeta(route), `[^/]+`) + "$")
}

// crawl follows links (and forms that pick from a list) from the home
// page until it has one URL for every route, the states in tourStates,
// each page's edit mode, an entry page for each of tourEntries, and
// tourExtra, last. It calls visit on each of those as it finds it, while
// the page is open. IDs come from links, never from guesses.
func (s *session) crawl(routes []string, visit func(path string)) {
	s.t.Helper()
	res := make([]*regexp.Regexp, len(routes))
	for i, r := range routes {
		res[i] = routeRegexp(r)
	}
	chosen := map[string]string{} // route → URL
	var order []string            // the URLs to visit
	visited := map[string]bool{}
	add := func(u string) {
		if !slices.Contains(order, u) {
			order = append(order, u)
		}
	}
	var queue []string
	for _, title := range tourEntries {
		queue = append(queue, "/library?q="+url.QueryEscape(title))
	}
	queue = append([]string{"/"}, queue...)
	extras := tourExtra
	for _, e := range extras {
		add(e)
	}
	seen := map[string]bool{}
	for len(queue) > 0 || len(extras) > 0 {
		if len(queue) == 0 {
			queue, extras = extras, nil
		}
		u := queue[0]
		queue = queue[1:]
		if seen[u] {
			continue
		}
		seen[u] = true
		s.open(u)
		// Links resolved against the page: edit modes are "?edit=1".
		// (getAttribute, not .href: SVG links' href isn't a string.)
		links := step(s, "links on "+u, chromedp.Evaluate[[]string](`[...document.querySelectorAll("a[href]")]
			.map(a => URL.parse(a.getAttribute("href"), location.href)).filter(l => l && l.origin === location.origin)
			.map(l => l.pathname + l.search)
			.concat([...document.querySelectorAll("form[method=get]:has(select[required]), form[method=get]:not(:has(input:not([type=hidden]), select, textarea))")].map(f => {
				// A form that picks one of a list (a person to merge): its first
				// pick. One of hidden fields only is a button to a page.
				const d = new FormData(f);
				for (const s of f.querySelectorAll("select[required]")) {
					const o = [...s.options].find(o => o.value);
					if (o) d.set(s.name, o.value);
				}
				return new URL(f.getAttribute("action"), location.href).pathname + "?" + new URLSearchParams(d);
			}))`))
		if strings.HasPrefix(u, "/library?q=") && len(links) > 0 {
			// The first result of a title search: that title's entry.
			for _, l := range links {
				if entryPath.MatchString(l) {
					add(l)
					queue = append(queue, l)
					break
				}
			}
		}
		for _, l := range append([]string{u}, links...) {
			p, _, _ := strings.Cut(l, "#")
			path, query, _ := strings.Cut(p, "?")
			// This page in edit mode: where the delete links are.
			if here, _, _ := strings.Cut(u, "?"); path == here && strings.Contains(query, "edit=") {
				add(p)
				queue = append(queue, p)
			}
			// A literal route (/people/new) wins over a pattern (/people/{id}),
			// as in the app's mux.
			literal := slices.Contains(routes, path)
			for i, re := range res {
				if literal && routes[i] != path || !re.MatchString(path) {
					continue
				}
				r := routes[i]
				_, ok := chosen[r]
				state := stateOf(r, query)
				if !ok || slices.Contains(tourEvery, r) && (query == "" || strings.HasPrefix(query, "from=") && r == "/entries/{id}/merge") || state != "" && !slices.ContainsFunc(order, func(o string) bool {
					op, oq, _ := strings.Cut(o, "?")
					return re.MatchString(op) && stateOf(r, oq) == state
				}) {
					if !ok {
						chosen[r] = p
					}
					add(p)
					queue = append(queue, p)
				}
			}
		}
		if slices.Contains(order, u) {
			visited[u] = true
			visit(u)
		}
	}
	for _, u := range order {
		if !visited[u] {
			s.open(u)
			visit(u)
		}
	}
	for _, r := range routes {
		if _, ok := chosen[r]; !ok {
			s.t.Errorf("tour: no link leads to %s with the demo library: link to it, seed what it needs, or add it to tourSkip", r)
		}
	}
	for r, states := range tourStates {
		for _, q := range states {
			if !slices.ContainsFunc(order, func(u string) bool {
				path, query, _ := strings.Cut(u, "?")
				return routeRegexp(r).MatchString(path) && stateOf(r, query) == q
			}) {
				s.t.Errorf("tour: no link leads to %s?%s with the demo library", r, q)
			}
		}
	}
}

// stateOf is which of route's tourStates query holds, or "".
func stateOf(route, query string) string {
	got, _ := url.ParseQuery(query)
	for _, q := range tourStates[route] {
		want, _ := url.ParseQuery(q)
		if !slices.ContainsFunc(slices.Collect(maps.Keys(want)), func(k string) bool {
			return !got.Has(k) || want.Get(k) != "" && got.Get(k) != want.Get(k)
		}) {
			return q
		}
	}
	return ""
}

// emulate sets the screen and colour scheme for a setup, and asks for
// less motion: the tour checks what's open at rest, and with less motion
// sheets fade rather than slide and pages swap without a crossfade
// (app.css), so it needn't wait for them.
func (s *session) emulate(setup tourSetup) {
	s.t.Helper()
	scale := 1.0
	if setup.mobile {
		scale = 2.625
	}
	scheme := "light"
	if setup.dark {
		scheme = "dark"
	}
	step(s, "emulate "+setup.name, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width: setup.width, Height: setup.height, DeviceScaleFactor: scale, Mobile: setup.mobile,
		}); err != nil {
			return err
		}
		// A phone has a touch screen; a desktop a mouse, which hovers.
		if _, err := cdp.Call(ctx, tg, emulation.SetTouchEmulationEnabled, emulation.SetTouchEmulationEnabledParams{
			Enabled: setup.mobile, MaxTouchPoints: 5,
		}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}},
		})
		return err
	}))
}

// audit is what tourScript finds on a page.
type audit struct {
	Overflow  int      `json:"overflow"`
	Unlabeled []string `json:"unlabeled"`
	NoAlt     int      `json:"noAlt"`
	H1        bool     `json:"h1"`
	Small     []string `json:"small"`
	Spills    []string `json:"spills"`
	Wide      []string `json:"wide"`
	Pixels    []string `json:"pixels"`
	// Axe is what axe-core finds (axe_test.go).
	Axe []string `json:"-"`
}

// tourScript measures the page, or what's inside root (an open sheet):
// a function of root. Tap targets: links, buttons, fields, summaries,
// and the labels of radios and checkboxes (the chips), but not links
// inside running text, which may be small (WCAG 2.5.8's inline
// exception).
var tourScript = `(root => {
	const min = ` + fmt.Sprint(minTarget) + `;
	const visible = el => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== "hidden"; };
	const name = el => (el.getAttribute("aria-label") || el.textContent || el.name || el.getAttribute("href") || "").trim().replace(/\s+/g, " ").slice(0, 40);
	// What a tap can land on: the element, or its ::after or ::before
	// when that is positioned over a larger area (a row's stretched title
	// link, or the invisible 44px pad around a short link; see app.css
	// "Tap targets").
	const hitArea = el => {
		let r = el.getBoundingClientRect();
		r = { width: r.width, height: r.height };
		for (const pseudo of ["::after", "::before"]) {
			const p = getComputedStyle(el, pseudo);
			if (p.content === "none" || p.position !== "absolute") continue;
			const cb = (getComputedStyle(el).position !== "static" ? el : el.offsetParent || el).getBoundingClientRect();
			const px = v => parseFloat(v) || 0;
			r = { width: Math.max(r.width, cb.width - px(p.left) - px(p.right)), height: Math.max(r.height, cb.height - px(p.top) - px(p.bottom)) };
		}
		return r;
	};
	const small = new Set();
	for (const el of root.querySelectorAll("a[href], button, input:not([type=hidden]), select, textarea, summary")) {
		let target = el;
		if (el.matches("input[type=radio], input[type=checkbox], input[type=file]")) {
			target = el.closest("label");
			if (!target) continue;
		} else if (el.matches("input, select, textarea") && el.closest("label")) {
			target = el.closest("label"); // a tap on the label lands in the field
		}
		if (el.matches("a") && el.parentElement && el.parentElement.matches("p, li, td, dd, span") &&
			el.parentElement.textContent.trim() !== el.textContent.trim() && !el.closest(".results")) continue;
		// A chart's bars and segments link too, but each figure also has a
		// text link of full size (its label, or "The numbers").
		if (el.closest("svg")) continue;
		// Kept from assistive technology and the keyboard: a mouse's
		// convenience (a strip's arrows), not a tap target.
		if (el.matches('[aria-hidden=true][tabindex="-1"]')) continue;
		// Its opposite: clipped out of sight until the keyboard focuses it
		// (a story's back and next buttons), so no tap lands on it.
		if (getComputedStyle(target).clipPath === "inset(50%)") continue;
		if (!visible(target)) continue;
		const r = hitArea(target);
		if (r.width < min - 0.5 || r.height < min - 0.5) small.add(target.tagName.toLowerCase() + ' "' + name(target) + '" ' + Math.round(r.width) + "x" + Math.round(r.height));
	}
	const unlabeled = [];
	for (const el of root.querySelectorAll("input:not([type=hidden]):not([type=submit]):not([type=button]), select, textarea")) {
		const labelled = el.closest("label") || (el.id && document.querySelector('label[for="' + el.id + '"]')) ||
			el.getAttribute("aria-label") || el.getAttribute("aria-labelledby") || el.getAttribute("title");
		if (!labelled) unlabeled.push(el.tagName.toLowerCase() + "[name=" + el.name + "]");
	}
	const doc = document.documentElement;
	// What makes the page scroll sideways: each element past the screen's
	// right edge whose box (its parent's) isn't, outside anything that
	// clips or scrolls it.
	const wide = [];
	const clips = el => { for (let a = el.parentElement; a && a !== document.body; a = a.parentElement) if (getComputedStyle(a).overflowX !== "visible") return true; return false; };
	if (doc.scrollWidth > doc.clientWidth) for (const el of document.body.querySelectorAll("*")) {
		const r = el.getBoundingClientRect(), p = el.parentElement.getBoundingClientRect();
		if (r.right > doc.clientWidth + 0.5 && (p.right <= doc.clientWidth + 0.5 || el.parentElement === document.body) && r.width > 0 &&
			getComputedStyle(el).position !== "fixed" && !clips(el))
			wide.push(el.tagName.toLowerCase() + [...el.classList].map(c => "." + c).join("") + ' "' + name(el) + '" by ' + Math.round(r.right - doc.clientWidth) + "px");
	}
	// What's drawn off the device pixel grid, so that it looks out of
	// line (app.css, "Device pixels"), at this screen's density and at
	// common phone and laptop ones: whether a width rounds evenly
	// shouldn't hang on the tour's. First, straight-edged SVG shapes (a
	// chart's bars and columns) between device pixels, smoothed: each
	// edge blurs by a different amount and neighbouring colours bleed
	// together. Icons and illustrations are curves, smoothed on purpose;
	// so is a shape with rounded corners, a gradient or a blur, and a
	// backdrop that fills its whole svg.
	const pixels = new Set();
	const densities = [devicePixelRatio, 1.25, 1.5, 1.75, 2.625, 2.75, 3];
	const off = v => densities.some(d => Math.abs(v * d - Math.round(v * d)) > 0.01);
	const label = el => el.tagName.toLowerCase() + [...el.classList].map(c => "." + c).join("");
	const paints = p => p !== "none" && p !== "transparent" && !p.startsWith("url(") && !/^rgba\(.*, 0\)$/.test(p);
	for (const el of root.querySelectorAll("svg rect, svg line")) {
		const svg = el.ownerSVGElement, cs = getComputedStyle(el);
		if (svg.closest("svg.icon, svg.art") || el.hasAttribute("rx") || el.hasAttribute("ry") || !visible(el)) continue;
		if (cs.shapeRendering === "crispedges" || getComputedStyle(svg).filter !== "none") continue;
		if (!paints(el.tagName === "rect" ? cs.fill : cs.stroke)) continue;
		const r = el.getBoundingClientRect(), b = svg.getBoundingClientRect();
		if (r.left === b.left && r.top === b.top && r.right === b.right && r.bottom === b.bottom) continue;
		if (off(r.left) || off(r.top) || off(r.right) || off(r.bottom)) pixels.add(label(svg) + " " + label(el) + ": edges between device pixels");
	}
	// A row of three or more textless painted boxes (a strip's segments)
	// whose gaps, each edge rounded to the device pixel as Chrome paints
	// it, come out at different widths.
	for (const el of root.querySelectorAll("*")) {
		const kids = [...el.children].filter(k => visible(k) && !k.textContent.trim() && paints(getComputedStyle(k).backgroundColor));
		if (kids.length < 3) continue;
		const rs = kids.map(k => k.getBoundingClientRect());
		if (rs.some(r => Math.abs(r.top - rs[0].top) > 0.01 || Math.abs(r.height - rs[0].height) > 0.01)) continue;
		for (const d of densities) {
			const gaps = new Set(rs.slice(1).map((r, i) => Math.round(r.left * d) - Math.round(rs[i].right * d)));
			if (gaps.size > 1) {
				pixels.add(label(el) + ": gaps of " + [...gaps].sort().join(" and ") + " device pixels at " + d + "x");
				break;
			}
		}
	}
	return {
		pixels: [...pixels],
		wide: wide.slice(0, 3),
		overflow: doc.scrollWidth - doc.clientWidth,
		unlabeled,
		noAlt: [...root.querySelectorAll("img")].filter(i => !i.hasAttribute("alt")).length,
		h1: !!document.querySelector("h1"),
		small: [...small],
		spills: ` + spillsIn + `(root === document ? document.body : root),
	};
})`

// spillsIn lists text inside root that sticks out of the sides of the box
// it sits in (the nearest element with a border, background or shadow),
// as a word too long for a chip. Text an overflow rule clips or scrolls
// is meant to. A select whose text can run under its arrow is listed too.
var spillsIn = `(root => {
	const visible = el => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== "hidden"; };
	const name = el => (el.getAttribute("aria-label") || el.textContent || "").trim().replace(/\s+/g, " ").slice(0, 40);
	const boxed = cs => parseFloat(cs.borderLeftWidth) > 0 || cs.backgroundColor !== "rgba(0, 0, 0, 0)" || cs.boxShadow !== "none";
	const spills = [];
	const range = document.createRange();
	for (const el of root.querySelectorAll("*")) {
		const texts = [...el.childNodes].filter(n => n.nodeType === Node.TEXT_NODE && n.textContent.trim());
		if (!texts.length || el.closest("svg") || !visible(el)) continue;
		let box = el, cs = getComputedStyle(el);
		while (box !== document.body && cs.overflowX === "visible" && !boxed(cs)) cs = getComputedStyle(box = box.parentElement);
		if (box === document.body || cs.overflowX !== "visible") continue;
		const b = box.getBoundingClientRect();
		const left = b.left + parseFloat(cs.borderLeftWidth), right = b.right - parseFloat(cs.borderRightWidth);
		let over = 0;
		for (const t of texts) {
			range.selectNodeContents(t);
			for (const r of range.getClientRects()) if (r.width > 0) over = Math.max(over, left - r.left, r.right - right);
		}
		if (over > 0.5) spills.push(el.tagName.toLowerCase() + ' "' + name(el) + '" by ' + Math.ceil(over) + "px");
	}
	// A select's text runs up to its padding, and app.css draws the arrow
	// in it: 10px, as far from the edge as the text is.
	for (const el of root.querySelectorAll("select")) {
		const cs = getComputedStyle(el);
		if (visible(el) && parseFloat(cs.paddingRight) < parseFloat(cs.paddingLeft) + 10) spills.push("select[name=" + el.name + "] under its arrow");
	}
	return spills;
})`

var spillsScript = spillsIn + `(document.body)`

// visit checks the page that's open, as path, then each sheet, menu and
// fold on it.
func (tr *tour) visit(path string) {
	tr.s.t.Helper()
	tr.audit(tr.s, path, "", nil)
	tr.openEach(path, "", "")
}

// foldsJS lists the closed <details> a tap can open, in page order:
// those showing in the page, or inside the one marked open (within). Each
// is marked (data-tour) to find again, and named for its screenshot by
// its data-hook, id or classes, numbered when several share them; of
// those in a list's rows (each row's menu), only the first counts. Each
// comes with its shape (a hash of its elements with their classes, hooks
// and fields, and which are checked, but not their text, links or how
// many times a row repeats) and whether it is in main.
const foldsJS = `(within => {
	const root = within ? document.querySelector('[data-tour="' + within + '"]') : document;
	const visible = el => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== "hidden"; };
	const shape = el => {
		let s = el.tagName;
		for (const a of ["class", "name", "type", "role", "data-hook", "hidden", "open", "disabled"]) {
			if (el.hasAttribute(a)) s += "[" + a + "=" + el.getAttribute(a) + "]";
		}
		if (el.matches("input[type=radio], input[type=checkbox]")) s += "[" + el.value + (el.checked ? "*" : "") + "]";
		const kids = [];
		for (const c of el.children) {
			const k = shape(c);
			if (k !== kids.at(-1)) kids.push(k);
		}
		return s + "(" + kids.join() + ")";
	};
	const hash = str => {
		let h = 2166136261;
		for (let i = 0; i < str.length; i++) h = Math.imul(h ^ str.charCodeAt(i), 16777619);
		return (h >>> 0).toString(36);
	};
	const seen = new Map(), out = [];
	for (const d of root.querySelectorAll("details:not([open])")) {
		const s = d.querySelector(":scope > summary");
		if (!s || !visible(s)) continue;
		const name = (d.dataset.hook || s.dataset.hook || d.id || [...d.classList].join("-") || "details").replace(/[^a-zA-Z0-9-]+/g, "-");
		const n = (seen.get(name) || 0) + 1;
		if (n > 1 && d.closest("li, tr")) continue;
		seen.set(name, n);
		d.dataset.tour ||= String(document.querySelectorAll("[data-tour]").length + 1);
		out.push([d.dataset.tour, n > 1 ? name + "-" + n : name, hash(shape(d)), String(!!d.closest("main"))]);
	}
	return out;
})`

// toggleJS taps a marked <details>' summary, as a person would, and
// reports whether the tap left the page as it was (no navigation).
const toggleJS = `(id => {
	window.tourHere = location.href;
	const d = document.querySelector('[data-tour="' + id + '"]');
	d.querySelector(":scope > summary").click();
	return true;
})`

// idSegment is a row ID in a path (internal/pid).
var idSegment = regexp.MustCompile(`/[a-z2-7]{13}(/|$)`)

// openEach opens, checks and closes each fold within the open one marked
// within ("" for the page), and those inside each in turn. It opens one
// fold of each kind: its name and shape, on the same route (an entry's
// sheets are the same on every entry of its kind and state), or on any
// page for those outside main (the header's menus).
func (tr *tour) openEach(path, within, prefix string) {
	s := tr.s
	s.t.Helper()
	arg, _ := json.Marshal(within)
	folds := step(s, "folds on "+path, chromedp.Evaluate[[][4]string](foldsJS+"("+string(arg)+")"))
	route, _, _ := strings.Cut(path, "?")
	route = idSegment.ReplaceAllString(route, "/{id}$1")
	for _, f := range folds {
		id, name := f[0], prefix+f[1]
		kind := name + " " + f[2]
		if f[3] == "true" {
			kind = route + " " + kind
		}
		if tr.checked[kind] {
			continue
		}
		tr.checked[kind] = true
		arg, _ := json.Marshal(id)
		step(s, "open "+name, chromedp.Evaluate[bool](toggleJS+"("+string(arg)+")"))
		s.settle()
		if !step(s, "still on "+path, chromedp.Evaluate[bool](`window.tourHere === location.href`)) {
			s.t.Errorf("%s %s: opening %s left the page", tr.setup.name, path, name)
			s.open(path)
			return
		}
		root := step(s, "opened "+name, chromedp.Evaluate[bool](`document.querySelector('[data-tour=`+string(arg)+`]').open`))
		if root {
			tr.audit(s, path, name, &id)
			tr.openEach(path, id, name+"~")
			// It shuts at once: with less motion, nothing slides.
			step(s, "close "+name, chromedp.Evaluate[bool](toggleJS+"("+string(arg)+")"))
		}
	}
}

// audit checks what's open: the page, as path, or the fold marked
// within, named fold. It screenshots it when the tour keeps them.
func (tr *tour) audit(s *session, path, fold string, within *string) {
	s.t.Helper()
	root := "document"
	where := tr.setup.name + " " + path
	if within != nil {
		root = `document.querySelector('[data-tour="` + *within + `"]')`
		where += " ~" + fold
	}
	script := tourScript + "(" + root + ")"
	if tr.setup.mobile {
		// Chrome's synthetic mouse moves after a tap show a mouse's
		// controls (app.js, "mouse"), which a phone doesn't.
		script = `(document.documentElement.classList.remove("mouse"), ` + script + `)`
	}
	a := step(s, "audit "+where, chromedp.Evaluate[audit](script))
	a.Axe = s.axe(root)
	if a.Overflow > 0 {
		if why := tr.known(path, fold); why != "" {
			s.t.Logf("%s: scrolls sideways by %dpx (known: %s)", where, a.Overflow, why)
		} else {
			s.t.Errorf("%s: scrolls sideways by %dpx: %v", where, a.Overflow, a.Wide)
		}
	}
	if len(a.Unlabeled) > 0 {
		s.t.Errorf("%s: fields without a label: %v", where, a.Unlabeled)
	}
	if a.NoAlt > 0 {
		s.t.Errorf("%s: %d images without alt", where, a.NoAlt)
	}
	if !a.H1 {
		s.t.Errorf("%s: no h1", where)
	}
	if len(a.Spills) > 0 {
		s.t.Errorf("%s: text out of its box: %v", where, a.Spills)
	}
	if len(a.Axe) > 0 {
		s.t.Errorf("%s: axe: %v", where, a.Axe)
	}
	if len(a.Pixels) > 0 {
		s.t.Errorf("%s: drawn off the device pixel grid: %v", where, a.Pixels)
	}
	if len(a.Small) > 0 {
		if strictTapTargets {
			s.t.Errorf("%s: tap targets under %dpx: %v", where, minTarget, a.Small)
		} else {
			s.t.Logf("%s: %d tap targets under %dpx", where, len(a.Small), minTarget)
		}
	}
	label := path
	if fold != "" {
		label += " ~" + fold
	}
	tr.rep.add(tr.setup.name, label, a)
	if tr.shots == "" {
		return
	}
	dir := filepath.Join(tr.shots, tr.setup.name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	slug := strings.Trim(regexp.MustCompile(`[^a-zA-Z0-9]+`).ReplaceAllString(path, "_"), "_")
	if slug == "" {
		slug = "home"
	}
	if fold != "" {
		slug += "~" + fold
	}
	png := step(s, "screenshot "+where, chromedp.CaptureScreenshot())
	if err := os.WriteFile(filepath.Join(dir, slug+".png"), png, 0o644); err != nil {
		s.t.Fatal(err)
	}
	if fold != "" {
		return
	}
	// The tab bar is fixed to the screen; in a full-page shot it would
	// sit in the middle of the page. Unfix it from script (an injected
	// <style> is blocked by the CSP), but not the side rail it becomes
	// on a wide screen, which a full page shows down its side.
	step(s, "unfix the tab bar", chromedp.Evaluate[bool](`(() => {
		const n = document.querySelector("nav.tabs");
		if (n && !matchMedia("(min-width: 60rem)").matches) n.style.position = "static";
		return true;
	})()`))
	png = step(s, "full screenshot "+where, chromedp.FullScreenshot(100))
	if err := os.WriteFile(filepath.Join(dir, slug+".full.png"), png, 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// report collects the tour's findings for report.txt.
type report struct {
	mu    sync.Mutex
	lines map[string][]string // setup → lines
}

func (r *report) add(setup, path string, a audit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lines == nil {
		r.lines = map[string][]string{}
	}
	var f []string
	if a.Overflow > 0 {
		f = append(f, fmt.Sprintf("  scrolls sideways by %dpx", a.Overflow))
	}
	for _, u := range a.Unlabeled {
		f = append(f, "  no label: "+u)
	}
	if a.NoAlt > 0 {
		f = append(f, fmt.Sprintf("  %d images without alt", a.NoAlt))
	}
	if !a.H1 {
		f = append(f, "  no h1")
	}
	for _, sm := range a.Small {
		f = append(f, "  small tap target: "+sm)
	}
	for _, sp := range a.Spills {
		f = append(f, "  spills out of its box: "+sp)
	}
	for _, x := range a.Axe {
		f = append(f, "  axe: "+x)
	}
	for _, p := range a.Pixels {
		f = append(f, "  off the device pixel grid: "+p)
	}
	if len(f) > 0 {
		r.lines[setup] = append(r.lines[setup], path+"\n"+strings.Join(f, "\n"))
	}
}

// save writes every setup's findings so far, so the last setup to finish
// writes them all.
func (r *report) save(path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return os.WriteFile(path, []byte(r.text()), 0o644)
}

func (r *report) text() string {
	var b strings.Builder
	setups := make([]string, 0, len(r.lines))
	for k := range r.lines {
		setups = append(setups, k)
	}
	sort.Strings(setups)
	for _, k := range setups {
		fmt.Fprintf(&b, "== %s\n%s\n\n", k, strings.Join(r.lines[k], "\n"))
	}
	if b.Len() == 0 {
		return "Nothing found.\n"
	}
	return b.String()
}
