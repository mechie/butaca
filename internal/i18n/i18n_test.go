package i18n

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n/i18ntest"
)

func TestPrinter(t *testing.T) {
	p := For("en")
	if got := p.T("oauth.seen", "3 May"); got != "Seen 3 May" {
		t.Errorf("T with args: %q", got)
	}
	if got := p.T("no.such.id"); got != "[no.such.id]" {
		t.Errorf("missing id: %q", got)
	}
	if got := p.N("library.count", 1); got != "1 title" {
		t.Errorf("N one: %q", got)
	}
	if got := p.N("library.count", 0); got != "0 titles" {
		t.Errorf("N zero: %q", got)
	}
	if got := p.N("whole.watched", 1); got != "Watched once" {
		t.Errorf("N one, spelt out: %q", got)
	}
	for d, want := range map[fuzzy.Date]string{"2019": "2019", "2019-03": "Mar 2019", "2019-03-04": "4 Mar 2019", "": ""} {
		if got := p.Date(d); got != want {
			t.Errorf("Date(%q) = %q, want %q", d, got, want)
		}
	}
	if got := p.Tenths(43) + " " + p.Tenths(0.064); got != "43.0 0.1" {
		t.Errorf("Tenths = %q", got)
	}
	if got := p.Number(62.5); got != "62.5" {
		t.Errorf("Number %q", got)
	}
	if For("xx").Lang != Default {
		t.Error("unsupported locale doesn't fall back")
	}
}

func TestCatalan(t *testing.T) {
	p := For("ca")
	for d, want := range map[fuzzy.Date]string{
		"2019":       "2019",
		"2019-03":    "març 2019",
		"2026-10":    "oct. 2026",
		"2019-03-04": "4 de març 2019",
		"2026-10-12": "12 d'oct. 2026",
		"2026-08-01": "1 d'ag. 2026",
	} {
		if got := p.Date(d); got != want {
			t.Errorf("Date(%q) = %q, want %q", d, got, want)
		}
	}
	if got := p.Tenths(100); got != "100,0" {
		t.Errorf("Tenths = %q", got)
	}
	if got := p.Number(62.5); got != "62,5" {
		t.Errorf("Number %q", got)
	}
	if got := p.N("library.count", 1); got != "1 títol" {
		t.Errorf("N one: %q", got)
	}
	if got := p.N("library.count", 3); got != "3 títols" {
		t.Errorf("N other: %q", got)
	}
}

func TestFallback(t *testing.T) {
	saved := ca["nav.home"]
	delete(ca, "nav.home")
	defer func() { ca["nav.home"] = saved }()
	if got := For("ca").T("nav.home"); got != en["nav.home"] {
		t.Errorf("fallback %q", got)
	}
}

func TestInt(t *testing.T) {
	for _, c := range []struct {
		lang string
		n    int
		want string
	}{
		{"en", 0, "0"}, {"en", 999, "999"}, {"en", 1000, "1,000"}, {"en", 1234567, "1,234,567"}, {"en", -12345, "-12,345"},
		{"ca", 999, "999"}, {"ca", 1234, "1234"}, {"ca", 12345, "12.345"}, {"ca", 1234567, "1.234.567"}, {"ca", -1234, "-1234"},
	} {
		if got := For(c.lang).Int(c.n); got != c.want {
			t.Errorf("%s Int(%d) = %q, want %q", c.lang, c.n, got, c.want)
		}
	}
	want := map[int]string{32: "-2,147,483,648", 64: "-9,223,372,036,854,775,808"}[strconv.IntSize]
	if got := For("en").Int(math.MinInt); got != want {
		t.Errorf("Int(MinInt) = %q, want %q", got, want)
	}
}

func TestParseNumber(t *testing.T) {
	for in, want := range map[string]float64{"62.5": 62.5, "62,5": 62.5, " 3 ": 3} {
		if got, err := ParseNumber(in); err != nil || got != want {
			t.Errorf("ParseNumber(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseNumber("lots"); err == nil {
		t.Error("ParseNumber accepted text")
	}
}

func TestMatch(t *testing.T) {
	cases := map[string]string{
		"":                                 "",
		"ca":                               "ca",
		"ca-ES,ca;q=0.9,en;q=0.8":          "ca",
		"es-ES,es;q=0.9,en;q=0.8,ca;q=0.7": "en",
		"en-US;q=0.5, ca;q=0.6":            "ca",
		"fr":                               "",
	}
	for in, want := range cases {
		if got := Match(in); got != want {
			t.Errorf("Match(%q) = %q, want %q", in, got, want)
		}
	}
}

// The CI check for translations: every catalog has exactly the English
// IDs, plurals come in pairs, and every translation uses each of the
// English message's arguments, with the same verb.
func TestCatalogs(t *testing.T) {
	for id := range en {
		if base, ok := strings.CutSuffix(id, ".one"); ok {
			if _, ok := en[base+".other"]; !ok {
				t.Errorf("%s has no .other", id)
			}
		}
	}
	for _, lang := range Locales() {
		if !Supported(lang) {
			t.Errorf("%s is listed but has no catalog", lang)
		}
	}
	for lang, cat := range catalogs {
		if lang == Default {
			continue
		}
		for id := range en {
			if _, ok := cat[id]; !ok {
				t.Errorf("%s: %s is not translated (add it to %s.go)", lang, id, lang)
			}
		}
		for id, msg := range cat {
			ref, ok := en[id]
			if !ok {
				t.Errorf("%s: %s isn't in the English catalog", lang, id)
				continue
			}
			args, wants := sampleArgs(ref)
			if len(args) == 0 {
				continue // printed as is, not as a format
			}
			got := fmt.Sprintf(msg, args...)
			if strings.Contains(got, "%!") {
				t.Errorf("%s: %s: bad format: %q", lang, id, got)
			}
			for _, w := range wants {
				if !strings.Contains(got, w) {
					t.Errorf("%s: %s doesn't use argument %s: %q", lang, id, w, got)
				}
			}
		}
	}
}

func TestTestIDs(t *testing.T) {
	ids, err := i18ntest.IDs()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	if want := slices.Sorted(maps.Keys(en)); !slices.Equal(ids, want) {
		t.Errorf("i18ntest.IDs has %d IDs, the catalog %d", len(ids), len(want))
	}
}

var verb = regexp.MustCompile(`%(?:\[(\d+)\])?([a-z%])`)

// sampleArgs builds distinct arguments for the English format ref, and
// the text each should produce.
func sampleArgs(ref string) (args []any, wants []string) {
	next := 0
	for _, m := range verb.FindAllStringSubmatch(ref, -1) {
		if m[2] == "%" {
			continue
		}
		i := next
		if m[1] != "" {
			i, _ = strconv.Atoi(m[1])
			i--
		}
		next = i + 1
		for len(args) <= i {
			args = append(args, nil)
			wants = append(wants, "")
		}
		if m[2] == "d" {
			args[i] = 9001 + i
		} else {
			args[i] = fmt.Sprintf("<arg%d>", i+1)
		}
		wants[i] = fmt.Sprint(args[i])
	}
	return args, wants
}

// Catalan elides el, al and del before 1 and 11, whatever an argument
// puts there; English and other numbers are left alone.
func TestCatalanElision(t *testing.T) {
	ca, en := For("ca"), For("en")
	for _, c := range []struct{ got, want string }{
		{ca.T("entry.fetched", ca.Date("2026-03-01")), "Obtingut l'1 de març 2026"},
		{ca.T("entry.fetched", ca.Date("2026-10-11")), "Obtingut l'11 d'oct. 2026"},
		{ca.T("entry.fetched", ca.Date("2026-03-04")), "Obtingut el 4 de març 2026"},
		{ca.T("entry.fetched", ca.Date("2026-03-21")), "Obtingut el 21 de març 2026"},
		{ca.T("entry.fetched", ca.Date("2026-03-10")), "Obtingut el 10 de març 2026"},
		{ca.T("oauth.lasts_until", ca.Date("2026-08-01")), "Fins a l'1 d'ag. 2026."},
		{ca.T("inbox.series_out", ca.Date("2026-03-11")), "des de l'11 de març 2026"},
		{fmt.Sprintf(elide("el seu %d, no el %d", []any{8, 1}), 8, 1), "el seu 8, no l'1"},
		{ca.T("review.score", 11), "coincidència de l'11 %"},
		{ca.T("review.score", 111), "coincidència del 111 %"},
		{ca.T("stats.same_as", 2011), "Igual que el 2011"},
		{fmt.Sprintf(elide("el seu %d, no el %d", []any{1, 11}), 1, 11), "el seu 1, no l'11"},
		{ca.T("toast.played", "1"), "Has apuntat una partida de 1"},
		{fmt.Sprintf(elide("El %s i al %[1]s, del %d %%", []any{"1", 11}), "1", 11), "L'1 i a l'1, de l'11 %"},
		{fmt.Sprintf(elide("Del %d, el %d", []any{11, 2}), 11, 2), "De l'11, el 2"},
		{elide("Bel %s, novel %s", []any{"1", "11"}), "Bel %s, novel %s"},
		{elide("el %[3]d", []any{1, 1}), "el %[3]d"},
		{elide("el %[0]d", []any{1}), "el %[0]d"},
		{elide("el %[99999999999999999999]d", []any{1}), "el %[99999999999999999999]d"},
		{elide("el %*d i el %d", []any{3, 2, 1}), "el %*d i el %d"},
		{elide("%del %d", []any{5, 1}), "%del %d"},
		{elide("100%% el %d", []any{1}), "100%% l'%d"},
		{elide("el %[2]d, el %d", []any{1, 11, 2}), "l'%[2]d, el %d"},
		{elide("el %-[2]d, el %d", []any{11, 2, 1}), "el %-[2]d, l'%d"},
		{elide("el %3d", []any{1}), "el %3d"},
		{elide("el %s, el %s, el %s", []any{"1r", "1.000", "1,5"}), "el %s, el %s, l'%s"},
		{ca.N("stats.more_than", 1, 11, "1"), "1 més que l'11"},
		{en.T("entry.fetched", en.Date("2026-03-01")), "Fetched 1 Mar 2026"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	// Titles are printed as they are, wherever they sit, even beside a
	// date on the 11th that does take an elided article.
	for _, title := range []string{"El 11", "L'1", "El 1 de 2", "11", "el 1", "Al 11", "Del 1"} {
		if got, want := ca.T("toast.played", title), "Has apuntat una partida de "+title; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		args := []any{title, ca.Date("2026-10-11")}
		got := fmt.Sprintf(elide("%s, el %s", args), args...)
		if want := title + ", l'11 d'oct. 2026"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
