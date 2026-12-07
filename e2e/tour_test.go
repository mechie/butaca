package e2e

import (
	"context"
	"fmt"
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

// tourSkip are GET routes the tour doesn't visit: files rather than
// pages, OAuth's consent, which needs a registered client, and the old
// year pages, which redirect to Stats.
var tourSkip = []string{
	"/manifest.webmanifest", "/sw.js", "/covers/{name}", "/photos/{name}", "/export/{format}",
	"/oauth/authorize", "/add/thumb", "/steam",
}

// tourExtra are pages the crawl wouldn't reach from links alone.
var tourExtra = []string{
	"/add?type=movie&q=Lighthouse", // a search: the providers fail fast, see closedURL
	"/share?text=Night%20Ferry",
	"/library?status=done&type=game", // the demo's saved view, with its delete link
	"/library?q=zzzz",                // nothing matches: its illustration
	"/backlog?type=live_event",       // an empty backlog: its illustration
	"/offline",                       // the service worker's fallback
	"/add/local?type=movie&q=night",  // app.js asks it as a title is typed
}

// tourEvery are routes the tour visits at every URL it finds, not only
// the first: each of the demo's review items is a different case, and so
// is each collection (the user's own, or shared from a provider).
var tourEvery = []string{"/review/{id}", "/collections/{id}"}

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
		s.open("/library?q=" + url.QueryEscape(title))
		entry := step(s, "entry of "+title, chromedp.Evaluate[string](`[...document.querySelectorAll("a[href^='/entries/']")]
			.map(a => a.getAttribute("href")).find(h => /^\/entries\/[a-z2-7]+$/.test(h)) || ""`))
		if entry == "" {
			s.t.Errorf("tour: no entry for %s", title)
			continue
		}
		s.open(entry)
		if done := s.attr(topDone, "href"); done != "" {
			out = append(out, done)
		}
	}
	return out
}

type tourSetup struct {
	name          string
	width, height int64
	mobile        bool
	dark          bool
	locale        string
}

var tourSetups = []tourSetup{
	{name: "phone-light-en", width: screenW, height: screenH, mobile: true, locale: "en"},
	{name: "phone-dark-ca", width: screenW, height: screenH, mobile: true, dark: true, locale: "ca"},
	{name: "small-phone-ca", width: 320, height: 640, mobile: true, locale: "ca"},
	{name: "desktop-en", width: 1280, height: 800, locale: "en"},
}

// TestTour visits every page with the demo library in several setups
// and checks what a person would trip over: errors, sideways scrolling,
// unlabelled fields, images without alt text, pages without a heading,
// and controls too small to tap. With BUTACA_QA_SHOTS=DIR it also saves
// screenshots and a report there (make qa).
func TestTour(t *testing.T) {
	shots := os.Getenv("BUTACA_QA_SHOTS")
	routes := getRoutes(t)
	var rep report
	for _, setup := range tourSetups {
		t.Run(setup.name, func(t *testing.T) {
			s := start(t, seeded)
			s.emulate(setup)
			if setup.locale != "en" {
				s.open("/settings")
				s.tapToLoad("input[name=locale][value=" + setup.locale + "] + span")
			}
			pages := append(s.crawl(routes), s.doneSheets()...)
			for _, p := range pages {
				s.tourPage(setup, p, shots, &rep)
			}
			// A missing entry is the 404 page, toured like any other.
			res := step(s, "open a missing entry", chromedp.NavigateResponse(s.base+"/entries/999999"))
			if res.Status != 404 {
				t.Errorf("missing entry: HTTP %d, want 404", res.Status)
			}
			s.settle()
			s.takeProblems() // the 404 itself
			s.auditPage(setup, "/entries/999999", shots, &rep)
		})
	}
	t.Cleanup(func() {
		if shots == "" {
			return
		}
		if err := os.WriteFile(filepath.Join(shots, "report.txt"), []byte(rep.String()), 0o644); err != nil {
			t.Error(err)
		}
		t.Logf("screenshots and report.txt in %s", shots)
	})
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
// page until it has one URL for every route, plus tourExtra and an entry page for each of tourEntries. IDs
// come from links, never from guesses.
func (s *session) crawl(routes []string) []string {
	s.t.Helper()
	res := make([]*regexp.Regexp, len(routes))
	for i, r := range routes {
		res[i] = routeRegexp(r)
	}
	chosen := map[string]string{} // route → URL
	var order []string
	add := func(u string) {
		if !slices.Contains(order, u) {
			order = append(order, u)
		}
	}
	queue := append([]string{"/"}, tourExtra...)
	for _, title := range tourEntries {
		queue = append(queue, "/library?q="+url.QueryEscape(title))
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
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
			.concat([...document.querySelectorAll("form[method=get]:has(select[required])")].map(f => {
				// A form that picks one of a list (a person to merge): its first pick.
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
				queue = append(queue, p)
			}
			// A literal route (/people/new) wins over a pattern (/people/{id}),
			// as in the app's mux.
			literal := slices.Contains(routes, path)
			for i, re := range res {
				if literal && routes[i] != path {
					continue
				}
				if _, ok := chosen[routes[i]]; (!ok || slices.Contains(tourEvery, routes[i]) && query == "") && re.MatchString(path) {
					chosen[routes[i]] = p
					add(p)
					queue = append(queue, p)
				}
			}
		}
	}
	for _, r := range routes {
		if _, ok := chosen[r]; !ok {
			s.t.Errorf("tour: no link leads to %s with the demo library: link to it, seed what it needs, or add it to tourSkip", r)
		}
	}
	for _, e := range tourExtra {
		add(e)
	}
	return order
}

// emulate sets the screen and colour scheme for a setup.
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
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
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
}

// tourScript measures the page. Tap targets: links, buttons, fields,
// summaries, and the labels of radios and checkboxes (the chips), but
// not links inside running text, which may be small (WCAG 2.5.8's
// inline exception).
var tourScript = `(() => {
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
	for (const el of document.querySelectorAll("a[href], button, input:not([type=hidden]), select, textarea, summary")) {
		let target = el;
		if (el.matches("input[type=radio], input[type=checkbox], input[type=file]")) {
			target = el.closest("label");
			if (!target) continue;
		}
		if (el.matches("a") && el.parentElement && el.parentElement.matches("p, li, td, dd, span") &&
			el.parentElement.textContent.trim() !== el.textContent.trim() && !el.closest(".results")) continue;
		// A chart's bars and segments link too, but each figure also has a
		// text link of full size (its label, or "The numbers").
		if (el.closest("svg")) continue;
		if (!visible(target)) continue;
		const r = hitArea(target);
		if (r.width < min - 0.5 || r.height < min - 0.5) small.add(target.tagName.toLowerCase() + ' "' + name(target) + '" ' + Math.round(r.width) + "x" + Math.round(r.height));
	}
	const unlabeled = [];
	for (const el of document.querySelectorAll("input:not([type=hidden]):not([type=submit]):not([type=button]), select, textarea")) {
		const labelled = el.closest("label") || (el.id && document.querySelector('label[for="' + el.id + '"]')) ||
			el.getAttribute("aria-label") || el.getAttribute("aria-labelledby") || el.getAttribute("title");
		if (!labelled) unlabeled.push(el.tagName.toLowerCase() + "[name=" + el.name + "]");
	}
	const doc = document.documentElement;
	return {
		overflow: doc.scrollWidth - doc.clientWidth,
		unlabeled,
		noAlt: [...document.querySelectorAll("img")].filter(i => !i.hasAttribute("alt")).length,
		h1: !!document.querySelector("h1"),
		small: [...small],
		spills: ` + spillsScript + `,
	};
})()`

// spillsScript lists text that sticks out of the sides of the box it sits
// in (the nearest element with a border, background or shadow), as a word
// too long for a chip. Text an overflow rule clips or scrolls is meant to.
var spillsScript = `(() => {
	const visible = el => { const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== "hidden"; };
	const name = el => (el.getAttribute("aria-label") || el.textContent || "").trim().replace(/\s+/g, " ").slice(0, 40);
	const boxed = cs => parseFloat(cs.borderLeftWidth) > 0 || cs.backgroundColor !== "rgba(0, 0, 0, 0)" || cs.boxShadow !== "none";
	const spills = [];
	const range = document.createRange();
	for (const el of document.body.querySelectorAll("*")) {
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
	return spills;
})()`

// tourPage opens one page, checks it, and saves its screenshots.
func (s *session) tourPage(setup tourSetup, path, shots string, rep *report) {
	s.t.Helper()
	s.open(path)
	s.auditPage(setup, path, shots, rep)
}

// auditPage checks the page that's open, as path, and screenshots it.
func (s *session) auditPage(setup tourSetup, path, shots string, rep *report) {
	s.t.Helper()
	a := step(s, "audit "+path, chromedp.Evaluate[audit](tourScript))
	where := setup.name + " " + path
	if a.Overflow > 0 {
		s.t.Errorf("%s: scrolls sideways by %dpx", where, a.Overflow)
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
	if len(a.Small) > 0 {
		if strictTapTargets {
			s.t.Errorf("%s: tap targets under %dpx: %v", where, minTarget, a.Small)
		} else {
			s.t.Logf("%s: %d tap targets under %dpx", where, len(a.Small), minTarget)
		}
	}
	rep.add(setup.name, path, a)
	if shots == "" {
		return
	}
	dir := filepath.Join(shots, setup.name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	slug := strings.Trim(regexp.MustCompile(`[^a-zA-Z0-9]+`).ReplaceAllString(path, "_"), "_")
	if slug == "" {
		slug = "home"
	}
	png := step(s, "screenshot "+path, chromedp.CaptureScreenshot())
	if err := os.WriteFile(filepath.Join(dir, slug+".png"), png, 0o644); err != nil {
		s.t.Fatal(err)
	}
	// The tab bar is fixed to the screen; in a full-page shot it would
	// sit in the middle of the page. Unfix it from script: an injected
	// <style> is blocked by the CSP.
	step(s, "unfix the tab bar", chromedp.Evaluate[bool](`(() => { const n = document.querySelector("nav.tabs"); if (n) n.style.position = "static"; return true; })()`))
	png = step(s, "full screenshot "+path, chromedp.FullScreenshot(100))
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
	if len(f) > 0 {
		r.lines[setup] = append(r.lines[setup], path+"\n"+strings.Join(f, "\n"))
	}
}

func (r *report) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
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
