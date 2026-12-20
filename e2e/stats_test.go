package e2e

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// Stats: the tab opens this year's review; All time and the year picker
// lead to each year's review, whose people and type bars lead to their
// titles in the Library.
func TestStats(t *testing.T) {
	s := start(t)
	finished := func(typ, title, y, m, with string) string {
		t.Helper()
		s.addByHand(typ, title, "done", "")
		s.setDate("main", "finished", y, m, "")
		if with != "" {
			s.typeIn(`input[name=companions]`, with)
		}
		s.tapToLoad(saveForm)
		return s.entryID()
	}
	movie := finished("movie", "Amber Coast", "2025", "6", "Sam")
	book := finished("book", "The Hollow Bell", "2024", "2", "")
	game := finished("game", "Starlit Forge", "2024", "11", "")

	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	boardGame := s.entryID()
	form := `form[action="/entries/` + boardGame + `/plays"]`
	s.tap(`details:has(` + form + `) summary`)
	s.set(form+` input[name=date]`, "2025-05-10")
	s.tap(form + ` label:has(input[value=coop_win]) span`)
	s.typeIn(form+` input[name=players]`, "Jordan")
	s.tapToLoad(form + ` [data-hook=save]`)

	s.open("/")
	s.tapToLoad(`[data-hook=tabs] a[href="/stats"]`)
	if s.count(`[data-hook=year-pick] > summary.on`) != 1 {
		t.Error("Stats doesn't open on a year")
	}
	s.tapToLoad(`[data-hook=stats-switch] a[href="/stats/all"]`)
	s.wantText(`[data-hook=stats-switch] a[aria-current="page"]`, "All time")

	s.tapToLoad(`#years a[href="/stats/2025"]`)
	s.wantText(`[data-hook=year-pick] > summary`, "2025")
	s.wantText("[data-hook=headline] strong", "2")
	if s.count(`#best a[href="/entries/`+movie+`"]`) != 0 {
		t.Error("an unscored movie is among the year's best")
	}
	s.wantContains("#numbers", "Won, 1 of 1")
	// Month by month: the movie, finished in June, is the only finish.
	if s.count(`#months svg.months[role=img]`) != 1 {
		t.Error("no month chart")
	}
	s.wantContains("#months [data-hook=busiest]", "June, with 1 title finished")
	people := `#people a[href^="/library?companion="]`
	if got := s.texts(people); !slices.Equal(got, []string{"Jordan", "Sam"}) {
		t.Errorf("people: %q", got)
	}
	if hrefs := s.attrs(people, "href"); len(hrefs) == 2 {
		s.tapToLoad(`#people a[href="` + hrefs[1] + `"]`)
		if s.count(row(movie)) != 1 || s.count(row(boardGame)) != 0 {
			t.Errorf("Sam's titles in 2025 (%s)", s.path())
		}
	}

	// The year picker leads to the other years; everything from a year
	// goes to the Library by type, and a type's bar to its titles.
	s.open("/stats/2025")
	s.tap(`[data-hook=year-pick] > summary`)
	s.tapToLoad(`[data-hook=year-pick] a[href="/stats/2024"]`)
	s.wantText(`[data-hook=year-pick] > summary`, "2024")
	s.tapToLoad(`#by-type a[href^="/library?year_from="]`)
	if p := s.path(); p != "/library?year_from=2024&year_to=2024&sort=type" {
		t.Errorf("everything from 2024 went to %s", p)
	}
	if got := s.texts("[data-hook=group]"); !slices.Equal(got, []string{"Books · 1", "Games · 1"}) {
		t.Errorf("2024's groups: %q", got)
	}
	for _, id := range []string{book, game} {
		if s.count(row(id)) != 1 {
			t.Errorf("entry %s missing from 2024", id)
		}
	}
	if s.count(row(movie)) != 0 {
		t.Error("the 2025 movie shows in 2024")
	}
	// Wrapped, offered for a past year, opens as a story: a tap moves on
	// a card, the close button goes back to the year, and each card
	// shares its picture, people's names hidden by default.
	s.open("/stats/2025")
	year := s.behind()
	s.tapToLoad(`[data-hook=wrapped]`)
	if s.path() != "/stats/2025/wrapped" || s.count(`.wrapped.playing #year.current`) != 1 {
		t.Fatalf("Wrapped didn't open as a story on its first card (%s)", s.path())
	}
	s.tap(`#year.current h2 span`)
	if s.count(`#year.current`) != 0 || s.count(`.story-card.current`) != 1 {
		t.Error("a tap didn't move to the next card")
	}
	// Escape shuts a card's open share sheet, and only that, however
	// often it's pressed while the sheet slides shut.
	s.tap(`.story-card.current [data-hook=share] > summary`)
	if s.count(`.story-card.current [data-hook=share][open]`) != 1 {
		t.Fatal("the share sheet didn't open")
	}
	step(s, "press Escape twice", chromedp.KeyEvent(kb.Escape+kb.Escape))
	s.eventually("Escape to shut the share sheet", func(ctx context.Context) bool {
		open, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!!document.querySelector(".story-card.current [data-hook=share][open]")`))
		return err == nil && !open
	})
	if s.count(`.wrapped.playing`) != 1 {
		t.Error("Escape on the share sheet closed the story too")
	}
	s.tap(`[data-story-close]`)
	s.wantPlace("the story closed", "/stats/2025", year)
	s.open("/stats/2025/wrapped#people")
	s.tap(`#people [data-hook=share] > summary`)
	if a := s.attr(`#people form[data-share]`, "action"); a != "/stats/2025/wrapped/people.jpg" {
		t.Errorf("the people card shares %q", a)
	}
	if s.count(`#people input[name=names][value=hide]:checked`) != 1 {
		t.Error("names aren't hidden by default")
	}
	// Showing or hiding names redraws the preview, dimmed while the new
	// picture is on the way.
	const preview = `#people .story-preview`
	shows := func(names string) {
		t.Helper()
		s.eventually("the preview with names="+names, func(ctx context.Context) bool {
			ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => {
				const i = document.querySelector("`+preview+`");
				return i.complete && i.naturalWidth > 0 && !i.classList.contains("stale") && (new URL(i.currentSrc).searchParams.get("names") || "") === "`+names+`";
			})()`))
			return err == nil && ok
		})
	}
	shows("hide")
	redraw := s.hold(func(r *http.Request) bool {
		return r.URL.Path == "/stats/2025/wrapped/people.jpg" && r.Header.Get("Sec-Fetch-Dest") == "image"
	})
	s.tap(`#people input[name=names]`)
	if s.count(preview+`.stale`) != 1 {
		t.Error("the old preview isn't dimmed while the new one is drawn")
	}
	redraw()
	shows("")
	s.tap(`#people input[name=names]`)
	shows("hide")
	// This browser's share menu takes no files, so the picture is saved,
	// its button busy until it has arrived.
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(s.ctx, stepTimeout)
	defer cancel()
	saves := chromedp.Events(ctx, browser.DownloadWillBegin)
	done := chromedp.Events(ctx, browser.DownloadProgress)
	step(s, "allow downloads", chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
		_, err := chromedp.Call(ctx, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
			Behavior:         browser.SetDownloadBehaviorBehaviorAllowAndName,
			BrowserContextID: chromedp.FromContext(s.ctx).BrowserContextID,
			DownloadPath:     dir,
			EventsEnabled:    new(true),
		})
		return err
	}))
	// The download's own request, not the preview's image.
	names := make(chan string, 1)
	release := s.hold(func(r *http.Request) bool {
		if r.URL.Path != "/stats/2025/wrapped/people.jpg" || r.Header.Get("Sec-Fetch-Dest") != "empty" {
			return false
		}
		select {
		case names <- r.URL.Query().Get("names"):
		default:
		}
		return true
	})
	s.tap(`#people form[data-share] button`)
	select {
	case n := <-names:
		if n != "hide" {
			t.Errorf("the picture was downloaded with names=%q, not hidden", n)
		}
	case <-time.After(stepTimeout):
		t.Fatal("the picture's download request never came")
	}
	if s.count(`#people form[data-share] button.busy`) != 1 {
		t.Error("the button isn't busy while its picture is on the way")
	}
	release()
	for ev, err := range saves {
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(ev.SuggestedFilename, "butaca-2025-") || !strings.HasSuffix(ev.SuggestedFilename, "-people.jpg") {
			t.Errorf("the people card saved as %q", ev.SuggestedFilename)
		}
		break
	}
	for ev, err := range done {
		if err != nil {
			t.Fatal(err)
		}
		if ev.State == browser.DownloadProgressStateInProgress {
			continue
		}
		if b, _ := os.ReadFile(filepath.Join(dir, ev.GUID)); ev.State != browser.DownloadProgressStateCompleted || !bytes.HasPrefix(b, []byte("\xff\xd8")) {
			t.Errorf("the people card's picture: %s, %d bytes", ev.State, len(b))
		}
		break
	}
	if s.count(`#people form[data-share] button.busy`) != 0 {
		t.Error("the button is still busy after its picture was saved")
	}
	s.open("/stats/2025")
	s.tapToLoad(`#by-type a[href^="/library?type=movie"]`)
	if s.count(row(movie)) != 1 || s.count(row(book)) != 0 || s.count(row(boardGame)) != 0 {
		t.Errorf("2025's movies on %s", s.path())
	}
}

// Where the share menu takes files, a card's picture is fetched before
// the tap that shares it: also when its preview arrived while the sheet
// was shut, again when names are hidden or shown, and once a preview
// that failed is tried again.
func TestWrappedShareMenu(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "6", "")
	s.typeIn(`input[name=companions]`, "Sam")
	s.tapToLoad(saveForm)
	step(s, "a share menu that takes files", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
			Source: `navigator.canShare = () => true; navigator.share = d => { window.sharedFile = d.files[0].name; return Promise.resolve(); };`,
		})
		return err
	}))
	release := s.hold(func(r *http.Request) bool {
		return r.URL.Path == "/stats/2025/wrapped/people.jpg"
	})
	s.open("/stats/2025/wrapped#people")
	fetches := func(file string) int {
		return int(s.numbers(`[performance.getEntriesByType("resource").filter(e => e.initiatorType === "fetch" && e.name.endsWith("/` + file + `")).length]`)[0])
	}
	fetched := func() int { return fetches("people.jpg?names=hide") }
	shows := func() {
		t.Helper()
		s.eventually("the preview", func(context.Context) bool {
			return s.count(`#people .story-preview:not(.stale)`) == 1 &&
				s.numbers(`[document.querySelector("#people .story-preview").naturalWidth]`)[0] > 0
		})
	}
	s.tap(`[data-story-pause]`)
	const summary = `#people.current [data-hook=share] > summary`
	shut := func() {
		t.Helper()
		step(s, "Escape", chromedp.KeyEvent(kb.Escape))
		s.eventually("the sheet to shut", func(context.Context) bool {
			return s.count(`#people [data-hook=share][open]`) == 0
		})
	}
	s.tap(summary)
	shut()
	release()
	shows()
	if n := fetched(); n != 0 {
		t.Errorf("%d fetches for a sheet that's shut", n)
	}
	s.tap(summary)
	s.eventually("the file of a preview that was already there", func(context.Context) bool { return fetched() == 1 })

	block := func(on bool) {
		t.Helper()
		step(s, "block pictures", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			var p network.SetBlockedURLsParams
			if on {
				p.URLPatterns = []*network.BlockPattern{{URLPattern: "*://*:*/stats/2025/wrapped/people.jpg", Block: true}}
			}
			_, err := cdp.Call(ctx, tg, network.SetBlockedURLs, p)
			return err
		}))
	}
	// Its first load, so the browser has no copy to show instead.
	block(true)
	s.tap(`#people input[name=names]`)
	s.eventually("the preview to fail", func(context.Context) bool {
		return s.count(`#people .story-preview:not(.stale)`) == 1 &&
			s.numbers(`[(i => i.complete && !i.naturalWidth ? 1 : 0)(document.querySelector("#people .story-preview"))]`)[0] == 1
	})
	shut()
	block(false)
	s.tap(summary)
	shows()
	s.eventually("the file of the preview tried again", func(context.Context) bool { return fetches("people.jpg") == 1 })

	s.tap(`#people input[name=names]`)
	s.eventually("the file to be fetched again with its preview", func(context.Context) bool { return fetched() == 2 })

	s.tap(`#people form[data-share] button`)
	s.eventually("the picture to be shared", func(context.Context) bool {
		return s.numbers(`[/-people\.jpg$/.test(window.sharedFile || "") ? 1 : 0]`)[0] == 1
	})
	if n := fetched(); n != 2 {
		t.Errorf("sharing fetched the picture again (%d times)", n)
	}
}

// The story goes on by itself when a card's time is up, waits under a
// finger, a sheet and Pause, and stays on the last card.
func TestWrappedPlays(t *testing.T) {
	s := start(t)
	for _, w := range []struct{ title, m, d string }{{"Amber Coast", "3", "4"}, {"Paper Moons", "9", "10"}} {
		s.addByHand("movie", w.title, "done", "")
		s.setDate("main", "finished", "2025", w.m, w.d)
		s.tapToLoad(saveForm)
	}
	s.open("/stats/2025/wrapped")
	const pause = `[data-story-pause]`
	card := func() string { return s.attr(`.story-card.current`, "id") }
	// mark is how many marks fill, and whether the one that does is running.
	mark := func() []float64 {
		return s.numbers(`(() => {
			const m = document.getAnimations().filter(a => a.animationName === "story-time");
			return [m.length, m.some(a => a.playState === "running") ? 1 : 0];
		})()`)
	}
	runs := func(what string, want float64) {
		t.Helper()
		s.eventually(what, func(context.Context) bool { return slices.Equal(mark(), []float64{1, want}) })
	}
	timeUp := func() {
		t.Helper()
		step(s, "the card's time is up", chromedp.Evaluate[bool](`document.getAnimations().find(a => a.animationName === "story-time").finish(); true`))
	}
	first := card()
	runs("the first card's time to run", 1)
	timeUp()
	s.eventually("the next card", func(context.Context) bool { return card() != first })
	second := card()

	at := s.numbers(`(r => [r.x + r.width * 0.8, r.y + r.height * 0.5])(document.querySelector(".story-card.current").getBoundingClientRect())`)
	step(s, "a finger down", touch(input.DispatchTouchEventTypeTouchStart, at[0], at[1]))
	runs("the time to wait under a finger", 0)
	time.Sleep(500 * time.Millisecond) // longer than a tap
	step(s, "the finger up", touch(input.DispatchTouchEventTypeTouchEnd, 0, 0))
	runs("the time to run again", 1)
	if card() != second {
		t.Error("letting go of a held card moved on")
	}

	s.tap(`.story-card.current [data-hook=share] > summary`)
	runs("the time to wait for a sheet", 0)
	step(s, "Escape", chromedp.KeyEvent(kb.Escape))
	s.eventually("the sheet to shut", func(context.Context) bool { return s.count(`[data-hook=share][open]`) == 0 })

	label := s.attr(pause, "aria-label")
	s.tap(pause)
	runs("the time to stop", 0)
	if s.attr(pause, "aria-label") == label {
		t.Errorf("paused, the button still says %q", label)
	}
	step(s, "the next card, paused", chromedp.KeyEvent(kb.ArrowRight))
	runs("the next card to stay paused", 0)
	s.tap(pause)
	runs("the time to run once played", 1)

	for range s.count(`.story-card`) {
		step(s, "on", chromedp.KeyEvent(kb.ArrowRight))
	}
	if card() != "end" || mark()[0] != 0 {
		t.Errorf("the last card, %s, has %v marks filling", card(), mark()[0])
	}
	if got := s.attr(pause, "aria-label"); got == label {
		t.Errorf("on the last card the button says %q", got)
	}
	s.tap(pause)
	runs("the story to play again", 1)
	if card() != first {
		t.Errorf("played again from %s, want %s", card(), first)
	}

	// Following a card's link stops the time, so Back finds its card.
	for s.count(`.story-card.current a.story-pic`) == 0 {
		step(s, "on", chromedp.KeyEvent(kb.ArrowRight))
	}
	step(s, "a link that goes nowhere yet", chromedp.Evaluate[bool](`(() => {
		const a = document.querySelector(".story-card.current a.story-pic");
		a.addEventListener("click", ev => ev.preventDefault());
		return true;
	})()`))
	step(s, "open the link in a tab of its own", chromedp.Evaluate[bool](`document.querySelector(".story-card.current a.story-pic")
		.dispatchEvent(new MouseEvent("click", {bubbles: true, cancelable: true, ctrlKey: true})); true`))
	if !slices.Equal(mark(), []float64{1, 1}) {
		t.Error("the time stopped for a link opened in another tab")
	}
	s.tap(`.story-card.current a.story-pic`)
	runs("the time to wait as a link is followed", 0)

	// Swiping down goes back to the year, from the page opened on its own.
	step(s, "swipe down", chromedp.Steps(
		touch(input.DispatchTouchEventTypeTouchStart, at[0], at[1]),
		touch(input.DispatchTouchEventTypeTouchMove, at[0], at[1]+80),
		touch(input.DispatchTouchEventTypeTouchMove, at[0], at[1]+160),
		touch(input.DispatchTouchEventTypeTouchEnd, 0, 0),
	))
	s.eventually("the year in review", func(context.Context) bool { return s.path() == "/stats/2025" })
}

// With reduced motion the story starts paused, its first card marked.
func TestWrappedReducedMotion(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "6", "")
	s.tapToLoad(saveForm)
	s.emulate(tourSetup{name: "reduced motion", width: screenW, height: screenH, mobile: true})
	s.open("/stats/2025/wrapped")
	if s.count(`.wrapped.playing.paused.waiting`) != 1 {
		t.Error("the story plays by itself with reduced motion")
	}
	s.tap(`[data-story-pause]`)
	if s.count(`.wrapped.playing:not(.paused, .waiting)`) != 1 {
		t.Error("the story doesn't play when asked to")
	}
}

// The last card's sheet shares every card's picture at once, with names
// as its box says.
func TestWrappedShareAll(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "6", "")
	s.typeIn(`input[name=companions]`, "Sam")
	s.tapToLoad(saveForm)
	step(s, "a share menu that takes files", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
			Source: `navigator.canShare = () => true; navigator.share = d => { window.shared = d.files.length; return Promise.resolve(); };`,
		})
		return err
	}))
	s.open("/stats/2025/wrapped#end")
	s.tap(`#end.current [data-hook=share] > summary`)
	cards := s.count(`.story-card`)
	s.wantText(`[data-share-all]`, fmt.Sprintf("Share all %d cards", cards))
	// Too slow for the share menu, it's the zip that's saved.
	zips := make(chan string, 1)
	release := s.hold(func(r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/wrapped.zip") {
			select {
			case zips <- r.URL.RawQuery:
			default:
			}
		}
		return strings.HasSuffix(r.URL.Path, "/year.jpg") && r.Header.Get("Sec-Fetch-Dest") == "empty"
	})
	s.tap(`[data-share-all]`)
	select {
	case q := <-zips:
		if q != "names=hide" {
			t.Errorf("the zip was asked for with %q", q)
		}
	case <-time.After(stepTimeout):
		t.Error("no zip when the pictures are slow")
	}
	release()
	s.eventually("the button to be ready again", func(context.Context) bool { return s.count(`[data-share-all].busy`) == 0 })
	s.tap(`[data-share-all]`)
	s.eventually("every card to be shared", func(context.Context) bool {
		return int(s.numbers(`[window.shared || 0]`)[0]) == cards
	})
}

// Hiding names can't be switched while a preview is drawn or a picture is
// shared, so what's shared is what the sheet shows.
func TestWrappedNamesWait(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "6", "")
	s.typeIn(`input[name=companions]`, "Sam")
	s.tapToLoad(saveForm)
	step(s, "a share menu that stays open", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
			Source: `navigator.canShare = () => true; navigator.share = () => new Promise(r => { window.shutMenu = r; });`,
		})
		return err
	}))
	s.open("/stats/2025/wrapped#people")
	const box = `#people input[name=names]`
	wait := func(what string, busy, checked int) {
		t.Helper()
		s.eventually(what, func(context.Context) bool {
			return s.count(`#people label[aria-busy=true]`) == busy && s.count(box+`:checked`) == checked
		})
	}
	space := func() {
		t.Helper()
		step(s, "Space", chromedp.KeyEvent(" "))
	}
	s.tap(`#people.current [data-hook=share] > summary`)
	s.eventually("the preview", func(context.Context) bool {
		return s.numbers(`[document.querySelector("#people .story-preview").naturalWidth]`)[0] > 0
	})
	release := s.hold(func(r *http.Request) bool {
		return r.URL.Path == "/stats/2025/wrapped/people.jpg"
	})
	s.tap(box)
	wait("the box to wait for the preview", 1, 0)
	space()
	wait("the box to stay as it was", 1, 0)
	release()
	wait("the box once the preview shows", 0, 0)

	s.tap(`#people form[data-share] button`)
	s.eventually("the share menu", func(context.Context) bool { return s.numbers(`[window.shutMenu ? 1 : 0]`)[0] == 1 })
	wait("the box to wait for the share", 1, 0)
	s.numbers(`[document.querySelector("` + box + `").focus() || 0]`)
	space()
	wait("the box to stay as it was", 1, 0)
	s.numbers(`[window.shutMenu() || 0]`)
	wait("the box once it's shared", 0, 0)
	space()
	wait("the box to switch again", 0, 1)
}

// Wrapped's covers all load as it starts playing, and an entry opened
// from a card links back to that card, playing.
func TestWrappedBackToCard(t *testing.T) {
	s := start(t)
	for _, w := range []struct{ title, m, d string }{{"Amber Coast", "3", "4"}, {"Paper Moons", "9", "10"}} {
		s.addByHand("movie", w.title, "done", "")
		s.setDate("main", "finished", "2025", w.m, w.d)
		s.tapToLoad(saveForm)
	}
	s.open("/stats/2025/wrapped")
	if n := s.count(`.story-pic img[loading=lazy]`); n != 0 {
		t.Errorf("%d covers wait for their card to load", n)
	}
	card := s.attr(`.story-card:has(a.story-pic[href^="/entries/"])`, "id")
	s.open("/stats/2025")
	s.open("/stats/2025/wrapped#" + card)
	s.tap(`[data-story-pause]`)
	s.tapToLoad(`#` + card + ` a.story-pic[href^="/entries/"]`)
	back := `a[data-back][href="/stats/2025/wrapped#` + card + `"]`
	s.wantText(back, "Wrapped 2025")
	s.tapToLoad(back)
	if s.count(`.wrapped.playing #`+card+`.current`) != 1 {
		t.Errorf("back from the entry, Wrapped isn't on the %s card (%s)", card, s.path())
	}
}

// On a phone taller than a card, Wrapped's card is the whole screen, the
// marks over its top; on one no taller, it keeps its shape under them.
func TestWrappedFillsThePhone(t *testing.T) {
	for _, c := range []struct {
		h    int64
		fill bool
	}{{915, true}, {700, false}} {
		t.Run(fmt.Sprint(c.h), func(t *testing.T) {
			s := start(t, withViewport(412, c.h))
			s.addByHand("movie", "Amber Coast", "done", "")
			s.setDate("main", "finished", "2025", "3", "4")
			s.tapToLoad(saveForm)
			s.open("/stats/2025")
			s.open("/stats/2025/wrapped")
			if got := s.count(`.wrapped.fill`) == 1; got != c.fill {
				t.Errorf("laid out to fill the screen: %v, want %v", got, c.fill)
			}
			// the card's top and height, the bar's bottom, the screen's height
			got := s.numbers(`(() => {
				const r = document.querySelector('.story-card.current').getBoundingClientRect();
				const b = document.querySelector('.story-bar').getBoundingClientRect();
				return [r.top, r.height, b.bottom, innerHeight];
			})()`)
			if fills := got[0] == 0 && math.Abs(got[1]-got[3]) <= 1; fills != c.fill {
				t.Errorf("the card at %vpx, %vpx tall, on a screen %vpx tall: fills it %v, want %v", got[0], got[1], got[3], fills, c.fill)
			}
			if !c.fill && got[0] < got[2] {
				t.Errorf("the card at %vpx, under the marks ending at %vpx", got[0], got[2])
			}
		})
	}
}

// A phone turned upright on Stats opens Wrapped laid out to its upright
// screen: the screen cookie follows the turn.
func TestWrappedAfterTurning(t *testing.T) {
	s := start(t, withViewport(915, 412))
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "3", "4")
	s.tapToLoad(saveForm)
	s.open("/stats/2025")
	step(s, "turn the phone upright", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width: 412, Height: 915, DeviceScaleFactor: 2.625, Mobile: true,
			ScreenOrientation: &emulation.ScreenOrientation{Type: emulation.ScreenOrientationTypePortraitPrimary},
		})
		return err
	}))
	s.eventually("the screen cookie to follow", func(context.Context) bool {
		return s.numbers(`[+document.cookie.includes("screen=412x915x")]`)[0] == 1
	})
	s.tapToLoad(`[data-hook=wrapped]`)
	if s.count(`.wrapped.fill`) != 1 {
		t.Error("Wrapped after turning upright isn't laid out to fill the screen")
	}
}

// Wrapped without JavaScript: the cards stack on the page, each with its
// picture's download form, the zip of them all on the last, and the box
// that hides names only on the cards that show them.
func TestWrappedWithoutJavaScript(t *testing.T) {
	s := start(t, withoutJS)
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "11", "")
	s.typeIn(`input[name=companions]`, "Sam")
	s.tapToLoad(saveForm)

	s.open("/stats/2025/wrapped")
	// A card is as its picture: 9 by 16, every line of its words on it
	// and placed by the year's stylesheet.
	if off := s.numbers(`[...document.querySelectorAll(".story-face :is(h2, p) > span, .story-face :is(h2, p) > a > span, .story-pic")].filter(e => {
		const r = e.getBoundingClientRect(), c = e.closest(".story-card").getBoundingClientRect();
		return r.width === 0 || r.left < c.left || r.right > c.right || r.top <= c.top || r.bottom > c.bottom;
	}).map(() => 1)`); len(off) != 0 {
		t.Errorf("%d lines or pictures off their cards", len(off))
	}
	if shapes := s.numbers(`[...document.querySelectorAll(".story-card")].map(c => c.getBoundingClientRect()).map(r => r.height / r.width)`); slices.ContainsFunc(shapes, func(r float64) bool { return r < 1.77 || r > 1.785 }) {
		t.Errorf("the cards' height to their width: %v", shapes)
	}
	// Focus shows on every ground a dark-inked card can have.
	if same := s.numbers(`(() => {
		const c = document.querySelector(".story-card.ink-dark"), b = c.querySelector("[data-hook=share] > summary"), was = c.className;
		b.focus({focusVisible: true});
		const same = ["pink", "sky", "yellow", "mint"].map(g => {
			c.className = was.replace(/ground-\w+/, "ground-" + g);
			return getComputedStyle(b).outlineColor === getComputedStyle(c).backgroundColor ? 1 : 0;
		});
		c.className = was;
		b.blur();
		return same;
	})()`); len(same) != 4 || slices.Contains(same, 1) {
		t.Errorf("grounds the focus ring is the colour of (pink, sky, yellow, mint): %v", same)
	}
	// So does it on the words that are links.
	if bare := s.numbers(`[...document.querySelectorAll(".story-face :is(h2, p) > a")].filter(a => {
		a.focus({focusVisible: true});
		return [...a.querySelectorAll("span")].some(l => l.getBoundingClientRect().width === 0 || getComputedStyle(l).outlineStyle === "none");
	}).map(() => 1)`); len(bare) != 0 || s.count(`.story-face :is(h2, p) > a`) == 0 {
		t.Errorf("%d links over a card's words don't show the focus", len(bare))
	}
	if s.count(`.wrapped.playing`) != 0 || s.count(`.story-card.current`) != 0 {
		t.Error("the story plays without JavaScript")
	}
	heights := s.numbers(`[...document.querySelectorAll(".story-card")].map(c => c.getBoundingClientRect().height)`)
	if len(heights) < 2 || slices.Contains(heights, 0) {
		t.Errorf("the cards' heights: %v", heights)
	}
	if n := s.numbers(`[...document.querySelectorAll("[data-story-bar]")].map(e => e.getBoundingClientRect().height)`); slices.ContainsFunc(n, func(h float64) bool { return h != 0 }) {
		t.Errorf("the story's controls show: %v", n)
	}
	s.tap(`#people [data-hook=share] > summary`)
	if a := s.attr(`#people form[data-share]`, "action"); a != "/stats/2025/wrapped/people.jpg" {
		t.Errorf("the people card downloads %q", a)
	}
	if s.count(`#people form[data-share] button`) != 1 {
		t.Error("the people card has no download button")
	}
	if got := s.attrs(`[data-share-all]`, "formaction"); !slices.Equal(got, []string{"/stats/2025/wrapped.zip"}) || s.count(`#end [data-share-all]`) != 1 {
		t.Errorf("the zips of every card: %q, want one, on the last card", got)
	}
	// The people card and the recap, which names who you shared the most
	// with, can hide names; no other card names anyone.
	if got := s.count(`.story-card input[name=names]`); got != 2 || s.count(`:is(#people, #end) input[name=names][value=hide]:checked`) != 2 {
		t.Errorf("%d cards have the box that hides names, want the people card and the recap", got)
	}
}
