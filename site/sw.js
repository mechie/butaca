// The demo site's service worker: it runs the app (demo/butaca.wasm, from
// cmd/butaca-wasm) and answers the site's requests with it, keeping the
// library in IndexedDB after each change. Files the static host has
// (the app's static files, covers, the landing page) never reach the app:
// it answers one request at a time, so each one it doesn't have to
// answer keeps pages from waiting.
"use strict";
importScripts("/demo/wasm_exec.js");

const STATIC = /^\/(static|covers|demo)\/|^\/(index|404)\.html$/;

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

// start opens the saved library for this schema, or the shipped one; a
// library saved under an older schema is dropped.
function start() {
  app ??= (async () => {
    const meta = await (await fetch("/demo/meta.json")).json();
    const key = "schema-" + meta.schema;
    let snapshot = await store("readonly", (s) => s.get(key));
    if (!snapshot) {
      await store("readwrite", (s) => s.clear());
      snapshot = new Uint8Array(await (await fetch("/demo/demo.db")).arrayBuffer());
    }
    const go = new Go();
    const ready = new Promise((resolve, reject) => {
      globalThis.butaca = { snapshot, ready: (err) => (err ? reject(new Error(err)) : resolve()) };
    });
    const { instance } = await WebAssembly.instantiateStreaming(fetch("/demo/butaca.wasm"), go.importObject);
    go.run(instance);
    await ready;
    return { key, serve: globalThis.butaca.serve };
  })();
  app.catch(() => { app = null; });
  return app;
}

let saving = Promise.resolve();

async function answer(req) {
  const { key, serve } = await start();
  const tz = self.cookieStore ? (await self.cookieStore.get("tz"))?.value ?? "" : "";
  const body = req.method === "GET" || req.method === "HEAD" ? null : new Uint8Array(await req.arrayBuffer());
  const res = await serve({
    method: req.method, url: req.url, headers: [...req.headers], body, mode: req.mode, tz,
  });
  if (res.db) {
    saving = saving.then(() => store("readwrite", (s) => s.put(res.db, key)));
    await saving;
  }
  const empty = res.status === 204 || res.status === 205 || res.status === 304;
  return new Response(empty ? null : res.body, { status: res.status, headers: res.headers });
}

self.addEventListener("install", (e) => e.waitUntil(start().then(() => self.skipWaiting())));
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));
self.addEventListener("fetch", (e) => {
  const url = new URL(e.request.url);
  if (url.origin !== location.origin || STATIC.test(url.pathname)) return;
  if (url.pathname.startsWith("/photos/")) {
    e.respondWith(fetch("/covers/" + url.pathname.slice("/photos/".length)));
    return;
  }
  e.respondWith(answer(e.request).catch((err) =>
    new Response(String(err), { status: 503, headers: { "Content-Type": "text/plain; charset=utf-8" } })));
});
