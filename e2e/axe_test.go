package e2e

import (
	_ "embed"
	"strings"

	"github.com/chromedp/chromedp"
)

// axeJS is axe-core (testdata/axe, MPL-2.0), the accessibility rules
// engine the tour runs on every page and open sheet, on top of its own
// checks in tourScript. It is vendored so the tests stay offline and need
// no npm. To bump: take package/axe.min.js and package/LICENSE from
// https://registry.npmjs.org/axe-core/-/axe-core-<version>.tgz.
//
//go:embed testdata/axe/axe.min.js
var axeJS string

// axeTags are the rules the tour holds pages to: WCAG 2.2, levels A and
// AA.
var axeTags = []string{"wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22a", "wcag22aa"}

// axeRunJS runs axe on root and lists each node that breaks a rule as
// "rule (impact): selector", at most three nodes a rule.
var axeRunJS = `(root => axe.run(root, {
	runOnly: {type: "tag", values: ["` + strings.Join(axeTags, `", "`) + `"]},
	resultTypes: ["violations"],
}).then(res => res.violations.flatMap(v => v.nodes.slice(0, 3).map(n =>
	v.id + " (" + v.impact + "): " + n.target.join(" ")))))`

// axe checks root (a JavaScript expression for an element, or
// "document") and returns what breaks a rule. The engine goes into the
// page the first time (a navigation drops it), through DevTools, which
// the page's CSP doesn't stop.
func (s *session) axe(root string) []string {
	s.t.Helper()
	if !step(s, "axe loaded", chromedp.Evaluate[bool](`typeof axe !== "undefined"`)) {
		step(s, "load axe", chromedp.Evaluate[bool](axeJS+"\n;true"))
	}
	return step(s, "axe", chromedp.Evaluate[[]string](axeRunJS+"("+root+")", chromedp.EvalAwaitPromise))
}
