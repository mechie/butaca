// Package e2e drives the real app in headless Chrome: it builds
// cmd/butaca, runs `butaca serve` on a scratch database behind a small
// proxy that adds the identity header (Tailscale Serve's job in
// production), and taps through pages on a phone-sized screen.
//
// Chrome is found through BUTACA_E2E_CHROME, then the one that
// getchrome.sh fetched, then the usual names on PATH. Without one the tests
// skip, unless CI is set. Chrome runs sandboxed unless CI or
// BUTACA_E2E_NO_SANDBOX=1 is set. With BUTACA_E2E_COVERDIR (make cover),
// the app records which statements the tests ran. The app gets no real provider keys and
// the tests never search a real provider; the tour, and the Steam and
// review tests, point the app at fake Steam and TMDB servers on this
// machine. Nothing leaves the machine.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/profiler"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

const (
	login = "e2e@example.com"
	// longLogin and longName sign in to the long demo library, so the
	// pages that show who's signed in are seen with long ones too.
	longLogin = "maximiliana.castellanos-ferrer.tester@example.com"
	longName  = "Maximiliana Castellanos Ferrer de la Vall"
	// stepTimeout bounds one action: a wait that takes longer is a failure.
	stepTimeout = 15 * time.Second
	// tick is how often a wait looks again: about a frame.
	tick = 20 * time.Millisecond
	// stillFor is how long a page stays still to count as settled.
	stillFor = 50 * time.Millisecond
	// coveredFor is how long an element can stay covered before a tap on it
	// fails.
	coveredFor = 3 * time.Second
	// Phone-sized screen (a common Android size).
	screenW, screenH = 412, 915
)

var (
	appBinary  string          // the butaca binary built for this run
	demoBinary string          // butaca-demo, which seeds the sample library
	scratch    string          // this run's temporary folder
	browserCtx context.Context // the shared browser; each test gets its own browser context
	skipReason string          // why tests skip, when no Chrome was found
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	chrome := findChrome()
	if chrome == "" {
		skipReason = "no Chrome found: set BUTACA_E2E_CHROME, or run e2e/getchrome.sh"
		if os.Getenv("CI") != "" {
			fmt.Fprintln(os.Stderr, "e2e:", skipReason, "(CI is set, so this fails)")
			return 1
		}
		if os.Getenv("BUTACA_E2E_JSCOVER") != "" {
			fmt.Fprintln(os.Stderr, "e2e:", skipReason, "(js coverage needs it)")
			return 1
		}
		return m.Run()
	}

	tmp, err := os.MkdirTemp("", "butaca-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	scratch = tmp
	appBinary = filepath.Join(tmp, "butaca")
	demoBinary = filepath.Join(tmp, "butaca-demo")
	// make cover sets BUTACA_E2E_COVERDIR: the binaries are built to
	// record coverage, and every run of them writes it there.
	coverArgs := []string{}
	if dir := os.Getenv("BUTACA_E2E_COVERDIR"); dir != "" {
		coverArgs = []string{"-cover", "-coverpkg=github.com/mechie/butaca/..."}
		os.Setenv("GOCOVERDIR", dir)
	}
	for _, b := range [][2]string{{appBinary, "./cmd/butaca"}, {demoBinary, "./cmd/butaca-demo"}} {
		build := exec.Command("go", append(append([]string{"build"}, coverArgs...), "-o", b[0], b[1])...)
		build.Dir = ".." // the repo root
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "e2e: building %s: %v\n%s", b[1], err, out)
			return 1
		}
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome),
		chromedp.UserDataDir(filepath.Join(tmp, "chrome")),
		// A mouse (a fine pointer that hovers), which headless Chrome
		// lacks; tabs that emulate touch (all but the tour's desktop) are
		// a phone's instead.
		chromedp.Flag("blink-settings", "primaryPointerType=4,availablePointerTypes=4,primaryHoverType=2,availableHoverTypes=2"),
	)
	// Ubuntu 24.04 (CI's runners) only lets programs with an AppArmor
	// profile create user namespaces, which the sandbox needs.
	if os.Getenv("CI") != "" || os.Getenv("BUTACA_E2E_NO_SANDBOX") == "1" {
		opts = append(opts, chromedp.NoSandbox)
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	ctx, cancel := chromedp.NewContext(allocCtx, chromedp.WithErrorf(debugf), chromedp.WithLogf(debugf))
	defer cancel()
	if err := chromedp.Do(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: starting %s: %v\n", chrome, err)
		return 1
	}
	browserCtx = ctx
	if dir := os.Getenv("BUTACA_E2E_JSCOVER"); dir != "" {
		if err := startJSCoverage(dir); err != nil {
			fmt.Fprintln(os.Stderr, "e2e: js coverage:", err)
			return 1
		}
	}
	code := m.Run()
	if err := writeJSCoverage(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e: js coverage:", err)
		return 1
	}
	return code
}

// debugf shows chromedp's own messages only when BUTACA_E2E_DEBUG is set.
func debugf(format string, args ...any) {
	if os.Getenv("BUTACA_E2E_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "chromedp: "+format+"\n", args...)
	}
}

func findChrome() string {
	if p := os.Getenv("BUTACA_E2E_CHROME"); p != "" {
		return p
	}
	if out, err := exec.Command("sh", "getchrome.sh", "path").Output(); err == nil {
		p := strings.TrimSpace(string(out))
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, name := range []string{"chrome-headless-shell", "headless-shell", "google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// app is a running `butaca serve`: its socket and data folder.
type app struct {
	sock, data string
	transport  *http.Transport
}

// startApp runs `butaca serve` on a fresh database (seeded as c says)
// with its clock in c.serverTZ.
func startApp(t *testing.T, c config) *app {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"data", "backups"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	seed := func(args ...string) {
		args = append([]string{"-db", filepath.Join(dir, "data", "butaca.db"), "-login", c.login()}, args...)
		if out, err := exec.Command(demoBinary, args...).CombinedOutput(); err != nil {
			t.Fatalf("seeding: %v\n%s", err, out)
		}
	}
	if c.seed {
		library := demoLibrary
		if c.long {
			library = longDemoLibrary
		}
		demo, err := library()
		if err != nil {
			t.Fatalf("seeding: %v", err)
		}
		if err := os.CopyFS(filepath.Join(dir, "data"), os.DirFS(demo)); err != nil {
			t.Fatal(err)
		}
	}
	if c.imported != "" {
		file := filepath.Join(dir, "imported.json")
		if err := os.WriteFile(file, []byte(c.imported), 0o600); err != nil {
			t.Fatal(err)
		}
		seed("-imported", file)
	}
	// A socket in the test's folder, not a port, so parallel tests can't
	// pick the same address.
	sock := filepath.Join(dir, "app.sock")
	var logs syncBuffer
	cmd := exec.Command(appBinary, "serve")
	// A clean environment: no provider keys, whatever the shell has. The
	// providers that need no key point at a closed port, so nothing
	// leaves the machine; a test's env can point them at a fake server
	// (a later KEY=value wins).
	cmd.Env = []string{
		"BUTACA_ADDR=unix:" + sock,
		"BUTACA_DATA_DIR=" + filepath.Join(dir, "data"),
		"BUTACA_BACKUP_DIR=" + filepath.Join(dir, "backups"),
		"BUTACA_ALLOWED_LOGINS=" + c.login(),
		"BUTACA_OPENLIBRARY_API_BASE=" + closedURL,
		"BUTACA_ANILIST_API_BASE=" + closedURL,
		"BUTACA_WIKIDATA_API_BASE=" + closedURL,
		"BUTACA_DEMO_STORES=1",
		"TZ=" + c.serverTZ,
	}
	if dir := os.Getenv("GOCOVERDIR"); dir != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+dir)
	}
	cmd.Env = append(cmd.Env, c.env...)
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			t.Logf("app log:\n%s", logs.String())
		}
	})

	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", sock)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	deadline := time.Now().Add(30 * time.Second)
	for {
		res, err := (&http.Client{Transport: transport}).Get("http://app/healthz")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("app didn't become healthy: %v\n%s", err, logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return &app{sock: sock, data: filepath.Join(dir, "data"), transport: transport}
}

// demoLibrary seeds the demo library once per run, in a data folder each
// app that starts with it copies; longDemoLibrary, the same with every
// name, title and note long.
var (
	demoLibrary     = sync.OnceValues(func() (string, error) { return seedDemo("demo", login) })
	longDemoLibrary = sync.OnceValues(func() (string, error) { return seedDemo("demo-long", longLogin, "-long") })
)

func seedDemo(name, login string, args ...string) (string, error) {
	dir := filepath.Join(scratch, name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return "", err
	}
	args = append([]string{"-db", filepath.Join(dir, "butaca.db"), "-login", login}, args...)
	if out, err := exec.Command(demoBinary, args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%v\n%s", err, out)
	}
	return dir, nil
}

// proxy returns the URL of a proxy in front of the app that signs
// requests in as login, named name, keeps those held back and loses the
// answers it's told to.
func (a *app) proxy(t *testing.T, login, name string, held *holds) string {
	t.Helper()
	target := &url.URL{Scheme: "http", Host: "app"}
	rp := &httputil.ReverseProxy{Transport: a.transport, Rewrite: func(r *httputil.ProxyRequest) {
		// As Tailscale Serve does in front of a socket.
		r.SetURL(target)
		r.Out.Host = "localhost"
		r.SetXForwarded()
		r.Out.Header.Set("Tailscale-User-Login", login)
		r.Out.Header.Set("Tailscale-User-Name", name)
		// The tests read English text, whatever the machine's locale.
		r.Out.Header.Set("Accept-Language", "en")
	}}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		held.wait(r)
		if held.lost(r) {
			rp.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler) // hang up without an answer
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	return proxy.URL
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// session is one test's app and browser tab.
type session struct {
	t    *testing.T
	ctx  context.Context
	app  *app
	c    config
	base string
	taps int // taps and clicks so far

	held *holds // requests its proxy keeps from the app (hold)

	mu       sync.Mutex
	problems []string                   // console errors, exceptions, CSP violations, error pages
	scripts  []*profiler.ScriptCoverage // what the tab ran of the app's scripts (make jscover)

	takeMu sync.Mutex // one coverage take at a time, kept before the next (flushJSCoverage)
}

// holds are the requests a session's proxy keeps from the app for now,
// and those whose answer it keeps from the browser.
type holds struct {
	mu    sync.Mutex
	match func(*http.Request) bool
	done  chan struct{}
	lose  func(*http.Request) bool
}

// lost says whether r's answer is to be lost.
func (h *holds) lost(r *http.Request) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lose != nil && h.lose(r)
}

// loseAnswers has the requests that match reach the app and be answered,
// the answer lost on the way back, until the connection is back.
func (s *session) loseAnswers(match func(*http.Request) bool) (back func()) {
	set := func(f func(*http.Request) bool) {
		s.held.mu.Lock()
		defer s.held.mu.Unlock()
		s.held.lose = f
	}
	set(match)
	return func() { set(nil) }
}

// wait keeps r until its hold is released, if it's held.
func (h *holds) wait(r *http.Request) {
	h.mu.Lock()
	match, done := h.match, h.done
	h.mu.Unlock()
	if match != nil && match(r) {
		// Until its body is read, the browser cancelling it goes unnoticed.
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}
}

// hold keeps the requests that match from reaching the app until release
// (or the test's end): to act on a page while its request is under way.
func (s *session) hold(match func(*http.Request) bool) (release func()) {
	done := make(chan struct{})
	s.held.mu.Lock()
	s.held.match, s.held.done = match, done
	s.held.mu.Unlock()
	var once sync.Once
	release = func() {
		once.Do(func() {
			s.held.mu.Lock()
			if s.held.done == done { // not one that has replaced it
				s.held.match = nil
			}
			s.held.mu.Unlock()
			close(done)
		})
	}
	s.t.Cleanup(release) // before the proxy closes, which waits for it
	return release
}

type config struct {
	serverTZ, browserTZ string
	noJS                bool
	seed                bool     // start with the demo library (internal/demo)
	long                bool     // with seed: its long version (butaca-demo -long)
	imported            string   // works to add first, as JSON (butaca-demo -imported)
	env                 []string // extra app environment, KEY=value
	width, height       int64    // the screen, in CSS pixels; 0: the default phone
}

// closedURL is where the keyless providers point: port 9 (discard) on
// this machine, which nothing listens on, so a request fails at once.
const closedURL = "http://127.0.0.1:9"

// login is who the app is used as: longLogin for the long library.
func (c config) login() string {
	if c.long {
		return longLogin
	}
	return login
}

// seeded starts the app with the demo library in the login's account.
func seeded(c *config) { c.seed = true }

// seededLong starts it with the demo library made long.
func seededLong(c *config) { c.seed, c.long = true, true }

type option func(*config)

// withImported starts the app with imported history in the login's
// account: works as JSON, a list of storetest.ImportedWork.
func withImported(works string) option {
	return func(c *config) { c.imported = works }
}

// zones runs the server's clock in one zone and the browser in another.
func zones(server, browser string) option {
	return func(c *config) { c.serverTZ, c.browserTZ = server, browser }
}

// withViewport sets the screen size in CSS pixels (still a phone).
func withViewport(w, h int64) option {
	return func(c *config) { c.width, c.height = w, h }
}

// withoutJS turns off JavaScript in the tab.
func withoutJS(c *config) { c.noJS = true }

// withEnv adds KEY=value settings to the app's environment, e.g. to
// point a provider at a fake server on this machine.
func withEnv(kv ...string) option {
	return func(c *config) { c.env = append(c.env, kv...) }
}

// start launches an app and opens a tab on it, in its own browser context
// (no cookies or service workers shared with other tests).
func start(t *testing.T, opts ...option) *session {
	t.Helper()
	if skipReason != "" {
		t.Skip(skipReason)
	}
	// Each test has its own app and browser context, so they can overlap.
	t.Parallel()
	// By default both clocks are in UTC, so app.js finds the zone the
	// page was drawn in and never reloads it.
	c := config{serverTZ: "UTC", browserTZ: "UTC", width: screenW, height: screenH}
	for _, o := range opts {
		o(&c)
	}
	return newSession(t, startApp(t, c), c, c.login())
}

// as opens a tab of its own on the same app, signed in as another login
// (which the app's BUTACA_ALLOWED_LOGINS must list).
func (s *session) as(login string) *session {
	s.t.Helper()
	return newSession(s.t, s.app, s.c, login)
}

func newSession(t *testing.T, a *app, c config, login string) *session {
	t.Helper()
	ctx, cancel := chromedp.NewContext(browserCtx, chromedp.WithNewBrowserContext())
	t.Cleanup(cancel)
	name := "E2E Tester"
	if c.long {
		name = longName
	}
	held := &holds{}
	s := &session{t: t, ctx: ctx, app: a, c: c, held: held, base: a.proxy(t, login, name, held)}
	err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width: c.width, Height: c.height, DeviceScaleFactor: 2.625, Mobile: true,
			ScreenOrientation: &emulation.ScreenOrientation{Type: emulation.ScreenOrientationTypePortraitPrimary},
		}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, tg, emulation.SetTouchEmulationEnabled, emulation.SetTouchEmulationEnabledParams{Enabled: true, MaxTouchPoints: 5}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, tg, emulation.SetTimezoneOverride, emulation.SetTimezoneOverrideParams{TimezoneID: c.browserTZ}); err != nil {
			return err
		}
		if _, err := cdp.Call(ctx, tg, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: c.noJS}); err != nil {
			return err
		}
		if err := recordJSCoverage(ctx, tg, c.noJS); err != nil {
			return err
		}
		return reportViolations(ctx, tg)
	}))
	if err != nil {
		t.Fatalf("setting up the tab: %v", err)
	}
	if err := s.watch(); err != nil {
		t.Fatalf("watching the tab: %v", err)
	}
	if !c.noJS {
		s.watchJSCoverage()
	}
	t.Cleanup(s.finish)
	return s
}

// violationWorld is where the tab listens for CSP violations, Trusted
// Types' included: a world of its own, so pages can't see or call it.
const violationWorld = "e2e-csp"

// violationScript reports each violation on every page the tab opens,
// naming the directive, the line and what was refused. Chrome also logs
// each one as an error, which watch's logs catch, but in words that change
// between versions. A page written in place (app.js's post) drops this
// listener with its own; Chrome's log still reports a violation there
// ("This document requires 'TrustedHTML' assignment").
const violationScript = `document.addEventListener("securitypolicyviolation", e => cspViolation(JSON.stringify({
	directive: e.effectiveDirective, blocked: e.blockedURI, at: e.sourceFile + ":" + e.lineNumber, sample: e.sample,
})), true)`

func reportViolations(ctx context.Context, tg *chromedp.Target) error {
	if _, err := cdp.Call(ctx, tg, runtime.AddBinding, runtime.AddBindingParams{Name: "cspViolation", ExecutionContextName: violationWorld}); err != nil {
		return err
	}
	_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: violationScript, WorldName: violationWorld})
	return err
}

// watch records what a healthy page never produces. It listens rather than
// ranging over Events, which queue: what came before a command's answer is
// recorded by the time the command returns (takeProblems).
func (s *session) watch() error {
	return chromedp.Listen(s.ctx, func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventBindingCalled:
			if ev.Name == "cspViolation" {
				s.problem("CSP violation: %s", ev.Payload)
			}
		case *runtime.EventExceptionThrown:
			d := ev.ExceptionDetails
			msg := d.Text
			if d.Exception != nil {
				msg += " " + d.Exception.Description
			}
			// A page's crossfade (app.css) that Chrome drops because the
			// service worker is still installing (a session's first pages)
			// rejects a promise no page can catch; the page just appears.
			if !strings.Contains(msg, "ViewTransition opt-in disabled") {
				s.problem("exception: %s (%s:%d)", msg, d.URL, d.LineNumber)
			}
		case *runtime.EventConsoleAPICalled:
			if ev.Type == runtime.ConsoleAPICalledTypeError || ev.Type == runtime.ConsoleAPICalledTypeAssert {
				var args []string
				for _, a := range ev.Args {
					args = append(args, a.Description+string(a.Value))
				}
				s.problem("console.%s: %s", ev.Type, strings.Join(args, " "))
			}
		case *cdplog.EventEntryAdded:
			// CSP violations arrive here as errors from the "security"
			// source; failed loads as errors from "network".
			if e := ev.Entry; e.Level == cdplog.EntryLevelError {
				s.problem("log (%s): %s %s", e.Source, e.Text, e.URL)
			}
		case *network.EventResponseReceived:
			if ev.Response.Status >= 400 {
				s.problem("HTTP %d for %s", ev.Response.Status, ev.Response.URL)
			}
		}
	})
}

func (s *session) problem(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.problems = append(s.problems, fmt.Sprintf(format, args...))
}

// takeProblems returns and forgets what watch recorded, first asking the
// tab for something, so that what it had already sent is in.
func (s *session) takeProblems() []string {
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	chromedp.Run(ctx, chromedp.Evaluate[int](`0`))
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.problems
	s.problems = nil
	return p
}

// finish fails the test on recorded problems and, for a failed test, saves
// a screenshot and the page's HTML.
func (s *session) finish() {
	s.takeJSCoverage()
	for _, p := range s.takeProblems() {
		s.t.Errorf("browser: %s", p)
	}
	if !s.t.Failed() {
		return
	}
	dir := os.Getenv("BUTACA_E2E_ARTIFACTS")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "butaca-e2e-artifacts")
	}
	dir = filepath.Join(dir, strings.NewReplacer("/", "_", " ", "_").Replace(s.t.Name()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Logf("artifacts: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, stepTimeout)
	defer cancel()
	if png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90)); err == nil {
		os.WriteFile(filepath.Join(dir, "screenshot.png"), png, 0o644)
	}
	if html, err := chromedp.Run(ctx, chromedp.Evaluate[string](pageHTML)); err == nil {
		os.WriteFile(filepath.Join(dir, "page.html"), []byte(html), 0o644)
	}
	loc, _ := chromedp.Run(ctx, chromedp.Location())
	s.t.Logf("last page %s; screenshot and HTML in %s", loc, dir)
}

// extra opens a pass form's optional detail (a + chip) to type in it.
func (s *session) extra(name string) {
	s.t.Helper()
	s.tap(`[data-hook=extra]:has(input[name=` + name + `]) > summary`)
	s.eventually(name+" focused", func(ctx context.Context) bool {
		focused, err := chromedp.Run(ctx, chromedp.Evaluate[string](focusedJS))
		return err == nil && focused == name
	})
}

const focusedJS = `document.activeElement && document.activeElement.name || ""`

// focused is the name of the field that has the focus, if any.
func (s *session) focused() string {
	s.t.Helper()
	return step(s, "focus", chromedp.Evaluate[string](focusedJS))
}

// step runs one action with a timeout and fails the test if it fails.
func step[T any](s *session, what string, a chromedp.Action[T]) T {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.ctx, stepTimeout)
	defer cancel()
	v, err := chromedp.Run(ctx, a)
	if err != nil {
		s.t.Fatalf("%s: %v", what, err)
	}
	return v
}

// open loads a path and checks the page.
func (s *session) open(path string) {
	s.t.Helper()
	s.flushJSCoverage() // a page typed in fires no navigate event (recordJSCoverage)
	res := step(s, "open "+path, chromedp.NavigateResponse(s.base+path))
	if res.Status != http.StatusOK {
		s.t.Fatalf("open %s: HTTP %d", path, res.Status)
	}
	s.settle()
	s.checkPage()
}

// tap taps an element that changes the page in place (a chip, a summary).
// Taps and typing wait for the element to be visible: a tap's effect, such
// as opening a details element, can land after the call returns.
func (s *session) tap(sel string) {
	s.t.Helper()
	s.taps++
	s.reach(sel)
	s.flushJSCoverage()
	step(s, "tap "+sel, chromedp.Tap(chromedp.CSS(sel), chromedp.NodeVisible))
}

// tapToLoad taps an element that loads a new page (a link, a submit
// button) and waits for that page.
func (s *session) tapToLoad(sel string) {
	s.t.Helper()
	s.taps++
	s.reach(sel)
	s.flushJSCoverage()
	step(s, "tap "+sel, chromedp.WaitEvent(page.LoadEventFired, nil, chromedp.Tap(chromedp.CSS(sel), chromedp.NodeVisible)))
	s.settle()
	s.checkPage()
}

// reach scrolls an element to the middle of the screen, as a thumb would
// before tapping it: at the edge, the fixed tab bar can cover it and catch
// the tap. It fails when something keeps covering the element.
func (s *session) reach(sel string) {
	s.t.Helper()
	step(s, "wait for "+sel, chromedp.WaitVisible(chromedp.CSS(sel)))
	s.settle()
	arg, _ := json.Marshal(sel)
	for deadline := time.Now().Add(coveredFor); ; time.Sleep(tick) {
		over := step(s, "scroll to "+sel, chromedp.Evaluate[string](`((sel) => {
			const e = document.querySelector(sel);
			if (!e) return "nothing, as it's gone";
			e.scrollIntoView({block: "center", inline: "center"});
			const r = e.getBoundingClientRect();
			const at = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2);
			return e.contains(at) ? "" : at ? at.outerHTML.slice(0, 200) : "the edge of the screen";
		})(`+string(arg)+`)`))
		if over == "" {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("tap %s: covered by %s", sel, over)
		}
	}
}

// settle waits for what's moving on the page (a page fading in, a
// section sliding open, a row gliding to its place) to come to rest, as a
// thumb would before the next tap; meanwhile a page fading in takes no
// taps. It polls rather than awaits in the page, so it works without
// JavaScript too, after a moment for a page just loaded to start its
// transition. Long or endless animations (a spinner, the loading bar) and
// scroll-driven ones don't count.
func (s *session) settle() {
	s.t.Helper()
	time.Sleep(tick)
	// Still for a while: what an animation does when it ends (a fold
	// closing its <details>) runs a moment after it stops.
	var since time.Time
	s.eventually("the page to settle", func(ctx context.Context) bool {
		still, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!document.activeViewTransition &&
			!document.getAnimations().some(a => a.timeline === document.timeline && a.effect &&
				a.effect.getComputedTiming().endTime <= 1000 && (a.playState === "running" || a.pending))`))
		if err != nil || !still {
			since = time.Time{}
			return false
		}
		if since.IsZero() {
			since = time.Now()
		}
		return time.Since(since) >= stillFor
	})
}

// typeIn types text into an empty field.
func (s *session) typeIn(sel, text string) {
	s.t.Helper()
	step(s, "type in "+sel, chromedp.SendKeys(chromedp.CSS(sel), text, chromedp.NodeVisible))
}

// setJS sets a field's value as typing would, firing input and change.
const setJS = `(([sel, v]) => {
	const e = document.querySelector(sel);
	e.value = v;
	e.dispatchEvent(new Event("input", {bubbles: true}));
	e.dispatchEvent(new Event("change", {bubbles: true}));
	return e.value;
})`

// set replaces a field's value (for selects and prefilled fields).
// chromedp.SetValue can't set "", so this sets the property itself.
func (s *session) set(sel, value string) {
	s.t.Helper()
	step(s, "wait for "+sel, chromedp.WaitReady(chromedp.CSS(sel)))
	args, _ := json.Marshal([]string{sel, value})
	got := step(s, "set "+sel, chromedp.Evaluate[string](setJS+`(`+string(args)+`)`))
	if got != value {
		s.t.Fatalf("set %s to %q: it holds %q", sel, value, got)
	}
}

// setToLoad sets a field of a form that saves as it changes (Settings)
// and waits for the page that comes back.
func (s *session) setToLoad(sel, value string) {
	s.t.Helper()
	step(s, "wait for "+sel, chromedp.WaitReady(chromedp.CSS(sel)))
	args, _ := json.Marshal([]string{sel, value})
	step(s, "set "+sel+" and wait", chromedp.WaitEvent(page.LoadEventFired, nil, chromedp.Evaluate[string](setJS+`(`+string(args)+`)`)))
	s.checkPage()
}

// setDate fills the fuzzy date input name inside the element scope;
// empty parts are cleared. A pass's date has its Today switch turned off
// first, as typing a date by hand needs.
func (s *session) setDate(scope, name, y, m, d string) {
	s.t.Helper()
	args, _ := json.Marshal([]string{fmt.Sprintf("%s input[name=%s_today]", scope, name)})
	step(s, "turn off "+name+"'s Today", chromedp.Evaluate[bool](`(([sel]) => {
		const sw = document.querySelector(sel);
		if (sw && sw.checked) sw.click();
		return true;
	})(`+string(args)+`)`))
	s.set(fmt.Sprintf("%s input[name=%s_y]", scope, name), y)
	s.set(fmt.Sprintf("%s select[name=%s_m]", scope, name), m)
	s.set(fmt.Sprintf("%s input[name=%s_d]", scope, name), d)
}

// date returns the parts of the fuzzy date input name inside scope.
func (s *session) date(scope, name string) [3]string {
	s.t.Helper()
	return [3]string{
		s.value(fmt.Sprintf("%s input[name=%s_y]", scope, name)),
		s.value(fmt.Sprintf("%s select[name=%s_m]", scope, name)),
		s.value(fmt.Sprintf("%s input[name=%s_d]", scope, name)),
	}
}

func (s *session) value(sel string) string {
	s.t.Helper()
	return step(s, "value of "+sel, chromedp.Value(chromedp.CSS(sel)))
}

// text returns an element's visible text with whitespace collapsed.
func (s *session) text(sel string) string {
	s.t.Helper()
	return squash(step(s, "text of "+sel, chromedp.Text(chromedp.CSS(sel))))
}

// textNow returns an element's visible text, or "" while there's none:
// for waits, where a region being redrawn is gone for a moment.
func (s *session) textNow(ctx context.Context, sel string) string {
	arg, _ := json.Marshal(sel)
	text, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector(`+string(arg)+`) || {}).innerText || ""`))
	return squash(text)
}

// texts returns the visible text of every matching element.
func (s *session) texts(sel string) []string {
	s.t.Helper()
	nodes := step(s, "find "+sel, chromedp.Nodes(chromedp.CSSAll(sel), chromedp.AtLeast(0)))
	var out []string
	for _, n := range nodes {
		out = append(out, squash(step(s, "text of "+sel, chromedp.Text(chromedp.NodeIDs{n.NodeID}))))
	}
	return out
}

// count returns how many elements match, without waiting for any.
// numbers evaluates a script returning an array of numbers.
func (s *session) numbers(js string) []float64 {
	s.t.Helper()
	return step(s, "evaluate "+js, chromedp.Evaluate[[]float64](js))
}

func (s *session) count(sel string) int {
	s.t.Helper()
	return len(step(s, "find "+sel, chromedp.Nodes(chromedp.CSSAll(sel), chromedp.AtLeast(0))))
}

func (s *session) path() string {
	s.t.Helper()
	u, err := url.Parse(step(s, "location", chromedp.Location()))
	if err != nil {
		s.t.Fatal(err)
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}

var entryPath = regexp.MustCompile(`^/entries/([a-z2-7]{13})`) // an opaque ID (internal/pid)

// entryID returns the ID in the current /entries/{id} URL.
func (s *session) entryID() string {
	s.t.Helper()
	p := s.path()
	m := entryPath.FindStringSubmatch(p)
	if m == nil {
		s.t.Fatalf("not on an entry page: %s", p)
	}
	return m[1]
}

// Same pattern as internal/web's tests: a message ID rendered as "[id]".
var missingMessage = regexp.MustCompile(`\[[a-z_]+\.[a-z0-9_.%]*\]`)

// pageHTML reads the page as it is now. A selector finds an element first
// and reads it after, and fails when Chrome renumbers a page's elements in
// between, as it can just after a page that reloads by itself.
const pageHTML = `document.documentElement.outerHTML`

// checkPage fails on untranslated messages.
func (s *session) checkPage() {
	s.t.Helper()
	html := step(s, "page HTML", chromedp.Evaluate[string](pageHTML))
	if m := missingMessage.FindAllString(html, -1); m != nil {
		s.t.Errorf("%s: untranslated messages %v", s.path(), m)
	}
}

func (s *session) cookie(name string) (string, bool) {
	s.t.Helper()
	res := step(s, "cookies", func(ctx context.Context, tg *chromedp.Target) (network.GetCookiesResult, error) {
		return cdp.Call(ctx, tg, network.GetCookies, network.GetCookiesParams{URLs: []string{s.base}})
	})
	for _, c := range res.Cookies {
		if c.Name == name {
			return c.Value, true
		}
	}
	return "", false
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

func (s *session) wantText(sel, want string) {
	s.t.Helper()
	if got := s.text(sel); got != want {
		s.t.Errorf("%s on %s: got %q, want %q", sel, s.path(), got, want)
	}
}

func (s *session) wantContains(sel, want string) {
	s.t.Helper()
	if got := s.text(sel); !strings.Contains(got, want) {
		s.t.Errorf("%s on %s: %q doesn't contain %q", sel, s.path(), got, want)
	}
}

func (s *session) attr(sel, name string) string {
	s.t.Helper()
	return step(s, "attribute "+name+" of "+sel, chromedp.AttributeValue(chromedp.CSS(sel), name)).Value
}

// attrs returns attribute name of every matching element.
func (s *session) attrs(sel, name string) []string {
	s.t.Helper()
	args, _ := json.Marshal([]string{sel, name})
	return step(s, "attributes "+name+" of "+sel, chromedp.Evaluate[[]string](`(([sel, name]) =>
		[...document.querySelectorAll(sel)].map(e => e.getAttribute(name) || ""))(`+string(args)+`)`))
}

// reloadUntil opens path again until ready, for what the app finishes in
// the background.
func (s *session) reloadUntil(what, path string, ready func() bool) {
	s.t.Helper()
	s.eventually(what, func(context.Context) bool {
		s.open(path)
		return ready()
	})
}

// eventually polls cond until it holds, for conditions no single event
// signals (a page that reloads itself, a message the browser logs).
func (s *session) eventually(what string, cond func(ctx context.Context) bool) {
	s.t.Helper()
	deadline := time.Now().Add(stepTimeout)
	for {
		ctx, cancel := context.WithTimeout(s.ctx, time.Second)
		ok := cond(ctx)
		cancel()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(tick)
	}
}
