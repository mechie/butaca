package epic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/storesync"
)

const (
	code    = "0123456789abcdef0123456789abcdef"
	refresh = "eg1~refresh-1"
	access  = "eg1~access-1"
	account = "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"
)

// fakeEpic answers like Epic's services. A path in fail answers that
// status instead, and one in answer that body.
type fakeEpic struct {
	t        *testing.T
	refusal  string // the grant's, with HTTP 400
	ended    string // refusal once a session was ended
	fail     map[string]int
	answer   map[string]string
	wishes   func(start int) string // the wishlist's page from there
	requests []*http.Request
	forms    []url.Values
}

const (
	tokenPath    = "/account/api/oauth/token"
	libraryPath  = "/library/api/public/items"
	itemsPath    = "/catalog/api/shared/bulk/items"
	playtimePath = "/library/api/public/playtime/account/" + account + "/all"
)

const (
	wishesPath = "/graphql"
	endPath    = "/account/api/oauth/sessions/kill/" + access
)

func offersPath(ns string) string { return "/catalog/api/shared/namespace/" + ns + "/offers" }

func (f *fakeEpic) file(name string) []byte {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		f.t.Error(err)
	}
	return b
}

func (f *fakeEpic) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests = append(f.requests, r)
	if r.URL.Path == tokenPath {
		r.ParseForm()
		f.forms = append(f.forms, r.PostForm)
		id, secret, _ := r.BasicAuth()
		if id != clientID || secret != clientSecret || r.PostForm.Get("token_type") != "eg1" {
			f.t.Errorf("grant as %q for %q", id, r.PostForm.Get("token_type"))
		}
		if f.refusal != "" {
			w.Header().Set("X-Epic-Error-Name", f.refusal)
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"errorCode":%q,"errorMessage":"Sorry the token '%s' is invalid"}`, f.refusal, r.PostForm.Get("refresh_token"))
			return
		}
	} else if r.URL.Path == wishesPath {
		if c, err := r.Cookie("EPIC_EG1"); err != nil || c.Value != access || r.Header.Get("Authorization") != "" {
			f.t.Errorf("the wishlist asked for with %v, %v", r.Cookies(), err)
		}
	} else if got := r.Header.Get("Authorization"); got != "bearer "+access {
		f.t.Errorf("%s asked as %q", r.URL.Path, got)
	}
	if status := f.fail[r.URL.Path]; status != 0 {
		w.WriteHeader(status)
		return
	}
	if r.URL.Path == endPath && r.Method == http.MethodDelete {
		f.refusal = f.ended
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == wishesPath && f.wishes != nil {
		var q struct{ Variables struct{ Start, Count int } }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Variables.Count != wishesPage {
			f.t.Errorf("asked for %+v, %v", q, err)
		}
		fmt.Fprint(w, f.wishes(q.Variables.Start))
		return
	}
	if body, ok := f.answer[r.URL.Path]; ok {
		fmt.Fprint(w, body)
		return
	}
	switch q := r.URL.Query(); r.URL.Path {
	case tokenPath:
		w.Write(f.file("token.json"))
	case libraryPath:
		switch q.Get("cursor") {
		case "":
			w.Write(f.file("library_1.json"))
		case "eyJvZmZzZXQiOjEwMH0=":
			w.Write(f.file("library_2.json"))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	case itemsPath:
		var all, out map[string]json.RawMessage
		json.Unmarshal(f.file("items.json"), &all)
		out = map[string]json.RawMessage{}
		for _, id := range q["id"] {
			if it, ok := all[id]; ok {
				out[id] = it
			}
		}
		json.NewEncoder(w).Encode(out)
	case playtimePath:
		w.Write(f.file("playtime.json"))
	default:
		var all map[string]json.RawMessage
		json.Unmarshal(f.file("offers.json"), &all)
		for ns, body := range all {
			if r.URL.Path == offersPath(ns) {
				w.Write(body)
				return
			}
		}
		f.t.Errorf("unexpected request for %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeEpic) count(path string) (n int) {
	for _, r := range f.requests {
		if r.URL.Path == path {
			n++
		}
	}
	return n
}

func fake(t *testing.T) (*fakeEpic, *API) {
	t.Helper()
	f := &fakeEpic{t: t, fail: map[string]int{}, answer: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	client := func(name string) *provider.Client {
		c := provider.NewClient(name, "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		c.Now = func() time.Time { return now }
		c.Sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
		return c
	}
	a := New(client("epic-account"), client("epic"))
	a.AccountBase, a.LibraryBase, a.CatalogBase, a.StoreBase = srv.URL, srv.URL, srv.URL, srv.URL
	return f, a
}

func ignore(string) error { return nil }

func TestConnect(t *testing.T) {
	f, a := fake(t)
	got, err := a.Connect(t.Context(), " \""+code+"\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Tidewatcher" || got.Secret != "eg1~refresh-2" {
		t.Errorf("credentials %+v", got)
	}
	if form := f.forms[0]; form.Get("grant_type") != "authorization_code" || form.Get("code") != code {
		t.Errorf("asked with %v", form)
	}
	if a.Service() != "epic" {
		t.Error(a.Service())
	}
}

func TestConnectRefused(t *testing.T) {
	f, a := fake(t)
	for _, bad := range []string{"", "hello", `{"redirectUrl":"https://localhost/launcher/authorized","authorizationCode":null,"sid":null}`, strings.Repeat("a", maxInput+1)} {
		if _, err := a.Connect(t.Context(), bad); !errors.Is(err, storesync.ErrInput) {
			t.Errorf("%.40q: %v", bad, err)
		}
	}
	if len(f.requests) != 0 {
		t.Errorf("asked Epic %d times about no code", len(f.requests))
	}
	// A code used twice, or too late; and terms to accept first.
	for _, name := range []string{"errors.com.epicgames.account.oauth.authorization_code_not_found", actionRequired} {
		f.refusal = name
		if _, err := a.Connect(t.Context(), code); !errors.Is(err, storesync.ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.refusal = "errors.com.epicgames.account.invalid_client_credentials"
	if _, err := a.Connect(t.Context(), code); err == nil || errors.Is(err, storesync.ErrInput) {
		t.Errorf("Epic refusing the launcher's client: %v", err)
	}
	f.refusal, f.fail[tokenPath] = "", http.StatusBadGateway
	if _, err := a.Connect(t.Context(), code); err == nil || errors.Is(err, storesync.ErrInput) {
		t.Errorf("outage: %v", err)
	}
}

func TestParseCode(t *testing.T) {
	for _, in := range []string{
		code, "  " + code + "\n", `"` + code + `"`, "“" + code + "”", code + `",`,
		`{"redirectUrl":"https://localhost/launcher/authorized?code=ffffffffffffffffffffffffffffffff","authorizationCode":"` + code + `","exchangeCode":null,"sid":null}`,
		"{\n  \"authorizationCode\" : \"" + code + "\"", `authorizationCode: ` + code, `“authorizationCode”:“` + code + `”`,
		"https://localhost/launcher/authorized?code=" + code, code + strings.Repeat(" ", maxInput-len(code)),
	} {
		if got, ok := parseCode(in); !ok || got != code {
			t.Errorf("parseCode(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"0123456789abcde", code + " " + code, strings.Repeat("a", 257), "https://www.epicgames.com/id/login"} {
		if got, ok := parseCode(in); ok {
			t.Errorf("parseCode(%q) = %q", in, got)
		}
	}
}

func TestSignInURL(t *testing.T) {
	u, err := url.Parse(SignInURL)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("redirectUrl"); got != CodeURL {
		t.Errorf("goes on to %q", got)
	}
}

func TestGames(t *testing.T) {
	f, a := fake(t)
	var saved []string
	got, err := a.Games(t.Context(), refresh, func(s string) error {
		if len(f.requests) != 1 {
			t.Errorf("saved after %d requests", len(f.requests))
		}
		saved = append(saved, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if form := f.forms[0]; form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != refresh {
		t.Errorf("asked with %v", form)
	}
	if !slices.Equal(saved, []string{"eg1~refresh-2"}) {
		t.Errorf("saved %q", saved)
	}
	want := []storesync.Game{
		{ID: "item-tide", Name: "Tidebreaker™", Minutes: 61, CoverURL: "https://cdn1.epicgames.com/tide/item/tall-1200x1600", IGDBUIDs: []string{"offer-tide-2020", "offer-tide"}},
		{ID: "item-moss", Name: "Moss Circuit", CoverURL: "https://cdn1.epicgames.com/moss/item/tall-1200x1600", IGDBUIDs: []string{"offer-moss"}},
		{ID: "item-kart", Name: "Kart Orchard", CoverURL: "https://cdn1.epicgames.com/kart/item/tall-1200x1600"},
		{ID: "item-arena", Name: "Arena Nine", CoverURL: "https://cdn1.epicgames.com/arena/item/tall-1200x1600", IGDBUIDs: []string{"offer-arena"}},
		{ID: "item-arena-race", Name: "Arena Nine Racing", CoverURL: "https://cdn1.epicgames.com/arena/item/tall-1200x1600"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if n := f.count(offersPath("arena")); n != 1 {
		t.Errorf("asked %d times for one namespace's offers", n)
	}
	for _, r := range f.requests {
		if r.URL.Path == libraryPath && r.URL.Query().Get("includeMetadata") != "true" {
			t.Errorf("asked for %s", r.URL)
		}
	}
}

func TestGamesNone(t *testing.T) {
	f, a := fake(t)
	f.answer[libraryPath] = `{"responseMetadata":{"nextCursor":null},"records":[]}`
	f.fail[playtimePath] = http.StatusNotFound
	got, err := a.Games(t.Context(), refresh, ignore)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("%+v, %v", got, err)
	}
	if n := f.count(itemsPath); n != 0 {
		t.Errorf("asked the catalog about nothing %d times", n)
	}
}

func TestRenewal(t *testing.T) {
	f, a := fake(t)
	full := errors.New("disk full")
	if _, err := a.Games(t.Context(), refresh, func(string) error { return full }); !errors.Is(err, full) {
		t.Errorf("a save that fails: %v", err)
	}
	if len(f.requests) != 1 {
		t.Errorf("went on after it: %d requests", len(f.requests))
	}
	saved := func(string) error { t.Error("saved a token Epic didn't give"); return nil }
	for _, name := range []string{refreshRefused, actionRequired} {
		f.refusal = name
		_, err := a.Games(t.Context(), refresh, saved)
		if !errors.Is(err, storesync.ErrSignedOut) {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), refresh) || !strings.Contains(err.Error(), name) {
			t.Errorf("error %q", err)
		}
	}
	f.refusal = "errors.com.epicgames.common.server_error"
	if _, err := a.Games(t.Context(), refresh, saved); err == nil || errors.Is(err, storesync.ErrSignedOut) {
		t.Errorf("another refusal: %v", err)
	}
	f.refusal = ""
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusInternalServerError, http.StatusTooManyRequests} {
		_, a := func() (*fakeEpic, *API) { f, a := fake(t); f.fail[tokenPath] = status; return f, a }()
		if _, err := a.Games(t.Context(), refresh, saved); err == nil || errors.Is(err, storesync.ErrSignedOut) {
			t.Errorf("HTTP %d: %v", status, err)
		}
	}
	for _, body := range []string{
		`{"refresh_token":"r","account_id":"a"}`, `{"access_token":"a","account_id":"a"}`, `{"access_token":"a","refresh_token":"r"}`, `<html>`,
	} {
		f.answer[tokenPath] = body
		if _, err := a.Games(t.Context(), refresh, saved); err == nil || errors.Is(err, storesync.ErrSignedOut) {
			t.Errorf("%s: %v", body, err)
		}
	}
}

// A refusal's name belongs to its own grant.
func TestRefusalIsForgotten(t *testing.T) {
	f, a := fake(t)
	f.refusal = refreshRefused
	if _, err := a.Games(t.Context(), refresh, ignore); !errors.Is(err, storesync.ErrSignedOut) {
		t.Fatal(err)
	}
	f.refusal, f.fail[tokenPath] = "", http.StatusBadRequest
	var named *refusedError
	if _, err := a.Games(t.Context(), refresh, ignore); err == nil || errors.Is(err, storesync.ErrSignedOut) || errors.As(err, &named) {
		t.Errorf("a refusal without a name: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a.granting <- struct{}{}
	if _, err := a.grant(ctx, url.Values{}); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting for another grant: %v", err)
	}
}

// Epic's own failure doesn't sign anyone out, whatever it's called.
func TestFailureIsNoRefusal(t *testing.T) {
	_, a := fake(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Epic-Error-Name", refreshRefused)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	a.AccountBase = srv.URL
	if _, err := a.Games(t.Context(), refresh, ignore); err == nil || errors.Is(err, storesync.ErrSignedOut) {
		t.Errorf("HTTP 500: %v", err)
	}
}

func TestOwnedSkips(t *testing.T) {
	f, a := fake(t)
	const whole = `{"namespace":"n","catalogItemId":"i","appName":"a","sandboxType":"PUBLIC"}`
	for record, fails := range map[string]bool{
		`{"namespace":"ue","catalogItemId":"j","appName":"a"}`:                        false,
		`{"namespace":"n","catalogItemId":"j"}`:                                       false,
		`{"namespace":"n","catalogItemId":"j","appName":"1"}`:                         false,
		`{"namespace":"n","catalogItemId":"j","appName":"a","sandboxType":"PRIVATE"}`: false,
		`{"namespace":"n","catalogItemId":"j"},{"namespace":"n","catalogItemId":"k"}`: true,
		`{"catalogItemId":"j","appName":"a"}`:                                         true,
		`{"namespace":"n","appName":"a"}`:                                             true,
		`null`:                                                                        true,
	} {
		f.answer[libraryPath] = `{"responseMetadata":{},"records":[` + whole + `,` + record + `]}`
		got, err := a.owned(t.Context(), session{AccessToken: access})
		if fails != (err != nil) || !fails && (len(got) != 1 || got[0].item != "i") {
			t.Errorf("%s: %+v, %v", record, got, err)
		}
	}
}

// The catalog may lack the odd item, not a batch's worth of them.
func TestItemsMissing(t *testing.T) {
	const good = `{"title":"Kiln","categories":[{"path":"games"}]}`
	for name, bad := range map[string]string{
		"null": `null`, "no title": `{"categories":[{"path":"games"}]}`, "no categories": `{"title":"Kiln"}`,
	} {
		for missing, fails := range map[int]bool{6: false, 7: true, maxItems: true} {
			_, a := fake(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				out := map[string]json.RawMessage{}
				for i, id := range r.URL.Query()["id"] {
					out[id] = json.RawMessage(good)
					if strings.HasPrefix(id, "b") && i < missing {
						out[id] = json.RawMessage(bad)
					}
				}
				json.NewEncoder(w).Encode(out)
			}))
			a.CatalogBase = srv.URL
			var owned []ownedItem
			for _, batch := range []string{"a", "b", "c"} {
				for i := range maxItems {
					owned = append(owned, ownedItem{item: fmt.Sprint(batch, i)})
				}
			}
			got, err := a.items(t.Context(), session{}, owned)
			srv.Close()
			if fails != (err != nil) || !fails && len(got) != len(owned)-missing {
				t.Errorf("%s, %d missing: %d items, %v", name, missing, len(got), err)
			}
		}
	}
}

func TestMissingItemsLogged(t *testing.T) {
	for ids, want := range map[string]bool{"item-tide item-moss": false, "item-tide item-gone": true} {
		_, a := fake(t)
		var log strings.Builder
		a.Client.Log = slog.New(slog.NewTextHandler(&log, nil))
		var owned []ownedItem
		for _, id := range strings.Fields(ids) {
			owned = append(owned, ownedItem{item: id})
		}
		if _, err := a.items(t.Context(), session{AccessToken: access}, owned); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(log.String(), "missing=1"); got != want || (log.Len() > 0) != want {
			t.Errorf("%s: logged %q", ids, log.String())
		}
	}
}

func TestGamesWholeOrError(t *testing.T) {
	for name, broken := range map[string]func(*fakeEpic){
		"library down":       func(f *fakeEpic) { f.fail[libraryPath] = http.StatusBadGateway },
		"signed out midway":  func(f *fakeEpic) { f.fail[itemsPath] = http.StatusUnauthorized },
		"catalog gone":       func(f *fakeEpic) { f.fail[itemsPath] = http.StatusNotFound },
		"catalog empty":      func(f *fakeEpic) { f.answer[itemsPath] = `{}` },
		"playtime down":      func(f *fakeEpic) { f.fail[playtimePath] = http.StatusInternalServerError },
		"no records":         func(f *fakeEpic) { f.answer[libraryPath] = `{"responseMetadata":{}}` },
		"no metadata":        func(f *fakeEpic) { f.answer[libraryPath] = `{"records":[]}` },
		"not JSON":           func(f *fakeEpic) { f.answer[libraryPath] = `<html>` },
		"cursor repeats":     func(f *fakeEpic) { f.answer[libraryPath] = `{"responseMetadata":{"nextCursor":"again"},"records":[]}` },
		"second page breaks": func(f *fakeEpic) { f.answer[libraryPath] = `{"responseMetadata":{"nextCursor":"bad"},"records":[]}` },
	} {
		f, a := fake(t)
		broken(f)
		if name == "second page breaks" {
			f.answer = map[string]string{}
			inner := a.Client.HTTP.Transport
			a.Client.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Get("cursor") != "" {
					return nil, errors.New("connection reset")
				}
				if inner == nil {
					return http.DefaultTransport.RoundTrip(r)
				}
				return inner.RoundTrip(r)
			})
		}
		got, err := a.Games(t.Context(), refresh, ignore)
		if err == nil || got != nil {
			t.Errorf("%s: %d games, %v", name, len(got), err)
		}
		if errors.Is(err, storesync.ErrSignedOut) {
			t.Errorf("%s: read as signed out", name)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEndlessLibrary(t *testing.T) {
	_, a := fake(t)
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n++
		fmt.Fprintf(w, `{"responseMetadata":{"nextCursor":"c%d"},"records":[]}`, n)
	}))
	defer srv.Close()
	a.LibraryBase = srv.URL
	if _, err := a.owned(t.Context(), session{}); err == nil || n != maxPages {
		t.Errorf("%d pages, %v", n, err)
	}
}

func TestItemsInBatches(t *testing.T) {
	_, a := fake(t)
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids := r.URL.Query()["id"]
		sizes = append(sizes, len(ids))
		if len(sizes) == 3 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		out := map[string]any{}
		for _, id := range ids {
			out[id] = map[string]any{"title": id, "categories": []any{}}
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	a.CatalogBase = srv.URL
	owned := make([]ownedItem, 2*maxItems+1)
	for i := range owned {
		owned[i].item = fmt.Sprint("item-", i)
	}
	got, err := a.items(t.Context(), session{}, owned[:2*maxItems])
	if err != nil || len(got) != 2*maxItems {
		t.Errorf("%d items, %v", len(got), err)
	}
	sizes = nil
	if got, err := a.items(t.Context(), session{}, owned); err == nil || got != nil || !slices.Equal(sizes, []int{maxItems, maxItems, 1}) {
		t.Errorf("third batch broken: %d items in %v, %v", len(got), sizes, err)
	}
}

func TestIsGame(t *testing.T) {
	for in, want := range map[string]bool{
		`{"title":"Kiln","categories":[{"path":"games"}]}`:                                                        true,
		`{"title":"Kiln","categories":[{"path":"applications"}]}`:                                                 true,
		`{"title":"Demolition Kiln","categories":[{"path":"games"}]}`:                                             true,
		`{"title":" ","categories":[{"path":"games"}]}`:                                                           false,
		`{"title":"Kiln","categories":[]}`:                                                                        false,
		`{"title":"Kiln","categories":[{"path":"hidden"}]}`:                                                       false,
		`{"title":"Kiln","categories":[{"path":"games"},{"path":"digitalextras"}]}`:                               false,
		`{"title":"Kiln","categories":[{"path":"games"},{"path":"mods"}]}`:                                        false,
		`{"title":"Kiln","categories":[{"path":"applications"},{"path":"plugins/engine"}]}`:                       false,
		`{"title":"Kiln","categories":[{"path":"games"},{"path":"addons"}]}`:                                      false,
		`{"title":"Kiln","categories":[{"path":"games"}],"mainGameItem":{"id":"x"}}`:                              false,
		`{"title":"Kiln","categories":[{"path":"games"}],"mainGameItemList":[{"id":"x"}]}`:                        false,
		`{"title":"Kiln","categories":[{"path":"games"},{"path":"addons/launchable"}],"mainGameItem":{"id":"x"}}`: true,
		`{"title":"Kiln Playtest","categories":[{"path":"games"}]}`:                                               false,
		`{"title":"Kiln (Test branch)","categories":[{"path":"games"}]}`:                                          false,
		`{"title":"Kiln Pre-game editor","categories":[{"path":"games"}]}`:                                        false,
		`{"title":"Kiln Resource archiver","categories":[{"path":"games"}]}`:                                      false,
		`{"title":"The Kiln Editor","categories":[{"path":"games"}]}`:                                             true,
		`{"title":"Kiln2Beta","categories":[{"path":"games"}]}`:                                                   false,
		`{"title":"Kiln Betas","categories":[{"path":"games"}]}`:                                                  true,
		`{"title":"Kiln Digital Artbook","categories":[{"path":"games"}]}`:                                        false,
	} {
		var it item
		if err := json.Unmarshal([]byte(in), &it); err != nil {
			t.Fatal(err)
		}
		if it.game() != want {
			t.Errorf("%s: game = %v", in, !want)
		}
	}
}

func TestOffersFailing(t *testing.T) {
	// One namespace's own trouble leaves the others alone.
	for _, status := range []int{http.StatusNotFound, http.StatusBadRequest} {
		f, a := fake(t)
		f.fail[offersPath("tide")] = status
		got, err := a.Games(t.Context(), refresh, ignore)
		if err != nil || len(got) != 5 || got[0].IGDBUIDs != nil || got[1].IGDBUIDs == nil {
			t.Errorf("HTTP %d: %+v, %v", status, got, err)
		}
	}
	f, a := fake(t)
	f.fail[offersPath("tide")] = http.StatusForbidden
	f.answer[offersPath("moss")] = `{"elements":null}`
	got, err := a.Games(t.Context(), refresh, ignore)
	if err != nil || len(got) != 5 || got[0].IGDBUIDs != nil || got[1].IGDBUIDs != nil || got[3].IGDBUIDs == nil {
		t.Errorf("two refused: %+v, %v", got, err)
	}

	// Several in a row are the catalog's trouble.
	f.requests = nil
	f.fail[offersPath("kart")] = http.StatusForbidden
	got, err = a.Games(t.Context(), refresh, ignore)
	if err != nil || len(got) != 5 || got[3].IGDBUIDs != nil {
		t.Errorf("three refused: %+v, %v", got, err)
	}
	if n := f.count(offersPath("arena")); n != 0 {
		t.Errorf("kept asking %d times", n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.addOffers(ctx, session{}, got, []string{"tide", "moss", "kart", "arena", "arena"}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

// The only offer of a namespace is a game's when no other game may be there.
func TestOnlyOfferOfNamespace(t *testing.T) {
	const kiln = `"kiln":{"title":"Kiln","categories":[{"path":"games"}]}`
	for name, c := range map[string]struct {
		items string
		want  []string
	}{
		"alone":               {kiln, []string{"o"}},
		"with an add-on":      {kiln + `,"other":{"title":"Kiln: Glazes","categories":[{"path":"addons"}]}`, []string{"o"}},
		"with a soundtrack":   {kiln + `,"other":{"title":"Kiln Soundtrack","categories":[{"path":"games"}]}`, []string{"o"}},
		"with a game":         {kiln + `,"other":{"title":"Kiln Racing","categories":[{"path":"games"}]}`, nil},
		"with a missing item": {kiln + `,"other":null`, nil},
		"an add-on by itself": {`"kiln":{"title":"Kiln Racing","categories":[{"path":"games"},{"path":"addons/launchable"}],"mainGameItem":{"id":"main"}}`, nil},
	} {
		f, a := fake(t)
		var records []string
		for _, id := range []string{"kiln", "other"} {
			if strings.Contains(c.items, `"`+id+`":`) {
				records = append(records, fmt.Sprintf(`{"namespace":"n","catalogItemId":%q,"appName":%q}`, id, id))
			}
		}
		f.answer[libraryPath] = `{"responseMetadata":{},"records":[` + strings.Join(records, ",") + `]}`
		f.answer[itemsPath] = `{` + c.items + `}`
		f.answer[offersPath("n")] = `{"elements":[{"id":"o","title":"Kiln: Launch Edition","offerType":"BASE_GAME","status":"ACTIVE"}],"paging":{"total":1}}`
		got, err := a.Games(t.Context(), refresh, ignore)
		if err != nil || len(got) == 0 || !slices.Equal(got[0].IGDBUIDs, c.want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// Refusals here and there, on every sync, don't park Epic for the others.
func TestOffersRefusedHereAndThere(t *testing.T) {
	_, a := fake(t)
	a.Client.Cache = &provider.Cache{DB: dbtest.Migrated(t)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/shut") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"elements":[{"id":"o","title":"Kiln","offerType":"BASE_GAME","status":"ACTIVE"}],"paging":{"total":1}}`)
	}))
	defer srv.Close()
	a.CatalogBase = srv.URL
	var namespaces []string
	sharing := map[string]int{}
	for i := range 8 {
		namespaces = append(namespaces, fmt.Sprint("shut", i), fmt.Sprint("open", i))
		sharing[fmt.Sprint("open", i)] = 1
	}
	for sync := range 2 {
		games := make([]storesync.Game, len(namespaces))
		if err := a.addOffers(t.Context(), session{}, games, namespaces, sharing); err != nil {
			t.Fatal(err)
		}
		if until := a.Client.Status().BrokenUntil; !until.IsZero() || games[len(games)-1].IGDBUIDs == nil {
			t.Errorf("sync %d: parked until %s, the last game %+v", sync, until, games[len(games)-1])
		}
	}
}

// Asked to slow down, it asks for no more namespaces.
func TestOffersRateLimited(t *testing.T) {
	f, a := fake(t)
	f.fail[offersPath("tide")] = http.StatusTooManyRequests
	if got, err := a.Games(t.Context(), refresh, ignore); err != nil || len(got) != 5 || f.count(offersPath("moss")) != 0 {
		t.Errorf("%d games, %v, asked %d times for the next", len(got), err, f.count(offersPath("moss")))
	}
}

func TestOffersCached(t *testing.T) {
	f, a := fake(t)
	a.Client.Cache = &provider.Cache{DB: dbtest.Migrated(t)}
	first, err := a.Games(t.Context(), refresh, ignore)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Games(t.Context(), refresh, ignore)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Errorf("from the cache %+v, %v", second, err)
	}
	var secrets int
	if err := a.Client.Cache.DB.QueryRow(`SELECT count(*) FROM provider_cache WHERE key NOT LIKE 'offers %' OR CAST(body AS TEXT) LIKE '%eg1~%'`).Scan(&secrets); err != nil || secrets != 0 {
		t.Errorf("%d responses cached besides offers, %v", secrets, err)
	}
	if n, library := f.count(offersPath("tide")), f.count(libraryPath); n != 1 || library != 4 {
		t.Errorf("%d requests for offers, %d for the library", n, library)
	}
}

func TestOffersTTL(t *testing.T) {
	seen := map[time.Duration]bool{}
	for i := range 200 {
		ttl := offersTTL(fmt.Sprint("ns", i))
		if ttl < 60*24*time.Hour || ttl >= 120*24*time.Hour {
			t.Errorf("%s", ttl)
		}
		seen[ttl] = true
	}
	if len(seen) < 30 {
		t.Errorf("200 namespaces expire on %d days", len(seen))
	}
}

func TestBaseGames(t *testing.T) {
	const el = `{"id":"o1","title":"Kiln","offerType":"BASE_GAME","status":"ACTIVE"}`
	for in, want := range map[string]string{
		`{"elements":[` + el + `],"paging":{"total":1}}`:                            "[" + el + "]",
		`{"elements":[` + el + `],"paging":{"total":2}}`:                            `[]`,
		`{"elements":[{"title":"x","offerType":"BASE_GAME"}],"paging":{"total":1}}`: `[]`,
	} {
		if got, err := baseGames([]byte(in)); err != nil || string(got) != want {
			t.Errorf("%s: %s, %v", in, got, err)
		}
	}
	for _, in := range []string{`{}`, `[]`} {
		if _, err := baseGames([]byte(in)); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
}

func TestUIDs(t *testing.T) {
	on := func(id, title string) offer { return offer{ID: id, Title: title, Status: "ACTIVE"} }
	off := func(id, title string) offer { return offer{ID: id, Title: title, Status: "SUNSET"} }
	for _, c := range []struct {
		name   string
		alone  bool
		offers []offer
		want   []string
	}{
		{"Kiln", true, []offer{on("a", "Kiln: Launch Edition")}, []string{"a"}},
		{"Kiln", false, []offer{on("a", "Kiln: Launch Edition")}, nil},
		{"Kiln", true, []offer{on("a", "Kiln Gold"), on("b", "KILN™")}, []string{"b"}},
		{"Kiln", true, []offer{off("a", "Kiln Gold")}, nil},
		{"Kiln", true, []offer{off("a", "Kiln"), on("b", "Kiln")}, []string{"b", "a"}},
		{"Kiln", false, []offer{off("a", "Kiln"), on("b", "Kiln")}, []string{"b", "a"}},
		{"Kiln", true, []offer{off("a", "Kiln"), on("b", "Kiln 2")}, []string{"a", "b"}},
		{"Potter’s Kiln", false, []offer{on("a", "Potter's  Kiln")}, []string{"a"}},
	} {
		if got := uids(c.name, c.alone, c.offers); !slices.Equal(got, c.want) {
			t.Errorf("%s, alone %v, of %+v: %q", c.name, c.alone, c.offers, got)
		}
	}
}

func TestLimits(t *testing.T) {
	if AuthLimits.Interval < time.Second || Limits.Interval < 500*time.Millisecond || AuthLimits.MaxInFlight != 1 || Limits.MaxInFlight != 1 {
		t.Errorf("%+v, %+v", AuthLimits, Limits)
	}
}

// A first sync cut short has saved its token, and the next one asks only
// for the offers it hadn't got to.
func TestCutShort(t *testing.T) {
	f, a := fake(t)
	a.Client.Cache = &provider.Cache{DB: dbtest.Migrated(t)}
	ctx, cancel := context.WithCancel(t.Context())
	a.Client.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == offersPath("moss") {
			cancel()
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	var saved string
	save := func(s string) error { saved = s; return nil }
	if got, err := a.Games(ctx, refresh, save); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("%d games, %v", len(got), err)
	}
	if saved != "eg1~refresh-2" {
		t.Errorf("saved %q", saved)
	}
	a.Client.HTTP.Transport, f.requests = nil, nil
	if got, err := a.Games(t.Context(), saved, save); err != nil || len(got) != 5 {
		t.Errorf("%d games, %v", len(got), err)
	}
	if f.count(offersPath("tide")) != 0 || f.count(offersPath("moss")) != 1 {
		t.Error("asked again for what it had, or not for the rest")
	}
}

// A token Epic has replaced is saved even if the server stops meanwhile.
func TestRenewSeenThrough(t *testing.T) {
	f, a := fake(t)
	ctx, cancel := context.WithCancel(t.Context())
	a.Auth.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		return http.DefaultTransport.RoundTrip(r)
	})
	saved := ""
	if _, err := a.Games(ctx, refresh, func(s string) error { saved = s; return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("went on: %v", err)
	}
	if saved != "eg1~refresh-2" {
		t.Errorf("saved %q", saved)
	}
	n := len(f.requests)
	if _, err := a.Games(ctx, refresh, ignore); !errors.Is(err, context.Canceled) || len(f.requests) != n {
		t.Errorf("a canceled sync spent the token: %v", err)
	}
}

// A first sync of a big library, a namespace a game, fits its 30 minutes.
func TestBigLibrary(t *testing.T) {
	const games = 600
	_, a := fake(t)
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		switch q := r.URL.Query(); {
		case r.URL.Path == tokenPath:
			fmt.Fprint(w, `{"access_token":"a","refresh_token":"b","account_id":"c"}`)
		case r.URL.Path == libraryPath:
			var from int
			fmt.Sscan(q.Get("cursor"), &from)
			var recs []string
			for i := from; i < from+100; i++ {
				recs = append(recs, fmt.Sprintf(`{"namespace":"n%d","catalogItemId":"i%d","appName":"a%d"}`, i, i, i))
			}
			next := ""
			if from+100 < games {
				next = fmt.Sprint(from + 100)
			}
			fmt.Fprintf(w, `{"responseMetadata":{"nextCursor":%q},"records":[%s]}`, next, strings.Join(recs, ","))
		case r.URL.Path == itemsPath:
			out := map[string]any{}
			for _, id := range q["id"] {
				out[id] = json.RawMessage(`{"title":"Game ` + id + `","categories":[{"path":"games"}]}`)
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasSuffix(r.URL.Path, "/all"):
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `{"elements":[{"id":"o","title":"Game","offerType":"BASE_GAME","status":"ACTIVE"}],"paging":{"total":1}}`)
		}
	}))
	defer srv.Close()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	start := now
	paced := provider.NewClient("epic", "", Limits, nil, slog.New(slog.DiscardHandler))
	paced.Now = func() time.Time { return now }
	paced.Sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
	a.Client, a.AccountBase, a.LibraryBase, a.CatalogBase = paced, srv.URL, srv.URL, srv.URL
	got, err := a.Games(t.Context(), refresh, ignore)
	if err != nil || len(got) != games || got[games-1].IGDBUIDs == nil {
		t.Fatalf("%d games, %v", len(got), err)
	}
	if n != 620 {
		t.Errorf("%d requests", n)
	}
	if took := now.Sub(start); took > 10*time.Minute {
		t.Errorf("paced over %s", took)
	}
}

func TestCover(t *testing.T) {
	for _, host := range CoverHosts {
		if !slices.Contains(registry.StoreCoverHosts, host) {
			t.Errorf("covers can't be downloaded: registry.StoreCoverHosts lacks %s", host)
		}
	}
	for in, want := range map[string]string{
		`[{"type":"DieselGameBox","url":"https://cdn1.epicgames.com/wide"}]`:                                                                        "",
		`[{"type":"OfferImageTall","url":"https://cdn1.epicgames.com/offer"},{"type":"DieselGameBoxTall","url":"https://cdn1.epicgames.com/tall"}]`: "https://cdn1.epicgames.com/tall",
		`[{"type":"DieselGameBoxTall","url":"https://cdn.example/tall"},{"type":"OfferImageTall","url":"https://cdn1.epicgames.com/offer"}]`:        "https://cdn1.epicgames.com/offer",
	} {
		var it item
		if err := json.Unmarshal([]byte(`{"keyImages":`+in+`}`), &it); err != nil {
			t.Fatal(err)
		}
		if got := it.cover(); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestEnd(t *testing.T) {
	asked := func(f *fakeEpic) (out string) {
		for _, r := range f.requests {
			out += r.Method + " " + r.URL.Path + "\n"
		}
		return out
	}
	const once = "POST " + tokenPath + "\nDELETE " + endPath + "\n"

	f, a := fake(t)
	f.ended = refreshRefused
	if err := a.End(t.Context(), refresh); err != nil {
		t.Fatal(err)
	}
	if got := asked(f); got != once+"POST "+tokenPath+"\n" {
		t.Errorf("asked for\n%s", got)
	}
	for _, form := range f.forms {
		if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != refresh {
			t.Errorf("asked with %v", form)
		}
	}

	// The saved token outlives its session: what it gave last is ended too.
	f, a = fake(t)
	if err := a.End(t.Context(), refresh); !errors.Is(err, errStillTaken) {
		t.Errorf("a token that still works: %v", err)
	}
	if got := asked(f); got != once+once {
		t.Errorf("asked for\n%s", got)
	}

	// Over already: nothing to end.
	f, a = fake(t)
	f.refusal = refreshRefused
	if err := a.End(t.Context(), refresh); err != nil || len(f.requests) != 1 {
		t.Errorf("a token Epic no longer takes: %v, after %d requests", err, len(f.requests))
	}
	// Refused for anything else, it may still be good.
	f.refusal = actionRequired
	if err := a.End(t.Context(), refresh); err == nil {
		t.Error("terms to accept first, taken for the end")
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusBadGateway} {
		f, a := fake(t)
		f.fail[endPath], f.ended = status, refreshRefused
		if err := a.End(t.Context(), refresh); err == nil || strings.Contains(err.Error(), access) {
			t.Errorf("HTTP %d: %v", status, err)
		}
	}
}

// Ending one user's sign-in while another's is refused mixes up neither
// (the race detector looks too).
func TestEndDuringASync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Method == http.MethodPost && r.PostForm.Get("refresh_token") != refresh {
			w.Header().Set("X-Epic-Error-Name", refreshRefused)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"r","account_id":"a"}`, access)
	}))
	defer srv.Close()
	client := provider.NewClient("epic-account", "Butaca/test", provider.Limits{MaxInFlight: 2}, nil, slog.New(slog.DiscardHandler))
	a := New(client, client)
	a.AccountBase = srv.URL
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := a.End(t.Context(), refresh); !errors.Is(err, errStillTaken) {
				t.Errorf("ending: %v", err)
			}
		})
		wg.Go(func() {
			if _, err := a.Games(t.Context(), "another's", ignore); !errors.Is(err, storesync.ErrSignedOut) {
				t.Errorf("refused: %v", err)
			}
		})
	}
	wg.Wait()
}
