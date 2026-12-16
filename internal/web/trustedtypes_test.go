package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The CSP requires Trusted Types, so a script that hands HTML text to the
// DOM fails in the browser, and only on the path that does it. This
// catches it before then: the scripts build elements (app.js's el, svg
// and icon), and parse HTML only from the server's pages, through the
// one policy the CSP names.
func TestScriptsBuildElements(t *testing.T) {
	t.Parallel()
	sink := regexp.MustCompile(`\.(innerHTML|outerHTML)\s*=[^=]|insertAdjacentHTML|setHTML(Unsafe)?\(|parseHTMLUnsafe|createContextualFragment|srcdoc|\beval\(|new Function\(|setTimeout\(\s*["'\x60]|setInterval\(\s*["'\x60]`)
	parse := regexp.MustCompile(`(document\.write(ln)?|parseFromString)\(([^,)]*)`)
	load := regexp.MustCompile(`(serviceWorker\.register|new (Shared)?Worker|importScripts)\(([^,)]*)`)
	policy := regexp.MustCompile(`createPolicy\(\s*"([^"]*)"`)
	names := regexp.MustCompile(`trusted-types ([^;]*)`).FindStringSubmatch(contentSecurityPolicy)
	if names == nil {
		t.Fatal("the CSP names no Trusted Types policy")
	}
	files, err := fs.Glob(staticFS, "static/*.js")
	if err != nil || len(files) == 0 {
		t.Fatalf("no scripts: %v", err)
	}
	policies := 0
	for _, f := range files {
		js, err := staticFS.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(js), "\n") {
			if m := sink.FindString(line); m != "" {
				t.Errorf("%s:%d: %q gives the DOM HTML text; build elements instead", f, i+1, m)
			}
			for _, m := range parse.FindAllStringSubmatch(line, -1) {
				if !strings.HasPrefix(m[3], "pages.createHTML(") {
					t.Errorf("%s:%d: %s parses %q, not a page through the policy", f, i+1, m[1], m[3])
				}
			}
			for _, m := range load.FindAllStringSubmatch(line, -1) {
				if !strings.HasPrefix(m[3], "pages.createScriptURL(") {
					t.Errorf("%s:%d: %s loads %q, not a script URL through the policy", f, i+1, m[1], m[3])
				}
			}
			for _, m := range policy.FindAllStringSubmatch(line, -1) {
				policies++
				if f != "static/app.js" || m[1] != names[1] {
					t.Errorf("%s:%d: policy %q; the CSP allows only %q, made in app.js", f, i+1, m[1], names[1])
				}
			}
		}
	}
	if policies != 1 {
		t.Errorf("%d Trusted Types policies made, want 1", policies)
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
