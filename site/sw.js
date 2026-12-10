// The demo site's service worker: it runs the app (demo/butaca.wasm, from
// cmd/butaca-wasm) and answers the site's requests with it, keeping the
// library and the covers it downloads (fs.js) in IndexedDB after each
// change. Files (the app's static files, covers, the landing page) never
// reach the app: it answers one request at a time, so each one it doesn't
// have to answer keeps pages from waiting.
"use strict";
importScripts("/demo/fs.js", "/demo/wasm_exec.js");

const STATIC = /^\/(static|demo)\/|^\/(index|404)\.html$/;
// fresh revalidates the app's files, so a new release's are used together.
const fresh = { cache: "no-cache" };
const TYPES = { jpg: "image/jpeg", jpeg: "image/jpeg", png: "image/png", webp: "image/webp", gif: "image/gif" };

function store(mode, f) {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("butaca-demo", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("libraries");
    open.onerror = () => reject(open.error);
    open.onsuccess = () => {
      const tx = open.result.transaction("libraries", mode);
      const req = f(tx.objectStore("libraries"));
      tx.oncomplete = () => resolve(req.result);
      tx.onerror = () => reject(tx.error);
    };
  });
}

let app = null;
let saving = Promise.resolve();

// keep queues a write, in order with the others.
function keep(f) {
  saving = saving.then(() => store("readwrite", f)).catch((err) => console.error("butaca: saving", err));
  return saving;
}

// start opens the saved library for this schema, or the shipped one, and
// its covers; what was saved under an older schema is dropped. Covers are
// kept as "<library key>:<path>".
function start() {
  app ??= (async () => {
    const meta = await (await fetch("/demo/meta.json", fresh)).json();
    const key = "schema-" + meta.schema;
    let snapshot = await store("readonly", (s) => s.get(key));
    if (snapshot) {
      const range = IDBKeyRange.bound(key + ":", key + ":\uffff");
      const [paths, files] = await Promise.all([
        store("readonly", (s) => s.getAllKeys(range)), store("readonly", (s) => s.getAll(range))]);
      demoFS.load(paths.map((p, i) => [p.slice(key.length + 1), files[i]]));
    } else {
      await store("readwrite", (s) => s.clear());
      snapshot = new Uint8Array(await (await fetch("/demo/demo.db", fresh)).arrayBuffer());
    }
    demoFS.changed = (path, data) => keep((s) => data === undefined ? s.delete(key + ":" + path) : s.put(data, key + ":" + path));
    const go = new Go();
    const ready = new Promise((resolve, reject) => {
      globalThis.butaca = {
        snapshot,
        ready: (err) => (err ? reject(new Error(err)) : resolve()),
        save: (db) => keep((s) => s.put(db, key)),
      };
    });
    const { instance } = await WebAssembly.instantiateStreaming(fetch("/demo/butaca.wasm", fresh), go.importObject);
    go.run(instance);
    await ready;
    return { key, serve: globalThis.butaca.serve };
  })();
  app.catch(() => { app = null; });
  return app;
}

async function answer(req) {
  const { key, serve } = await start();
  const tz = self.cookieStore ? (await self.cookieStore.get("tz"))?.value ?? "" : "";
  const body = req.method === "GET" || req.method === "HEAD" ? null : new Uint8Array(await req.arrayBuffer());
  const res = await serve({
    method: req.method, url: req.url, headers: [...req.headers], body, mode: req.mode, tz,
  });
  if (res.db) await keep((s) => s.put(res.db, key));
  const empty = res.status === 204 || res.status === 205 || res.status === 304;
  return new Response(empty ? null : res.body, { status: res.status, headers: res.headers });
}

// cover answers /covers/x and /photos/x (the same folder): from fs.js when
// the app wrote or removed it, else from the static host.
async function cover(path) {
  await start();
  const data = demoFS.file(path);
  if (data === undefined) return fetch(path);
  if (data === null) return new Response(null, { status: 404 });
  const type = TYPES[path.slice(path.lastIndexOf(".") + 1).toLowerCase()] ?? "application/octet-stream";
  return new Response(data, { headers: { "Content-Type": type, "Cache-Control": "no-cache" } });
}

// thumb answers a search result's picture straight from the provider's
// image host, which the app would fetch and shrink on its only thread
// (internal/web/thumbs.go). It is sent as the site's own, as the page's
// CSP wants; a host that refuses cross-origin requests, or a failure, gets
// the app's transparent GIF, so the placeholder shows.
const NO_PICTURE = Uint8Array.from(atob("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAICRAEAOw=="), (c) => c.charCodeAt(0));
async function thumb(url) {
  const u = url.searchParams.get("u") ?? "";
  if (u.startsWith("https://")) {
    try {
      const res = await fetch(u, { mode: "cors", credentials: "omit", referrerPolicy: "no-referrer" });
      if (res.ok) {
        const type = res.headers.get("Content-Type") ?? "";
        if (type.startsWith("image/")) return new Response(await res.blob(), { headers: { "Content-Type": type } });
      }
    } catch {}
  }
  return new Response(NO_PICTURE, { headers: { "Content-Type": "image/gif" } });
}

self.addEventListener("install", (e) => e.waitUntil(start().then(() => self.skipWaiting())));
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));
self.addEventListener("fetch", (e) => {
  const url = new URL(e.request.url);
  if (url.origin !== location.origin || STATIC.test(url.pathname)) return;
  if (url.pathname === "/add/thumb") {
    e.respondWith(thumb(url));
    return;
  }
  const file = url.pathname.match(/^\/(?:covers|photos)\/([^/]+)$/);
  if (file) {
    e.respondWith(cover("/covers/" + file[1]));
    return;
  }
  e.respondWith(answer(e.request).catch((err) =>
    new Response(String(err), { status: 503, headers: { "Content-Type": "text/plain; charset=utf-8" } })));
});
