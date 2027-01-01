package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

var (
	alertRE   = regexp.MustCompile(`<p class="error" role="alert">(.*?)</p>`)
	messageID = regexp.MustCompile(`\[[a-z_]+(\.[a-z_]+)+\]`)
)

// taps are buttons, with nothing typed to keep: a refused one answers
// with a message rather than a form.
var taps = map[string]bool{
	"POST /entries/{id}/score":                 true,
	"POST /passes/{id}/score":                  true,
	"POST /passes/{id}/status":                 true,
	"POST /year/{year}/rank/{type}/{id}/move":  true,
	"POST /collections/{id}/works/{work}/move": true,
}

// choice says whether a page offers field name as a choice of values
// (a select, or several buttons or boxes), which can't show one it
// doesn't offer.
func choice(page, name string) bool {
	attr := `name="` + name + `"`
	return strings.Contains(page, "<select "+attr) || strings.Count(page, attr) > 1
}

// TestFormErrors posts each route's invalid form (sweepRoutes) as robin,
// in each language. The answer is a 422 in that language that says what
// is wrong and writes nothing; unless the route is a tap, it is the form
// again (its error an alert), filled with what was sent.
func TestFormErrors(t *testing.T) {
	t.Parallel()
	f := loadSweepFixture(t)
	read := f.app(t)
	for _, r := range sweepRoutes {
		if r.invalid == "" {
			continue
		}
		t.Run(r.pattern, func(t *testing.T) {
			t.Parallel()
			invalid := strings.ReplaceAll(r.invalid, "{long}", strings.Repeat("a", store.MaxNotes+1))
			method, path, body := fill(t, r.pattern, invalid, f.values(t, read.d, r, sweepAttacker))
			if method != http.MethodPost {
				t.Fatalf("invalid is for POST routes")
			}
			sent, err := url.ParseQuery(invalid)
			if err != nil {
				t.Fatal(err)
			}
			said := map[string]string{}
			for _, lang := range i18n.Locales() {
				a := f.app(t)
				w := a.doIn(lang, method, path, body)
				page := w.Body.String()
				checkNesting(t, path, w)
				if w.Code != http.StatusUnprocessableEntity {
					t.Fatalf("%s: %d, want 422\n%s", lang, w.Code, pageMessage(page))
				}
				d, err := exactDigest(t.Context(), a.d)
				if err != nil {
					t.Fatal(err)
				}
				if c := changed(f.digest, d); len(c) > 0 {
					t.Errorf("%s: refused, but changed %v", lang, c)
				}
				if !strings.Contains(page, `<html lang="`+lang+`"`) {
					t.Errorf("%s: the page isn't in %s", lang, lang)
				}
				if l := messageID.FindAllString(page, -1); len(l) > 0 {
					t.Errorf("%s: untranslated %v", lang, l)
				}
				m := alertRE.FindStringSubmatch(page)
				if m == nil {
					if !taps[r.pattern] {
						t.Errorf("%s: the form isn't shown again, with its error", lang)
					}
					said[lang] = pageMessage(page)
					continue
				}
				said[lang] = m[1]
				for name, vals := range sent {
					for _, v := range vals {
						if v != "" && !strings.Contains(v, "{") && !strings.Contains(page, html.EscapeString(v)) && !choice(page, name) {
							t.Errorf("%s: the form doesn't show the %s sent, %q", lang, name, v)
						}
					}
				}
			}
			if said["en"] == said["ca"] {
				t.Errorf("the error reads the same in every language: %q", said["en"])
			}
		})
	}
}
