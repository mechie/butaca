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

func offered(id, offer string) string {
	return fmt.Sprintf(`{"offerId":%q,"created":"2026-11-02T10:20:30.123Z","offer":%s}`, id, offer)
}

func TestWishes(t *testing.T) {
	t.Parallel()
	f, a := fake(t) // on 2026-12-26
	f.answer[wishesPath] = wishes(
		offered("o1", `{"title":" Lantern Keep ","offerType":"BASE_GAME","releaseDate":"2021-05-06T15:00:00.000Z","pcReleaseDate":null,"effectiveDate":"2021-04-01T15:00:00.000Z","prePurchase":null,
			"keyImages":[{"type":"OfferImageWide","url":"https://cdn1.epicgames.com/w.jpg"},{"type":"OfferImageTall","url":"https://cdn1.epicgames.com/t.jpg"}]}`),
		offered("o2", `{"title":"Moss Circuit","offerType":"EDITION","releaseDate":"2027-03-04T15:00:00.000Z","keyImages":[{"type":"OfferImageTall","url":"https://elsewhere.example/t.jpg"}]}`),
		offered("o3", `{"title":"Fog Lamp","offerType":"BASE_GAME","releaseDate":"2099-01-01T00:00:00.000Z"}`),
		offered("o4", `{"title":"Kite Season","offerType":"BASE_GAME","releaseDate":"2020-01-01T00:00:00.000Z","pcReleaseDate":"2027-02-01T00:00:00.000Z"}`),
		offered("o5", `{"title":"Dune Post","offerType":"BASE_GAME","releaseDate":"2026-12-01T00:00:00.000Z","prePurchase":true}`),
		offered("o6", `{"title":"Salt Ferry","offerType":"BUNDLE","effectiveDate":"2027-01-05T00:00:00.000Z","prePurchase":false}`),
		offered("o7", `{"title":"Tin Owl","offerType":"BASE_GAME"}`),
		offered("o8", `{"title":"Tin Owl: Feathers","offerType":"ADD_ON"}`),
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
		"o5 Dune Post true 2026-12-01 ", "o6 Salt Ferry true 2027-01-05 ", "o7 Tin Owl false  "}
	if !slices.Equal(lines, want) {
		t.Errorf("wishes\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if len(saved) != 1 || saved[0] == "" || saved[0] == refresh {
		t.Errorf("saved %d secrets", len(saved))
	}

	f.answer[wishesPath] = wishes()
	if got, err := a.Wishes(t.Context(), refresh, func(string) error { return nil }); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty: %v, %v", got, err)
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
		"none known":   wishes(offered("o1", "null"), offered("o2", "null")),
		"another page": `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, a := fake(t)
			f.answer[wishesPath] = body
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
