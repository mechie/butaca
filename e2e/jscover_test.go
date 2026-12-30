package e2e

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/debugger"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/profiler"
	"github.com/chromedp/chromedp"
)

// JavaScript coverage (make jscover): with BUTACA_E2E_JSCOVER set to a
// folder, every tab records V8's block coverage from before its first
// page, and each test's share of the app's scripts (internal/web/static)
// is written there when the run ends: js.lcov (one record per test and
// script, so it says which tests run each line), summary.txt and
// index.html (each script's lines, coloured by whether any test ran them).
// The service worker runs in a target of its own and isn't measured.

// staticDir is where the scripts under /static/ come from, from e2e/.
const staticDir = "../internal/web/static"

var jsCover *jsCoverage

type jsCoverage struct {
	dir     string
	mu      sync.Mutex
	records []coverRecord
}

// coverRecord is one test's coverage of the app's scripts.
type coverRecord struct {
	test    string
	scripts []*profiler.ScriptCoverage
}

func startJSCoverage(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	jsCover = &jsCoverage{dir: dir}
	return nil
}

// recordJSCoverage starts a tab's coverage, before it opens a page.
//
// Chrome drops a page's counts when the tab moves on, and answers nothing
// for the tab while a navigation is under way. So a listener in a world of
// its own pauses the page as it starts one (the Navigation API's navigate
// event, which a link, a form, a script and a reload fire), and
// watchJSCoverage takes what the page ran before it lets it go on. Back
// and Forward fire it once under way, too late to pause, so taps (which
// lead to those) take the counts first; a page loses what ran between a
// tap and its going Back. Chrome also sends counts on its own while a page
// loads (its paints).
//
// A tab without JavaScript runs none, and refuses the listener.
func recordJSCoverage(ctx context.Context, tg *chromedp.Target, noJS bool) error {
	if jsCover == nil || noJS {
		return nil
	}
	if _, err := cdp.Call(ctx, tg, profiler.Enable, cdp.Empty{}); err != nil {
		return err
	}
	if _, err := cdp.Call(ctx, tg, debugger.Enable, debugger.EnableParams{}); err != nil {
		return err
	}
	yes := true
	if _, err := cdp.Call(ctx, tg, profiler.StartPreciseCoverage, profiler.StartPreciseCoverageParams{CallCount: &yes, Detailed: &yes, AllowTriggeredUpdates: &yes}); err != nil {
		return err
	}
	_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
		Source:    leaveScript,
		WorldName: "e2e-jscover",
	})
	return err
}

// leaveHook is the listener that pauses a page as it starts a navigation.
const leaveHook = "jscoverLeaving"

// leaveScript pauses once, on the page's first navigation to another
// document: a second one starts while the first is under way, when the
// pause could never be lifted. A replaceState (a search's redraw) fires
// navigate too, but within the document.
const leaveScript = `if (window.navigation) {
	let leaving = false;
	navigation.addEventListener("navigate", function ` + leaveHook + `(e) {
		if (leaving || e.navigationType === "traverse" || e.destination.sameDocument || e.downloadRequest !== null) return;
		leaving = true;
		debugger;
	});
}`

// watchJSCoverage keeps what the tab runs: the counts Chrome sends, and
// those taken as a page leaves.
func (s *session) watchJSCoverage() {
	if jsCover == nil {
		return
	}
	// Listen, not Events: an update Chrome sends before answering a
	// take is kept before the take returns, so the test's last take
	// misses none.
	if err := chromedp.Listen(s.ctx, func(ev any) {
		if u, ok := ev.(*profiler.EventPreciseCoverageDeltaUpdate); ok {
			s.keepJSCoverage(u.Result)
		}
	}); err != nil {
		s.t.Logf("js coverage: %v", err)
	}
	pauses := chromedp.Events(s.ctx, debugger.Paused)
	go func() {
		for ev, err := range pauses {
			if err != nil {
				return
			}
			if len(ev.CallFrames) > 0 && ev.CallFrames[0].FunctionName == leaveHook {
				s.flushJSCoverage()
			}
			// Nothing else pauses: carry on whatever it was.
			ctx, cancel := context.WithTimeout(s.ctx, stepTimeout)
			_, err := chromedp.Call(ctx, debugger.Resume, debugger.ResumeParams{})
			cancel()
			if err != nil {
				s.t.Logf("js coverage: resuming the page: %v", err)
			}
		}
	}()
}

// flushJSCoverage keeps what the tab ran since the last time.
func (s *session) flushJSCoverage() {
	if jsCover == nil || s.c.noJS {
		return
	}
	// A take resets Chrome's counts: the pause's and the test's own must
	// not interleave, or the last one can return before the counts the
	// other took are kept.
	s.takeMu.Lock()
	defer s.takeMu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, stepTimeout)
	defer cancel()
	res, err := chromedp.Call(ctx, profiler.TakePreciseCoverage, cdp.Empty{})
	if err != nil {
		s.t.Logf("js coverage: %v", err)
		return
	}
	s.keepJSCoverage(res.Result)
}

// takeJSCoverage keeps the session's coverage for the report.
func (s *session) takeJSCoverage() {
	if jsCover == nil {
		return
	}
	s.flushJSCoverage()
	s.mu.Lock()
	kept := s.scripts
	s.mu.Unlock()
	jsCover.mu.Lock()
	defer jsCover.mu.Unlock()
	// A test with tabs of its own (s.as) has one record, of them all.
	for i, rec := range jsCover.records {
		if rec.test == s.t.Name() {
			jsCover.records[i].scripts = append(rec.scripts, kept...)
			return
		}
	}
	jsCover.records = append(jsCover.records, coverRecord{test: s.t.Name(), scripts: kept})
}

func (s *session) keepJSCoverage(scripts []*profiler.ScriptCoverage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range scripts {
		if staticScript(sc.URL) != "" {
			s.scripts = append(s.scripts, sc)
		}
	}
}

// staticScript is the file name of one of the app's scripts at u, or "".
func staticScript(u string) string {
	p, err := url.Parse(u)
	if err != nil || !strings.HasPrefix(p.Path, "/static/") || !strings.HasSuffix(p.Path, ".js") {
		return ""
	}
	return path.Base(p.Path)
}

// script is one of the app's scripts, split into lines.
type script struct {
	name  string
	lines []string
	// starts holds each line's first UTF-16 offset, which is how V8
	// counts; the last entry is the source's length.
	starts []int
	code   []bool // lines that hold code, not blanks, comments or closers
}

func loadScript(name string) (*script, error) {
	src, err := os.ReadFile(filepath.Join(staticDir, name))
	if err != nil {
		return nil, err
	}
	return newScript(name, string(src)), nil
}

func newScript(name, src string) *script {
	sc := &script{name: name, lines: strings.Split(src, "\n")}
	off := 0
	for _, l := range sc.lines {
		sc.starts = append(sc.starts, off)
		off += len(utf16.Encode([]rune(l))) + 1
		sc.code = append(sc.code, isCode(l))
	}
	sc.starts = append(sc.starts, off-1)
	return sc
}

// isCode tells a line with something to run from one that has none of its
// own: blank, a comment, or only closing brackets.
func isCode(l string) bool {
	t := strings.TrimSpace(l)
	if t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") {
		return false
	}
	return strings.Trim(t, "})];,") != ""
}

// charCounts paints V8's ranges over the source, inner ranges over the
// ones holding them: how often each character ran.
//
// An update Chrome sends after a reset can leave out a function that
// didn't run since, even inside one that did, whose count would then
// paint it. But a function that ran is never left out, so each function
// known from any update (known: their spans) that this one leaves out
// counts 0 in it.
func (sc *script) charCounts(cov *profiler.ScriptCoverage, known map[span]bool) []int64 {
	n := sc.starts[len(sc.starts)-1]
	counts := make([]int64, n)
	var ranges []*profiler.CoverageRange
	listed := map[span]bool{}
	for _, f := range cov.Functions {
		ranges = append(ranges, f.Ranges...)
		if len(f.Ranges) > 0 {
			listed[spanOf(f)] = true
		}
	}
	for sp := range known {
		if !listed[sp] {
			ranges = append(ranges, &profiler.CoverageRange{StartOffset: sp[0], EndOffset: sp[1]})
		}
	}
	slices.SortStableFunc(ranges, func(a, b *profiler.CoverageRange) int {
		return cmp.Or(cmp.Compare(a.StartOffset, b.StartOffset), cmp.Compare(b.EndOffset, a.EndOffset))
	})
	for _, r := range ranges {
		for i := max(r.StartOffset, 0); i < min(r.EndOffset, int64(n)); i++ {
			counts[i] = r.Count
		}
	}
	return counts
}

// span is a function's extent in the source, in UTF-16 offsets.
type span [2]int64

func spanOf(f *profiler.FunctionCoverage) span {
	return span{f.Ranges[0].StartOffset, f.Ranges[0].EndOffset}
}

// lineCounts gives each code line the least count among its characters
// (0: some of it never ran) and the most (0: none of it ran). Each of
// Chrome's updates counts only what ran since the one before, so counts
// are added up by character before they're read by line.
func (sc *script) lineCounts(counts []int64) (least, most []int64) {
	least, most = make([]int64, len(sc.lines)), make([]int64, len(sc.lines))
	for i, l := range sc.lines {
		if !sc.code[i] {
			continue
		}
		first := true
		for j, u := range utf16.Encode([]rune(l)) {
			if u == ' ' || u == '\t' || sc.starts[i]+j >= len(counts) {
				continue
			}
			c := counts[sc.starts[i]+j]
			if first {
				least[i], most[i], first = c, c, false
			}
			least[i], most[i] = min(least[i], c), max(most[i], c)
		}
	}
	return least, most
}

// fileCover is what all tests ran of one script.
type fileCover struct {
	*script
	counts []int64    // by character, summed over tests
	tests  [][]string // the tests that ran each line, all of it
}

func (files coverFiles) get(name string) (*fileCover, error) {
	if fc := files[name]; fc != nil {
		return fc, nil
	}
	sc, err := loadScript(name)
	if err != nil {
		return nil, err
	}
	fc := &fileCover{script: sc, counts: make([]int64, sc.starts[len(sc.starts)-1]), tests: make([][]string, len(sc.lines))}
	files[name] = fc
	return fc, nil
}

type coverFiles map[string]*fileCover

func writeJSCoverage() error {
	if jsCover == nil {
		return nil
	}
	files := coverFiles{}
	known := map[string]map[span]bool{} // each script's functions
	for _, rec := range jsCover.records {
		for _, cov := range rec.scripts {
			name := staticScript(cov.URL)
			if known[name] == nil {
				known[name] = map[span]bool{}
			}
			for _, f := range cov.Functions {
				if len(f.Ranges) > 0 {
					known[name][spanOf(f)] = true
				}
			}
		}
	}
	var lcov strings.Builder
	slices.SortFunc(jsCover.records, func(a, b coverRecord) int { return cmp.Compare(a.test, b.test) })
	for _, rec := range jsCover.records {
		// A test's tab loads a script again on each page, and Chrome
		// sends it in parts: add them up.
		perTest := map[string][]int64{}
		for _, cov := range rec.scripts {
			name := staticScript(cov.URL)
			fc, err := files.get(name)
			if err != nil {
				return err
			}
			sum := perTest[name]
			if sum == nil {
				sum = make([]int64, len(fc.counts))
			}
			for i, c := range fc.charCounts(cov, known[name]) {
				sum[i] += c
			}
			perTest[name] = sum
		}
		for _, name := range slices.Sorted(maps.Keys(perTest)) {
			fc, sum := files[name], perTest[name]
			for i, c := range sum {
				fc.counts[i] += c
			}
			least, _ := fc.lineCounts(sum)
			fmt.Fprintf(&lcov, "TN:%s\nSF:internal/web/static/%s\n", lcovName(rec.test), name)
			found, hit := 0, 0
			for i, c := range least {
				if !fc.code[i] {
					continue
				}
				found++
				if c > 0 {
					hit++
					fc.tests[i] = append(fc.tests[i], rec.test)
				}
				fmt.Fprintf(&lcov, "DA:%d,%d\n", i+1, c)
			}
			fmt.Fprintf(&lcov, "LF:%d\nLH:%d\nend_of_record\n", found, hit)
		}
	}
	if err := os.WriteFile(filepath.Join(jsCover.dir, "js.lcov"), []byte(lcov.String()), 0o644); err != nil {
		return err
	}

	// Scripts no test loaded still count, as all unrun.
	statics, err := filepath.Glob(filepath.Join(staticDir, "*.js"))
	if err != nil {
		return err
	}
	for _, p := range statics {
		if _, err := files.get(filepath.Base(p)); err != nil {
			return err
		}
	}
	var summary strings.Builder
	var page []htmlFile
	allFound, allRun, allPart := 0, 0, 0
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fc := files[name]
		least, most := fc.lineCounts(fc.counts)
		found, run, part := 0, 0, 0
		hf := htmlFile{Name: name}
		for i, l := range fc.lines {
			hl := htmlLine{N: i + 1, Text: l}
			if fc.code[i] {
				found++
				switch {
				case least[i] > 0:
					run++
					hl.Class = "run"
				case most[i] > 0:
					part++
					hl.Class = "part"
				default:
					hl.Class = "unrun"
				}
				hl.Tests = len(fc.tests[i])
				hl.Title = strings.Join(fc.tests[i], "\n")
			}
			hf.Lines = append(hf.Lines, hl)
		}
		hf.Summary = fmt.Sprintf("%.1f%% of %d lines run, %d in part", pct(run, found), found, part)
		page = append(page, hf)
		fmt.Fprintf(&summary, "%5.1f%%  %4d/%4d lines, %3d in part  %s\n", pct(run, found), run, found, part, name)
		allFound, allRun, allPart = allFound+found, allRun+run, allPart+part
	}
	fmt.Fprintf(&summary, "%5.1f%%  %4d/%4d lines, %3d in part  (all, %d tests)\n", pct(allRun, allFound), allRun, allFound, allPart, len(jsCover.records))
	if err := os.WriteFile(filepath.Join(jsCover.dir, "summary.txt"), []byte(summary.String()), 0o644); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(jsCover.dir, "index.html"))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := coverPage.Execute(f, page); err != nil {
		return err
	}
	ran := map[string]bool{}
	for _, rec := range jsCover.records {
		ran[rec.test] = true
	}
	if problems := checkJSCoverage(files, ran, jsCanaries); len(problems) > 0 {
		return fmt.Errorf("the report looks wrong (a Chrome update may have changed what recordJSCoverage relies on):\n\t%s", strings.Join(problems, "\n\t"))
	}
	return nil
}

// jsCanary is a line whose coverage the tests settle: a report that gets
// it wrong is wrong elsewhere too, and Chrome's part in it can change
// with a new version without anything failing. The line is found by its
// text, so it may move.
type jsCanary struct {
	file, text string
	test       string // the test that runs it all, or doesn't; "" for all of them
	ran        bool
	// With no text: at most this share of the file's lines is the
	// test's.
	most float64
	why  string
}

var jsCanaries = []jsCanary{
	// Typed after the page loaded, sent as it leaves: the pause on
	// navigate keeps it.
	{file: "people.js", text: "ev.formData.set(", test: "TestPeople", ran: true, why: "TestPeople saves people it typed in"},
	// The test opens one page, which reloads from its own script: reading
	// Chrome's updates as if they listed every function once credited it
	// with nearly all of app.js (a third is right).
	{file: "app.js", test: "TestTimeZoneFollowsDevice", most: 0.5, why: "TestTimeZoneFollowsDevice only opens the home page"},
	// ... and a share that low still needs its counts: it reloads here.
	{file: "app.js", text: "drawn !== tz &&", test: "TestTimeZoneFollowsDevice", ran: true, why: "TestTimeZoneFollowsDevice reloads for the device's zone"},
	{file: "app.js", text: `b.classList.add("copied")`, why: "the one test that taps a copy button is refused the clipboard"},
}

// checkJSCoverage says which canaries the report gets wrong. One whose
// test didn't run (go test -run) is skipped.
func checkJSCoverage(files coverFiles, ran map[string]bool, canaries []jsCanary) []string {
	var problems []string
	for _, c := range canaries {
		if c.test != "" && !ran[c.test] {
			continue
		}
		fc := files[c.file]
		if fc == nil {
			problems = append(problems, fmt.Sprintf("%s: not in the report", c.file))
			continue
		}
		if c.text == "" {
			code, its := 0, 0
			for i := range fc.lines {
				if fc.code[i] {
					code++
					if slices.Contains(fc.tests[i], c.test) {
						its++
					}
				}
			}
			if share := float64(its) / float64(max(code, 1)); share > c.most {
				problems = append(problems, fmt.Sprintf("%s: %s ran %.0f%% of it, want at most %.0f%%, as %s", c.file, c.test, 100*share, 100*c.most, c.why))
			}
			continue
		}
		line := -1
		for i, l := range fc.lines {
			if strings.Contains(l, c.text) {
				if line >= 0 {
					line = -2
					break
				}
				line = i
			}
		}
		if line < 0 {
			problems = append(problems, fmt.Sprintf("%s: no one line holds %q (update jsCanaries)", c.file, c.text))
			continue
		}
		var got bool
		if c.test == "" {
			_, most := fc.lineCounts(fc.counts)
			got = most[line] > 0
		} else {
			got = slices.Contains(fc.tests[line], c.test)
		}
		if got != c.ran {
			who := c.test
			if who == "" {
				who = "a test"
			}
			verb := "ran"
			if !c.ran {
				verb = "didn't run"
			}
			problems = append(problems, fmt.Sprintf("%s:%d (%q): want %s %s it, as %s", c.file, line+1, c.text, who, verb, c.why))
		}
	}
	return problems
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}

// lcovName makes a test's name one lcov takes: letters, digits and _.
func lcovName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, s)
}

type htmlFile struct {
	Name, Summary string
	Lines         []htmlLine
}

type htmlLine struct {
	N           int
	Text, Class string
	Title       string
	Tests       int
}

var coverPage = template.Must(template.New("").Parse(`<!doctype html>
<meta charset="utf-8"><title>JavaScript coverage</title>
<style>
body { font: 13px/1.4 ui-monospace, monospace; margin: 1rem; }
.l { display: grid; grid-template-columns: 4em 3em 1fr; white-space: pre; }
.n, .t { color: #888; text-align: right; padding-right: .7em; }
.run { background: #e6f4e6; } .part { background: #fff3c4; } .unrun { background: #fbdcdc; }
h2 { font-family: sans-serif; margin-top: 2rem; }
</style>
<p>Lines of the app's scripts the browser tests ran: green all of it, yellow part, red none. The second column counts the tests that ran a line all through; hover for their names.</p>
<ul>{{range .}}<li><a href="#{{.Name}}">{{.Name}}</a>: {{.Summary}}</li>{{end}}</ul>
{{range .}}<h2 id="{{.Name}}">{{.Name}}</h2><p>{{.Summary}}</p>
{{range .Lines}}<div class="l {{.Class}}" title="{{.Title}}"><span class="n">{{.N}}</span><span class="t">{{if .Class}}{{.Tests}}{{end}}</span><span>{{.Text}}</span></div>
{{end}}{{end}}`))
