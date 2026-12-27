// Where a store's sign-in comes back to. A store sends its users to one
// registered address, and every Butaca has its own: so a Butaca sends its
// user here first, and this page remembers, in this browser alone, which
// address to pass the store's answer on to. The code in that answer is
// worth nothing without the verifier, which never leaves that Butaca.
//
//   /landing/connect/#service=itch&to=<origin>&client_id=…&state=…&code_challenge=…
//   /landing/connect/?code=…&state=… (or error=…&state=…), from the store
//
// It's under /landing/ because the demo's workers, those of old releases
// still in some browsers too, leave that folder alone.
"use strict";
(() => {
  const SERVICES = {
    itch: { authorize: "https://itch.io/user/oauth", scope: "profile:me profile:owned", back: "/settings/stores/itch/callback" },
  };
  const KEY = "butaca-connect:";
  const KEPT = 60 * 60 * 1000;

  // The address goes in the # part, which no server is sent.
  const asked = new URLSearchParams(location.hash.slice(1));
  const answer = new URLSearchParams(location.search);

  // Each sign-in under way has a key of its own, so that two tabs' don't
  // meet: read gives one, if there is one that hasn't run out.
  const read = (key) => {
    try {
      const start = JSON.parse(localStorage.getItem(key));
      return Date.now() - start.at < KEPT ? start : null;
    } catch {
      return null;
    }
  };
  const keep = (state, start) => {
    localStorage.setItem(KEY + state, JSON.stringify({ ...start, at: Date.now() }));
  };
  // Those that ran out go on the next visit, whatever it's for.
  try {
    Object.keys(localStorage).filter((key) => key.startsWith(KEY) && !read(key)).forEach((key) => localStorage.removeItem(key));
  } catch {}

  // butaca is the address given, if a Butaca can be there.
  const butaca = (address) => {
    try {
      const url = new URL(address);
      return ["https:", "http:"].includes(url.protocol) && url.hostname ? url : null;
    } catch {
      return null;
    }
  };

  const page = [...document.querySelectorAll(".connect")];
  const want = navigator.languages.map((l) => l.slice(0, 2).toLowerCase()).find((l) => page.some((p) => p.lang === l));
  const shown = page.find((p) => p.lang === want) ?? page[0];
  const show = (step) => {
    document.documentElement.lang = shown.lang;
    shown.hidden = false;
    const main = shown.querySelector(`[data-step="${step}"]`);
    main.hidden = false;
    document.title = main.querySelector("h1").textContent;
    return main;
  };

  addEventListener("hashchange", () => location.reload());

  // Framed, another site could have its own address approved by a tap
  // meant for something else.
  if (window.top !== window) return show("lost");

  if (answer.has("state")) {
    const start = read(KEY + answer.get("state"));
    const service = SERVICES[start?.service];
    const to = butaca(start?.to);
    if (!service || !to) return show("lost");
    const back = new URL(service.back, to.origin);
    for (const name of ["code", "error", "state"]) if (answer.has(name)) back.searchParams.set(name, answer.get(name));
    // Its Butaca may take a while to answer, or need the VPN turned on.
    const link = show("back").querySelector("[data-host]");
    link.textContent = to.host;
    link.href = back;
    location.replace(back);
    return;
  }

  // A store's older kind of sign-in answers with the token itself.
  if (asked.has("access_token")) history.replaceState(null, "", location.pathname);

  const service = Object.hasOwn(SERVICES, asked.get("service")) ? SERVICES[asked.get("service")] : null;
  const to = butaca(asked.get("to"));
  const sent = ["client_id", "state", "code_challenge"];
  if (!service || !to || !sent.every((name) => asked.get(name))) return show("lost");

  const ask = show("ask");
  ask.querySelector("[data-host]").textContent = to.host;
  ask.querySelector("[data-continue]").addEventListener("click", () => {
    try {
      keep(asked.get("state"), { service: asked.get("service"), to: to.origin });
    } catch {
      ask.hidden = true;
      show("blocked");
      return;
    }
    const url = new URL(service.authorize);
    for (const name of sent) url.searchParams.set(name, asked.get(name));
    url.searchParams.set("scope", service.scope);
    url.searchParams.set("response_type", "code");
    url.searchParams.set("code_challenge_method", "S256");
    url.searchParams.set("redirect_uri", location.origin + "/landing/connect/");
    location.assign(url);
  });
})();
