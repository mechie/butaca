package web

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// manifest makes the app installable. Names stay "Butaca" in every
// locale; the description is translated.
func (s *server) manifest(w http.ResponseWriter, r *http.Request) {
	p := reqCtx(r.Context()).printer
	icon := func(src, size, purpose string) map[string]string {
		return map[string]string{"src": src, "sizes": size, "type": "image/png", "purpose": purpose}
	}
	m := map[string]any{
		"name":             "Butaca",
		"short_name":       "Butaca",
		"description":      p.T("app.description"),
		"lang":             p.Lang,
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#33302c",
		"theme_color":      "#a8233a",
		"icons": []map[string]string{
			icon("/static/icon-192.png", "192x192", "any"),
			icon("/static/icon-512.png", "512x512", "any"),
			icon("/static/icon-maskable-512.png", "512x512", "maskable"),
			icon("/static/icon-mono-512.png", "512x512", "monochrome"),
		},
		// Android's share sheet lists the installed app and opens
		// /share with what was shared (see share.go). GET, so it's a
		// plain navigation: nothing to post across origins.
		"share_target": map[string]any{
			"action": "/share",
			"method": "GET",
			"params": map[string]string{"title": "title", "text": "text", "url": "url"},
		},
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(m)
}

// serviceWorker keeps the app shell for starting offline and shows the
// offline page when a navigation fails. Pages themselves are never cached:
// they hold personal data and must be fresh. The cache name carries the
// static files' hash, so changing them replaces the shell.
func (s *server) serviceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write([]byte(`"use strict";
const CACHE = "butaca-" + ` + strconv.Quote(assetVersion) + `;
const SHELL = ["/static/app.css?v=" + ` + strconv.Quote(assetVersion) + `, "/static/icon-192.png", "/static/favicon.svg", "/offline"];

self.addEventListener("install", (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener("activate", (e) => {
  e.waitUntil(caches.keys()
    .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
    .then(() => self.clients.claim()));
});

self.addEventListener("fetch", (e) => {
  const req = e.request;
  if (req.method !== "GET") return;
  if (req.mode === "navigate") {
    e.respondWith(fetch(req).catch(() => caches.match("/offline")));
    return;
  }
  if (new URL(req.url).pathname.startsWith("/static/")) {
    e.respondWith(caches.match(req).then((hit) => hit || fetch(req)));
  }
});
`))
}

func (s *server) offline(w http.ResponseWriter, r *http.Request) {
	e := errorPage{Art: "offline", Title: "offline.title", Text: "offline.body", URL: "/", Action: "action.retry"}
	if err := s.writeError(w, r, http.StatusOK, e); err != nil {
		s.serverError(w, r, err)
	}
}
