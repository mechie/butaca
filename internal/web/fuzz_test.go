package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
)

// localPath guards every redirect and back link (seeOther, redirect,
// queryBack). Whatever it accepts must stay on the site as a browser
// reads it once http.Redirect has cleaned it: browsers drop tabs and
// newlines and take a backslash for a slash.
func FuzzLocalPath(f *testing.F) {
	for _, s := range []string{
		"/", "/entries/abcdefghijklm", "/library?status=done&type=movie#x", "//evil.example", `/\evil.example`,
		"/\t/evil.example", "/\n/evil.example", "https://evil.example/", "javascript:alert(1)", "/%2F%2Fevil.example",
		" /x", "", `\\evil.example`, "/./", "/..//evil.example", `/a/../\evil.example`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		if !localPath(p) {
			return
		}
		rec := httptest.NewRecorder()
		http.Redirect(rec, httptest.NewRequest(http.MethodGet, "/", nil), p, http.StatusSeeOther)
		browser := strings.NewReplacer("\t", "", "\n", "", "\r", "", `\`, "/").Replace(rec.Header().Get("Location"))
		if !strings.HasPrefix(browser, "/") || strings.HasPrefix(browser, "//") {
			t.Fatalf("localPath(%q) is true, but a browser goes to %q", p, browser)
		}
		u, err := url.Parse(browser)
		if err != nil || u.Host != "" || u.Scheme != "" || u.User != nil {
			t.Fatalf("localPath(%q) is true, but it reads as %#v (%v)", p, u, err)
		}
	})
}

// A quick-rating card key goes out and comes back through forms and
// URLs: what parseRateKey accepts is exactly what rateKey writes, and no
// row ID in it is an integer.
func FuzzRateKey(f *testing.F) {
	ids, err := pid.New(make([]byte, 32))
	if err != nil {
		f.Fatal(err)
	}
	s := &server{Config: Config{IDs: ids}}
	for _, k := range []store.RateKey{{Date: "2024-03", Kind: "p", ID: 17}, {Kind: "e", ID: 2}, {Date: "2019-12-31", Kind: "p", ID: 1 << 40}} {
		f.Add(rateKey(ids, k))
	}
	f.Add("2024-03_p17")
	f.Add("_x" + ids.Encode(3))
	f.Fuzz(func(t *testing.T, v string) {
		k, ok := s.parseRateKey(v)
		if !ok {
			return
		}
		if k.ID <= 0 || (k.Kind != "p" && k.Kind != "e") {
			t.Fatalf("%q read as %+v", v, k)
		}
		if back := rateKey(ids, k); back != v {
			t.Fatalf("%q read as %+v, which writes as %q", v, k, back)
		}
	})
}
