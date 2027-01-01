"use strict";
// Butaca works without JavaScript. This script installs the service
// worker, tells the server the device's time zone (the "tz" cookie, so
// "today" is where the user is) and the screen's shape (the "screen"
// cookie, for Wrapped's cards), shows that a form is working and sends
// it once, floats toasts with their Undo, fades covers in, slides
// <details> open and shut, and centres scrolling strips on their current
// tab, with arrows for a mouse; app.css crossfades from page to page.
// The rest templates ask for with these attributes, read here or in the
// scripts layout.html loads after this one (add, people, image, reorder,
// wrapped):
//
//   data-task          POST form done with once sent: Back skips it        form pages
//                      (="page" when the form is the whole page)
//   data-leave         Cancel link: back to where the form was opened      form pages
//                      (set here on the heading's back link of one)
//   data-gone="/path"  POST form deleting that page: Back skips it too     confirm
//   data-retry         link to the page's own address: loads it again,     offline
//                      with its #fragment, which an empty href drops
//   data-native        POST form the browser sends itself (leaves the app) consent
//                      and Back draws its page again
//   data-sheet         link whose page's form opens as a sheet here, or a  home, entry, lists,
//                      form's button that leads to such a page             add, share, inbox,
//                                                                         collection, backlog
//   data-shown-at="/path" a sheet open as the page loads (a Rate badge      entry
//                      leads there): the page's address without it
//   data-back          an item's back link: the last list this tab showed  entry
//   data-back="also"   … on a page that is a list too: its own items link    person,
//                      back to it, and it keeps its back link as they do  collection
//   data-swap="id…"    GET search form that redraws only those regions     rematch, review_item,
//                      (a form that also saves searches with its           collection_add,
//                      formmethod="get" buttons)                          entry_merge,
//                                                                         surprise
//   data-live="id…"    search field: as it's typed (and on Enter) its      list_search, library,
//                      form redraws only those regions; so does a menu     collection_add,
//                      picked from                                         entry_merge
//   data-say           in a region a search redraws: read out by screen    library, people,
//                      readers, as what's found takes the old one's place collections,
//                                                                         entry_merge
//   data-say="text"    on the region itself: that is read out instead     inbox, surprise,
//                                                                         collection_add
//   data-grow="n"      a long list's Show more, after its n rows: the next grow
//                      rows join the list (in the element with an id
//                      around it) well before it's reached; a heading
//                      whose data-key is the last one's isn't repeated
//   data-tally="text"  button that says how many titles its form has       collection_add
//                      ticked (data-tally-one, -other), or that text and
//                      waits, with none
//   data-poll="id…"    something under way: refetch, redraw those regions  entry, review*,
//                      until it's gone; no form that saves by itself       source_pending,
//                      goes in one (redraw)                                store, settings,
//                                                                         entry_merge
//   data-fallback      by-hand link, hidden while data-poll works          same pages, add
//   data-more="id"     a "more results" link that appends to region id     add
//   data-append        the list in a region that keeps its rows (by        add, review*, rematch
//                      data-key) and gains new ones; data-joined text is
//                      rewritten for the joined pages
//   data-local="url"   Add's form: library matches as the title is typed   add
//   data-similar="url" by-hand title: similar titles as it's typed         add
//   data-for="type…"   shown only while Add's picked type is one of these  add
//   data-type-hand     by-hand type question, hidden once Add has a type   add
//                      (unless data-invalid)
//   data-types="t…"    field hidden and not sent unless a picked type fits add, library
//   data-needs="a b"   form not sent until one of those fields has a value entry
//                      (data-needs-msg says so)
//   data-count="url"   a filter sheet's button counts what it would show   library
//   data-autosave      form sent on each change; its data-save buttons hide settings, rate,
//                                                                          collection
//   data-autosave="id…" … and saved, only those regions are redrawn       store
//   data-paste-send    field whose form is sent once something is pasted    store
//   data-bookmark="key" link made a bookmark that brings a store's games  store
//                      here, sent at once if they come with the key
//   data-reorder       list whose rows (data-id) drag, posting to data-move backlog, ranking,
//                                                                            collection
//   data-reveal        tile grid: first tap on a cover reveals, second opens home
//   data-today="date"  Today switch that fills and locks its date picker   date fields
//   data-takes="param=field…" link that takes along the fields changed in  done sheet
//                      its form, each in its query
//   data-hands="name=field…" … and hands these fields to that page's form  done sheet
//                      (as name there, if it's another), not in its address
//   data-ends="value…" status choices that end a pass: picking one turns   pass form
//                      on Today for its finish date, while that's empty
//   data-until="name…" a note that goes once one of those fields changes  log sheet
//   data-player        a play's row for someone: a winner was there, and   log and edit play
//                      whoever wasn't didn't win
//   data-pick          dropdown of radio buttons: shows the one picked,    service_field
//                      and shuts once it's tapped
//   data-people="role" text field shown as chips (people_list's datalist   people fields
//                      carries aliases, usual people and texts)
//   data-image-field   cover or photo field framed before upload           image_field
//   data-toast         a toast to float; "stays": until the next page      layout, rate
//   data-copy="id"     hidden button shown here: copies that field's       copy_field
//                      value, then says data-copied for a moment
//   data-story         Wrapped's page, played as a story (wrapped.js)      wrapped
//   data-story-deck, data-story-bar, data-story-pause, data-story-close:
//                      its cards, progress marks, pause and close buttons  wrapped
//   data-story-prev, data-story-next, data-story-live: the keyboard's   wrapped
//                      back and next buttons, the line read on each card
//   data-share         a card's picture form: shared, else downloaded      wrapped
//                      (the button then reads the page's data-share-label)
//   data-share-all     button for every picture: files shared, or the zip  wrapped
//                      (data-share-all-label)
//   data-hide-names    checkboxes kept in step and remembered; previews    wrapped
//                      follow them
//
// Translated text the script shows comes in data-* too (body, the
// datalist, the image field); <html data-tz> is the zone a page was drawn in.
(function () {
  // A cookie for the server to read on every page, one that a link on
  // another site leads to included: SameSite=Strict would hold it back
  // there. It's written on every page too, so one left Strict by an older
  // version doesn't stay so, nor any run out.
  var tell = function (name, value) {
    document.cookie = name + "=" + value + "; Path=/; Max-Age=31536000; SameSite=Lax" +
      (location.protocol === "https:" ? "; Secure" : "");
  };
  var tz;
  try {
    tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch (e) {}
  if (tz) {
    var m = document.cookie.match(/(?:^|; )tz=([^;]*)/);
    tell("tz", encodeURIComponent(tz));
    if (!m || decodeURIComponent(m[1]) !== tz) {
      // The zone just changed (first visit, or after a flight): a page
      // drawn with the old one may show the wrong "today", so draw it
      // again, once. Only GET pages carry data-tz.
      var drawn = document.documentElement.dataset.tz;
      if (drawn !== undefined && drawn !== tz && /(?:^|; )tz=/.test(document.cookie)) {
        location.reload();
        return; // or this page would send what it was opened with too
      }
    }
  }
  var root = document.documentElement;
  root.classList.add("autosaves"); // app.css hides the data-save buttons
  // The screen's size and its safe areas, so Wrapped's cards can be laid
  // out to fill it (the "screen" cookie: wrapped_bg.go), again when the
  // phone turns.
  var told;
  var measure = function () {
    try {
      var cs = getComputedStyle(root);
      var screen = [innerWidth, innerHeight, parseFloat(cs.getPropertyValue("--safe-top")) || 0,
        parseFloat(cs.getPropertyValue("--safe-bottom")) || 0].map(Math.round).join("x");
      if (screen !== told) tell("screen", told = screen);
    } catch (e) {}
  };
  measure();
  window.addEventListener("resize", measure);
  // Line icons drawn here; the paths are icons.go's.
  var paths = { close: "M6 6l12 12M18 6 6 18", plus: "M12 5v14M5 12h14", back: "M15 5l-7 7 7 7", chevron: "M9 5l7 7-7 7" };
  // The scripts build what they add to a page from elements, never from
  // HTML text: the CSP requires Trusted Types (middleware.go), so the one
  // place HTML is parsed, a page the server sent (post, fetchPage), goes
  // through the policy below. el makes an element with those attributes
  // and children (elements or text); svg an SVG one with those attributes.
  var el = function (tag, attrs, kids) {
    var e = document.createElement(tag);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    if (kids) e.append.apply(e, kids);
    return e;
  };
  var svg = function (tag, attrs) {
    var e = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    return e;
  };
  // icon draws the path d, after the shape lead if there is one.
  var icon = function (d, lead) {
    var s = svg("svg", { "class": "icon", viewBox: "0 0 24 24", "aria-hidden": "true" });
    if (lead) s.appendChild(lead);
    s.appendChild(svg("path", { d: d }));
    return s;
  };
  // pages is the one Trusted Types policy the CSP allows ("butaca"): it
  // passes HTML through as it is, and is used only on pages fetched from
  // this app's own server; the one script URL it passes is the service
  // worker's. A page written in place (post) runs this script again in
  // the same window, which keeps the policy it made, and a second one by
  // that name would be refused. Without Trusted Types (an older browser)
  // it hands back strings.
  var pages = window.butacaPages;
  if (!pages) {
    var rules = {
      createHTML: function (s) { return s; },
      createScriptURL: function (s) {
        if (s !== "/sw.js") throw new TypeError("not a script of this app: " + s);
        return s;
      },
    };
    pages = window.trustedTypes ? trustedTypes.createPolicy("butaca", rules) : rules;
    Object.defineProperty(window, "butacaPages", { value: pages });
  }
  var each = function (list, f) {
    Array.prototype.slice.call(list).forEach(f);
  };
  var busy = function (b, on) {
    if (!b) return;
    b.classList.toggle("busy", on);
    if (on) b.setAttribute("aria-disabled", "true");
    else b.removeAttribute("aria-disabled");
  };
  // What the other scripts (add, people, image, reorder: loaded after
  // this one) share; enhancers also run on a sheet's content.
  var enhancers = [];
  var enhance = function (scope) {
    enhancers.forEach(function (f) { f(scope); });
  };
  window.butaca = { root: root, paths: paths, el: el, svg: svg, icon: icon, each: each, busy: busy, still: still, fetchPage: fetchPage, redraw: redraw, say: say, enhancers: enhancers };
  // What the last tap did floats above the tab bar for a few seconds,
  // longer while a finger or the focus is on it (its Undo), or for good if
  // it says so.
  var float = function (t) {
    var timer, over = false, focused = false;
    var later = function () {
      clearTimeout(timer);
      if (over || focused) return;
      timer = setTimeout(function () {
        t.classList.add("gone");
        setTimeout(function () { t.remove(); }, 300);
      }, 4500);
    };
    t.classList.add("float");
    if (t.dataset.toast === "stays") return;
    t.addEventListener("pointerenter", function () { over = true; later(); });
    t.addEventListener("pointerleave", function () { over = false; later(); });
    t.addEventListener("focusin", function () { focused = true; later(); });
    t.addEventListener("focusout", function () { focused = false; later(); });
    later();
  };
  each(document.querySelectorAll("[data-toast]"), float);
  // A field shown to copy (a URL, a token) gets a button that copies it.
  each(document.querySelectorAll("button[data-copy]"), function (b) {
    var field = document.getElementById(b.dataset.copy);
    if (!field || !navigator.clipboard) return;
    var label = b.getAttribute("aria-label"), timer;
    b.hidden = false;
    b.addEventListener("click", function () {
      navigator.clipboard.writeText(field.value).then(function () {
        b.classList.add("copied");
        b.setAttribute("aria-label", b.dataset.copied);
        clearTimeout(timer);
        timer = setTimeout(function () {
          b.classList.remove("copied");
          b.setAttribute("aria-label", label);
        }, 2000);
      }, function () {
        field.focus();
        field.select();
        say(b.dataset.copyFailed);
      });
    });
  });
  // A form that needs one of some fields (data-needs="a b") says so on
  // the first of them instead of being sent. People chips only reach the
  // form's data, so that's what is checked.
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    if (!form.dataset.needs) return;
    var names = form.dataset.needs.split(" ");
    var data = new FormData(form);
    if (names.some(function (n) { return String(data.get(n) || "").trim(); })) return;
    ev.preventDefault();
    var first = form.elements[names[0]];
    var clear = function () {
      first.setCustomValidity("");
      form.removeEventListener("input", clear);
      form.removeEventListener("click", clear, true);
    };
    first.setCustomValidity(form.dataset.needsMsg);
    first.reportValidity();
    form.addEventListener("input", clear);
    form.addEventListener("click", clear, true);
  }, true);
  // A form that loads a page shows it's working at once (its button
  // spins, a bar runs along the top), and a second tap doesn't send it
  // again. One with data-swap="id…" is a search that only redraws those
  // regions of the page.
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    if (ev.defaultPrevented) return;
    var searches = form.dataset.swap && (form.method === "get" || (ev.submitter && ev.submitter.formMethod === "get")) && window.fetch;
    if (form.dataset.sent && (searches || form.dataset.sent !== "search")) {
      ev.preventDefault();
      return;
    }
    form.dataset.sent = searches ? "search" : "1"; // swap clears only its own
    busy(ev.submitter, true);
    if (searches) {
      ev.preventDefault();
      swap(form, ev.submitter, form.dataset.swap.split(" "), true);
      return;
    }
    root.classList.add("loading");
    if (form.method === "post" && form.dataset.native !== undefined) {
      // It leaves the app having changed something (a consent page is
      // answered): the copy of this page the browser keeps for Back is
      // out of date, so pageshow draws it again.
      try {
        sessionStorage.setItem("changed", String(Date.now()));
      } catch (e) {}
    } else if (form.method === "post" && window.fetch) {
      ev.preventDefault();
      post(form, ev.submitter);
    }
  });
  // A page that is one form (data-task="page") is only a step on the way:
  // once it's saved or cancelled, going back skips it.
  var task = !!document.querySelector('main form[data-task="page"]');
  var nav = window.navigation;
  if (nav && nav.currentEntry && nav.updateCurrentEntry) {
    nav.updateCurrentEntry({ state: { task: task } });
  }
  // Its heading's back link leaves it as Cancel does.
  if (task) each(document.querySelectorAll(".heading a.back"), function (a) {
    a.dataset.leave = "";
  });
  // Cancel goes back to where the form was opened from; so does an item's
  // link back to its list, when that's the page just before.
  document.addEventListener("click", function (ev) {
    var a = ev.target.closest && ev.target.closest("a[data-leave], a[data-back]");
    if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
    if (a.dataset.leave !== undefined && window.butaca.drops) {
      ev.preventDefault();
      root.classList.add("loading");
      afterDrops(function () {
        if (!back(new URL(a.href))) location.replace(a.href);
      });
      return;
    }
    if (back(new URL(a.href))) {
      ev.preventDefault();
    } else if (a.dataset.leave !== undefined) {
      ev.preventDefault();
      location.replace(a.href);
    }
  });
  if (window.MutationObserver && window.performance && performance.setResourceTimingBufferSize && !still()) {
    performance.setResourceTimingBufferSize(1000);
    each(document.querySelectorAll("img"), fadeIn);
    new MutationObserver(function (changes) {
      changes.forEach(function (c) {
        each(c.addedNodes, function (n) {
          if (n.nodeType !== 1) return;
          if (n.tagName === "IMG") fadeIn(n);
          each(n.querySelectorAll("img"), fadeIn);
        });
      });
    }).observe(document.body, { childList: true, subtree: true });
  }
  // Back to a page the browser kept as it was left: nothing is loading,
  // and if something was saved since, it's drawn again.
  var drawn = Date.now();
  window.butaca.drew = function () { drawn = Date.now(); }; // it shows what was just saved
  window.addEventListener("pageshow", function (ev) {
    if (!ev.persisted) return;
    if (changedSince(drawn)) {
      location.reload();
      return;
    }
    root.classList.remove("loading");
    each(document.querySelectorAll("form[data-sent]"), function (f) {
      delete f.dataset.sent;
    });
    each(document.querySelectorAll(".busy"), function (b) {
      busy(b, false);
    });
  });
  poll();
  // A setting still being saved as its page was left may get there after
  // this one was drawn: it's read again for a while, and one with no
  // regions of its own is loaded again once it's in.
  var arriving = 0;
  try {
    arriving = Number(sessionStorage.getItem("left")) + 30000;
  } catch (e) {}
  var arrive = function (f) {
    var drawn = savedOf(f);
    setTimeout(function () {
      asKept(f).then(function () {
        var now = filled(f);
        if (f.dataset.sent || now !== drawn && now !== f.saved) return; // changed since
        if (f.saved !== drawn) location.reload();
        else if (Date.now() < arriving) arrive(f);
      });
    }, 1000);
  };
  if (Date.now() < arriving) each(document.querySelectorAll("form[method=post][data-autosave]"), function (f) {
    if (f.dataset.autosave) poll(f.dataset.autosave.split(" "));
    else arrive(f);
  });
  // A save goes on after its page is left (post); a change that waited for
  // it goes then.
  window.addEventListener("pagehide", function () {
    each(document.querySelectorAll("form[method=post][data-autosave][data-sent]"), function (f) {
      if (f.again && f.checkValidity()) send(f, new FormData(f)).catch(function () {});
      else if (typeof f.sending !== "string") return; // saved
      try {
        sessionStorage.setItem("changed", String(Date.now()));
        sessionStorage.setItem("left", String(Date.now()));
      } catch (e) {}
    });
  });
  window.addEventListener("pointermove", function mouse(ev) {
    if (ev.pointerType !== "mouse") return;
    root.classList.add("mouse");
    window.removeEventListener("pointermove", mouse);
  }, { passive: true });
  strips(document);
  window.addEventListener("resize", function () {
    each(document.querySelectorAll(".strip-wrap"), function (wrap) {
      wrap.ends();
    });
  });
  // Fields that only fit some types (data-types) hide, and stop being
  // sent, while the form's picked types don't include any of them; the
  // library's filter for what has no score turns its score range off.
  Array.prototype.forEach.call(document.querySelectorAll("form"), function (form) {
    var typed = form.querySelectorAll("[data-types]");
    var unscored = form.querySelector("select[name=unscored]");
    if (!typed.length && !unscored) return;
    var sync = function () {
      var picked = Array.prototype.filter.call(form.querySelectorAll("input[name=type]"), function (i) {
        return i.checked;
      }).map(function (i) {
        return i.value;
      });
      Array.prototype.forEach.call(typed, function (el) {
        var fits = !picked.length || el.dataset.types.split(" ").some(function (t) {
          return picked.indexOf(t) >= 0;
        });
        el.hidden = !fits;
        Array.prototype.forEach.call(el.querySelectorAll("input, select"), function (i) {
          i.disabled = !fits;
        });
      });
      if (unscored) {
        Array.prototype.forEach.call(form.querySelectorAll("input[name=score_min], input[name=score_max]"), function (i) {
          i.disabled = unscored.value !== "";
        });
      }
    };
    form.addEventListener("change", sync);
    sync();
  });
  // A pass's date with Today on fills its greyed picker with today and
  // keeps it out of reach; what the picker shows is still what's sent.
  Array.prototype.forEach.call(document.querySelectorAll("input[role=switch][data-today]"), function (sw) {
    var picker = sw.closest("fieldset.date-field").querySelector("fieldset.date");
    var sync = function () {
      if (sw.checked) {
        var d = sw.dataset.today.split("-");
        Array.prototype.forEach.call(picker.querySelectorAll("input, select"), function (i, n) {
          i.value = String(Number(d[n]));
        });
      }
      picker.inert = sw.checked;
    };
    sw.addEventListener("change", sync);
    sync();
  });
  // A pass that is now marked done or given up ended today, unless it has
  // a date: its Today goes on, and off again if the status goes back. One
  // that had ended without a date is left so. A Today turned on by hand is
  // sent as "own", so a form sent back still knows it stays.
  each(document.querySelectorAll("fieldset[data-ends]"), function (statuses) {
    var form = statuses.closest("form"), sw = form.querySelector("input[name=finished_today]");
    var ends = function () {
      var picked = statuses.querySelector("input:checked");
      return !!picked && statuses.dataset.ends.split(" ").indexOf(picked.value) >= 0;
    };
    var parts = form.querySelectorAll("[name=finished_y], [name=finished_m], [name=finished_d]");
    var empty = function () {
      return Array.prototype.every.call(parts, function (i) { return !i.value; });
    };
    var ended = ends(), filled = ended && sw.checked && sw.value !== "own", undated = ended && empty();
    var mark = function (on) {
      filled = on;
      sw.value = on ? "1" : "own";
    };
    var set = function (on) {
      sw.checked = on;
      sw.dispatchEvent(new Event("change", { bubbles: true }));
      mark(on);
    };
    sw.addEventListener("change", function () { mark(false); });
    statuses.addEventListener("change", function () {
      var was = ended;
      ended = ends();
      if (ended && !was && !undated && empty()) {
        set(true);
      } else if (!ended && filled) {
        set(false);
        each(parts, function (i) { i.value = ""; });
      }
    });
  });
  // A sheet that was up as the page came is a step on the way: the page is
  // kept, and gone back to, without it. The focus starts in it, on none of
  // its buttons.
  each(document.querySelectorAll("details[data-shown-at]"), function (d) {
    var panel = d.querySelector(".panel");
    panel.tabIndex = -1;
    panel.focus();
    history.replaceState(history.state, "", d.dataset.shownAt);
  });
  document.addEventListener("change", function (ev) {
    var a = ev.target.form && ev.target.form.querySelector("a[data-takes]");
    if (!a) return;
    a.dataset.takes.split(" ").forEach(function (pair) {
      var names = pair.split("="), to = new URL(a.href);
      if (names[1] !== ev.target.name) return;
      to.searchParams.set(names[0], ev.target.value);
      a.href = to.href;
    });
  });
  ["input", "change"].forEach(function (type) {
    document.addEventListener(type, function (ev) {
      if (!ev.target.form) return;
      each(ev.target.form.querySelectorAll("[data-until]"), function (note) {
        if (note.dataset.until.split(" ").indexOf(ev.target.name) >= 0) note.remove();
      });
    });
  });
  // What was filled in on a form goes along to the whole one its link
  // (data-hands) opens: kept by this tab until its next page, as it can be
  // long and private for an address. What's as the form came (was, less
  // what a browser changes: plain in edit_form.go) isn't, as the page has
  // it as it is by now.
  var plain = function (s) { return (s || "").replace(/\r\n/g, "\n").trim(); };
  document.addEventListener("click", function (ev) {
    var a = ev.target.closest && ev.target.closest("a[data-hands]");
    if (!a || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
    var form = a.closest("form"), data = new FormData(form), fields = {};
    var was = JSON.parse((form.elements.was || {}).value || "{}");
    a.dataset.hands.split(" ").forEach(function (pair) {
      var names = pair.split("="), from = names[1] || names[0];
      if (!form.elements[from]) return;
      var value = data.get(from) || "";
      if (!was[from] || plain(value) !== plain(was[from][0])) fields[names[0]] = value;
    });
    try {
      sessionStorage.setItem("handed", JSON.stringify({ to: a.href, fields: fields }));
    } catch (e) {}
  }, true);
  // It's filled in before people.js reads the names. The offline page
  // shows at the same address, so there it waits for the retry.
  (function () {
    var form = document.querySelector('main form[data-task="page"]'), handed;
    try {
      handed = JSON.parse(sessionStorage.getItem("handed") || "null");
      if (!handed || handed.to === location.href && !form) return;
      sessionStorage.removeItem("handed");
    } catch (e) {
      return;
    }
    if (handed.to !== location.href) return;
    var now = new FormData(form);
    Object.keys(handed.fields).forEach(function (name) {
      var value = handed.fields[name], fields = form.querySelectorAll('[name="' + name + '"]:not([type=hidden])');
      if (!fields.length || (now.get(name) || "") === value) return;
      each(fields, function (f) {
        if (f.type === "radio") f.checked = f.value === value;
        else f.value = value;
      });
      fields[0].dispatchEvent(new Event("change", { bubbles: true }));
    });
  })();
  // A list's search runs as it's typed, redrawing the list under it.
  if (window.fetch) {
    var search = function (i, entered) {
      if (i.form) swap(i.form, null, i.dataset.live.split(" "), entered);
    };
    document.addEventListener("input", function (ev) {
      var i = ev.target;
      if (!i.dataset || !i.dataset.live || !i.form) return;
      clearTimeout(i.typing);
      i.typing = setTimeout(search, 300, i);
    });
    document.addEventListener("keydown", function (ev) {
      var i = ev.target;
      if (ev.key !== "Enter" || ev.isComposing || !i.dataset || !i.dataset.live || !i.form) return;
      ev.preventDefault();
      clearTimeout(i.typing);
      search(i, true);
    });
  }
  // A long list loads its next rows while two screens away from its end,
  // so scrolling never reaches it; reached anyway, its Show more is
  // working, or (with no observer) loads them when tapped.
  var nears = window.fetch && window.IntersectionObserver && function (scroller) {
    return new IntersectionObserver(function (seen) {
      seen.forEach(function (e) {
        if (e.isIntersecting) grow(e.target);
      });
    }, { root: scroller, rootMargin: "0px 0px 200% 0px" });
  };
  var nearing = nears && nears(null);
  watch(document);
  if (window.fetch) {
    document.addEventListener("click", function (ev) {
      var a = ev.target.closest && ev.target.closest("[data-grow]");
      if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
      ev.preventDefault();
      grow(a);
    });
  }
  // A form that picks several titles says how many on its button. One
  // ticked in two places (among those picked before, and in the rows that
  // came since) is one.
  document.addEventListener("change", function (ev) {
    var i = ev.target, b = i.form && i.form.querySelector("button[data-tally]");
    if (!b || i.type !== "checkbox") return;
    each(i.form.querySelectorAll("input[type=checkbox]"), function (o) {
      if (o.name === i.name && o.value === i.value) o.checked = i.checked;
    });
    tally(b);
  });
  var tallies = function (scope) {
    each(scope.querySelectorAll("button[data-tally]"), tally);
  };
  enhancers.push(tallies);
  tallies(document);
  // A filter sheet's button counts what it would show, as the filters
  // change (data-count is the page that counts).
  Array.prototype.forEach.call(document.querySelectorAll("button[data-count]"), function (b) {
    var form = b.form, timer, seq = 0;
    if (!form || !window.fetch) return;
    var panel = b.closest(".panel");
    var recount = function (ev) {
      if (panel && !panel.contains(ev.target) && !ev.target.dataset.live) return;
      clearTimeout(timer);
      // A field that doesn't hold what it should says so; it's not counted.
      var bad = Array.prototype.some.call(form.querySelectorAll("input:enabled"), function (i) {
        return !i.validity.valid;
      });
      if (bad) return;
      timer = setTimeout(function () {
        var q = new URLSearchParams(new FormData(form));
        q.set("count", "1");
        var mine = ++seq;
        fetch(b.dataset.count + "?" + q.toString(), { credentials: "same-origin" }).then(function (r) {
          return r.ok ? r.text() : null;
        }).then(function (text) {
          if (text && mine === seq) b.textContent = text;
        }).catch(function () {});
      }, 250);
    };
    // Typed fields (years, scores) count as they're typed, not on leaving.
    form.addEventListener("change", recount);
    form.addEventListener("input", recount);
  });
  // Settings save as they change; their Save buttons are for pages
  // without JavaScript. A field that doesn't pass its own check (a
  // SteamID's pattern) says so instead of being sent. Enter in a field
  // submits the form too, right after its change event: send once. A
  // change while a save is under way is sent when it ends (post); a
  // search's replaces the one before.
  document.addEventListener("change", function (ev) {
    var form = ev.target.form;
    if (!form || form.dataset.autosave === undefined) return;
    var set = filled(form);
    var waits = function () {
      if (form.dataset.sent) form.again = set !== form.sending;
      return form.dataset.sent;
    };
    if (form.method === "get") delete form.dataset.sent;
    waits(); // at once, as the page may be left next
    setTimeout(function () {
      if (!waits() && form.reportValidity()) form.requestSubmit();
    }, 0);
  });
  // What was typed in one stays after a save that failed: leaving the
  // field again sends it again.
  document.addEventListener("focusout", function (ev) {
    var form = ev.target.form;
    if (!form || !form.unsent || form.dataset.sent || filled(form) === form.saved || !form.checkValidity()) return;
    form.requestSubmit();
  });
  document.addEventListener("paste", function (ev) {
    var field = ev.target;
    if (!field.matches || !field.matches("[data-paste-send]")) return;
    setTimeout(function () {
      if (field.value.trim() && !field.form.dataset.sent) field.form.requestSubmit();
    }, 0);
  });
  each(document.querySelectorAll("[data-bookmark]"), function (box) {
    var link = box.querySelector("a"), key = box.dataset.bookmark;
    var here = location.origin + location.pathname;
    var field = document.querySelector("textarea[name=input]");
    link.href = "javascript:" + encodeURIComponent("(" + bringGames + ")(" +
      [here + "#games=" + key + ".", box.dataset.signedOut, box.dataset.unread].map(function (s) { return JSON.stringify(s); }).join(",") + ")");
    link.removeAttribute("target");
    box.hidden = false;
    // Here the address can't run: a tap copies it.
    link.addEventListener("click", function (ev) {
      ev.preventDefault();
      var failed = function () { say(box.dataset.copyFailed); };
      if (!navigator.clipboard) failed();
      else navigator.clipboard.writeText(link.href).then(function () { say(box.dataset.copied); }, failed);
    });
    var brought = location.hash.match(/^#games=([a-z2-7]*)\.(.+)$/);
    if (!brought || !field) return;
    history.replaceState(history.state, "", here);
    try {
      field.value = decodeURIComponent(brought[2]);
    } catch (e) { // cut short on the way
      say(box.dataset.unread);
      field.closest("details").open = true;
      return;
    }
    // Any site can link here with a list of its own: without the key, the
    // user looks at it first.
    if (brought[1] === key) field.form.requestSubmit();
    else field.closest("details").open = true;
  });
  // A folded section (<details>: a description's More and Less, Add's
  // by-hand form, filters…) slides open and shut instead of jumping. The
  // menu drops down over the page, so CSS fades it in instead.
  if (Element.prototype.animate) {
    document.addEventListener("click", function (ev) {
      var s = ev.target.closest && ev.target.closest("summary");
      var d = s && s.parentElement;
      if (ev.defaultPrevented || !d || d.tagName !== "DETAILS" || d.classList.contains("menu") ||
        s !== d.querySelector(":scope > summary") || still()) return;
      ev.preventDefault();
      fold(d, !(d.dataset.folding ? d.dataset.folding === "open" : d.open));
    });
  }
  // An item's page links back to the last page this tab showed that
  // isn't the item's own (its edits, passes, plays…), so working through
  // a list stays one tap per item, however many steps each one takes.
  try {
    var link = document.querySelector("a[data-back]");
    if (link) {
      var from = JSON.parse(sessionStorage.getItem("back") || "null");
      // A page that is a list too (a person's) is what its items link
      // back to, so coming back from one finds itself, or its own edit
      // form: it keeps the back link it first had.
      if (link.dataset.back === "also") {
        var key = "back " + location.pathname, path = from && from.url.split(/[?#]/)[0];
        if (path === location.pathname || (path && path.indexOf(location.pathname + "/") === 0)) {
          from = JSON.parse(sessionStorage.getItem(key) || "null");
        } else if (from) {
          sessionStorage.setItem(key, JSON.stringify(from));
        }
      }
      // Only a path on this site: "//host" would leave it.
      if (from && /^\/(?![\/\\])/.test(from.url)) {
        link.href = from.url;
        link.querySelector("span").textContent = from.label;
        link.parentNode.hidden = false;
      }
    }
  } catch (e) {}
  remember();
  // A pass's + chip opens into its field, ready to type in.
  document.addEventListener("click", function (ev) {
    var s = ev.target.closest && ev.target.closest("details.extra > summary");
    if (!s || s.parentNode.open) return;
    s.parentNode.addEventListener("toggle", function () {
      var i = s.parentNode.querySelector("input");
      if (i) i.focus();
    }, { once: true });
  }, true);
  // A dropdown of radio buttons (data-pick) shows the one picked, and
  // shuts on a tap; the arrow keys go through them with it open.
  document.addEventListener("change", function (ev) {
    var pick = ev.target.closest("details[data-pick]");
    if (pick) pick.querySelector("summary > span").replaceChildren(ev.target.nextElementSibling.cloneNode(true));
  });
  document.addEventListener("click", function (ev) {
    var pick = ev.detail && ev.target.type === "radio" && ev.target.closest("details[data-pick]");
    if (!pick) return;
    if (pick.fold) pick.fold.cancel(); // still opening, it would open again
    pick.open = false;
    pick.querySelector("summary").focus();
  });
  document.addEventListener("change", function (ev) {
    var row = ev.target.closest && ev.target.closest("[data-player]");
    if (!row) return;
    var there = row.querySelector(".who input"), won = row.querySelector(".won input");
    if (ev.target === won && won.checked) there.checked = true;
    if (ev.target === there && !there.checked) won.checked = false;
  });
  // A link marked data-sheet opens its page's form as a sheet over this
  // one, so a quick task (done and a score) comes back to where it began.
  // The form posts as it would on its own page.
  if (window.fetch) {
    document.addEventListener("click", function (ev) {
      var a = ev.target.closest && ev.target.closest("a[data-sheet]");
      if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
      ev.preventDefault();
      if (opening) return;
      // In a menu, which closes for it, the focus comes back to its button.
      var menu = a.closest("details.menu"), from = a;
      if (menu) {
        menu.open = false;
        from = menu.querySelector("summary");
      }
      sheet(a.href, function () { from.focus(); });
    });
  }
  document.addEventListener("click", function (ev) {
    var a = ev.target.closest && ev.target.closest("a[data-retry]");
    if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
    ev.preventDefault();
    location.reload();
  });
  // Poster tiles: the first tap on a cover reveals its title and done
  // button, the second opens it; a tap anywhere else hides it again.
  document.addEventListener("click", function (ev) {
    var open = document.querySelector(".tile[data-open]");
    var art = ev.target.closest && ev.target.closest("[data-reveal] .tile > .art");
    var tile = art && art.parentNode;
    if (open && open !== tile && !(ev.target.closest && ev.target.closest(".tile[data-open]"))) {
      delete open.dataset.open;
    }
    if (!tile || tile.dataset.open !== undefined || ev.defaultPrevented) return;
    if (window.matchMedia && matchMedia("(hover: hover)").matches) return;
    ev.preventDefault();
    tile.dataset.open = "";
  });
  // Escape shuts an open menu or sheet and gives focus back to its button
  // (Wrapped's own keys shut the one on a story).
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    each(document.querySelectorAll("details.menu[open], .sheet-menu[open]:not(.story-share)"), function (d) {
      if (d.fold) d.fold.cancel(); // still opening, it would open again
      d.open = false;
      d.querySelector("summary").focus();
    });
  });
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register(pages.createScriptURL("/sw.js"), { updateViaCache: "none" });
  }

  // sheet fetches a page and shows its main content in a bottom sheet: a
  // scrim behind, focus kept inside, closed by its button, the scrim or
  // Escape, and then closed is called. With task, the page under it is
  // done with once the sheet's form is saved (post) or a link in it is
  // followed. Failing that, it goes to the page. What it returns resolves
  // once either is done.
  var opening = false;
  function sheet(url, closed, task) {
    opening = true;
    root.classList.add("loading");
    return fetchPage(url, 0, task).then(function (doc) {
      root.classList.remove("loading");
      var main = doc.querySelector("main");
      if (!main) throw new Error("no main");
      var scrim = document.createElement("div");
      scrim.className = "scrim";
      var box = document.createElement("section");
      box.className = "sheet";
      box.setAttribute("role", "dialog");
      box.setAttribute("aria-modal", "true");
      if (task) {
        box.dataset.task = "";
        box.addEventListener("click", function (ev) {
          var a = ev.target.closest("a[href]");
          if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
          ev.preventDefault();
          location.replace(a.href);
        });
      }
      var head = main.querySelector("h1");
      if (head && head.id) box.setAttribute("aria-labelledby", head.id);
      var grab = document.createElement("span");
      grab.className = "grab";
      var close = document.createElement("button");
      close.type = "button";
      close.className = "close";
      close.dataset.hook = "close";
      close.setAttribute("aria-label", document.body.dataset.close || "Close");
      close.appendChild(icon(paths.close));
      var body = document.createElement("div");
      body.className = "sheet-body";
      each(main.childNodes, function (n) {
        body.appendChild(document.adoptNode(n));
      });
      box.appendChild(grab);
      box.appendChild(close);
      box.appendChild(body);
      document.body.appendChild(scrim);
      var saidUnder = said;
      if (body.querySelector("[data-live], [data-swap]")) sayIn(box); // the page under it isn't read
      document.body.appendChild(box);
      root.classList.add("sheeted");
      enhance(body);
      strips(body);
      watch(body);
      var shut = function () {
        document.removeEventListener("keydown", keys, true);
        root.classList.remove("sheeted");
        scrim.remove();
        box.remove();
        said = saidUnder;
        closed();
      };
      var keys = function (ev) {
        if (ev.key === "Escape") {
          ev.stopPropagation();
          shut();
        } else if (ev.key === "Tab") {
          var f = Array.prototype.filter.call(box.querySelectorAll("a[href], button:not([disabled]), input:not([type=hidden]):not([disabled]), select, textarea"), function (e) {
            return e.tabIndex >= 0 && e.getClientRects().length;
          });
          var first = f[0], last = f[f.length - 1];
          if (!box.contains(document.activeElement)) { // redrawn from under it
            ev.preventDefault();
            first.focus();
          } else if (ev.shiftKey && document.activeElement === first) {
            ev.preventDefault();
            last.focus();
          } else if (!ev.shiftKey && document.activeElement === last) {
            ev.preventDefault();
            first.focus();
          }
        }
      };
      document.addEventListener("keydown", keys, true);
      scrim.addEventListener("click", shut);
      close.addEventListener("click", shut);
      var focus = box.querySelector("[autofocus]") || close;
      focus.focus();
    }).catch(function (err) {
      if (err.message !== "moved") location[task ? "replace" : "assign"](url);
    }).then(function () { opening = false; });
  }

  // post sends a form and goes where the server says, as posting it would,
  // except that the browser's history doesn't grow: a page that posts to
  // itself is drawn again where it was, and one whose form is done with
  // (data-task) gives way to the page it led to. Any other answer (a
  // field to fix, something gone) is a page, shown in place, but for a
  // server's error, which says why if it can, or an answer that isn't a
  // page: the form stays, as it holds the only copy of what was typed.
  // Settings (data-autosave) are sent even if the page is left meanwhile,
  // and once saved redraw only their regions, if they name them.
  // A button marked data-sheet leads to a form that opens as a sheet here
  // (unless what it sent was saved before, and leads where that did);
  // closed, the page is drawn again, as what was sent has changed it, or
  // the title's shows if the page was done with.
  function post(form, button) {
    var auto = form.dataset.autosave;
    var task = (form.closest(".sheet") || form).dataset.task !== undefined;
    var data = new FormData(form);
    if (button && button.name) data.append(button.name, button.value);
    // A picked image goes as the copy read when it was picked (imageField).
    each(form.querySelectorAll("[data-image-field]"), function (f) {
      if (f.picked) data.set("image", f.picked, f.picked.name);
    });
    var values = form.sending = filled(form);
    var before = auto === undefined ? undefined : savedOf(form);
    var ready = function () {
      delete form.dataset.sent;
      busy(button, false);
      root.classList.remove("loading");
    };
    // again sends a setting that was changed again while it was being saved
    // (its change event left it to this), or is back as it was after a save
    // that failed, which may still arrive (unsure). Text still being typed
    // waits for its change event.
    form.again = false;
    var again = function (unsure) {
      if (!form.again || filled(form) === values) return false;
      ready();
      if ((unsure || filled(form) !== form.saved) && form.reportValidity()) form.requestSubmit();
      return true;
    };
    var stay = function () {
      ready();
      unsent(form, false);
      poll(auto.split(" "));
    };
    afterDrops(function () {
      return send(form, data);
    }).then(function (r) {
      try {
        sessionStorage.setItem("changed", String(Date.now()));
      } catch (e) {}
      var to = r.headers.get("Butaca-Go");
      if (!to && (r.status >= 500 || !/^text\/html/.test(r.headers.get("Content-Type")))) throw r;
      if (to && auto !== undefined) {
        form.saved = values;
        form.sending = null;
      }
      if (to && auto && samePage(new URL(to, location.href), location)) {
        stay();
        again();
        return;
      }
      if (auto !== undefined && again()) return;
      if (to && button && button.dataset.sheet !== undefined && /\/finish(\?|$)/.test(to)) {
        return sheet(new URL(to, location.href).href, function () {
          if (task) location.replace(to.replace(/\/finish(\?.*)?$/, ""));
          else location.reload();
        }, task).then(function () {
          ready();
          var menu = form.closest(".sheet-menu, .row-menu");
          if (menu) menu.open = false;
        });
      }
      if (to) {
        afterDrops(function () {
          go(new URL(to, location.href), task, form.dataset.gone);
        });
        return;
      }
      if (auto !== undefined && filled(form) !== values) { // other text is being typed there
        ready();
        return failed(r);
      }
      return r.text().then(function (page) {
        stop(); // its own script takes over
        document.open();
        document.write(pages.createHTML(page));
        document.close();
      });
    }).catch(function (err) {
      if (auto === undefined) {
        ready();
        if (form.missed) form.missed();
        if (window.butaca.unskip) window.butaca.unskip();
        return failed(err, document.body.dataset.offline);
      }
      return asKept(form).then(function (asked) {
        if (again(true)) return;
        if (form.saved === values || before !== null && form.saved !== before && became(values, form.saved)) { // only the answer was lost
          if (filled(form) === values) put(form, form.saved, true);
          if (auto) return stay();
          if (asked) return location.reload();
        }
        ready();
        unsent(form, values);
        put(form, form.saved);
        if (!asked && auto) poll(auto.split(" ")); // until it answers
        return failed(err, document.body.dataset.offlineSetting);
      });
    });
  }

  function send(form, data) {
    return fetch(form.getAttribute("action"), {
      keepalive: form.dataset.autosave !== undefined, method: "POST", body: form.enctype === "multipart/form-data" ? data : new URLSearchParams(data), credentials: "same-origin", headers: { "Butaca-Go": "1" },
    });
  }

  // afterDrops does f once the rows dropped beside a form are saved
  // (reorder.js's drops), those dropped meanwhile too, so the page it leads
  // to has them in order; or after a few seconds, if they're not.
  function afterDrops(f) {
    if (!window.butaca.drops) return f();
    var late = new Promise(function (done) {
      setTimeout(function () { done(true); }, 5000);
    });
    var wait = function (last) {
      var drops = window.butaca.drops;
      if (!drops || drops === last) return f();
      return Promise.race([drops, late]).then(function (over) {
        if (over !== true) return wait(drops);
        window.butaca.skipDrop(); // given up on, by what comes next too
        return f();
      });
    };
    return wait();
  }

  // ticked is the titles ticked in a form whose button counts them
  // (data-tally), by value; none in any other.
  function ticked(form) {
    var out = {};
    if (form && form.querySelector("button[data-tally]")) {
      each(form.querySelectorAll("input[type=checkbox]:checked"), function (i) {
        out[i.value] = true;
      });
    }
    return out;
  }

  function tally(b) {
    var n = Object.keys(ticked(b.form)).length;
    b.textContent = n ? (n === 1 ? b.dataset.tallyOne : b.dataset.tallyOther.replace("%d", n)) : b.dataset.tally;
    b.disabled = !n;
  }

  // filled is what a form would send, to tell whether it changed.
  function filled(form) {
    return new URLSearchParams(new FormData(form)).toString();
  }

  // The bookmark: it runs on Battle.net's own site, alone, so it uses
  // nothing of this script's. CD keys stay there. Tapped on any other site
  // it only goes to Battle.net, and calls nothing: that site could have put
  // its own alert there, and read Butaca's address and the key through it.
  function bringGames(to, signedOut, unread) {
    "use strict";
    if (location.host !== "account.battle.net") {
      location.href = "https://account.battle.net/";
      return;
    }
    function list(path, name, fields) {
      return fetch("/api/" + path).then(function (r) {
        if (r.status === 401) throw signedOut;
        if (!r.ok) throw unread;
        return r.json();
      }).then(function (page) {
        return page[name].map(function (game) {
          var kept = {};
          fields.forEach(function (f) {
            // No classic game was seen, to know whether each has an icon.
            if (!(f in game) && f !== "regionalGameFranchiseIconFilename") throw unread;
            kept[f] = game[f];
          });
          return kept;
        });
      });
    }
    Promise.all([
      list("games-and-subs", "gameAccounts", ["titleId", "localizedGameName", "gameAccountStatus", "gameAccountRegion", "lastPlayedDateMillis"]),
      list("classic-games", "classicGames", ["localizedGameName", "regionalGameFranchiseIconFilename"])
    ]).then(function (lists) {
      location.href = to + encodeURIComponent(JSON.stringify({ gameAccounts: lists[0], classicGames: lists[1] }));
    }).catch(function (e) {
      alert(e === signedOut ? signedOut : unread);
    });
  }

  // say floats a message of something that went wrong, over the sheet if
  // one is open, in place of the one before.
  var warned;
  function say(text) {
    if (warned) warned.remove();
    var t = warned = el("div", { "class": "toast", "data-hook": "toast", role: "alert" }, [text]);
    (document.querySelector(".sheet") || document.querySelector("main")).prepend(t);
    float(t);
  }

  function go(to, task, gone) {
    if (task && back(to, gone)) return;
    if (!samePage(to, location)) {
      location[task ? "replace" : "assign"](to.href);
    } else if (task && !to.hash) {
      location.replace(to.href);
    } else {
      if (to.hash) history.replaceState(history.state, "", to.href);
      location.reload();
    }
  }

  function samePage(a, b) {
    return a.origin === b.origin && a.pathname === b.pathname && a.search === b.search;
  }

  function clearError() {
    each(document.querySelectorAll("main > .error[role=alert]"), function (e) { e.remove(); });
  }

  // failed says why a form wasn't saved: what the server's error page says,
  // or that there was no answer. What the page said of an earlier try goes.
  function failed(err, offline) {
    clearError();
    if (!(err instanceof Response)) return say(offline);
    return err.text().then(function (page) {
      var why = parsePage(page).querySelector("main > .error[role=alert]");
      say(why ? why.textContent : document.body.dataset.failed);
    }).catch(function () {
      say(document.body.dataset.failed);
    });
  }

  // A form that saves by itself knows what the server has of it (savedOf,
  // as filled gives it: at first what it was drawn with, or null if that
  // was refused, on the page that says so), so that it never shows
  // something else as saved. asKept asks the server, and says whether it
  // answered: a save whose answer was lost may have arrived.
  function savedOf(form) {
    if (form.saved === undefined && form.querySelector("label.invalid")) form.saved = null;
    if (form.saved === undefined) {
      var drawn = form.cloneNode(true);
      drawn.reset();
      form.saved = filled(drawn);
    }
    return form.saved;
  }

  function asKept(form) {
    return fetchPage(location.href, 10000).then(function (doc) {
      var there = twin(form, doc);
      if (there) form.saved = filled(there);
      return true;
    }).catch(function () { return false; });
  }

  function twin(form, doc) {
    return Array.prototype.filter.call(doc.querySelectorAll("form[data-autosave]"), function (f) {
      return f.getAttribute("action") === form.getAttribute("action");
    })[0];
  }

  // put sets a form's boxes and choices to values (filled's), and with
  // typed its text fields too.
  function put(form, values, typed) {
    if (values === null) return; // it isn't known
    var q = new URLSearchParams(values);
    each(form.querySelectorAll("input"), function (i) {
      if (i.type === "checkbox" || i.type === "radio") i.checked = q.getAll(i.name).indexOf(i.value) >= 0;
      else if (typed) i.value = q.get(i.name) || "";
    });
  }

  // became says whether what the server has (there) can be what was sent:
  // that, or the ID in a profile's link.
  function became(sent, there) {
    var q = new URLSearchParams(sent);
    return sent === there || Array.from(new URLSearchParams(there)).every(function (f) {
      return f[1] && (q.get(f[0]) || "").indexOf(f[1]) >= 0;
    });
  }

  // unsent marks the text fields of a form that wasn't saved, whose text
  // stays there, with what it had sent; or, with false, no longer, nor what
  // the page said of it.
  function unsent(form, sent) {
    if (!sent && form.querySelector("label.invalid")) clearError();
    form.unsent = sent;
    each(form.querySelectorAll("label > input:not([type=checkbox]):not([type=radio])"), function (i) {
      i.parentNode.classList.toggle("invalid", !!sent);
    });
  }

  function changedSince(when) {
    try {
      return Number(sessionStorage.getItem("changed")) > when;
    } catch (e) {
      return false;
    }
  }

  // back goes back to a page, if it's the one before this, not counting
  // forms on the way. With gone, the page of something just deleted, it
  // goes back past that too, to whatever came before. It reports whether
  // it did.
  function back(to, gone) {
    if (!nav || !nav.currentEntry || !nav.traverseTo) return false;
    var all = nav.entries();
    for (var i = nav.currentEntry.index - 1, past = false; i >= 0; i--) {
      var e = all[i], url = e.url && new URL(e.url), state = e.getState();
      if (!url) return false;
      var dead = gone && (url.pathname === gone || url.pathname.indexOf(gone + "/") === 0);
      if (dead) past = true;
      if (dead || !(past || samePage(url, to))) {
        if (dead || (state && state.task)) continue;
        return false;
      }
      var moved = nav.traverseTo(e.key);
      moved.committed.catch(function () {});
      moved.finished.catch(function () {});
      return true;
    }
    return false;
  }

  // fadeIn shows a picture that has to be downloaded with a short fade;
  // one the browser has kept just appears.
  function fadeIn(img) {
    if (img.complete || img.classList.contains("coming")) return;
    img.classList.add("coming");
    var show = function () {
      img.classList.remove("coming");
      var t = performance.getEntriesByName(img.currentSrc).pop();
      if (t && t.transferSize > 0) img.classList.add("came");
    };
    img.addEventListener("load", show, { once: true });
    img.addEventListener("error", show, { once: true });
  }

  // remember keeps this page as the one its items link back to, as its
  // address is now (a search typed, a list grown, a fragment a script
  // moved, as Wrapped's card: so again as the page is left).
  addEventListener("pagehide", remember);
  addEventListener("pageshow", function (ev) {
    if (ev.persisted) remember();
  });
  function remember() {
    try {
      if (document.querySelector("a[data-back]:not([data-back=also])") || /^\/(entries|passes|plays|recommendations|activity|backlog)\//.test(location.pathname)) return;
      var h1 = document.querySelector("h1");
      sessionStorage.setItem("back", JSON.stringify({
        url: location.pathname + location.search + location.hash,
        label: (h1 ? h1.textContent : document.title).trim(),
      }));
    } catch (e) {}
  }

  // watch starts loading the rows after each Show more in scope as it nears.
  // A strip that scrolls sideways shows its current tab: centre it. With a
  // mouse, which can't swipe, it gets an arrow at each end it can scroll to
  // (CSS shows them only for a mouse: one the device reports, or one seen
  // moving). They're for the pointer alone: a keyboard tabs through the
  // chips. A region redrawn with a strip in it sets its strip up again.
  function strips(scope) {
    each(scope.querySelectorAll("nav.strip [aria-current]"), function (a) {
      var strip = a.parentNode, r = a.getBoundingClientRect(), n = strip.getBoundingClientRect();
      strip.scrollLeft += r.left - n.left - (n.width - r.width) / 2;
    });
    each(scope.querySelectorAll("nav.strip, .chips.type-strip, .chips.ticked-strip"), function (strip) {
      var wrap = document.createElement("div");
      wrap.className = "strip-wrap";
      wrap.dataset.hook = "strip";
      strip.parentNode.insertBefore(wrap, strip);
      wrap.appendChild(strip);
      var arrow = function (dir) {
        var b = document.createElement("button");
        b.type = "button";
        b.className = "strip-arrow " + dir;
        b.dataset.hook = "strip-" + dir;
        b.tabIndex = -1;
        b.setAttribute("aria-hidden", "true");
        b.appendChild(icon(dir === "prev" ? paths.back : paths.chevron));
        b.addEventListener("click", function () {
          strip.scrollBy({ left: (dir === "prev" ? -1 : 1) * strip.clientWidth * 0.7, behavior: still() ? "auto" : "smooth" });
        });
        wrap.appendChild(b);
      };
      arrow("prev");
      arrow("next");
      var ends = function () {
        wrap.classList.toggle("can-prev", strip.scrollLeft > 2);
        wrap.classList.toggle("can-next", strip.scrollLeft + strip.clientWidth < strip.scrollWidth - 2);
      };
      wrap.ends = ends;
      strip.addEventListener("scroll", ends, { passive: true });
      ends();
    });
  }

  function watch(scope) {
    if (!nearing) return;
    each(scope.querySelectorAll("[data-grow]"), function (a) {
      var list = a.closest(".sheet") && a.closest("[id]"); // a sheet's list scrolls on its own
      a.nearing = list ? nears(list) : nearing;
      a.nearing.observe(a);
    });
  }

  // grow fetches the rows of a long list after the ones it shows and adds
  // them to it; the address follows, so Back and a reload show as many.
  // Forms sent from the list (their hidden n) come back to as many too.
  // Failing, it says so by its link, which tries again when tapped. In a
  // form that saves what's ticked, the link is a button sending that along.
  function grow(a) {
    if (a.growing) return;
    a.growing = true;
    if (a.nearing) a.nearing.unobserve(a);
    var foot = a.parentNode, box = a.closest("[id]");
    var failed = foot.querySelector(".grow-failed");
    if (failed) failed.remove();
    busy(a, true);
    var more = a.form ? searched(a.form, a) : a.href, url = new URL(more);
    url.searchParams.set("from", a.dataset.grow);
    fetchPage(url.href).then(function (doc) {
      if (box && !box.isConnected) return; // searched again, or its sheet shut
      var there = box && doc.getElementById(box.id);
      if (!there) throw new Error("no list");
      // Ticked or not as it is by now, not as it was asked for.
      var now = ticked(a.form);
      if (a.form) each(there.querySelectorAll("input[type=checkbox]"), function (i) {
        i.checked = !!now[i.value];
      });
      join(box, there, foot);
      if (box.closest(".sheet")) {
        watch(box);
        return;
      }
      history.replaceState(history.state, "", more);
      remember();
      var n = new URL(more).searchParams.get("n");
      each(document.querySelectorAll("form input[type=hidden][name=n]"), function (i) {
        i.value = n;
      });
      watch(box);
    }).catch(function (err) {
      if (err.message === "moved") return;
      a.growing = false;
      busy(a, false);
      var p = document.createElement("span");
      p.className = "grow-failed";
      p.setAttribute("role", "status");
      p.textContent = document.body.dataset.growFailed;
      foot.insertBefore(p, a);
    });
  }

  // join adds a fetched batch's rows (there's) to a list's (box), where
  // its footer foot was: the first list's rows go on the last list here,
  // after a heading only if it starts a new group; rows already shown
  // (data-key) are left out. The batch's own footer takes foot's place.
  function join(box, there, foot) {
    var heads = box.querySelectorAll(":scope > [data-key]");
    var head = heads[heads.length - 1], next = null, joining = true, shown = {};
    each(box.querySelectorAll("li[data-key]"), function (li) {
      shown[li.dataset.key] = true;
    });
    each(there.children, function (c) {
      if (c.querySelector("[data-grow]")) {
        next = c;
        return;
      }
      if (joining && head && c.dataset.key === head.dataset.key) return;
      var list = foot.previousElementSibling;
      if (joining && list && list.tagName === c.tagName && /^[OU]L$/.test(c.tagName)) {
        each(c.children, function (li) {
          if (!li.dataset.key || !shown[li.dataset.key]) list.appendChild(document.adoptNode(li));
        });
      } else {
        box.insertBefore(document.adoptNode(c), foot);
      }
      joining = false;
    });
    foot.remove();
    if (next) box.appendChild(document.adoptNode(next));
  }

  // still reports whether the user asked for less motion.
  function still() {
    return !!(window.matchMedia && matchMedia("(prefers-reduced-motion: reduce)").matches);
  }

  // fold opens or shuts a <details> by animating its height from where it
  // is now (a second tap halfway turns it back). It stays open, clipped,
  // until it's shut, so its contents slide out of view rather than vanish.
  function fold(d, open) {
    var from = d.getBoundingClientRect().height;
    if (d.fold) d.fold.cancel();
    d.open = true;
    var to = d.getBoundingClientRect().height;
    if (!open) {
      d.open = false;
      to = d.getBoundingClientRect().height;
      d.open = true;
    }
    d.dataset.folding = open ? "open" : "shut";
    var a = d.fold = d.animate({ height: [from + "px", to + "px"] }, {
      duration: Math.min(400, 160 + Math.abs(to - from) / 3),
      easing: "cubic-bezier(0.2, 0, 0, 1)",
    });
    a.onfinish = function () {
      d.open = open;
      a.oncancel();
    };
    a.oncancel = function () {
      if (d.fold !== a) return;
      d.fold = null;
      delete d.dataset.folding;
    };
  }

  // fetchPage gets a page as a document. Sent somewhere else (a match
  // decided meanwhile), it goes there instead, in place of this page if
  // that's done with.
  function fetchPage(url, timeout, done) {
    var opts = { credentials: "same-origin", cache: "no-store" };
    if (timeout && AbortSignal.timeout) opts.signal = AbortSignal.timeout(timeout);
    return fetch(url, opts).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      if (r.redirected) {
        location[done ? "replace" : "assign"](r.url);
        throw new Error("moved");
      }
      return r.text();
    }).then(parsePage);
  }

  function parsePage(text) {
    return new DOMParser().parseFromString(pages.createHTML(text), "text/html");
  }

  // redraw puts the regions (by id) of a fetched page in place of this
  // page's, reporting whether both have them all. With add, a region's
  // list marked data-append keeps its rows (keyed by data-key) and gains
  // the new ones at the end, so nothing moves under a thumb about to tap;
  // the rest of the region is redrawn around it, what's above the list
  // staying above, and text marked data-joined reading as it should for
  // the pages joined together.
  function redraw(doc, ids, add) {
    var own = ":scope > form[data-autosave]";
    return ids.every(function (id) {
      var here = document.getElementById(id), there = doc.getElementById(id);
      if (!here || !there) return false;
      // Drawn as it is, it stays, with the focus and a press under way.
      if (add && here.isEqualNode(there)) return true;
      // A region that is a form that saves by itself only comes and goes:
      // what it holds is the user's.
      if (here.querySelector(own) && there.querySelector(own)) return true;
      var at = here.contains(document.activeElement) && document.activeElement;
      var list = add && here.querySelector(":scope > [data-append]"), more = there.querySelector(":scope > [data-append]");
      if (!list || !more || !list.querySelector("[data-key]")) {
        if (!add) there.classList.add("redrawn");
        here.replaceWith(document.adoptNode(there));
        if (at) refocus(at, there);
        watch(there);
        strips(there);
        return true;
      }
      var shown = {};
      each(list.children, function (li) {
        shown[li.dataset.key] = true;
      });
      each(more.children, function (li) {
        if (shown[li.dataset.key]) return;
        li.classList.add("arrived");
        list.appendChild(document.adoptNode(li));
      });
      each(here.children, function (c) {
        if (c !== list) c.remove();
      });
      var above = true;
      each(there.children, function (c) {
        if (c === more) {
          above = false;
          return;
        }
        each(c.querySelectorAll("[data-joined]"), function (j) {
          j.textContent = j.dataset.joined;
        });
        here.insertBefore(document.adoptNode(c), above ? list : null);
      });
      watch(here);
      return true;
    });
  }

  // refocus gives the focus that was on an element to the one that has
  // taken its place in a region, if there's one.
  function refocus(was, region) {
    var same = function (e) {
      return ["id", "name", "value", "href", "aria-label"].every(function (a) { return e.getAttribute(a) === was.getAttribute(a); }) &&
        e.textContent === was.textContent && (e.form && e.form.getAttribute("action")) === (was.form && was.form.getAttribute("action"));
    };
    var now = Array.prototype.filter.call(region.querySelectorAll(was.tagName), same)[0];
    if (now) now.focus({ preventScroll: true });
  }

  // A redrawn region is new elements, which a screen reader doesn't read
  // out by itself: what a search found (data-say) goes through one that
  // stays. As it's typed, a count that stays the same isn't read again; a
  // search sent on purpose (entered) always is, which takes emptying the
  // element first.
  var said, sayAgain;
  if (document.querySelector("[data-live], [data-swap], [data-poll], [data-autosave]")) sayIn(document.body);
  function sayIn(box) {
    said = el("p", { "class": "sr", "aria-live": "polite" });
    box.append(said);
  }
  function announce(ids, entered) {
    var found = [];
    ids.forEach(function (id) {
      var r = document.getElementById(id);
      if (r.dataset.say) found.push(r.dataset.say);
      else each(document.querySelectorAll("#" + id + "[data-say], #" + id + " [data-say]"), function (s) { found.push(s.textContent); });
    });
    found = found.join(". ");
    if (!said) return;
    clearTimeout(sayAgain);
    if (said.textContent !== found) {
      said.textContent = found;
    } else if (entered) {
      said.textContent = "";
      sayAgain = setTimeout(function () { said.textContent = found; }, 100);
    }
  }

  // swap runs a search form's query and redraws its regions (ids); the
  // address follows, so a reload shows the same, but for a sheet's, which
  // isn't the page's. Should anything fail, the form loads the page as it
  // would without JavaScript; while it's being saved, which leads on by
  // itself, that waits (missed), and only a save that fails searches again.
  function swap(form, button, ids, entered) {
    if (!form.isConnected) return; // its sheet was shut
    var url = new URL(searched(form, button));
    ids.forEach(function (id) {
      var r = document.getElementById(id);
      if (r) r.setAttribute("aria-busy", "true");
    });
    var mine = form.asked = (form.asked || 0) + 1;
    form.missed = null;
    var had = chosen(form);
    fetchPage(url.href).then(function (doc) {
      if (mine !== form.asked || !form.isConnected) return;
      if (had !== chosen(form)) {
        swap(form, button, ids, entered); // ticked or picked meanwhile, which the answer lacks
        return;
      }
      if (!redraw(doc, ids, false)) throw new Error("no region");
      each(form.querySelectorAll("button[data-tally]"), tally); // one ticked may be gone
      announce(ids, entered);
      if (!form.closest(".sheet")) {
        history.replaceState(null, "", url.href);
        if (nav && nav.currentEntry && nav.updateCurrentEntry) nav.updateCurrentEntry({ state: { task: task } });
        remember();
      }
      poll();
    }).catch(function (err) {
      if (err.message === "moved" || mine !== form.asked || !form.isConnected) return;
      if (form.dataset.sent === "1") {
        form.missed = function () { swap(form, null, ids, entered); };
        return;
      }
      location.assign(searched(form, button)); // with what's ticked by now
    }).finally(function () {
      busy(button, false);
      if (mine !== form.asked || !form.isConnected) return; // another is under way, or its sheet was shut
      if (form.dataset.sent === "search") delete form.dataset.sent;
      ids.forEach(function (id) {
        var r = document.getElementById(id);
        if (r) r.removeAttribute("aria-busy");
      });
    });
  }

  // chosen is what's ticked and picked in a form, to tell a change by.
  function chosen(form) {
    return Array.prototype.filter.call(form.elements, function (i) {
      return i.checked || i.tagName === "SELECT";
    }).map(function (i) {
      return i.name + "=" + i.value;
    }).concat(Object.keys(ticked(form))).sort().join();
  }

  // searched is the page a form's search leads to, sent with button (or
  // none): the form's own, or that of its button for searching.
  function searched(form, button) {
    var by = form.querySelector("button[formmethod=get]");
    var url = new URL(by ? by.formAction : form.action);
    url.search = new URLSearchParams(button ? new FormData(form, button) : new FormData(form)).toString();
    return url.href;
  }

  // While a page shows something still under way (data-poll="id…": a
  // provider searching, seasons being found, matches waiting), it fetches
  // itself and redraws those regions until that's done, or loads the page
  // if they're gone. One that can't be fetched is asked for again. Links to
  // check by hand (data-fallback) hide meanwhile, and come back if it gives
  // up, after some 40 minutes. A setting just saved has its regions (saved)
  // redrawn at once: a page asked for before that no longer counts.
  var polling, owed, asking, tries, timer;
  function poll(saved) {
    if (!saved && (polling || !document.querySelector("[data-poll]"))) return;
    polling = true;
    root.classList.add("polling");
    owed = (owed || []).concat(saved || []);
    asking = asking || 0;
    tries = 0;
    clearTimeout(timer);
    if (saved) tick();
    else wait();
  }
  function tick() {
    var mine = ++asking;
    if (document.hidden) {
      document.addEventListener("visibilitychange", function () {
        if (mine === asking) tick();
      }, { once: true });
      return;
    }
    var el = document.querySelector("[data-poll]");
    var ids = owed.concat(el ? el.dataset.poll.split(" ") : []).filter(function (id, i, all) { return all.indexOf(id) === i; });
    if (!ids.length || !ids.every(function (id) { return document.getElementById(id); })) return stop();
    var url = location.href;
    fetchPage(url, 20000).then(function (doc) {
      if (mine !== asking) return;
      // One being sent leads elsewhere, or holds what was typed.
      if (document.querySelector("form[data-sent]:not([data-autosave])")) return wait();
      // A sheet that's up in a region stays, and they wait for it.
      if (ids.some(function (id) { return document.getElementById(id).querySelector(".sheet-menu[open]"); })) return wait();
      if (Date.now() > arriving) owed = [];
      if (url === location.href) {
        var was = status(ids);
        if (!redraw(doc, ids, true)) {
          location.reload();
          return;
        }
        if (said && status(ids) !== was) said.textContent = status(ids);
        // One with no regions changes the page: it's loaded again (arrive).
        each(document.querySelectorAll('form[data-autosave]:not([data-autosave=""])'), function (f) {
          // As the server has it: a profile's link is its ID, and a save
          // may have arrived after this page was drawn.
          var there = twin(f, doc);
          if (!there || f.dataset.sent) return;
          var arrived = f.unsent && f.unsent === filled(f) && f.saved !== null && f.saved !== filled(there) && became(f.unsent, filled(there));
          if (!arrived && filled(f) !== savedOf(f)) return;
          if (arrived) unsent(f, false);
          f.saved = filled(there);
          put(f, f.saved, true);
        });
      }
      wait();
    }).catch(function (err) {
      if (mine !== asking) return;
      if (/^(moved|4..)$/.test(err.message)) stop(); // gone elsewhere, or for good
      else wait();
    });
  }
  function wait() {
    if (!owed.length && !document.querySelector("[data-poll]") || ++tries > 300) return stop();
    timer = setTimeout(tick, tries <= 10 ? 1000 : tries <= 100 ? 3000 : 10000);
  }
  function stop() {
    clearTimeout(timer);
    asking++;
    polling = false;
    owed = [];
    root.classList.remove("polling");
  }

  // status is what regions say of how something is doing, to read out
  // when it changes.
  function status(ids) {
    return ids.map(function (id) {
      return Array.prototype.map.call(document.querySelectorAll("#" + id + " [role=status]"), function (s) { return s.textContent.trim(); }).join(" ");
    }).join(" ").trim();
  }
})();
