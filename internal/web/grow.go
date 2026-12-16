package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
)

// listBatch is how many rows a list that grows as it's scrolled (decision
// "Long lists grow as you scroll") shows at first, and adds each time.
const listBatch = 50

// growth is the part of a growing list a page draws: rows From to Shown
// of Total (?from= and ?n=). From is past 0 only when app.js asks for the
// rows it doesn't have yet. More is the same page with a batch more rows,
// or "" when every row is shown.
type growth struct {
	From, Shown, Total int
	More               string
}

func (s *server) batch() int {
	if s.ListBatch > 0 {
		return s.ListBatch
	}
	return listBatch
}

// growing reads which rows of a growing list to draw from q.
func (s *server) growing(q url.Values) growth {
	n, err := strconv.Atoi(q.Get("n"))
	if err != nil || n < 1 {
		n = s.batch()
	}
	n = min(n, 100000)
	from, _ := strconv.Atoi(q.Get("from"))
	return growth{From: max(0, min(from, n)), Shown: n}
}

// window is g as the store reads it.
func (g growth) window() store.Window {
	return store.Window{Offset: g.From, Limit: max(1, g.Shown-g.From)}
}

// grown is g once the list counts total rows: when some aren't shown,
// More links path with params and a batch more.
func (s *server) grown(g growth, total int, path string, params url.Values) growth {
	g.Total = total
	if total > g.Shown {
		q := url.Values{}
		for k, v := range params {
			q[k] = v
		}
		q.Set("n", strconv.Itoa(g.Shown+s.batch()))
		g.More = path + "?" + q.Encode()
	}
	return g
}

// rowsOf is a list made in Go (all rows, total) cut to g.
func rowsOf[T any](s *server, all []T, g growth, path string, params url.Values) ([]T, growth) {
	g = s.grown(g, len(all), path, params)
	return all[min(g.From, len(all)):min(g.Shown, len(all))], g
}

// growURL is path with a growing list's search q and its length n as
// the form that was sent from it says (canonical: nothing at the default).
func (s *server) growURL(path string, q url.Values, form url.Values) string {
	if v := strings.TrimSpace(form.Get("q")); v != "" {
		q.Set("q", v)
	}
	if n, err := strconv.Atoi(form.Get("n")); err == nil && n > s.batch() && n <= 100000 {
		q.Set("n", strconv.Itoa(n))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// grownBack is where a form sent from a growing list goes back to: its
// back (else def) with as many rows as the form's n says were shown, or
// as back's own n says if that's more (one more, to keep in view a row
// moved below the last one shown), at the row back's #fragment names.
func (s *server) grownBack(r *http.Request, def string) string {
	back := r.PostFormValue("back")
	if !localPath(back) {
		back = def
	}
	u, _ := url.Parse(back) // a local path parses
	q := u.Query()
	atoi := func(v string) int { n, _ := strconv.Atoi(v); return n }
	n := max(atoi(q.Get("n")), atoi(r.PostFormValue("n")))
	q.Del("n")
	to := s.growURL(u.Path, q, url.Values{"n": {strconv.Itoa(n)}})
	if u.Fragment != "" {
		to += "#" + u.EscapedFragment()
	}
	return to
}

// searchParams is a list's search, as its links keep it.
func searchParams(q string) url.Values {
	out := url.Values{}
	if q = strings.TrimSpace(q); q != "" {
		out.Set("q", q)
	}
	return out
}

// nameHolds reports whether name holds the search q, as typed.
func nameHolds(name, q string) bool {
	return strings.Contains(titles.Plain(name), titles.Plain(q))
}
