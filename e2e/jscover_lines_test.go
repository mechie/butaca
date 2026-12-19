package e2e

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/chromedp/cdproto/profiler"
)

// TestJSCoverageLines reads V8's ranges as make jscover does: inner ranges
// over outer ones, offsets in UTF-16 units, and a line run only when all
// of it ran.
func TestJSCoverageLines(t *testing.T) {
	lines := []string{
		`// “quoted” comment`, // non-ASCII before any code shifts offsets
		`function f(x) {`,
		`  if (x) return 1;`,
		`  return 2;`,
		`}`,
		`f(0);`,
	}
	src := strings.Join(lines, "\n")
	sc := newScript("t.js", src)
	at := func(s string) int64 { // the UTF-16 offset of s in src
		return int64(len(utf16.Encode([]rune(src[:strings.Index(src, s)]))))
	}
	end := int64(len(utf16.Encode([]rune(src))))
	cov := &profiler.ScriptCoverage{Functions: []*profiler.FunctionCoverage{
		{Ranges: []*profiler.CoverageRange{{StartOffset: 0, EndOffset: end, Count: 1}}},
		{Ranges: []*profiler.CoverageRange{
			{StartOffset: at("function"), EndOffset: at("f(0)") - 1, Count: 1},
			{StartOffset: at("return 1"), EndOffset: at("return 1") + int64(len("return 1;")), Count: 0},
		}},
	}}
	least, most := sc.lineCounts(sc.charCounts(cov, nil))
	if want := []int64{0, 1, 0, 1, 0, 1}; !slices.Equal(least, want) {
		t.Errorf("least = %v, want %v (line 3 only in part)", least, want)
	}
	if want := []int64{0, 1, 1, 1, 0, 1}; !slices.Equal(most, want) {
		t.Errorf("most = %v, want %v", most, want)
	}
	if want := []bool{false, true, true, true, false, true}; !slices.Equal(sc.code, want) {
		t.Errorf("code lines = %v, want %v", sc.code, want)
	}
}

// TestJSCoverageLeftOut reads an update that lists a function that ran
// but not the one inside it that didn't, as Chrome's can after a reset:
// the inner one, known from another update, counts 0, not its parent's.
func TestJSCoverageLeftOut(t *testing.T) {
	src := "function f() {\n  g = function () {\n    inner();\n  };\n  outer();\n}\n"
	sc := newScript("t.js", src)
	at := func(s string) int64 { return int64(strings.Index(src, s)) }
	fSpan := profiler.CoverageRange{StartOffset: 0, EndOffset: int64(len(src)) - 1}
	gSpan := profiler.CoverageRange{StartOffset: at("function ()"), EndOffset: at("};") + 1}
	full := &profiler.ScriptCoverage{Functions: []*profiler.FunctionCoverage{
		{Ranges: []*profiler.CoverageRange{&fSpan}},
		{Ranges: []*profiler.CoverageRange{&gSpan}},
	}}
	delta := &profiler.ScriptCoverage{Functions: []*profiler.FunctionCoverage{
		{Ranges: []*profiler.CoverageRange{{StartOffset: fSpan.StartOffset, EndOffset: fSpan.EndOffset, Count: 1}}},
	}}
	known := map[span]bool{spanOf(full.Functions[0]): true, spanOf(full.Functions[1]): true}
	least, _ := sc.lineCounts(sc.charCounts(delta, known))
	if want := []int64{1, 0, 0, 0, 1, 0, 0}; !slices.Equal(least, want) {
		t.Errorf("least = %v, want %v (g didn't run)", least, want)
	}
}

// TestJSCoverageCanaries checks that the canaries catch a report that
// credits lines wrongly, and let a right one through.
func TestJSCoverageCanaries(t *testing.T) {
	src := "function f() {\n  send();\n}\nfunction g() {\n  copy();\n}\n"
	report := func(sendBy []string, copied bool) coverFiles {
		fc := &fileCover{script: newScript("t.js", src)}
		fc.counts = make([]int64, fc.starts[len(fc.starts)-1])
		fc.tests = make([][]string, len(fc.lines))
		fc.tests[1] = sendBy
		if copied {
			at := fc.starts[4] + 2
			fc.counts[at] = 1
		}
		return coverFiles{"t.js": fc}
	}
	canaries := []jsCanary{
		{file: "t.js", text: "send()", test: "TestSend", ran: true, why: "it sends"},
		{file: "t.js", text: "send()", test: "TestOther", why: "it doesn't"},
		{file: "t.js", test: "TestOther", most: 0.4, why: "it runs little"},
		{file: "t.js", text: "copy()", why: "nothing copies"},
	}
	ran := map[string]bool{"TestSend": true, "TestOther": true}
	shared := func() coverFiles { // TestOther credited with g whole
		files := report([]string{"TestSend"}, false)
		fc := files["t.js"]
		for _, i := range []int{3, 4} {
			fc.tests[i] = []string{"TestOther"}
		}
		return files
	}
	if p := checkJSCoverage(report([]string{"TestSend"}, false), ran, canaries); len(p) != 0 {
		t.Errorf("a right report: %q", p)
	}
	for name, files := range map[string]coverFiles{
		"lost":      report(nil, false),
		"overcount": report([]string{"TestOther", "TestSend"}, false),
		"share":     shared(),
		"phantom":   report([]string{"TestSend"}, true),
	} {
		if p := checkJSCoverage(files, ran, canaries); len(p) != 1 {
			t.Errorf("%s: %d problems, want 1: %q", name, len(p), p)
		}
	}
	// A canary whose test didn't run is skipped; one whose line is gone isn't.
	if p := checkJSCoverage(report(nil, false), map[string]bool{"TestOther": true}, canaries); len(p) != 0 {
		t.Errorf("TestSend not run: %q", p)
	}
	gone := []jsCanary{{file: "t.js", text: "moved()"}, {file: "t.js", text: "()"}}
	if p := checkJSCoverage(report(nil, false), ran, gone); len(p) != 2 {
		t.Errorf("missing and ambiguous text: %q", p)
	}
}
