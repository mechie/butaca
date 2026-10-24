package i18n

import (
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestPrinter(t *testing.T) {
	p := For("en")
	if got := p.T("footer.signed_in", "alex@example.com"); got != "Signed in as alex@example.com" {
		t.Errorf("T with args: %q", got)
	}
	if got := p.T("no.such.id"); got != "[no.such.id]" {
		t.Errorf("missing id: %q", got)
	}
	if got := p.N("library.count", 1); got != "1 item" {
		t.Errorf("N one: %q", got)
	}
	if got := p.N("library.count", 0); got != "0 items" {
		t.Errorf("N zero: %q", got)
	}
	for d, want := range map[fuzzy.Date]string{"2019": "2019", "2019-03": "Mar 2019", "2019-03-04": "4 Mar 2019", "": ""} {
		if got := p.Date(d); got != want {
			t.Errorf("Date(%q) = %q, want %q", d, got, want)
		}
	}
	if got := p.Number(62.5); got != "62.5" {
		t.Errorf("Number %q", got)
	}
	if For("xx").Lang != Default {
		t.Error("unsupported locale doesn't fall back")
	}
}

func TestFallback(t *testing.T) {
	saved := ca["number.decimal"]
	ca["number.decimal"] = ","
	defer func() {
		if saved == "" {
			delete(ca, "number.decimal")
		} else {
			ca["number.decimal"] = saved
		}
	}()
	p := For("ca")
	if got := p.Number(62.5); got != "62,5" {
		t.Errorf("Catalan number %q", got)
	}
	// Anything not yet translated falls back to English.
	if got := p.T("nav.home"); got == "" || strings.HasPrefix(got, "[") {
		t.Errorf("fallback %q", got)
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

// Plurals come in pairs, and every format in a translation takes the
// same arguments as the English one.
func TestCatalogs(t *testing.T) {
	for id := range en {
		if base, ok := strings.CutSuffix(id, ".one"); ok {
			if _, ok := en[base+".other"]; !ok {
				t.Errorf("%s has no .other", id)
			}
		}
	}
	for lang, cat := range catalogs {
		for id, msg := range cat {
			ref, ok := en[id]
			if !ok {
				t.Errorf("%s: %s isn't in the English catalog", lang, id)
				continue
			}
			if strings.Count(msg, "%") != strings.Count(ref, "%") {
				t.Errorf("%s: %s has different arguments from English", lang, id)
			}
		}
	}
}
