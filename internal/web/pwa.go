package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/mechie/butaca/internal/store"
)

// manifest makes the app installable. Names stay "Butaca" in every
// locale; the description is translated.
//
// Chrome on Android paints an installed app's gesture area, and tints the
// bar it draws while a page loads, with theme_color, so it's the page's
// background (app.css, --bg) for both to blend in. A manifest holds one
// colour: following the device gets light's.
func (s *server) manifest(w http.ResponseWriter, r *http.Request) {
	p := reqCtx(r.Context()).printer
	icon := func(src, size, purpose string) map[string]string {
		return map[string]string{"src": src, "sizes": size, "type": "image/png", "purpose": purpose}
	}
	theme := "#f6f1e9"
	if reqCtx(r.Context()).user.Theme == "dark" {
		theme = "#33302c"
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
		"theme_color":      theme,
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
// static files' hash, and the app's version for the offline page's texts,
// so changing them replaces the shell, fetched past the
// browser's own cache, which may hold an older version's icons. Settings,
// drawn again once saved, has the offline page kept anew: its language or
// theme may have changed.
func (s *server) serviceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write([]byte(`"use strict";
const CACHE = ` + strconv.Quote("butaca-"+assetVersion+"-"+s.Version) + `;
const V = ` + strconv.Quote("?v="+assetVersion) + `;
const SHELL = ["/static/app.css" + V, "/static/app.js" + V, "/static/icon-192.png", "/static/favicon.svg", "/offline"];
const fresh = (url) => new Request(url, { cache: "reload" });
let refreshed = Promise.resolve();

self.addEventListener("install", (e) => {
  // What a form sends goes straight to the app: by way of here, one sent as
  // its page is left is often lost.
  if (e.addRoutes) e.addRoutes({ condition: { requestMethod: "POST" }, source: "network" });
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL.map(fresh))).then(() => self.skipWaiting()));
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
    const page = fetch(req);
    e.respondWith(page.catch(() => caches.match("/offline")));
    if (new URL(req.url).pathname === "/settings") {
      // One at a time: an earlier answer never lands on a later one.
      refreshed = refreshed.then(() => page).then(() => caches.open(CACHE)).then((c) => c.add(fresh("/offline"))).catch(() => {});
      e.waitUntil(refreshed);
    }
    return;
  }
  if (new URL(req.url).pathname.startsWith("/static/")) {
    e.respondWith(caches.match(req).then((hit) => hit || fetch(req)));
  }
});
`))
}

// offline is the page the service worker caches and shows to whoever
// uses the browser later, so it carries nobody's library: no counts.
// It stands in for the page that was asked for, at that page's address, so
// an empty one tries that again.
func (s *server) offline(w http.ResponseWriter, r *http.Request) {
	rc := *reqCtx(r.Context())
	rc.identity, rc.user = Identity{}, store.User{Theme: rc.user.Theme}
	r = r.WithContext(context.WithValue(r.Context(), reqKey{}, &rc))
	e := errorPage{Art: "offline", Title: "offline.title", Text: "offline.body", URL: "", Action: "action.retry"}
	if err := s.writeError(w, r, http.StatusOK, e); err != nil {
		s.serverError(w, r, err)
	}
}
