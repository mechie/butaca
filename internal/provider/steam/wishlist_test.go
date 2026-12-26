package steam

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"
)

// answering serves one file of testdata at path, and records the queries.
func answering(t *testing.T, path, body string) (*API, *[]map[string][]string) {
	t.Helper()
	var asked []map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query())
		if r.URL.Path != path {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return at(srv.URL), &asked
}

func testdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const wishlistPath, itemsPath = "/IWishlistService/GetWishlist/v1/", "/IStoreBrowseService/GetItems/v1/"

func TestWishlist(t *testing.T) {
	t.Parallel()
	a, asked := answering(t, wishlistPath, testdata(t, "wishlist.json"))
	got, err := a.Wishlist(t.Context(), steamID)
	if want := []Wish{{990001, time.Date(2024, 5, 3, 12, 0, 0, 0, time.UTC)}, {AppID: 990002}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("wishlist %v, %v, want %v", got, err, want)
	}
	if q := (*asked)[0]; len(q) != 1 || q["steamid"][0] != steamID {
		t.Errorf("asked with %v, want the account alone", q)
	}
	if _, err := a.Wishlist(t.Context(), "someone"); err == nil || len(*asked) != 1 {
		t.Errorf("a bad ID was asked about: %v", err)
	}
	for _, body := range []string{`{}`, `{"response":{}}`, `{"response":{"items":[]}}`} {
		a, _ := answering(t, wishlistPath, body)
		if got, err := a.Wishlist(t.Context(), steamID); !errors.Is(err, ErrNoWishlist) {
			t.Errorf("%s: %v, %v, want ErrNoWishlist", body, got, err)
		}
	}
	a, _ = answering(t, "/elsewhere", "")
	if _, err := a.Wishlist(t.Context(), steamID); err == nil || errors.Is(err, ErrNoWishlist) {
		t.Errorf("a refusal: %v", err)
	}
}

func TestStoreItems(t *testing.T) {
	t.Parallel()
	a, asked := answering(t, itemsPath, testdata(t, "store_items.json"))
	got, err := a.StoreItems(t.Context(), []int64{1, 2})
	want := []StoreItem{
		{AppID: 1, Name: "Saltpan Express", Release: "2024-05-03",
			Cover: "https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/1/abc/library_600x900_2x.jpg"},
		{AppID: 2, Name: "Day", Release: "2027-06-30", Coming: true},
		{AppID: 3, Name: "Month", Release: "2027-06", Coming: true},
		{AppID: 4, Name: "Quarter", Release: "2027", Quarter: 2, Coming: true},
		{AppID: 5, Name: "Year", Release: "2027", Coming: true},
		{AppID: 6, Name: "Someday", Coming: true},
		{AppID: 7, Name: "Unsaid"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("items %+v, %v\nwant %+v", got, err, want)
	}
	var in struct {
		IDs []struct {
			AppID int64 `json:"appid"`
		} `json:"ids"`
		Context map[string]string `json:"context"`
		Request map[string]bool   `json:"data_request"`
	}
	if err := json.Unmarshal([]byte((*asked)[0]["input_json"][0]), &in); err != nil || len(in.IDs) != 2 || in.IDs[1].AppID != 2 ||
		in.Context["language"] == "" || in.Context["country_code"] == "" || !in.Request["include_release"] || !in.Request["include_assets"] {
		t.Errorf("asked %+v, %v", in, err)
	}
	if _, err := a.StoreItems(t.Context(), make([]int64, MaxStoreApps)); err != nil {
		t.Errorf("a full call: %v", err)
	}
	for _, n := range []int{0, MaxStoreApps + 1} {
		if _, err := a.StoreItems(t.Context(), make([]int64, n)); err == nil {
			t.Errorf("%d apps were asked about", n)
		}
	}
	a, _ = answering(t, "/elsewhere", "")
	if _, err := a.StoreItems(t.Context(), []int64{1}); err == nil {
		t.Error("a refusal is no error")
	}
}

func TestReleasedQuarter(t *testing.T) {
	t.Parallel()
	for m, want := range map[time.Month]int{1: 1, 3: 1, 4: 2, 6: 2, 7: 3, 9: 3, 10: 4, 12: 4} {
		if d, q := released(time.Date(2027, m, 1, 0, 0, 0, 0, time.UTC), true, "date_quarter"); d != "2027" || q != want {
			t.Errorf("%s: %s Q%d, want Q%d", m, d, q, want)
		}
	}
}
