//go:build site

// Package site drives the demo site (make site, into _site/) in headless
// Chrome, served as GitHub Pages serves it: run by make site-test.
package site

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/chromedp"
)

const dir = "../../_site"

// pages serves dir as GitHub Pages does: a missing file gets 404.html.
// With newSchema set, demo/meta.json names the next schema.
func pages(newSchema *atomic.Bool) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/demo/meta.json" && newSchema.Load() {
			b, _ := os.ReadFile(filepath.Join(dir, "demo", "meta.json"))
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(strings.Replace(string(b), `"schema":`, `"schema":1`, 1)))
			return
		}
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(r.URL.Path))); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			b, _ := os.ReadFile(filepath.Join(dir, "404.html"))
			w.Write(b)
			return
		}
		files.ServeHTTP(w, r)
	})
}

func browser(t *testing.T) context.Context {
	t.Helper()
	chrome := os.Getenv("BUTACA_E2E_CHROME")
	if chrome == "" {
		if out, err := exec.Command("sh", "../getchrome.sh", "path").Output(); err == nil {
			chrome = strings.TrimSpace(string(out))
		}
	}
	if _, err := os.Stat(chrome); err != nil {
		if chrome, err = exec.LookPath("chromium"); err != nil {
			t.Skip("no Chrome: make chrome")
		}
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome), chromedp.UserDataDir(t.TempDir()), chromedp.WindowSize(412, 900))
	if os.Getenv("CI") != "" || os.Getenv("BUTACA_E2E_NO_SANDBOX") == "1" {
		opts = append(opts, chromedp.NoSandbox)
	}
	// Not t.Context(): it ends before cleanups run, and reportViolations'
	// cleanup still talks to the browser. The cleanups below close it.
	actx, cancel := chromedp.NewExecAllocator(context.WithoutCancel(t.Context()), opts...)
	t.Cleanup(cancel)
	actx, cancel = context.WithTimeout(actx, 4*time.Minute)
	t.Cleanup(cancel)
	ctx, cancel := chromedp.NewContext(actx)
	t.Cleanup(cancel)
	reportViolations(t, ctx)
	return ctx
}

// reportViolations fails the test on any CSP violation, Trusted Types'
// included, on the pages the app's worker draws (they carry the app's
// policy) and on the site's own: as the e2e harness does, from a world
// of its own that pages can't see.
func reportViolations(t *testing.T, ctx context.Context) {
	t.Helper()
	const world = "site-csp"
	run(t, ctx, "listen for CSP violations", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, runtime.AddBinding, runtime.AddBindingParams{Name: "cspViolation", ExecutionContextName: world}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{WorldName: world,
			Source: `document.addEventListener("securitypolicyviolation", e => cspViolation(e.effectiveDirective + " " + e.sourceFile + ":" + e.lineNumber + " " + e.sample), true)`})
		return err
	}))
	var (
		mu   sync.Mutex
		seen []string
	)
	// Listen sees each event before the reply to any later command, so the
	// round trip in the cleanup delivers every violation sent before it.
	err := chromedp.Listen(ctx, func(ev any) {
		if ev, ok := ev.(*runtime.EventBindingCalled); ok && ev.Name == "cspViolation" {
			mu.Lock()
			seen = append(seen, ev.Payload)
			mu.Unlock()
		}
	})
	if err != nil {
		t.Fatalf("listen for CSP violations: %v", err)
	}
	t.Cleanup(func() {
		if ctx.Err() == nil {
			run(t, ctx, "deliver the last CSP violations", chromedp.Evaluate[int]("0"))
		} else {
			t.Errorf("the last CSP violations weren't delivered: %v", ctx.Err())
		}
		mu.Lock()
		defer mu.Unlock()
		for _, v := range seen {
			t.Errorf("CSP violation: %s", v)
		}
	})
}

func run[T any](t *testing.T, ctx context.Context, what string, a chromedp.Action[T]) T {
	t.Helper()
	v, err := chromedp.Run(ctx, a)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	return v
}

func eval[T any](t *testing.T, ctx context.Context, js string) T {
	t.Helper()
	return run(t, ctx, js, chromedp.Evaluate[T](js, chromedp.EvalAwaitPromise))
}

// drawn holds once a page is drawn in the browser's time zone: on the
// first app page, app.js sets the zone and reloads, which would replace a
// navigation the test starts meanwhile.
const drawn = `[undefined, Intl.DateTimeFormat().resolvedOptions().timeZone].includes(document.documentElement.dataset.tz)`

// appPage holds on an app page drawn in the browser's time zone.
const appPage = `!!document.querySelector("nav a[href='/library']") && ` + drawn

// open goes to url and waits for an app page.
func open(t *testing.T, ctx context.Context, url string) string {
	t.Helper()
	run(t, ctx, "go to "+url, chromedp.Navigate(url))
	waitFor(t, ctx, "app page at "+url, appPage)
	return eval[string](t, ctx, `document.title`)
}

func waitFor(t *testing.T, ctx context.Context, what, js string) {
	t.Helper()
	for range 100 {
		if ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](js, chromedp.EvalAwaitPromise)); err == nil && ok {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func stopWorkers(t *testing.T, ctx context.Context) {
	t.Helper()
	run(t, ctx, "stop the worker", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, serviceworker.Enable, cdp.Empty{}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, serviceworker.StopAllWorkers, cdp.Empty{})
		return err
	}))
}

const hasTag = `!!document.body?.innerText.includes("site-test")`

func TestSite(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dir, "demo", "butaca.wasm")); err != nil {
		t.Skip("no site: make site")
	}
	var newSchema atomic.Bool
	srv := httptest.NewServer(pages(&newSchema))
	t.Cleanup(srv.Close)
	base := srv.URL
	ctx := browser(t)

	// A deep link opened before the worker exists gets the landing page,
	// and opening the demo goes on to it.
	run(t, ctx, "deep link", chromedp.Navigate(base+"/stats"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	run(t, ctx, "stats after the landing", chromedp.WaitVisible(chromedp.CSS("main")))
	waitFor(t, ctx, "/stats", `location.pathname === "/stats" && `+appPage)

	// The site's address is the landing page even with the worker running,
	// from the other language's page too; the app's own link home is the
	// app's.
	run(t, ctx, "the site's address", chromedp.Navigate(base+"/"))
	run(t, ctx, "the landing page", chromedp.WaitVisible(chromedp.CSS("[data-open]")))
	run(t, ctx, "the Catalan page", chromedp.Click(chromedp.CSS(`a[hreflang="ca"]`)))
	waitFor(t, ctx, "/ca.html", `location.pathname === "/ca.html"`)
	run(t, ctx, "back to English", chromedp.Click(chromedp.CSS(`a[hreflang="en"]`)))
	waitFor(t, ctx, "the English landing page", `location.pathname === "/" && document.documentElement.lang === "en" && !!document.querySelector("[data-open]")`)
	open(t, ctx, base+"/library")
	run(t, ctx, "the app's link home", chromedp.Click(chromedp.CSS(`nav a[href="/"]`)))
	waitFor(t, ctx, "the app's home", `location.pathname === "/" && `+appPage)

	for _, p := range []string{"/library", "/people", "/collections", "/inbox", "/settings", "/add"} {
		if title := open(t, ctx, base+p); !strings.Contains(title, "Butaca") {
			t.Errorf("%s: title %q", p, title)
		}
	}

	open(t, ctx, base+"/library")
	waitFor(t, ctx, "a cover", `[...document.querySelectorAll('img[src^="/covers/"]')].some(i => i.complete && i.naturalWidth > 0)`)
	entry := eval[string](t, ctx, `document.querySelector('a[href^="/entries/"]').getAttribute("href")`)

	open(t, ctx, base+entry)
	eval[bool](t, ctx, `(() => {
		const f = [...document.querySelectorAll("form")].find(f => f.querySelector("input[name=tag]"));
		f.querySelector("input[name=tag]").value = "site-test";
		f.requestSubmit();
		return true;
	})()`)
	waitFor(t, ctx, "the tag", hasTag)

	if status := eval[int](t, ctx, `fetch("`+entry+`#seasons").then(r => r.status)`); status != 200 {
		t.Errorf("an address with a fragment: HTTP %d", status)
	}
	if status := eval[int](t, ctx, `fetch("/100%").then(r => r.status)`); status != 400 {
		t.Errorf("an address that can't be read: HTTP %d, want 400", status)
	}

	// The toast travels in a cookie the worker keeps for the page.
	open(t, ctx, base+entry)
	run(t, ctx, "still on it", chromedp.WaitEvent(page.LoadEventFired, nil, chromedp.Evaluate[bool](`(() => {
		const f = document.createElement("form");
		f.method = "post"; f.action = "`+entry+`/still";
		document.body.append(f); f.submit();
		return true;
	})()`)))
	waitFor(t, ctx, "the toast", `!!document.querySelector('[data-hook="toast"]')`)

	// A photo is a file the app writes: fs.js holds it, the worker serves
	// and keeps it.
	open(t, ctx, base+"/people")
	person := eval[string](t, ctx, `document.querySelector('main a[href^="/people/"]').getAttribute("href")`)
	open(t, ctx, base+person)
	const photoSrc = `[...document.querySelectorAll('img[src^="/photos/"]')].map(i => i.getAttribute("src")).join(" ")`
	before := eval[string](t, ctx, photoSrc)
	open(t, ctx, base+person+"?edit=1")
	eval[bool](t, ctx, `(async () => {
		const c = new OffscreenCanvas(64, 64), g = c.getContext("2d");
		g.fillStyle = "#c0392b"; g.fillRect(0, 0, 64, 64);
		const file = new File([await c.convertToBlob({type: "image/png"})], "photo.png", {type: "image/png"});
		const input = document.querySelector('input[type=file][name=image]'), dt = new DataTransfer();
		dt.items.add(file); input.files = dt.files;
		input.form.requestSubmit();
		return true;
	})()`)
	waitFor(t, ctx, "the saved person", `!location.search.includes("edit")`)
	open(t, ctx, base+person)
	const photo = `[...document.querySelectorAll('img[src^="/photos/"]')].some(i => i.complete && i.naturalWidth > 0)`
	waitFor(t, ctx, "the photo", photo)
	after := eval[string](t, ctx, photoSrc)
	if after == "" || after == before {
		t.Errorf("the person's photo is %q after the upload, %q before", after, before)
	}

	stopWorkers(t, ctx)
	open(t, ctx, base+entry)
	if !eval[bool](t, ctx, hasTag) {
		t.Error("the tag is gone after the worker restarted")
	}
	open(t, ctx, base+person)
	waitFor(t, ctx, "the photo after the worker restarted", photo)
	if got := eval[string](t, ctx, photoSrc); got != after {
		t.Errorf("the person's photo is %q after the worker restarted, %q before", got, after)
	}

	// The tab closes after its violations are checked: cleanups run last
	// first.
	tab, closeTab := chromedp.NewContext(ctx)
	t.Cleanup(closeTab)
	reportViolations(t, tab)
	open(t, tab, base+entry)
	if !eval[bool](t, tab, hasTag) {
		t.Error("the tag is missing in a new tab")
	}

	newSchema.Store(true)
	stopWorkers(t, tab)
	open(t, tab, base+entry)
	if eval[bool](t, tab, hasTag) {
		t.Error("a library saved under an older schema was kept")
	}
}

// The landing page downloads nothing of the app until its button is
// pressed, shows a mark's picture, keeps a deep link when its language
// changes, says when the demo didn't start and lets it be tried
// again, a deep link opens on this site whatever its slashes, and a new
// release keeps what was saved while it downloaded.
func TestLanding(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dir, "demo", "butaca.wasm")); err != nil {
		t.Skip("no site: make site")
	}
	var newSchema, broken, noLibrary, slow, clicked, release, forgets, before, newer atomic.Bool
	var delay, checks atomic.Int64
	delay.Store(int64(50 * time.Millisecond))
	site := pages(&newSchema)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/demo/") && !clicked.Load() {
			t.Errorf("%s before the button was pressed", r.URL.Path)
		}
		if r.URL.Path == "/sw.js" || r.URL.Path == "/demo/meta.json" && newer.Load() {
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(r.URL.Path)))
			if err != nil {
				t.Error(err)
				return
			}
			if newer.Load() {
				b = regexp.MustCompile(`(APP = "|"app":")`).ReplaceAll(b, []byte("${1}1"))
			}
			if r.URL.Path == "/demo/meta.json" {
				w.Header().Set("Content-Type", "application/json")
				w.Write(b)
				return
			}
			defer checks.Add(1)
			if before.Load() {
				b = bytes.Replace(b, []byte(`addEventListener("message"`), []byte(`addEventListener("unheard"`), 1)
			}
			if release.Load() {
				b = append(b, "\n// the next release\n"...)
			}
			if forgets.Load() {
				b = bytes.Replace(append(b, "// and one more\n"...), []byte("load().then(() => self.skipWaiting())"), []byte("load()"), 1)
			}
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(b)
			return
		}
		if r.URL.Path == "/demo/demo.db" && noLibrary.Load() {
			http.NotFound(w, r)
			return
		}
		switch {
		case r.URL.Path != "/demo/butaca.wasm":
		case broken.Load():
			http.NotFound(w, r)
			return
		case slow.Load():
			b, err := os.ReadFile(filepath.Join(dir, "demo", "butaca.wasm"))
			if err != nil {
				t.Error(err)
				return
			}
			w.Header().Set("Content-Type", "application/wasm")
			for len(b) > 0 {
				n := min(len(b), 1<<20)
				w.Write(b[:n])
				w.(http.Flusher).Flush()
				b = b[n:]
				time.Sleep(time.Duration(delay.Load()))
			}
			return
		}
		site.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ctx := browser(t)

	// The first release takes no messages, as those before "claim".
	before.Store(true)
	broken.Store(true)
	run(t, ctx, "deep link", chromedp.Navigate(srv.URL+"//evil.example/x"))
	run(t, ctx, "pick a mark", chromedp.Click(chromedp.CSS(`a[href="#note3"]`)))
	waitFor(t, ctx, "its picture", `!document.getElementById("note3").inert && document.getElementById("home").inert`)
	run(t, ctx, "the other language", chromedp.Click(chromedp.CSS(`a[hreflang="ca"]`)))
	waitFor(t, ctx, "the Catalan page", `document.documentElement.lang === "ca" && location.pathname === "/ca.html"`)
	clicked.Store(true)
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the failure", `!document.querySelector("[data-failed]").hidden && !document.querySelector("[data-open]").disabled`)

	// The app downloads but can't start: the worker activates all the same.
	broken.Store(false)
	noLibrary.Store(true)
	slow.Store(true)
	run(t, ctx, "open it again", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the download's progress", `(() => {
		const b = document.querySelector("[data-open]"), part = parseFloat(b.style.getPropertyValue("--downloaded"));
		return b.dataset.state === "downloading" && part > 0 && part < 100;
	})()`)
	slow.Store(false)
	waitFor(t, ctx, "the failure to start", `!document.querySelector("[data-failed]").hidden && !document.querySelector("[data-open]").disabled`)

	noLibrary.Store(false)
	run(t, ctx, "open it once more", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the deep link on this site", `location.origin === "`+srv.URL+`" && location.pathname === "/evil.example/x" && `+drawn)

	// A hard reload leaves the page without its worker, and the demo still
	// opens: with a new release out while the last one's worker doesn't
	// answer the page, with this release's worker, and with a newer one out
	// while this one's has stopped.
	for _, c := range []struct {
		name   string
		change func()
	}{
		{"a worker that takes no messages", func() { before.Store(false) }},
		{"this release's worker", func() {}},
		{"a worker of the release before", func() { newer.Store(true); stopWorkers(t, ctx) }},
	} {
		// The browser checks for a new worker once the page has loaded: the
		// next release comes after that, for the page to find.
		n := checks.Load()
		run(t, ctx, "the landing page", chromedp.Navigate(srv.URL+"/ca.html"))
		for range 100 {
			if checks.Load() > n {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if checks.Load() == n {
			t.Fatal("the browser didn't check for a new worker")
		}
		c.change()
		run(t, ctx, "a hard reload", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, page.Reload, page.ReloadParams{IgnoreCache: new(true)})
			return err
		}))
		waitFor(t, ctx, "a page without "+c.name, `document.readyState === "complete" && !!document.querySelector("[data-open]") && !navigator.serviceWorker.controller`)
		run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
		waitFor(t, ctx, "the app's home, after "+c.name, `location.pathname === "/" && `+appPage)
	}

	// A deep link the browser would read as another site's (it drops the
	// tab) opens the app's home instead.
	run(t, ctx, "a deep link off the site", chromedp.Navigate(srv.URL+"/ca.html?to=%09%2F%2Fexample.invalid%2Fx"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the app's home", `location.origin === "`+srv.URL+`" && location.pathname === "/" && `+appPage)
	// Nor one that is no address at all.
	run(t, ctx, "a deep link with no host", chromedp.Navigate(srv.URL+"/ca.html?to=%09%2F"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the app's home", `location.origin === "`+srv.URL+`" && location.pathname === "/" && `+appPage)
	// A landing page's own query isn't a deep link.
	run(t, ctx, "a landing page with a query", chromedp.Navigate(srv.URL+"/ca.html?utm_source=example"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the app's home", `location.origin === "`+srv.URL+`" && location.pathname === "/" && `+appPage)
	// Nor one whose dots resolve to two slashes.
	run(t, ctx, "a deep link with dots", chromedp.Navigate(srv.URL+"/ca.html?to=%2F.%2F%2Fexample.invalid%2Fx"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "this site", `location.origin === "`+srv.URL+`" && location.pathname === "/example.invalid/x" && `+drawn)

	// A new release's worker downloads while the last one still answers;
	// what's saved meanwhile is in the library it takes over with.
	open(t, ctx, srv.URL+"/library")
	entry := eval[string](t, ctx, `document.querySelector('a[href^="/entries/"]').getAttribute("href")`)
	open(t, ctx, srv.URL+entry)
	release.Store(true)
	slow.Store(true)
	delay.Store(int64(150 * time.Millisecond))
	eval[bool](t, ctx, `(navigator.serviceWorker.getRegistration().then((r) => r.update()), true)`)
	waitFor(t, ctx, "the next release installing", `navigator.serviceWorker.getRegistration().then((r) => !!r.installing)`)
	eval[bool](t, ctx, `(() => {
		const f = [...document.querySelectorAll("form")].find(f => f.querySelector("input[name=tag]"));
		f.querySelector("input[name=tag]").value = "site-test";
		f.requestSubmit();
		return true;
	})()`)
	waitFor(t, ctx, "the tag", hasTag)
	if !eval[bool](t, ctx, `navigator.serviceWorker.getRegistration().then((r) => !!r.installing)`) {
		t.Fatal("the next release took over before the tag was saved: slow its download further")
	}
	waitFor(t, ctx, "the next release in charge", `navigator.serviceWorker.getRegistration().then((r) => !r.installing && !r.waiting && r.active?.state === "activated")`)
	slow.Store(false)
	open(t, ctx, srv.URL+entry)
	if !eval[bool](t, ctx, hasTag) {
		t.Error("the tag saved while the next release downloaded is gone")
	}

	// A release that Chrome forgets to put in charge takes over once a page
	// asks for anything.
	forgets.Store(true)
	eval[bool](t, ctx, `(navigator.serviceWorker.getRegistration().then((r) => r.update()), true)`)
	waitFor(t, ctx, "a release that waits", `navigator.serviceWorker.getRegistration().then((r) => !!(window.next = r.waiting))`)
	if state := eval[string](t, ctx, `next.state`); state != "installed" {
		t.Errorf("the release that waits is %s already", state)
	}
	eval[int](t, ctx, `fetch("/healthz").then((r) => r.status)`)
	waitFor(t, ctx, "the release that waited in charge", `next.state === "activated"`)

	// Only an <img> gets the worker's picture; a page asking goes to the
	// app, which refuses an unsigned URL.
	run(t, ctx, "a thumb as a page", chromedp.Navigate(srv.URL+"/add/thumb?u=https%3A%2F%2Fexample.invalid%2Fx.svg"))
	if typ := eval[string](t, ctx, `document.contentType`); typ != "text/html" {
		t.Errorf("/add/thumb as a page: %s", typ)
	}
}
