package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mechie/butaca/internal/i18n"
	"golang.org/x/sync/semaphore"
)

// uploadOf is a request for a form with files, of n bytes (-1: unknown).
func uploadOf(ctx context.Context, n int64) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	r.ContentLength = n
	return r
}

// Uploads share maxUpload: one waits, unread, until what's left of it
// fits it. An export larger than that, or an upload of unknown size,
// goes alone.
func TestTakeUpload(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		held, next int64
		waits      bool
	}{
		"both fit":        {maxUpload - maxForm - 1, maxForm + 1, false},
		"a byte too many": {maxUpload - maxForm, maxForm + 1, true},
		"an export":       {maxExportUpload, maxForm + 1, true},
		"unknown size":    {-1, maxForm + 1, true},
		"a small form":    {maxExportUpload, maxForm, false},
		"an empty form":   {maxExportUpload, 0, false},
		"after a small":   {maxForm, maxUpload, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &server{uploads: semaphore.NewWeighted(maxUpload)}
				release, err := s.takeUpload(httptest.NewRecorder(), uploadOf(t.Context(), c.held))
				if err != nil {
					t.Fatal(err)
				}
				in := make(chan func(), 1)
				go func() {
					release, err := s.takeUpload(httptest.NewRecorder(), uploadOf(t.Context(), c.next))
					if err != nil {
						t.Error(err)
						release = func() {}
					}
					in <- release
				}()
				synctest.Wait()
				if waits := len(in) == 0; waits != c.waits {
					t.Errorf("waits: %t", waits)
				}
				release()
				(<-in)()
				if !s.uploads.TryAcquire(maxUpload) {
					t.Error("not all given back")
				}
			})
		})
	}
}

// deadlines notes the deadlines a handler sets.
type deadlines struct {
	http.ResponseWriter
	read, write time.Time
}

func (d *deadlines) SetReadDeadline(t time.Time) error  { d.read = t; return nil }
func (d *deadlines) SetWriteDeadline(t time.Time) error { d.write = t; return nil }

// Any upload gets uploadTime, counted from when its turn comes; another
// form keeps the server's timeouts.
func TestTakeUploadDeadlines(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := &server{uploads: semaphore.NewWeighted(maxUpload)}
		small := &deadlines{}
		if _, err := s.takeUpload(small, uploadOf(t.Context(), 10)); err != nil {
			t.Fatal(err)
		}
		if now := time.Now(); !small.read.Equal(now.Add(uploadTime)) || !small.write.Equal(now.Add(2*uploadTime)) {
			t.Errorf("a small upload: read %v, write %v", small.read, small.write)
		}
		plain := &deadlines{}
		form := uploadOf(t.Context(), 10)
		form.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err := s.takeUpload(plain, form); err != nil || !plain.read.IsZero() {
			t.Errorf("a plain form: %v, %v", plain.read, err)
		}
		release, err := s.takeUpload(&deadlines{}, uploadOf(t.Context(), maxUpload))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(time.Minute, release)
		waited := &deadlines{}
		start := time.Now()
		if _, err := s.takeUpload(waited, uploadOf(t.Context(), maxUpload)); err != nil {
			t.Fatal(err)
		}
		if !waited.read.Equal(start.Add(time.Minute + uploadTime)) {
			t.Errorf("after a wait: read %v", waited.read.Sub(start))
		}
	})
}

// A form without files never waits, and an upload gives up after
// uploadTime.
func TestTakeUploadBusy(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := &server{uploads: semaphore.NewWeighted(maxUpload)}
		if _, err := s.takeUpload(httptest.NewRecorder(), uploadOf(t.Context(), maxUpload)); err != nil {
			t.Fatal(err)
		}
		plain := uploadOf(t.Context(), maxUpload)
		plain.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err := s.takeUpload(httptest.NewRecorder(), plain); err != nil {
			t.Errorf("a plain form: %v", err)
		}
		start := time.Now()
		if _, err := s.takeUpload(httptest.NewRecorder(), uploadOf(t.Context(), maxUpload)); err == nil || time.Since(start) != uploadTime {
			t.Errorf("%v after %v", err, time.Since(start))
		}
	})
}

// It says so in the user's language.
func TestTooManyUploads(t *testing.T) {
	t.Parallel()
	s := &server{Config: Config{Log: slog.New(slog.DiscardHandler)}}
	for lang, want := range map[string]string{"en": "Too many uploads at once", "ca": "Massa fitxers alhora"} {
		ctx := context.WithValue(t.Context(), reqKey{}, &reqContext{printer: i18n.For(lang)})
		w := httptest.NewRecorder()
		s.tooManyUploads(w, httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), want) || strings.Count(w.Body.String(), "</html>") != 1 {
			t.Errorf("%s: %d %s", lang, w.Code, w.Body)
		}
	}
}
