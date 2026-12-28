package epic

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/storesync"
)

func wishes(elements ...string) string {
	return `{"data":{"Wishlist":{"wishlistItems":{"elements":[` + strings.Join(elements, ",") + `]}}}}`
}

func onePage(elements ...string) func(int) string { return pages(wishesPage, elements) }

// pages answers with up to size of the elements, from where it's asked.
func pages(size int, elements []string) func(int) string {
	return func(start int) string {
		start = min(start, len(elements))
		return wishes(elements[start:min(start+size, len(elements))]...)
	}
}

func offered(id, offer string) string {
	return fmt.Sprintf(`{"offerId":%q,"created":"2026-11-02T10:20:30.123Z","offer":%s}`, id, offer)
}

func TestWishes(t *testing.T) {
	t.Parallel()
	f, a := fake(t) // on 2026-12-26
	f.wishes = onePage(
		offered("o1", `{"title":" Lantern Keep ","offerType":"BASE_GAME","releaseDate":"2021-05-06T15:00:00.000Z","pcReleaseDate":null,"effectiveDate":"2021-04-01T15:00:00.000Z","prePurchase":null,
			"keyImages":[{"type":"OfferImageWide","url":"https://cdn1.epicgames.com/w.jpg"},{"type":"OfferImageTall","url":"https://cdn1.epicgames.com/t.jpg"}]}`),
		offered("o2", `{"title":"Moss Circuit","offerType":"EDITION","releaseDate":"2027-03-04T15:00:00.000Z","keyImages":[{"type":"OfferImageTall","url":"https://elsewhere.example/t.jpg"}]}`),
		offered("o3", `{"title":"Fog Lamp","offerType":"BASE_GAME","releaseDate":"2099-01-01T00:00:00.000Z"}`),
		offered("o4", `{"title":"Kite Season","offerType":"BASE_GAME","releaseDate":"2020-01-01T00:00:00.000Z","pcReleaseDate":"2027-02-01T00:00:00.000Z"}`),
		offered("o5", `{"title":"Dune Post","offerType":"BASE_GAME","releaseDate":"2026-12-01T00:00:00.000Z","prePurchase":true}`),
		offered("o6", `{"title":"Salt Ferry","offerType":"BUNDLE","effectiveDate":"2027-01-05T00:00:00.000Z","prePurchase":false}`),
		offered("o7", `{"title":"Tin Owl","offerType":"BASE_GAME"}`),
		offered("o8", `{"title":"Tin Owl: Feathers","offerType":"ADD_ON"}`),
		offered("o11", `{"title":"Owl Parts Bundle","offerType":"BUNDLE","categories":[{"path":"addons"},{"path":"addons/bundle"}]}`),
		offered("o12", `{"title":"Reed Harbour","offerType":"BASE_GAME","releaseDate":"2027-03-31T15:00:00.000Z","effectiveDate":"2099-01-01T00:00:00.000Z"}`),
		offered("o13", `{"title":"Slate Run","offerType":"BASE_GAME","releaseDate":"2027-03-30T15:00:00.000Z","effectiveDate":"2099-01-01T00:00:00.000Z"}`),
		offered("o14", `{"title":"Tide Post","offerType":"BASE_GAME","releaseDate":"2027-03-31T15:00:00.000Z","effectiveDate":"2026-11-01T00:00:00.000Z","prePurchase":true}`),
		offered("o15", `{"title":"Umber","offerType":"EDITION","pcReleaseDate":"2024-05-06T00:00:00.000Z","effectiveDate":"2027-02-03T00:00:00.000Z","keyImages":[{"type":"OfferImageTall","url":"https://cdn2.unrealengine.com/u.jpg"}]}`),
		offered("o16", `{"title":"Vane","offerType":"BASE_GAME","releaseDate":"2026-06-30T00:00:00.000Z","effectiveDate":"2099-01-01T00:00:00.000Z"}`),
		offered("o17", `{"title":"Wicker","offerType":"BASE_GAME","prePurchase":true}`),
		offered("o18", `{"title":"Yarrow","offerType":"BASE_GAME","releaseDate":"2027-06-30T00:00:00.000Z","effectiveDate":"2090-05-02T00:00:00.000Z"}`),
		offered("o19", `{"title":"Zinc","offerType":"BASE_GAME","releaseDate":"2090-05-02T00:00:00.000Z"}`),
		offered("o9", `null`), offered("o10", `{"title":" "}`))
	var saved []string
	got, err := a.Wishes(t.Context(), refresh, func(s string) error { saved = append(saved, s); return nil })
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, w := range got {
		date := ""
		if !w.Release.IsZero() {
			date = w.Release.Format(time.DateOnly)
		}
		if !slices.Equal(w.IGDBUIDs, []string{w.ID}) || w.Added.Format(time.DateTime) != "2026-11-02 10:20:30" {
			t.Errorf("wish %+v", w)
		}
		lines = append(lines, fmt.Sprintf("%s %s %v %s %s", w.ID, w.Name, w.Coming, date, w.CoverURL))
	}
	want := []string{"o1 Lantern Keep false 2021-05-06 https://cdn1.epicgames.com/t.jpg", "o2 Moss Circuit true 2027-03-04 ", "o3 Fog Lamp true  ", "o4 Kite Season true 2027-02-01 ",
		"o5 Dune Post false 2026-12-01 ", "o6 Salt Ferry true 2027-01-05 ", "o7 Tin Owl false  ",
		"o12 Reed Harbour true  ", "o13 Slate Run true 2027-03-30 ", "o14 Tide Post true 2027-03-31 ", "o15 Umber true 2027-02-03 https://cdn2.unrealengine.com/u.jpg", "o16 Vane true  ", "o17 Wicker true  ", "o18 Yarrow true  ", "o19 Zinc true  "}
	if !slices.Equal(lines, want) {
		t.Errorf("wishes\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if len(saved) != 1 || saved[0] == "" || saved[0] == refresh {
		t.Errorf("saved %d secrets", len(saved))
	}

	for _, list := range [][]string{{}, {offered("o1", "null")}} { // or its only game is gone from the store
		f.wishes = onePage(list...)
		if got, err := a.Wishes(t.Context(), refresh, func(string) error { return nil }); err != nil || got == nil || len(got) != 0 {
			t.Errorf("empty: %v, %v", got, err)
		}
	}
}

func TestWishesRefused(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"errors":       `{"errors":[{"message":"no"}],"data":{"Wishlist":null}}`,
		"no wishlist":  `{"data":{"Wishlist":null}}`,
		"no items":     `{"data":{"Wishlist":{"wishlistItems":null}}}`,
		"no list":      `{"data":{"Wishlist":{"wishlistItems":{}}}}`,
		"no offer ID":  wishes(offered("", `{"title":"Kelp"}`)),
		"another page": `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, a := fake(t)
			f.wishes = func(int) string { return body }
			if got, err := a.Wishes(t.Context(), refresh, func(string) error { return nil }); err == nil || got != nil || strings.Contains(err.Error(), access) {
				t.Errorf("%v, %v", got, err)
			}
		})
	}
	f, a := fake(t)
	f.fail[wishesPath] = http.StatusForbidden
	if _, err := a.Wishes(t.Context(), refresh, func(string) error { return nil }); err == nil {
		t.Error("a refusal wasn't an error")
	}
	f.refusal = refreshRefused
	if _, err := a.Wishes(t.Context(), refresh, func(string) error { return nil }); !errors.Is(err, storesync.ErrSignedOut) {
		t.Errorf("signed out: %v", err)
	}
}

func TestLongWishlist(t *testing.T) {
	t.Parallel()
	page := func(from, n int) (out []string) {
		for i := range n {
			out = append(out, offered(fmt.Sprint("o", from+i), `{"title":"Kelp"}`))
		}
		return out
	}
	const stalled = `{"errors":[{"message":"WishlistQuery/wishlistItems: Timed out after 10000ms"}],"data":{"Wishlist":{"wishlistItems":null}}}`
	ask := func(t *testing.T, answer func(int) string) (int, int, error) {
		f, a := fake(t)
		f.wishes = answer
		got, err := a.Wishes(t.Context(), refresh, func(string) error { return nil })
		return len(got), f.count(wishesPath), err
	}
	// A page shorter than asked for isn't the end: one with nothing new is.
	if n, asked, err := ask(t, pages(60, page(0, 143))); n != 143 || asked != 4 || err != nil {
		t.Errorf("%d wishes in %d requests, %v", n, asked, err)
	}
	if n, _, err := ask(t, func(start int) string {
		if start == maxWishPages {
			return wishes(page(start, 1)...)
		}
		return wishes(page(start, 2)...)
	}); n != maxWishPages+1 || err != nil {
		t.Errorf("as long as can be: %d wishes, %v", n, err)
	}
	stalls := 0
	if n, asked, err := ask(t, func(start int) string {
		if stalls++; stalls == 1 {
			return stalled
		}
		return onePage(page(0, 2)...)(start)
	}); n != 2 || asked != 3 || err != nil {
		t.Errorf("stalled once: %d wishes in %d requests, %v", n, asked, err)
	}
	for name, c := range map[string]struct {
		answer func(int) string
		asked  int
		says   string
	}{
		"always stalled": {func(int) string { return stalled }, 2, "Timed out"},
		"refused":        {func(int) string { return `{"errors":[{"message":"notLoggedIn"}]}` }, 1, "notLoggedIn"},
		"one taken off":  {func(start int) string { return pages(3, page(start/2, 4-start/2))(start) }, 2, "changed while"},
		"one added": {func(start int) string {
			return pages(3, append([]string{offered("new", "null")}[:start/2], page(0, 4)...))(start)
		}, 2, "changed while"},
		"moved":      {func(start int) string { return wishes(append(page(start, 3-start), page(0, 1)[:start/2]...)...) }, 2, "changed while"},
		"emptied":    {func(start int) string { return wishes(page(0, 2-start*2)...) }, 2, "changed while"},
		"none known": {onePage(offered("o1", "null"), offered("o2", "null")), 2, "have a name"},
		"endless":    {func(start int) string { return wishes(page(start, 2)...) }, maxWishPages + 1, "past 100 pages"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if n, asked, err := ask(t, c.answer); err == nil || !strings.Contains(err.Error(), c.says) || n != 0 || asked != c.asked {
				t.Errorf("%d wishes in %d requests, %v", n, asked, err)
			}
		})
	}
}
