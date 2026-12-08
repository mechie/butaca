package steamsync

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/mechie/butaca/internal/provider/igdb"
)

const imageBase = "https://images.igdb.com/igdb/image/upload/t_cover_big_2x/"

// IGDB's image host, answered in this process: good.jpg is a picture,
// bad.jpg isn't one, and anything else is missing.
func init() { http.DefaultTransport = imageHost{next: http.DefaultTransport} }

type imageHost struct{ next http.RoundTripper }

func (h imageHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "images.igdb.com" {
		return h.next.RoundTrip(r)
	}
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: http.NoBody}
	switch filepath.Base(r.URL.Path) {
	case "good.jpg":
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 264, 352))); err != nil {
			return nil, err
		}
		res.Body = io.NopCloser(&buf)
	case "bad.jpg":
		res.Body = io.NopCloser(bytes.NewReader([]byte("not a picture")))
	default:
		res.StatusCode = http.StatusNotFound
	}
	return res, nil
}

// A sync downloads the covers IGDB names; one that can't be had counts
// as none and isn't tried again until IGDB is asked again. Games matched
// before covers were asked for are asked again once.
func TestSyncCovers(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	fi.known[20] = igdb.SteamGame{ID: 7020, CoverURL: imageBase + "bad.jpg"}
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	g, err := s.Store.SteamGame(ctx, u, 10)
	if err != nil || g.Cover == "" {
		t.Fatalf("game 10 %+v, %v", g, err)
	}
	if _, err := os.Stat(filepath.Join(s.Covers.Dir, g.Cover)); err != nil {
		t.Error(err)
	}
	if ok, err := s.Store.CoverVisible(ctx, u, g.Cover); !ok || err != nil {
		t.Errorf("cover visible %t, %v", ok, err)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 20); g.Cover != "" || g.IGDBID != 7020 {
		t.Errorf("game 20 %+v", g)
	}
	if todo, err := s.Store.SteamCoversToFetch(ctx, u); len(todo) != 0 || err != nil {
		t.Errorf("still to fetch %v, %v", todo, err)
	}

	// The next sync asks IGDB about nothing (game 20's missing cover waits
	// for the monthly recheck) and downloads nothing again.
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if len(fi.asked) != 1 {
		t.Errorf("IGDB asked %v", fi.asked)
	}
	if g2, _ := s.Store.SteamGame(ctx, u, 10); g2.Cover != g.Cover {
		t.Errorf("cover changed: %q, then %q", g.Cover, g2.Cover)
	}

	// A game matched before covers were asked for (cover_url NULL) is asked
	// about again at the next sync.
	if _, err := s.Store.DB.ExecContext(ctx, `UPDATE steam_games SET cover_url = NULL, cover_path = NULL WHERE app_id = 10`); err != nil {
		t.Fatal(err)
	}
	fs.games[0].Minutes++
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if len(fi.asked) != 2 || len(fi.asked[1]) != 1 || fi.asked[1][0] != 10 {
		t.Errorf("IGDB asked %v", fi.asked)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 10); g.Cover == "" {
		t.Error("no cover after asking again")
	}
}
