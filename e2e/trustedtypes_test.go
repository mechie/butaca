package e2e

import (
	"context"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// The CSP requires Trusted Types (internal/web/middleware.go): HTML text
// handed to the DOM, or a policy the CSP doesn't name, is refused, and
// every test's tab reports the violation (harness's violationScript), so
// a script that slips one in fails the tests that reach it. This checks
// both halves on a page.
func TestTrustedTypes(t *testing.T) {
	s := start(t, seeded)
	s.open("/library")
	got := step(s, "HTML text and a second policy", chromedp.Evaluate[[]string](`[
		(() => { try { document.createElement("div").innerHTML = "<b>x</b>"; return "allowed"; } catch (e) { return e.name; } })(),
		(() => { try { trustedTypes.createPolicy("other", { createHTML: s => s }); return "allowed"; } catch (e) { return e.name; } })(),
	]`))
	if len(got) != 2 || got[0] != "TypeError" || got[1] != "TypeError" {
		t.Errorf("innerHTML and createPolicy: %v, want both refused", got)
	}
	var reported []string
	logged := 0
	s.eventually("both violations reported", func(context.Context) bool {
		for _, p := range s.takeProblems() {
			if !strings.HasPrefix(p, "CSP violation: ") {
				// Chrome's own log line for each refusal, which can come
				// after the reports: wait for both, or finish sees one.
				if strings.Contains(p, "Trusted") || strings.Contains(p, "trusted-types") {
					logged++
					continue
				}
				t.Errorf("browser: %s", p)
				continue
			}
			reported = append(reported, p)
		}
		return len(reported) >= 2 && logged >= 2
	})
	for i, want := range []string{`"directive":"require-trusted-types-for"`, `"directive":"trusted-types"`} {
		if i >= len(reported) || !strings.Contains(reported[i], want) {
			t.Errorf("violations %q: want %s", reported, want)
		}
	}
}
