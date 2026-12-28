// The demo site's service worker: it runs the app (demo/butaca.wasm, from
// cmd/butaca-wasm) and answers the site's requests with it, keeping the
// library and the covers it downloads (fs.js) in IndexedDB after each
// change. Files (the app's static files, covers, the landing page) never
// reach the app: it answers one request at a time, so each one it doesn't
// have to answer keeps pages from waiting.
"use strict";
importScripts("/demo/fs.js", "/demo/wasm_exec.js");

const STATIC = /^\/(static|demo|landing)\/|^\/(index|404|ca)\.html$/;
// fresh revalidates the app's files, so a new release's are used together.
const fresh = { cache: "no-cache" };
const TYPES = { jpg: "image/jpeg", jpeg: "image/jpeg", png: "image/png", webp: "image/webp", gif: "image/gif" };
const PICTURES = new Set(Object.values(TYPES));

// picture is an image the worker serves as the site's own: never run as a
// page, whatever it holds.
function picture(body, type) {
  return new Response(body, { headers: {
    "Content-Type": type, "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "sandbox; default-src 'none'",
    "Cache-Control": "no-cache",
  } });
}

// store runs f's request (or requests, as an array) in one transaction
// and gives its result (or theirs).
function store(mode, f) {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("butaca-demo", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("libraries");
    open.onerror = () => reject(open.error);
    open.onsuccess = () => {
      const db = open.result;
      try {
        const tx = db.transaction("libraries", mode);
        const req = f(tx.objectStore("libraries"));
        tx.oncomplete = () => {
          db.close();
          resolve(Array.isArray(req) ? req.map((r) => r.result) : req.result);
        };
        tx.onabort = () => {
          db.close();
          reject(tx.error ?? new Error("IndexedDB: transaction aborted"));
        };
      } catch (err) {
        db.close();
        reject(err);
      }
    };
  });
}

let app = null;
let saving = Promise.resolve();

// download fetches the app, telling the open pages how much of its size
// (meta.json's bytes) has come, at most every 100 ms and once at the end.
function download(url, size) {
  return fetch(url, fresh).then((res) => {
    if (!size || !res.ok || !res.body) return res;
    const tell = async (part) => {
      for (const c of await self.clients.matchAll({ type: "window", includeUncontrolled: true })) c.postMessage({ downloaded: part });
    };
    let got = 0, last = 0;
    const counted = res.body.pipeThrough(new TransformStream({
      transform(chunk, out) {
        got += chunk.byteLength;
        if (Date.now() - last > 100) {
          last = Date.now();
          tell(Math.min(got / size, 1));
        }
        out.enqueue(chunk);
      },
      flush() { tell(1); },
    }));
    return new Response(counted, { status: res.status, headers: res.headers });
  });
}

// load downloads and compiles the app, once per worker: installing it
// does, so that it's ready when the worker takes over. The site holds one
// release; a worker of an older one (APP, which the site's build appends,
// names its app) asks for the new one instead of running its app.
let loading = null;
function load() {
  loading ??= (async () => {
    const meta = await (await fetch("/demo/meta.json", fresh)).json();
    if (meta.app !== APP) {
      self.registration.update();
      throw new Error("a new release of the demo is on its way: reload the page in a moment");
    }
    const module = await WebAssembly.compileStreaming(download("/demo/butaca.wasm", meta.bytes));
    return { meta, module };
  })();
  loading.catch(() => { loading = null; });
  return loading;
}

// start opens the saved library for this schema, or the shipped one, and
// its covers; what was saved under an older schema is dropped. Covers are
// kept as "<library key>:<path>". It runs once the worker has taken over,
// so it reads what the worker before it last saved.
function start() {
  app ??= (async () => {
    const { meta, module } = await load();
    await saving; // what an app that stopped had left to save
    const key = "schema-" + meta.schema;
    const range = IDBKeyRange.bound(key + ":", key + ":\uffff");
    let [snapshot, paths, files] = await store("readonly", (s) => [s.get(key), s.getAllKeys(range), s.getAll(range)]);
    demoFS.load(snapshot ? paths.map((p, i) => [p.slice(key.length + 1), files[i]]) : []);
    if (!snapshot) {
      await store("readwrite", (s) => s.clear());
      snapshot = new Uint8Array(await (await fetch("/demo/demo.db", fresh)).arrayBuffer());
    }
    // save keeps a library with the covers changed before it, in one
    // transaction, so a kept library never names a cover that isn't. The
    // app calls it as it copies the library out, so saves come in order,
    // and they're written one after another. One that fails fails for its
    // caller, and the next write takes its covers along.
    let changed = new Map(), failed = new Map();
    demoFS.changed = (path, data) => changed.set(path, data);
    const save = (db) => {
      const mine = changed;
      changed = new Map();
      const write = () => {
        const files = new Map([...failed, ...mine]);
        failed = new Map();
        return store("readwrite", (s) => [s.put(db, key), ...[...files].map(([path, data]) =>
          data === undefined ? s.delete(key + ":" + path) : s.put(data, key + ":" + path))]).catch((err) => {
          failed = files;
          throw err;
        });
      };
      const done = saving.then(write);
      saving = done.catch((err) => console.error("butaca: saving", err));
      return done;
    };
    const go = new Go();
    const ready = new Promise((resolve, reject) => {
      globalThis.butaca = { snapshot, save, ready: (err) => (err ? reject(new Error(err)) : resolve()) };
    });
    // The app runs until it fails; then the next request starts it again,
    // from what was saved.
    const exited = go.run(await WebAssembly.instantiate(module, go.importObject));
    const restart = () => { app = null; };
    exited.then(restart, restart);
    await Promise.race([ready, exited.then(() => { throw new Error("the demo app stopped before it was ready"); })]);
    return { serve: globalThis.butaca.serve };
  })();
  app.catch(() => { app = null; });
  return app;
}

async function answer(req) {
  const { serve } = await start();
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";
  const body = req.method === "GET" || req.method === "HEAD" ? null : new Uint8Array(await req.arrayBuffer());
  // A redirect's address keeps its fragment here, which no server is sent.
  const res = await serve({
    method: req.method, url: req.url.split("#")[0], headers: [...req.headers], body, mode: req.mode, tz,
  });
  await res.saved;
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
  return picture(data, type);
}

// thumb answers a search result's picture straight from the provider's
// image host, which the app would fetch and shrink on its only thread
// (internal/web/thumbs.go). It is sent as the site's own, as the page's
// CSP wants, and only for an <img>: anything else asking goes to the app.
// A host that refuses cross-origin requests, a type that isn't a plain
// picture, or a failure gets the app's transparent GIF, so the placeholder
// shows.
const NO_PICTURE = Uint8Array.from(atob("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAICRAEAOw=="), (c) => c.charCodeAt(0));
async function thumb(url) {
  const u = url.searchParams.get("u") ?? "";
  if (u.startsWith("https://")) {
    try {
      const res = await fetch(u, { mode: "cors", credentials: "omit", referrerPolicy: "no-referrer" });
      if (res.ok) {
        const type = (res.headers.get("Content-Type") ?? "").split(";")[0].trim().toLowerCase();
        if (PICTURES.has(type)) return picture(res.body, type);
      }
    } catch {}
  }
  return picture(NO_PICTURE, "image/gif");
}

self.addEventListener("install", (e) => e.waitUntil(load().then(() => self.skipWaiting())));
// Pages are claimed even when the app didn't start, so that asking again
// reaches this worker, which tries again.
self.addEventListener("activate", (e) => e.waitUntil(start().finally(() => self.clients.claim())));
// The landing page asks for the first after a hard reload, which leaves a
// page without its worker, and the worker before this one for the second.
self.addEventListener("message", (e) => {
  if (e.origin !== location.origin) return;
  if (e.data === "claim") e.waitUntil(self.clients.claim());
  if (e.data === "take over") e.waitUntil(self.skipWaiting());
});
self.addEventListener("fetch", (e) => {
  // Chrome forgets that a new release's worker asked to take over if this
  // one stops and starts again just then, and pages that refresh keep this
  // one from ever being idle: it has the new one ask again.
  self.registration.waiting?.postMessage("take over");
  const url = new URL(e.request.url);
  if (url.origin !== location.origin || STATIC.test(url.pathname)) return;
  // The site's address is the landing page, unless it's the app's own
  // link home: only the app and the landing page's button send this site
  // as the referrer (the language links send none).
  if (url.pathname === "/" && e.request.mode === "navigate" && !e.request.referrer.startsWith(location.origin + "/")) return;
  if (url.pathname === "/add/thumb" && e.request.destination === "image") {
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
