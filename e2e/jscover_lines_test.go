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
	least, most := sc.lineCounts(sc.charCounts(cov))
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
