package refresh

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/jobs"
)

// TMDB's image host, answered in this process for every test here:
// /cover.png is a picture, /text.png isn't one, and anything else is
// missing. Other hosts go out as usual.
func init() { http.DefaultTransport = imageHost{next: http.DefaultTransport} }

type imageHost struct{ next http.RoundTripper }

func (h imageHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "image.tmdb.org" {
		return h.next.RoundTrip(r)
	}
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: http.NoBody}
	switch r.URL.Path {
	case "/cover.png":
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 200, 300))); err != nil {
			return nil, err
		}
		res.Body = io.NopCloser(&buf)
	case "/text.png":
		res.Body = io.NopCloser(bytes.NewReader([]byte("not a picture")))
	default:
		res.StatusCode = http.StatusNotFound
	}
	return res, nil
}

// The cover job puts a downloaded cover in place of the old one and
// deletes the old file; one that can't be had leaves both as they were.
func TestCoverJob(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	a := addShow(t, st, d, 201, 0)
	const old = "abcdefghijklmnopqrstuvwxyz.jpg"
	for _, f := range []string{old, covers.Thumb(old)} {
		if err := os.WriteFile(r.Covers.Dir+"/"+f, []byte("jpg"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Shared.SetCover(t.Context(), a.WorkID, old); err != nil {
		t.Fatal(err)
	}
	run := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	// job runs a cover download once, and says whether it gave up.
	job := func(url string, workID int64) (failed bool) {
		t.Helper()
		if err := r.Queue.Enqueue(t.Context(), KindCover, url+fmt.Sprint(workID), coverJob{workID, url, "tmdb"}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if ran, err := run.RunOne(t.Context()); !ran || err != nil {
			t.Fatalf("%s: ran %v, %v", url, ran, err)
		}
		if err := d.QueryRow(`SELECT failed FROM jobs WHERE key = ?`, url+fmt.Sprint(workID)).Scan(&failed); err != nil {
			t.Fatal(err)
		}
		return failed
	}
	state := func() (string, []string) {
		t.Helper()
		var name string
		if err := d.QueryRow(`SELECT coalesce(cover_path, '') FROM works WHERE id = ?`, a.WorkID).Scan(&name); err != nil {
			t.Fatal(err)
		}
		ents, err := os.ReadDir(r.Covers.Dir)
		if err != nil {
			t.Fatal(err)
		}
		var files []string
		for _, e := range ents {
			files = append(files, e.Name())
		}
		return name, files
	}
	for _, url := range []string{"https://image.tmdb.org/text.png", "https://image.tmdb.org/gone.png", "https://example.com/cover.png"} {
		if !job(url, a.WorkID) {
			t.Errorf("%s: not given up", url)
		}
		if name, files := state(); name != old || len(files) != 2 {
			t.Errorf("%s: cover %q, files %v; want the old one kept", url, name, files)
		}
	}

	job("https://image.tmdb.org/cover.png", a.WorkID)
	name, files := state()
	if name == old || slices.Contains(files, old) || !slices.Equal(files, []string{covers.Thumb(name), name}) {
		t.Errorf("after the download: cover %q, files %v", name, files)
	}

	// For a work gone meanwhile (merged, or never there), the job is done
	// and nothing is downloaded.
	b := addShow(t, st, d, 202, 0)
	if _, err := d.Exec(`UPDATE works SET merged_into = ?, deleted_at = '2026-10-24T12:00:00Z' WHERE id = ?`, a.WorkID, b.WorkID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{b.WorkID, a.WorkID + 1000} {
		if job("https://image.tmdb.org/cover.png", id) {
			t.Errorf("work %d: the cover job failed", id)
		}
		var pending bool
		if err := d.QueryRow(`SELECT done_at IS NULL FROM jobs WHERE key = ?`, "https://image.tmdb.org/cover.png"+fmt.Sprint(id)).Scan(&pending); err != nil || pending {
			t.Errorf("work %d: the cover job is still to run (%v)", id, err)
		}
	}
	if _, after := state(); !slices.Equal(after, files) {
		t.Errorf("a missing work's cover left files: %v", after)
	}
}

// Without a cover store, the job does nothing.
func TestCoverJobWithoutCovers(t *testing.T) {
	t.Parallel()
	r, _, _, _ := setup(t, nil)
	r.Covers = nil
	payload, _ := json.Marshal(coverJob{1, "https://image.tmdb.org/cover.png", "tmdb"})
	if err := r.Handlers()[KindCover](t.Context(), payload); err != nil {
		t.Error(err)
	}
}
