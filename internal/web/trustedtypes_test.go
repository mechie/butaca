package web

import (
	"io/fs"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// sinks are what hands a script HTML or code as text, however it's
// spelled: the bare words catch +=, bracket access, a sink called
// through a variable and an assignment split over two lines, and the
// "script" literal any script element built here (its text or src).
var sinks = regexp.MustCompile(`\b(innerHTML|outerHTML|insertAdjacentHTML|setHTML|setHTMLUnsafe|parseHTMLUnsafe|createContextualFragment|srcdoc|parseFromString|write|writeln|eval|Function)\b|["'\x60]script["'\x60]`)

// timers are setTimeout and setInterval calls, each matched alone. The
// first argument must be a function, on the same line: a function
// expression, an arrow function, or a name the script only ever
// gives a function, passed as is (not called, which could make a
// string).
var (
	timers   = regexp.MustCompile(`\bset(Timeout|Interval)\s*\(\s*`)
	callback = regexp.MustCompile(`^(function\b|\([^()]*\)\s*=>|[A-Za-z_$][\w$]*\s*=>)`)
	named    = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\s*[,)]`)
)

// loads are what runs a script from a URL, each matched alone. The only
// URL is a literal through the policy, and the only other argument an
// options object.
var (
	loads     = regexp.MustCompile(`\b(serviceWorker\.register|Worker|SharedWorker|importScripts)\s*\(\s*`)
	scriptURL = regexp.MustCompile(`^pages\.createScriptURL\("[^"]*"\)\s*(,\s*\{[^{}]*\}\s*)?\)`)
)

// Where a script gives a name a value: a function declaration, or an
// assignment (compound ones too), with what follows the = sign.
var (
	declared = regexp.MustCompile(`\bfunction\s+([A-Za-z_$][\w$]*)\s*\(`)
	assigned = regexp.MustCompile(`(?:^|[^\w$.])([A-Za-z_$][\w$]*)\s*([-+*/%&|^<>?]*)=([^=>][^;,]*|$)`)
)

// functions are the names js only ever gives a function.
func functions(js string) map[string]bool {
	funcs, other := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(js, "\n") {
		for _, m := range declared.FindAllStringSubmatch(line, -1) {
			funcs[m[1]] = true
		}
		for _, m := range assigned.FindAllStringSubmatch(line, -1) {
			if m[2] == "" && callback.MatchString(strings.TrimSpace(m[3])) {
				funcs[m[1]] = true
			} else {
				other[m[1]] = true
			}
		}
	}
	for name := range other {
		delete(funcs, name)
	}
	return funcs
}

// rests are what follows each match of call on line.
func rests(call *regexp.Regexp, line string) (calls, rest []string) {
	for _, loc := range call.FindAllStringIndex(line, -1) {
		calls = append(calls, line[loc[0]:loc[1]])
		rest = append(rest, line[loc[1]:])
	}
	return calls, rest
}

// sink is the first thing on line that hands the DOM text as HTML or
// code, or "". funcs are the names the script only gives functions.
func sink(line string, funcs map[string]bool) string {
	if m := sinks.FindString(line); m != "" {
		return m
	}
	calls, rest := rests(timers, line)
	for i, arg := range rest {
		if callback.MatchString(arg) {
			continue
		}
		if m := named.FindStringSubmatch(arg); m != nil && funcs[m[1]] {
			continue
		}
		return calls[i]
	}
	return ""
}

// badLoads are the script loads on line that don't take a URL from the
// policy alone.
func badLoads(line string) (bad []string) {
	calls, rest := rests(loads, line)
	for i, arg := range rest {
		if !scriptURL.MatchString(arg) {
			bad = append(bad, calls[i])
		}
	}
	return bad
}

// checkScript reports each line of the script js (named name) that hands
// the DOM text as HTML or code, unless it parses a page through the
// policy, and each script it loads other than through the policy. It
// returns how many lines go through the policy's createHTML.
func checkScript(t *testing.T, name, js string) (parsed int) {
	t.Helper()
	funcs := functions(js)
	for i, line := range strings.Split(js, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if m := sink(line, funcs); m != "" {
			if pageParse.MatchString(line) {
				parsed++
			} else {
				t.Errorf("%s:%d: %q hands the DOM text as HTML or code; build elements instead", name, i+1, m)
			}
		}
		for _, m := range badLoads(line) {
			t.Errorf("%s:%d: %q loads a script by a URL not made by the policy alone", name, i+1, m)
		}
	}
	return parsed
}

// pageParse is the one form a page goes into the DOM as HTML: a fetched
// page, through the policy, into document.write or DOMParser.
var pageParse = regexp.MustCompile(`^\s*(document\.write|return new DOMParser\(\)\.parseFromString)\(pages\.createHTML\((page|text)\)(, "text/html")?\);$`)

// The CSP requires Trusted Types, so a script that hands the DOM HTML
// text fails in the browser, and only on the path that does it. This
// catches it before then: the scripts build elements (app.js's el, svg
// and icon), and parse HTML only from the server's pages, through the
// one policy the CSP names.
func TestScriptsBuildElements(t *testing.T) {
	t.Parallel()
	policy := regexp.MustCompile(`createPolicy\(\s*"([^"]*)"`)
	names := regexp.MustCompile(`trusted-types ([^;]*)`).FindStringSubmatch(contentSecurityPolicy)
	if names == nil {
		t.Fatal("the CSP names no Trusted Types policy")
	}
	files, err := fs.Glob(staticFS, "static/*.js")
	if err != nil || len(files) == 0 {
		t.Fatalf("no scripts: %v", err)
	}
	parsed, policies := 0, 0
	for _, f := range files {
		js, err := staticFS.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		parsed += checkScript(t, f, string(js))
		for _, m := range policy.FindAllStringSubmatch(string(js), -1) {
			policies++
			if f != "static/app.js" || m[1] != names[1] {
				t.Errorf("%s: policy %q; the CSP allows only %q, made in app.js", f, m[1], names[1])
			}
		}
	}
	if parsed != 2 {
		t.Errorf("%d pages parsed through the policy, want 2 (post's document.write, parsePage's DOMParser)", parsed)
	}
	if policies != 1 {
		t.Errorf("%d Trusted Types policies made, want 1", policies)
	}

	// The service worker pwa.go writes runs under the same CSP.
	h, _ := newTest(t, alex)
	sw := do(h, req{path: "/sw.js", hdr: map[string]string{loginHeader: alex}})
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), "caches.open") {
		t.Fatalf("/sw.js: %d %.80q", sw.Code, sw.Body.String())
	}
	if n := checkScript(t, "/sw.js", sw.Body.String()); n != 0 {
		t.Errorf("/sw.js parses %d pages", n)
	}
}

// The patterns catch each way of spelling a sink, and let the rest by.
func TestScriptSinks(t *testing.T) {
	t.Parallel()
	funcs := functions(`
		var search = function (i) {
		var tick = function () {
		function go() {}
		var s = "go()"; var f = function () {}; f = "go()";
		var g = () => go(); g += "()";
	`)
	for name, want := range map[string]bool{"search": true, "tick": true, "go": true, "s": false, "f": false, "g": false} {
		if funcs[name] != want {
			t.Errorf("%s a function: %v, want %v", name, funcs[name], want)
		}
	}
	for _, line := range []string{
		`el.innerHTML = s;`, `el.innerHTML += s;`, `el["innerHTML"] = s;`, `el.outerHTML += s;`,
		`el.innerHTML`, `document["write"](s);`, `var w = document.write;`, `w.call(document, s);
		document.writeln(s);`, `Function("return 1")();`, `new Function(s);`, `eval(s);`,
		`setTimeout("go()", 10);`, "setInterval(`go()`, 10);", `setTimeout(  'go()');`, `setTimeout ("go()", 10);`,
		`setTimeout(`, `setTimeout(String("go()"), 10);`, `setTimeout(a.b, 10);`, `x(); setTimeout("go()");`,
		`setTimeout(() => {}, 0); setTimeout(String("go()"), 10);`, `setTimeout(s, 10);`, `setTimeout(f, 10);`,
		`setTimeout(g, 10);`, `setTimeout(nowhere, 10);`,
		`var s = document.createElement("script");`, `el.insertAdjacentHTML("beforeend", s);`,
		`new DOMParser().parseFromString(s, "text/html");`, `document.write(page);`,
		`document.write(pages.createHTML(page)); el.innerHTML = s;`,
	} {
		if sink(line, funcs) == "" || pageParse.MatchString(line) {
			t.Errorf("%q passes", line)
		}
	}
	for _, line := range []string{
		`setTimeout(function () {`, `setTimeout(search, 300, i);`, `setTimeout(() => go(), 1);`, `setTimeout(tick)`, `setTimeout(go, 1); setInterval(() => go(), 2);`,
		`setTimeout(t => go(t), 1);`, `setTimeout(function () { t.remove(); }, 300);`,
		`navigator.clipboard.writeText(v);`, `return r.text();`, `el.textContent = s;`, `writer.close();`,
	} {
		if sink(line, funcs) != "" {
			t.Errorf("%q refused", line)
		}
	}
	for _, line := range []string{
		`        document.write(pages.createHTML(page));`,
		`      return new DOMParser().parseFromString(pages.createHTML(text), "text/html");`,
	} {
		if !pageParse.MatchString(line) {
			t.Errorf("%q refused", line)
		}
	}
	for _, line := range []string{
		`navigator.serviceWorker.register("/sw.js");`, `navigator.serviceWorker.register ("/sw.js");`,
		`navigator.serviceWorker.register(`, `new Worker(u);`, `importScripts("/a.js");`,
		`navigator.serviceWorker.register(pages.createScriptURL("/sw.js") + "?v=2");`,
		`importScripts(pages.createScriptURL("/sw.js"), "/extra.js");`,
		`new Worker(pages.createScriptURL(u));`,
		`navigator.serviceWorker.register(pages.createScriptURL("/sw.js")); importScripts("/a.js");`,
		`importScripts(pages.createScriptURL("/sw.js"), {}, "/extra.js");`,
	} {
		if badLoads(line) == nil {
			t.Errorf("%q passes", line)
		}
	}
	for _, line := range []string{
		`    navigator.serviceWorker.register(pages.createScriptURL("/sw.js"), { updateViaCache: "none" });`,
		`importScripts(pages.createScriptURL("/a.js"));`, `postMessage(x); fetch(u);`,
	} {
		if bad := badLoads(line); bad != nil {
			t.Errorf("%q refused: %q", line, bad)
		}
	}
}

// The consent page's CSP is the app's, with forms also allowed to the
// client's redirect.
func TestCSPFormAction(t *testing.T) {
	t.Parallel()
	got := cspFormAction("https://example.com")
	want := strings.Replace(contentSecurityPolicy, "form-action 'self';", "form-action 'self' https://example.com;", 1)
	if got != want || got == contentSecurityPolicy {
		t.Errorf("cspFormAction: %q", got)
	}
	for origin, action := range map[string]string{
		"":                       "'self'",
		"https://example.com":    "'self' https://example.com",
		"http://127.0.0.1:8123":  "'self' http://127.0.0.1:8123",
		"http://[::1]:8123":      "'self' http:", // no policy can name it
		"com.example.assistant:": "'self' com.example.assistant:",
	} {
		w := httptest.NewRecorder()
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		consentCSP(w, origin)
		if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action "+action+";") {
			t.Errorf("a client at %q: %s", origin, csp)
		}
	}
}
