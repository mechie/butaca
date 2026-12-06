package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"time"
)

// Search results show the provider's picture through Butaca, not from the
// provider's image host: the CSP stays 'self', and the phone talks to
// nothing but Butaca. Each is one image request, made lazily by the
// browser, which keeps it for a day; nothing is saved.
//
// The URL is signed, so /add/thumb fetches only what a search gave, not
// any address a page asks for.

// thumbURL is the /add/thumb link for a result's picture, "" without one.
func (s *server) thumbURL(source, coverURL string) string {
	if s.Covers == nil || coverURL == "" {
		return ""
	}
	return "/add/thumb?" + url.Values{"src": {source}, "u": {coverURL}, "sig": {s.thumbSig(source, coverURL)}}.Encode()
}

func (s *server) thumbSig(source, coverURL string) string {
	m := hmac.New(sha256.New, s.thumbKey)
	m.Write([]byte(source + "\n" + coverURL))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// noPicture is a transparent 1×1 GIF, sent for a picture that can't be had
// so the placeholder under it shows (template "pic").
var noPicture = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")

// thumb serves a search result's picture, shrunk to a thumbnail.
func (s *server) thumb(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	src, u := q.Get("src"), q.Get("u")
	if s.Covers == nil || !hmac.Equal([]byte(q.Get("sig")), []byte(s.thumbSig(src, u))) {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	img, err := s.Covers.Preview(ctx, u, src)
	if err != nil {
		s.Log.Warn("search picture failed", "source", src, "err", err)
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Write(noPicture)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(img) // #nosec G705 -- a JPEG Butaca encoded itself (covers.Shrink), sent as image/jpeg with nosniff
}
