package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A form app.js sent is told where to go rather than redirected, and
// never off the site.
func TestGoHeader(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ method, header, to, wantGo, wantLoc string }{
		{http.MethodPost, "1", "/entries/x#watches", "/entries/x#watches", ""},
		{http.MethodPost, "1", "//evil.example", "/", ""},
		{http.MethodPost, "", "/library", "", "/library"},
		{http.MethodGet, "1", "/library", "", "/library"},
	} {
		r := httptest.NewRequest(c.method, "/x", nil)
		if c.header != "" {
			r.Header.Set(goHeader, c.header)
		}
		w := httptest.NewRecorder()
		seeOther(w, r, c.to)
		want := http.StatusSeeOther
		if c.wantGo != "" {
			want = http.StatusNoContent
		}
		if w.Code != want || w.Header().Get(goHeader) != c.wantGo || w.Header().Get("Location") != c.wantLoc {
			t.Errorf("%+v: %d %v", c, w.Code, w.Header())
		}
	}
}
