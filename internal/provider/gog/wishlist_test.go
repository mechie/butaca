package gog

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/storesync"
)

const account = "48000000000000001"

func wishJSON(n, pages, total int, user string, products ...string) string {
	return fmt.Sprintf(`{"sortBy":"date_added","page":%d,"totalPages":%d,"totalProducts":%d,"products":[%s]%s}`, n, pages, total, strings.Join(products, ","), user)
}

func wished(ids ...int) []string {
	var out []string
	for _, id := range ids {
		out = append(out, fmt.Sprintf(`{"id":%d,"title":"Game %d"}`, id, id))
	}
	return out
}

const owner = `,"userInfo":{"id":"` + account + `"}`

// wishlist serves a profile whose wishlist's page holds first, and whose
// others are answered by more.
func wishlist(t *testing.T, status int, first string, more func(n string) string) *API {
	t.Helper()
	a, _ := serve(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query(); r.URL.Path {
		case "/u/" + player + "/wishlist":
			w.WriteHeader(status)
			fmt.Fprint(w, first)
		case "/public_wishlist/" + account + "/search":
			if q.Get("hiddenFlag") != "0" || q.Get("sortBy") != "date_added" {
				t.Errorf("asked %s", r.URL)
			}
			fmt.Fprint(w, more(q.Get("page")))
		default:
			t.Errorf("asked %s", r.URL)
		}
	}))
	t.Cleanup(srv.Close)
	a.Base = srv.URL
	return a
}

func webPage(data string) string {
	return "<!DOCTYPE html><script>\n        var gogData = " + data + ";\n        var translationData = {};</script>"
}

func TestWishes(t *testing.T) {
	t.Parallel()
	hash := strings.Repeat("0123456789abcdef", 4)
	first := webPage(wishJSON(1, 2, 8, owner,
		`{"id":1900000001,"title":" Lantern Keep ","image":"//images-4.gog-statics.com/`+hash+`","releaseDate":1600290000,"isGame":true}`,
		`{"id":1900000002,"title":"Moss Circuit","releaseDate":1830373200,"isComingSoon":true,"isTBA":true}`,
		`{"id":1900000003,"title":"Fog Lamp","releaseDate":-7200,"isComingSoon":true,"isTBA":true}`,
		`{"id":1900000004,"title":"Kite Season","releaseDate":1600290000,"isComingSoon":false,"isTBA":true}`,
		`{"id":1900000008,"title":"Salt Ferry","releaseDate":0}`,
		`{"id":1900000005,"title":"The Making of Kites","isMovie":true}`))
	a := wishlist(t, http.StatusOK, first, func(n string) string {
		if n != "2" {
			t.Errorf("page %s", n)
		}
		return wishJSON(2, 2, 8, "", wished(1900000006, 1900000007)...)
	})
	got, err := a.Wishes(t.Context(), player, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, w := range got {
		date := ""
		if !w.Release.IsZero() {
			date = w.Release.Format(time.DateOnly)
		}
		if !slices.Equal(w.IGDBUIDs, []string{w.ID}) || !w.Added.IsZero() {
			t.Errorf("wish %+v", w)
		}
		lines = append(lines, fmt.Sprintf("%s %s %v %s", w.ID, w.Name, w.Coming, date))
	}
	want := []string{"1900000001 Lantern Keep false 2020-09-17", "1900000002 Moss Circuit true 2028-01-02", "1900000003 Fog Lamp true ", "1900000004 Kite Season true 2020-09-17",
		"1900000008 Salt Ferry false ",
		"1900000006 Game 1900000006 false ", "1900000007 Game 1900000007 false "}
	if !slices.Equal(lines, want) {
		t.Errorf("wishes\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if c := got[0].CoverURL; c != "https://"+CoverHost+"/"+hash+"_glx_vertical_cover.jpg" {
		t.Errorf("cover %q", c)
	}
}

func TestWishesEmpty(t *testing.T) {
	t.Parallel()
	for _, pages := range []int{0, 1} {
		a := wishlist(t, http.StatusOK, webPage(wishJSON(1, pages, 0, "")), nil)
		if got, err := a.Wishes(t.Context(), player, nil); err != nil || len(got) != 0 {
			t.Errorf("of %d pages: %v, %v", pages, got, err)
		}
	}
}

func TestWishesRefused(t *testing.T) {
	t.Parallel()
	one := wished(1)
	never := func(string) string { return `{}` }
	for name, c := range map[string]struct {
		status int
		first  string
		more   func(string) string
		want   error  // nil: any
		says   string // in it
	}{
		"private":          {http.StatusNotFound, webPage(`{"now":1}`), never, storesync.ErrPrivate, ""},
		"no data":          {http.StatusOK, "<html>", never, nil, "holds no data"},
		"cut short":        {http.StatusOK, webPage(`{"products":[`), never, nil, "another shape"},
		"no list":          {http.StatusOK, webPage(`{"page":1,"totalPages":1,"totalProducts":0}`), never, nil, "holds no wishlist"},
		"no pages":         {http.StatusOK, webPage(`{"page":1,"totalProducts":0,"products":[]}`), never, nil, "how long"},
		"no total":         {http.StatusOK, webPage(`{"page":1,"totalPages":1,"products":[]}`), never, nil, "how long"},
		"none listed":      {http.StatusOK, webPage(wishJSON(1, 1, 3, owner)), never, nil, "none of the wishlist's 3"},
		"no ID":            {http.StatusOK, webPage(wishJSON(1, 1, 1, owner, `{"title":"Kelp"}`)), never, nil, "without a product ID"},
		"nobody's":         {http.StatusOK, webPage(wishJSON(1, 2, 2, "", one...)), never, nil, "whose it is"},
		"too long":         {http.StatusOK, webPage(wishJSON(1, wishPages+1, 2, owner, one...)), never, nil, "of 101 pages"},
		"another page":     {http.StatusOK, webPage(wishJSON(1, 2, 2, owner, one...)), func(string) string { return wishJSON(1, 2, 2, "", one...) }, nil, "asked for page 2"},
		"an empty page":    {http.StatusOK, webPage(wishJSON(1, 3, 2, owner, one...)), func(string) string { return wishJSON(2, 3, 2, "") }, nil, "page 2 of 3 is empty"},
		"longer meanwhile": {http.StatusOK, webPage(wishJSON(1, 2, 2, owner, one...)), func(string) string { return wishJSON(2, 2, 3, "", wished(2)...) }, errWishes, ""},
		"more pages":       {http.StatusOK, webPage(wishJSON(1, 2, 2, owner, one...)), func(string) string { return wishJSON(2, 3, 2, "", wished(2)...) }, errWishes, ""},
		"moved":            {http.StatusOK, webPage(wishJSON(1, 2, 2, owner, one...)), func(string) string { return wishJSON(2, 2, 2, "", one...) }, errWishes, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := wishlist(t, c.status, c.first, c.more).Wishes(t.Context(), player, nil)
			if err == nil || got != nil || c.want != nil && !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v, %v", got, err)
			}
		})
	}
	a := wishlist(t, http.StatusOK, webPage(wishJSON(1, wishPages, 1, owner, one...)), func(string) string { return `{` })
	if _, err := a.Wishes(t.Context(), player, nil); err == nil || !strings.Contains(err.Error(), "page 2 of 100") {
		t.Errorf("as long as can be, its second page broken: %v", err)
	}
	if _, err := a.Wishes(t.Context(), "?", nil); err != storesync.ErrSignedOut {
		t.Errorf("no name: %v", err)
	}
}
