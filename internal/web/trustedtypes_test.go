package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// sinks are what hands a script HTML or code as text, however it's
// spelled: the bare words catch +=, bracket access, a sink called
// through a variable and an assignment split over two lines, and the
// "script" literal any script element built here (its text or src).
// A first argument to setTimeout or setInterval must be a function, on
// the same line as the call.
var sinks = regexp.MustCompile(`\b(innerHTML|outerHTML|insertAdjacentHTML|setHTML|setHTMLUnsafe|parseHTMLUnsafe|createContextualFragment|srcdoc|parseFromString|write|writeln|eval|Function)\b|["'\x60]script["'\x60]|\bset(Timeout|Interval)\s*\(\s*([^\sfa-zA-Z(]|$)`)

// loads are what runs a script from a URL.
var loads = regexp.MustCompile(`\b(serviceWorker\.register|Worker|SharedWorker|importScripts)\s*\(\s*([^,)]*)`)

// checkScript reports each line of the script js (named name) that hands
// the DOM text as HTML or code, unless it parses a page through the
// policy, and each script it loads other than through the policy. It
// returns how many lines go through the policy's createHTML.
func checkScript(t *testing.T, name, js string) (parsed int) {
	t.Helper()
	for i, line := range strings.Split(js, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if m := sinks.FindString(line); m != "" {
			if pageParse.MatchString(line) {
				parsed++
			} else {
				t.Errorf("%s:%d: %q hands the DOM text as HTML or code; build elements instead", name, i+1, m)
			}
		}
		for _, m := range loads.FindAllStringSubmatch(line, -1) {
			if !strings.HasPrefix(m[2], "pages.createScriptURL(") {
				t.Errorf("%s:%d: %s loads %q, not a script URL through the policy", name, i+1, m[1], m[2])
			}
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
		t.Errorf("%d pages parsed through the policy, want 2 (post's document.write, fetchPage's DOMParser)", parsed)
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
	for _, line := range []string{
		`el.innerHTML = s;`, `el.innerHTML += s;`, `el["innerHTML"] = s;`, `el.outerHTML += s;`,
		`el.innerHTML`, `document["write"](s);`, `var w = document.write;`, `w.call(document, s);
		document.writeln(s);`, `Function("return 1")();`, `new Function(s);`, `eval(s);`,
		`setTimeout("go()", 10);`, "setInterval(`go()`, 10);", `setTimeout(  'go()');`, `setTimeout ("go()", 10);`,
		`setTimeout(`,
		`var s = document.createElement("script");`, `el.insertAdjacentHTML("beforeend", s);`,
		`new DOMParser().parseFromString(s, "text/html");`, `document.write(page);`,
		`document.write(pages.createHTML(page)); el.innerHTML = s;`,
	} {
		if !sinks.MatchString(line) || pageParse.MatchString(line) {
			t.Errorf("%q passes", line)
		}
	}
	for _, line := range []string{
		`setTimeout(function () {`, `setTimeout(search, 300, i);`, `setTimeout(() => go(), 1);`,
		`navigator.clipboard.writeText(v);`, `return r.text();`, `el.textContent = s;`, `writer.close();`,
	} {
		if sinks.MatchString(line) {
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
	} {
		if m := loads.FindStringSubmatch(line); m == nil || strings.HasPrefix(m[2], "pages.createScriptURL(") {
			t.Errorf("%q passes", line)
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
}
