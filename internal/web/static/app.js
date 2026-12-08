"use strict";
// Butaca works without JavaScript. This script installs the service
// worker, tells the server the device's time zone (the "tz" cookie, so
// "today" is where the user is), shows that a form is working and sends
// it once, floats toasts with their Undo, fades covers in, slides
// <details> open and shut, and centres scrolling strips on their current
// tab, with arrows for a mouse; app.css crossfades from page to page.
// The rest templates ask for with these attributes:
//
//   data-task          POST form done with once sent: Back skips it        form pages
//                      (="page" when the form is the whole page)
//   data-leave         Cancel link: back to where the form was opened      form pages
//   data-gone="/path"  POST form deleting that page: Back skips it too     confirm
//   data-native        POST form the browser sends itself (leaves the app) consent
//   data-sheet         link whose page's form opens as a sheet here        home, entry, lists
//   data-back          an item's back link: the last list this tab showed  entry
//   data-swap="id…"    GET search form that redraws only those regions     rematch, review_item
//   data-poll="id…"    something under way: refetch, redraw those regions  entry, review*,
//                      until it's gone                                     source_pending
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
//   data-autosave      form sent on each change; its data-save buttons hide settings, rate
//   data-reorder       list whose rows (data-id) drag, posting to data-move backlog, ranking
//   data-reveal        tile grid: first tap on a cover reveals, second opens home
//   data-today="date"  Today switch that fills and locks its date picker   date fields
//   data-people="role" text field shown as chips (people_list's datalist   people fields
//                      carries aliases, usual people and texts)
//   data-image-field   cover or photo field framed before upload           image_field
//   data-toast         a toast to float                                    layout, rate
//
// Translated text the script shows comes in data-* too (body, the
// datalist, the image field); <html data-tz> is the zone a page was drawn in.
(function () {
  var tz;
  try {
    tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch (e) {}
  if (tz) {
    var m = document.cookie.match(/(?:^|; )tz=([^;]*)/);
    if (!m || decodeURIComponent(m[1]) !== tz) {
      document.cookie = "tz=" + encodeURIComponent(tz) + "; Path=/; Max-Age=31536000; SameSite=Strict" +
        (location.protocol === "https:" ? "; Secure" : "");
      // The zone just changed (first visit, or after a flight): a page
      // drawn with the old one may show the wrong "today", so draw it
      // again, once. Only GET pages carry data-tz.
      var drawn = document.documentElement.dataset.tz;
      if (drawn !== undefined && drawn !== tz && /(?:^|; )tz=/.test(document.cookie)) {
        location.reload();
      }
    }
  }
  var root = document.documentElement;
  // Line icons drawn here; the paths are icons.go's.
  var paths = { close: "M6 6l12 12M18 6 6 18", plus: "M12 5v14M5 12h14", back: "M15 5l-7 7 7 7", chevron: "M9 5l7 7-7 7" };
  var lens = '<circle cx="11" cy="11" r="6.5"/>';
  var icon = function (d, lead) {
    return '<svg class="icon" viewBox="0 0 24 24" aria-hidden="true">' + (lead || "") + '<path d="' + d + '"/></svg>';
  };
  var each = function (list, f) {
    Array.prototype.slice.call(list).forEach(f);
  };
  var busy = function (b, on) {
    if (!b) return;
    b.classList.toggle("busy", on);
    if (on) b.setAttribute("aria-disabled", "true");
    else b.removeAttribute("aria-disabled");
  };
  // What the last tap did floats above the tab bar for a few seconds,
  // longer while a finger or the focus is on it (its Undo).
  var float = function (t) {
    var timer;
    var later = function () {
      clearTimeout(timer);
      timer = setTimeout(function () {
        t.classList.add("gone");
        setTimeout(function () { t.remove(); }, 300);
      }, 4500);
    };
    t.classList.add("float");
    t.addEventListener("pointerenter", function () { clearTimeout(timer); });
    t.addEventListener("focusin", function () { clearTimeout(timer); });
    t.addEventListener("pointerleave", later);
    t.addEventListener("focusout", later);
    later();
  };
  each(document.querySelectorAll("[data-toast]"), float);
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
    if (form.dataset.sent) {
      ev.preventDefault();
      return;
    }
    form.dataset.sent = "1";
    busy(ev.submitter, true);
    if (form.dataset.swap && form.method === "get" && window.fetch) {
      ev.preventDefault();
      swap(form, ev.submitter);
      return;
    }
    root.classList.add("loading");
    if (form.method === "post" && form.dataset.native === undefined && window.fetch) {
      ev.preventDefault();
      post(form, ev.submitter);
    }
  });
  // A page that is one form (data-task="page") is only a step on the way:
  // once it's saved or cancelled, going back skips it.
  var nav = window.navigation;
  if (nav && nav.currentEntry && nav.updateCurrentEntry) {
    nav.updateCurrentEntry({ state: { task: !!document.querySelector('main form[data-task="page"]') } });
  }
  // Cancel goes back to where the form was opened from; so does an item's
  // link back to its list, when that's the page just before.
  document.addEventListener("click", function (ev) {
    var a = ev.target.closest && ev.target.closest("a[data-leave], a[data-back]");
    if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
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
  peopleFields(document);
  // A strip that scrolls sideways shows its current tab: centre it.
  Array.prototype.forEach.call(document.querySelectorAll("nav.strip [aria-current]"), function (a) {
    var strip = a.parentNode, r = a.getBoundingClientRect(), n = strip.getBoundingClientRect();
    strip.scrollLeft += r.left - n.left - (n.width - r.width) / 2;
  });
  // With a mouse, which can't swipe, a strip that scrolls sideways gets an
  // arrow at each end it can scroll to (CSS shows them only for a mouse:
  // one the device reports, or one seen moving). They're for the pointer
  // alone: a keyboard tabs through the chips.
  window.addEventListener("pointermove", function mouse(ev) {
    if (ev.pointerType !== "mouse") return;
    root.classList.add("mouse");
    window.removeEventListener("pointermove", mouse);
  }, { passive: true });
  each(document.querySelectorAll("nav.strip, .chips.type-strip"), function (strip) {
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
      b.innerHTML = icon(dir === "prev" ? paths.back : paths.chevron);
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
    strip.addEventListener("scroll", ends, { passive: true });
    window.addEventListener("resize", ends);
    ends();
  });
  // Fields that only fit some types (data-types) hide, and stop being
  // sent, while the form's picked types don't include any of them; the
  // library's "Unscored only" turns its score range off.
  Array.prototype.forEach.call(document.querySelectorAll("form"), function (form) {
    var typed = form.querySelectorAll("[data-types]");
    var unscored = form.querySelector("input[name=unscored][type=checkbox]");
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
          i.disabled = unscored.checked;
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
  // A filter sheet's button counts what it would show, as the filters
  // change (data-count is the page that counts).
  Array.prototype.forEach.call(document.querySelectorAll("button[data-count]"), function (b) {
    var form = b.form, timer, seq = 0;
    if (!form || !window.fetch) return;
    var panel = b.closest(".panel");
    var recount = function (ev) {
      if (panel && !panel.contains(ev.target)) return;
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
  // SteamID's pattern) says so instead of being sent.
  Array.prototype.forEach.call(document.querySelectorAll("form[data-autosave]"), function (form) {
    Array.prototype.forEach.call(form.querySelectorAll("[data-save]"), function (b) {
      b.hidden = true;
    });
    // Enter in a field submits the form too, right after its change
    // event: send once.
    var sent = false;
    form.addEventListener("submit", function () {
      sent = true;
    });
    form.addEventListener("change", function () {
      setTimeout(function () {
        if (!sent && form.reportValidity()) form.requestSubmit();
      }, 0);
    });
  });
  if (window.fetch) {
    document.querySelectorAll("ol[data-reorder]").forEach(reorder);
  }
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
      if (from) {
        link.href = from.url;
        link.querySelector("span").textContent = from.label;
        link.parentNode.hidden = false;
      }
    } else if (!/^\/(entries|passes|plays|recommendations|activity)\//.test(location.pathname)) {
      var h1 = document.querySelector("h1");
      sessionStorage.setItem("back", JSON.stringify({
        url: location.pathname + location.search,
        label: (h1 ? h1.textContent : document.title).trim(),
      }));
    }
  } catch (e) {}
  // A pass's + chip opens into its field, ready to type in.
  document.addEventListener("click", function (ev) {
    var s = ev.target.closest && ev.target.closest("details.extra > summary");
    if (!s || s.parentNode.open) return;
    s.parentNode.addEventListener("toggle", function () {
      var i = s.parentNode.querySelector("input");
      if (i) i.focus();
    }, { once: true });
  }, true);
  // A link marked data-sheet opens its page's form as a sheet over this
  // one, so a quick task (done and a score) comes back to where it began.
  // The form posts as it would on its own page.
  if (window.fetch) {
    document.addEventListener("click", function (ev) {
      var a = ev.target.closest && ev.target.closest("a[data-sheet]");
      if (!a || ev.defaultPrevented || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
      ev.preventDefault();
      sheet(a);
    });
  }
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
  // Add: what the library has shows as the title is typed (no provider
  // is asked until Enter or →), and so does what's like the title being
  // added by hand.
  if (window.fetch) {
    var live = function (input, base, region, typeOf) {
      var timer, seq = 0;
      input.addEventListener("input", function () {
        clearTimeout(timer);
        timer = setTimeout(function () {
          var q = input.value.trim();
          var url = base + "?" + new URLSearchParams({ type: typeOf(), q: q.length >= 3 ? q : "" }).toString();
          var mine = ++seq;
          fetchPage(url).then(function (doc) {
            if (mine === seq) redraw(doc, [region], false);
          }).catch(function () {});
        }, 250);
      });
    };
    each(document.querySelectorAll("form[data-local]"), function (form) {
      var picked = function () {
        var r = form.querySelector("input[name=type]:checked");
        return r ? r.value : "";
      };
      var q = form.querySelector("input[name=q]");
      if (!q) return;
      live(q, form.dataset.local, "local", picked);
      // Adding by hand takes the type picked here rather than asking again.
      var ask = document.querySelector("#by-hand [data-type-hand]:not([data-invalid])");
      if (ask && picked()) ask.hidden = true;
      form.addEventListener("change", function (ev) {
        if (ev.target.name === "type") retype(form, picked(), q);
        if (ev.target.name === "src") nameSources(form);
      });
    });
    each(document.querySelectorAll("input[data-similar]"), function (input) {
      var form = input.form;
      live(input, input.dataset.similar, "similar", function () {
        var r = form.querySelector("input[name=type]:checked");
        return r ? r.value : "";
      });
    });
    // More results join the list instead of replacing it.
    root.classList.add("more-js");
    document.addEventListener("click", function (ev) {
      var a = ev.target.closest && ev.target.closest("a[data-more]");
      if (!a || ev.defaultPrevented) return;
      ev.preventDefault();
      busy(a, true);
      fetchPage(a.href).then(function (doc) {
        if (!redraw(doc, [a.dataset.more], true)) throw new Error("no region");
        history.replaceState(null, "", a.href);
      }).catch(function () {
        location.assign(a.href);
      });
    });
  }
  // A tap anywhere else shuts Add's provider menu.
  document.addEventListener("click", function (ev) {
    each(document.querySelectorAll(".source-pick[open]"), function (d) {
      if (!d.contains(ev.target)) d.open = false;
    });
  });
  // Escape shuts an open menu (More's sheet) and gives focus back to its button.
  document.addEventListener("keydown", function (ev) {
    if (ev.key !== "Escape") return;
    each(document.querySelectorAll("details.menu[open]"), function (d) {
      d.open = false;
      d.querySelector("summary").focus();
    });
  });
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/sw.js");
  }

  // sheet fetches a link's page and shows its main content in a bottom
  // sheet: a scrim behind, focus kept inside, closed by its button, the
  // scrim or Escape, with focus back on the link. Failing that, it goes
  // to the page.
  function sheet(a) {
    var url = a.href;
    root.classList.add("loading");
    fetchPage(url).then(function (doc) {
      root.classList.remove("loading");
      var main = doc.querySelector("main");
      if (!main) throw new Error("no main");
      var scrim = document.createElement("div");
      scrim.className = "scrim";
      var box = document.createElement("section");
      box.className = "sheet";
      box.setAttribute("role", "dialog");
      box.setAttribute("aria-modal", "true");
      var head = main.querySelector("h1");
      if (head && head.id) box.setAttribute("aria-labelledby", head.id);
      var grab = document.createElement("span");
      grab.className = "grab";
      var close = document.createElement("button");
      close.type = "button";
      close.className = "close";
      close.setAttribute("aria-label", document.body.dataset.close || "Close");
      close.innerHTML = icon(paths.close);
      var body = document.createElement("div");
      body.className = "sheet-body";
      each(main.childNodes, function (n) {
        body.appendChild(document.adoptNode(n));
      });
      box.appendChild(grab);
      box.appendChild(close);
      box.appendChild(body);
      document.body.appendChild(scrim);
      document.body.appendChild(box);
      root.classList.add("sheeted");
      peopleFields(body);
      var shut = function () {
        document.removeEventListener("keydown", keys, true);
        root.classList.remove("sheeted");
        scrim.remove();
        box.remove();
        a.focus();
      };
      var keys = function (ev) {
        if (ev.key === "Escape") {
          ev.stopPropagation();
          shut();
        } else if (ev.key === "Tab") {
          var f = box.querySelectorAll("a[href], button:not([disabled]), input:not([type=hidden]):not([disabled]), select, textarea");
          var first = f[0], last = f[f.length - 1];
          if (ev.shiftKey && document.activeElement === first) {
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
      if (err.message !== "moved") location.assign(url);
    });
  }

  // post sends a form and goes where the server says, as posting it would,
  // except that the browser's history doesn't grow: a page that posts to
  // itself is drawn again where it was, and one whose form is done with
  // (data-task) gives way to the page it led to. Any other answer (a
  // field to fix, an error) is a page, shown in place.
  function post(form, button) {
    var task = form.dataset.task !== undefined && !form.closest(".sheet");
    var data = new FormData(form);
    if (button && button.name) data.append(button.name, button.value);
    // A picked image goes as the copy read when it was picked (imageField).
    each(form.querySelectorAll("[data-image-field]"), function (f) {
      if (f.picked) data.set("image", f.picked, f.picked.name);
    });
    fetch(form.getAttribute("action"), {
      method: "POST", body: form.enctype === "multipart/form-data" ? data : new URLSearchParams(data), credentials: "same-origin", headers: { "Butaca-Go": "1" },
    }).then(function (r) {
      try {
        sessionStorage.setItem("changed", String(Date.now()));
      } catch (e) {}
      var to = r.headers.get("Butaca-Go");
      if (to) {
        go(new URL(to, location.href), task, form.dataset.gone);
        return;
      }
      return r.text().then(function (page) {
        document.open();
        document.write(page);
        document.close();
      });
    }).catch(function () {
      delete form.dataset.sent;
      busy(button, false);
      root.classList.remove("loading");
      var t = document.createElement("div");
      t.className = "toast";
      t.dataset.hook = "toast";
      t.setAttribute("role", "alert");
      t.textContent = document.body.dataset.offline;
      document.querySelector("main").prepend(t);
      float(t);
    });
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

  // retype makes Add follow the type picked: the providers that have it,
  // the library's matches, and the type of what's added by hand. Results
  // for another type go; searching again takes another tap.
  function retype(form, type, q) {
    form.asked = (form.asked || 0) + 1; // a search under way is no longer wanted
    each(form.querySelectorAll("[data-for]"), function (el) {
      var fits = el.dataset.for.split(" ").indexOf(type) >= 0;
      el.hidden = !fits;
      each(el.querySelectorAll("input"), function (i) {
        i.disabled = !fits;
      });
    });
    var menu = form.querySelector(".source-pick");
    if (menu) {
      var boxes = menu.querySelectorAll("input:enabled");
      menu.hidden = boxes.length < 2;
      menu.open = false;
      if (boxes.length && !menu.querySelector("input:enabled:checked")) boxes[0].checked = true;
      nameSources(form);
    }
    each(["search-status", "search-results"], function (id) {
      var r = document.getElementById(id);
      if (r) r.textContent = "";
    });
    var shared = form.querySelector("input[name=shared]");
    var at = new URLSearchParams({ type: type });
    if (shared) at.set("shared", shared.value);
    history.replaceState(history.state, "", "/add?" + at.toString());
    q.dispatchEvent(new Event("input"));
    var hand = document.querySelector('#by-hand input[name=type][value="' + type + '"]');
    if (!hand) return;
    hand.checked = true;
    hand.dispatchEvent(new Event("change", { bubbles: true }));
    var ask = document.querySelector("#by-hand [data-type-hand]");
    if (ask) ask.hidden = true;
  }

  // nameSources labels Add's provider menu: the first one ticked (none
  // ticked searches the first there is), and how many more.
  function nameSources(form) {
    var menu = form.querySelector(".source-pick");
    var on = menu.querySelectorAll("input:enabled:checked");
    var first = on[0] || menu.querySelector("input:enabled");
    var others = menu.querySelector(".others");
    menu.querySelector(".first").textContent = first ? first.parentNode.textContent.trim() : "";
    others.hidden = on.length < 2;
    others.textContent = "+" + (on.length - 1);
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
  // decided meanwhile), it goes there instead.
  function fetchPage(url, timeout) {
    var opts = { credentials: "same-origin", cache: "no-store" };
    if (timeout && AbortSignal.timeout) opts.signal = AbortSignal.timeout(timeout);
    return fetch(url, opts).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      if (r.redirected) {
        location.assign(r.url);
        throw new Error("moved");
      }
      return r.text();
    }).then(function (text) {
      return new DOMParser().parseFromString(text, "text/html");
    });
  }

  // redraw puts the regions (by id) of a fetched page in place of this
  // page's, reporting whether both have them all. With add, a region's
  // list marked data-append keeps its rows (keyed by data-key) and gains
  // the new ones at the end, so nothing moves under a thumb about to tap;
  // the rest of the region is redrawn around it, what's above the list
  // staying above, and text marked data-joined reading as it should for
  // the pages joined together.
  function redraw(doc, ids, add) {
    return ids.every(function (id) {
      var here = document.getElementById(id), there = doc.getElementById(id);
      if (!here || !there) return false;
      var list = add && here.querySelector(":scope > [data-append]"), more = there.querySelector(":scope > [data-append]");
      if (!list || !more || !list.querySelector("[data-key]")) {
        if (!add) there.classList.add("redrawn");
        here.replaceWith(document.adoptNode(there));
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
      return true;
    });
  }

  // swap runs a search form's query and redraws its regions; the address
  // follows, so a reload shows the same. Should anything fail, the form
  // loads the page as it would without JavaScript.
  function swap(form, button) {
    var ids = form.dataset.swap.split(" ");
    var url = new URL(form.action);
    url.search = new URLSearchParams(button ? new FormData(form, button) : new FormData(form)).toString();
    ids.forEach(function (id) {
      var r = document.getElementById(id);
      if (r) r.setAttribute("aria-busy", "true");
    });
    var mine = form.asked = (form.asked || 0) + 1;
    fetchPage(url.href).then(function (doc) {
      if (mine !== form.asked) return;
      if (!redraw(doc, ids, false)) throw new Error("no region");
      history.replaceState(null, "", url.href);
      poll();
    }).catch(function (err) {
      if (err.message !== "moved") location.assign(url.href);
    }).finally(function () {
      delete form.dataset.sent;
      busy(button, false);
      ids.forEach(function (id) {
        var r = document.getElementById(id);
        if (r) r.removeAttribute("aria-busy");
      });
    });
  }

  // While a page shows something still under way (data-poll="id…": a
  // provider searching, seasons being found, matches waiting), it fetches
  // itself and redraws those regions until that's done, or loads the page
  // if they're gone. Links to check by hand (data-fallback) hide meanwhile,
  // and come back if it gives up.
  var polling = false;
  function poll() {
    if (polling || !document.querySelector("[data-poll]")) return;
    polling = true;
    root.classList.add("polling");
    var tries = 0;
    var stop = function () {
      polling = false;
      root.classList.remove("polling");
    };
    var tick = function () {
      if (document.hidden) {
        document.addEventListener("visibilitychange", tick, { once: true });
        return;
      }
      var el = document.querySelector("[data-poll]");
      var ids = el ? el.dataset.poll.split(" ") : [];
      if (!el || !ids.every(function (id) { return document.getElementById(id); })) return stop();
      var url = location.href;
      fetchPage(url, 20000).then(function (doc) {
        if (url === location.href && !redraw(doc, ids, true)) {
          location.reload();
          return;
        }
        wait();
      }).catch(stop);
    };
    var wait = function () {
      if (!document.querySelector("[data-poll]") || ++tries > 300) return stop();
      setTimeout(tick, tries <= 10 ? 1000 : 3000);
    };
    wait();
  }

  // Drag a row by its handle; on drop, tell the server which row it now
  // sits above, at the row's data-move URL. Pointer events cover touch and mouse. The list captures
  // the pointer, not the handle: moving the row in the DOM would release
  // the handle's capture and lose the rest of the gesture.
  function reorder(list) {
    // Drops reach the server one at a time, in the order they were made.
    var dropped = Promise.resolve();
    var rows = function () {
      return Array.prototype.slice.call(list.querySelectorAll("li[data-id]"));
    };
    rows().forEach(function (li) {
      var h = document.createElement("span");
      h.className = "handle";
      h.dataset.hook = "handle";
      h.setAttribute("aria-hidden", "true");
      h.textContent = "\u283f";
      li.insertBefore(h, li.firstChild);
      h.addEventListener("pointerdown", function (ev) {
        drag(ev, li);
      });
    });
    // slide makes a change in the rows' order, and the rows it moves
    // glide from where they were to where they are now.
    function slide(change) {
      var all = rows();
      var was = all.map(function (r) {
        var top = r.getBoundingClientRect().top;
        if (r.slid) r.slid.cancel();
        return top;
      });
      change();
      if (still() || !Element.prototype.animate) return;
      all.forEach(function (r, i) {
        var dy = was[i] - r.getBoundingClientRect().top;
        if (dy) r.slid = r.animate({ transform: ["translateY(" + dy + "px)", "none"] }, { duration: 150, easing: "ease-out" });
      });
    }
    function drag(ev, li) {
      ev.preventDefault();
      list.setPointerCapture(ev.pointerId);
      li.classList.add("dragging");
      var from = li.nextElementSibling;
      function move(e) {
        if (e.pointerId !== ev.pointerId) return;
        if (e.clientY < 40) window.scrollBy(0, -12);
        if (e.clientY > window.innerHeight - 100) window.scrollBy(0, 12);
        rows().some(function (r) {
          if (r === li) return false;
          var b = r.getBoundingClientRect();
          if (e.clientY < b.top || e.clientY >= b.bottom) return false;
          var to = e.clientY < b.top + b.height / 2 ? r : r.nextSibling;
          if (to === li || to === li.nextSibling) return true;
          slide(function () {
            list.insertBefore(li, to);
          });
          return true;
        });
      }
      function end(e) {
        if (e.pointerId !== ev.pointerId) return;
        list.removeEventListener("pointermove", move);
        list.removeEventListener("pointerup", end);
        list.removeEventListener("pointercancel", end);
        li.classList.remove("dragging");
        var next = li.nextElementSibling;
        if (next === from) return;
        // A ranking's "#1", "#2"… follow the rows at once.
        rows().forEach(function (r, i) {
          var n = r.querySelector(".rank");
          if (n) n.textContent = n.textContent.replace(/\d+/, String(i + 1));
        });
        var body = next && next.dataset.id ? { before: next.dataset.id } : { move: "bottom" };
        rows().forEach(function (r, i) {
          r.querySelectorAll("button[value=top], button[value=up]").forEach(function (b) {
            b.disabled = i === 0;
          });
        });
        dropped = dropped.then(function () {
          return fetch(li.dataset.move, {
            method: "POST", body: new URLSearchParams(body), credentials: "same-origin", headers: { "Butaca-Go": "1" },
          });
        }).then(function (r) {
          if (!r.ok) throw new Error(r.status);
          try {
            sessionStorage.setItem("changed", String(Date.now()));
          } catch (e) {}
        }).catch(function () {
          location.reload();
        });
      }
      list.addEventListener("pointermove", move);
      list.addEventListener("pointerup", end);
      list.addEventListener("pointercancel", end);
    }
  }
  // A field that names people (data-people="role") becomes chips, one
  // per person. Typing suggests people and aliases (an alias for several
  // people becomes a chip for each) and says when a name would be someone
  // new; the empty field offers the role's usual picks. The form still
  // sends one comma-separated field, as it does without JavaScript, and
  // the server reads the names the same way.
  function peopleFields(scope) {
    each(scope.querySelectorAll("input[data-people]"), peopleField);
  }

  var popups = 0;
  function peopleField(input) {
    var list = document.getElementById(input.getAttribute("list"));
    if (!list || input.dataset.chips) return;
    input.dataset.chips = "1";
    var low = function (s) {
      return s.trim().replace(/\s+/g, " ").toLowerCase();
    };
    var people = [], aliases = [];
    each(list.options, function (o) {
      if (o.dataset.people) aliases.push({ label: o.value, names: JSON.parse(o.dataset.people) });
      else people.push(o.value);
    });
    var usual = (JSON.parse(list.dataset.usual || "{}") || {})[input.dataset.people] || [];
    var heading = list.dataset["heading" + input.dataset.people.charAt(0).toUpperCase() + input.dataset.people.slice(1)];
    var aliasFor = function (s) {
      return aliases.filter(function (a) { return low(a.label) === low(s); })[0];
    };
    var personFor = function (s) {
      return people.filter(function (p) { return low(p) === low(s); })[0];
    };
    // A name as the server reads it: an alias first, then a person, else
    // someone new.
    var exact = function (s) {
      var a = aliasFor(s), p = personFor(s);
      if (a) return { label: a.label, names: a.names, alias: true };
      if (p) return { label: p, names: [p] };
      s = s.trim().replace(/\s+/g, " ");
      return { label: s, names: [s], isNew: true };
    };

    // Names typed in one go come apart as the server splits them.
    var addTyped = function (text) {
      text.replace(/ and | & |[\/+;]/g, ",").split(",").forEach(function (p) {
        if (p.trim()) add(exact(p));
      });
    };
    var chosen = [];
    var has = function (name) {
      return chosen.some(function (c) { return low(c.name) === low(name); });
    };
    input.removeAttribute("list");
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-expanded", "false");
    var chips = document.createElement("span");
    chips.className = "people-chips";
    chips.setAttribute("aria-live", "polite");
    var pop = document.createElement("div");
    pop.className = "people-pop";
    pop.id = "people-pop-" + ++popups;
    pop.setAttribute("role", "listbox");
    pop.hidden = true;
    input.setAttribute("aria-controls", pop.id);
    // The label holds the chips' buttons too: tie it to the field, or a
    // tap on it would press the first chip's ×.
    var label = input.closest("label");
    if (label && !label.htmlFor) {
      input.id = input.id || pop.id + "-field";
      label.htmlFor = input.id;
    }
    // In a row of small fields (a field chip, a player) the chips go
    // before it; otherwise the field becomes a box that holds them.
    var anchor = input.closest(".field-chip, .player");
    var placeholder = input.placeholder;
    if (anchor) {
      anchor.parentNode.insertBefore(chips, anchor);
    } else {
      anchor = document.createElement("span");
      anchor.className = "people-box";
      input.before(anchor);
      anchor.appendChild(chips);
      anchor.appendChild(input);
      placeholder = list.dataset.placeholder;
      anchor.addEventListener("click", function (ev) {
        if (ev.target === anchor) input.focus();
      });
    }
    anchor.classList.add("people-anchor");
    anchor.appendChild(pop);

    var sync = function () {
      if (!anchor.classList.contains("field-chip")) input.placeholder = chosen.length ? "" : placeholder;
    };
    if (input.form) {
      input.form.addEventListener("formdata", function (ev) {
        if (input.disabled) return;
        var names = chosen.map(function (c) { return c.name; });
        if (input.value.trim()) names.push(input.value.trim());
        ev.formData.set(input.name, names.join(", "));
      });
    }
    var drawChips = function () {
      chips.textContent = "";
      chosen.forEach(function (c, i) {
        var chip = document.createElement("span");
        chip.className = "chip removable person-chip" + (c.isNew ? " new" : "") + (c.again ? " again" : "");
        chip.dataset.hook = c.isNew ? "new-person-chip" : "person-chip";
        c.again = false;
        chip.appendChild(document.createTextNode(c.name));
        if (c.isNew) {
          var badge = document.createElement("small");
          badge.className = "badge";
          badge.textContent = list.dataset.new;
          chip.appendChild(badge);
        }
        var x = document.createElement("button");
        x.type = "button";
        x.className = "x";
        x.setAttribute("aria-label", list.dataset.remove.replace("{}", c.name));
        x.innerHTML = icon(paths.close);
        x.addEventListener("click", function () {
          chosen.splice(i, 1);
          drawChips();
          input.focus();
        });
        chip.appendChild(x);
        chips.appendChild(chip);
      });
      sync();
    };
    var add = function (o) {
      o.names.forEach(function (name) {
        var c = chosen.filter(function (c) { return low(c.name) === low(name); })[0];
        if (c) c.again = true;
        else chosen.push({ name: name, isNew: !!o.isNew });
      });
      drawChips();
    };

    var options = [], active = -1;
    var starts = function (s, q) {
      return low(s).indexOf(q) === 0 || low(s).split(" ").some(function (w) { return w.indexOf(q) === 0; });
    };
    var suggest = function (text) {
      if (/ and | & |[\/+]/.test(text)) return [];
      var q = low(text), out = [];
      var person = function (p) {
        if (!has(p) && !out.some(function (o) { return o.label === p; })) out.push({ label: p, names: [p] });
      };
      // An alias for one person suggests that person.
      aliases.forEach(function (a) {
        if (!starts(a.label, q)) return;
        if (a.names.length === 1) person(a.names[0]);
        else if (!a.names.every(has)) out.push({ label: a.label, names: a.names, alias: true });
      });
      people.forEach(function (p) {
        if (starts(p, q)) person(p);
      });
      var rank = function (o) {
        var u = usual.indexOf(o.label);
        return (low(o.label) === q ? -1000 : 0) + (u < 0 ? usual.length : u);
      };
      out = out.map(function (o, i) { return [rank(o), i, o]; }).sort(function (a, b) {
        return a[0] - b[0] || a[1] - b[1];
      }).map(function (x) { return x[2]; }).slice(0, 6);
      if (!aliasFor(text) && !personFor(text)) out.push(exact(text));
      return out;
    };
    var draw = function () {
      var text = input.value.trim();
      var typed = text !== "";
      options = typed ? suggest(text) : usual.map(exact).filter(function (o) {
        return !o.isNew && !o.names.every(has);
      });
      if (active >= options.length) active = options.length - 1;
      pop.textContent = "";
      pop.classList.toggle("usual", !typed);
      if (!typed && heading && options.length) {
        var h = document.createElement("p");
        h.className = "label";
        h.textContent = heading;
        pop.appendChild(h);
      }
      options.forEach(function (o, i) {
        var el = document.createElement("div");
        el.id = pop.id + "-" + i;
        el.setAttribute("role", "option");
        el.dataset.value = o.label;
        el.setAttribute("aria-selected", String(i === active));
        el.className = o.isNew ? "make" : "";
        if (o.isNew) el.dataset.hook = "make";
        if (o.isNew) {
          el.innerHTML = icon(paths.plus);
          el.appendChild(document.createTextNode(list.dataset.add.replace("{}", o.label)));
        } else {
          var who = document.createElement("span");
          who.className = "people-name";
          who.textContent = o.label;
          el.appendChild(who);
          if (o.alias) {
            var also = document.createElement("span");
            also.className = "muted";
            also.textContent = o.names.join(" + ");
            el.appendChild(also);
          }
        }
        el.addEventListener("mousedown", function (ev) {
          ev.preventDefault();
        });
        el.addEventListener("click", function () {
          pick(o);
        });
        pop.appendChild(el);
      });
      var open = document.activeElement === input && options.length > 0;
      pop.hidden = !open;
      input.setAttribute("aria-expanded", String(open));
      if (open && active >= 0) input.setAttribute("aria-activedescendant", pop.id + "-" + active);
      else input.removeAttribute("aria-activedescendant");
    };
    var pick = function (o) {
      add(o);
      input.value = "";
      active = -1;
      sync();
      draw();
    };
    // Typed names end at a comma; pasted lists come apart the same way.
    var split = function () {
      var parts = input.value.split(/[,;]/);
      if (parts.length < 2) return false;
      var last = parts.pop();
      if (parts.length === 1 && !last.trim() && options[active]) {
        add(options[active]);
      } else {
        addTyped(parts.join(","));
      }
      input.value = last.replace(/^\s+/, "");
      return true;
    };
    input.addEventListener("input", function () {
      active = input.value.trim() ? 0 : -1;
      if (split()) active = input.value.trim() ? 0 : -1;
      sync();
      draw();
    });
    var chipped = false;
    input.addEventListener("keydown", function (ev) {
      chipped = false;
      if (ev.key === "Enter") {
        chipped = !!(options[active] || input.value.trim());
        if (active >= 0 && options[active]) {
          ev.preventDefault();
          pick(options[active]);
        } else if (input.value.trim()) {
          ev.preventDefault();
          addTyped(input.value);
          input.value = "";
          draw();
        }
      } else if ((ev.key === "ArrowDown" || ev.key === "ArrowUp") && options.length && !pop.hidden) {
        ev.preventDefault();
        var n = options.length;
        active = ev.key === "ArrowDown" ? (active + 1) % n : (active - 1 + n) % n;
        draw();
      } else if (ev.key === "Escape" && !pop.hidden) {
        ev.stopPropagation();
        pop.hidden = true;
        input.setAttribute("aria-expanded", "false");
      } else if (ev.key === "Backspace" && !input.value && chosen.length) {
        chosen.pop();
        drawChips();
        draw();
      }
    });
    // Enter that made a chip doesn't also send the form (its keypress
    // can come on its own).
    input.addEventListener("keypress", function (ev) {
      if (ev.key === "Enter" && chipped) ev.preventDefault();
      chipped = false;
    });
    input.addEventListener("focus", draw);
    // What's typed and left is sent as it is. Turning it into chips here
    // would move the page under the finger that's tapping Save.
    input.addEventListener("blur", function () {
      active = -1;
      pop.hidden = true;
      input.setAttribute("aria-expanded", "false");
    });

    addTyped(input.value);
    input.value = "";
    drawChips();
  }

  // An image field (a cover, a photo: images.go) frames what's picked
  // and shows it in place before Save. A photo is always framed, in a
  // circle; a cover only when it isn't about 2:3 already. The framing
  // goes with the original file (image_frame), and the server cuts it.
  // Remove fades the picture until Save, with a way back.
  each(document.querySelectorAll("[data-image-field]"), imageField);

  function imageField(field) {
    root.classList.add("images-js");
    var shape = field.dataset.imageField;
    var input = field.querySelector("input[type=file]");
    var frameInput = field.querySelector("input[name=image_frame]");
    var remove = field.querySelector("input[name=image_remove]");
    var menu = field.querySelector("details");
    var now = field.querySelector(".image-now");
    var shown = now.innerHTML;
    var note = document.createElement("p");
    note.className = "image-note";
    note.setAttribute("role", "status");
    note.hidden = true;
    field.appendChild(note);

    function say(text, problem, keep) {
      note.textContent = text || "";
      note.className = "image-note" + (problem ? " problem" : "");
      note.hidden = !text;
      field.classList.toggle("invalid", !!problem);
      if (keep) {
        var b = document.createElement("button");
        b.type = "button";
        b.className = "link";
        b.textContent = field.dataset.keep;
        b.addEventListener("click", keep);
        note.appendChild(b);
      }
    }
    function restore() {
      field.picked = null;
      input.value = "";
      frameInput.value = "";
      if (remove) remove.checked = false;
      now.innerHTML = shown;
      field.classList.remove("removing");
      say("");
    }
    if (remove) {
      remove.addEventListener("change", function () {
        if (menu) menu.open = false;
        if (!remove.checked) return restore();
        field.picked = null;
        input.value = "";
        frameInput.value = "";
        now.innerHTML = shown;
        field.classList.add("removing");
        say(field.dataset.removed, false, restore);
      });
    }
    input.addEventListener("change", function () {
      if (menu) menu.open = false;
      var file = input.files && input.files[0];
      if (!file) return;
      if (remove) remove.checked = false;
      field.classList.remove("removing");
      if (file.size > 20 * 1024 * 1024) {
        input.value = "";
        say(field.dataset.error, true);
        return;
      }
      // Read it now: a phone lends the page a picked photo, and may not
      // let it be sent minutes later at Save (Chrome then fails the
      // request as if offline). The copy is what post sends.
      file.arrayBuffer().then(function (buf) {
        field.picked = new File([buf], file.name || "image", { type: file.type });
        input.value = "";
        return window.createImageBitmap ? createImageBitmap(field.picked) : null;
      }).then(function (img) {
        if (!img) return;
        say("");
        if (shape === "poster" && Math.abs(img.width / img.height - 2 / 3) < 0.03) {
          show(img, null);
          return;
        }
        framer(field, img, shape).then(function (fr) {
          if (fr === undefined) {
            restore();
          } else {
            show(img, fr);
          }
        });
      }, function () {
        field.picked = null;
        input.value = "";
        say(field.dataset.error, true);
      });
    });

    // show draws the framed picture where the old one was.
    function show(img, fr) {
      frameInput.value = fr ? [fr.x, fr.y, fr.w, fr.h].map(function (v) { return v.toFixed(5); }).join(" ") : "";
      var r = fr ? { x: fr.x * img.width, y: fr.y * img.height, w: fr.w * img.width, h: fr.h * img.height } :
        centred(img.width, img.height, shape === "circle" ? 1 : 2 / 3);
      var c = document.createElement("canvas");
      c.width = 192;
      c.height = shape === "circle" ? 192 : 288;
      c.getContext("2d").drawImage(img, r.x, r.y, r.w, r.h, 0, 0, c.width, c.height);
      now.innerHTML = "";
      now.appendChild(c);
    }
  }

  // centred is the largest w:h box in the middle of a W×H image.
  function centred(W, H, ratio) {
    var w = Math.min(W, H * ratio), h = w / ratio;
    return { x: (W - w) / 2, y: (H - h) / 2, w: w, h: h };
  }

  // framer opens a sheet to frame img in a circle or a 2:3 poster: drag
  // to move; pinch, scroll, the slider or +/− to zoom; arrows move too.
  // It resolves to the frame (fractions of img), null for the whole
  // image, or undefined if it was closed.
  function framer(field, img, shape) {
    return new Promise(function (resolve) {
      var d = field.dataset;
      var scrim = document.createElement("div");
      scrim.className = "scrim";
      var box = document.createElement("section");
      box.className = "sheet framer";
      box.dataset.hook = "framer";
      box.setAttribute("role", "dialog");
      box.setAttribute("aria-modal", "true");
      box.setAttribute("aria-label", d.title);
      box.innerHTML = '<span class="grab"></span><button type="button" class="close">' + icon(paths.close) + '</button>' +
        '<div class="sheet-body"><h2></h2><canvas tabindex="0"></canvas><div class="zoom">' +
        '<button type="button" data-z="-1">' + icon("M8 11h6M16 16l4 4", lens) + '</button>' +
        '<input type="range" min="1" max="4" step="0.01" value="1">' +
        '<button type="button" data-z="1">' + icon("M8 11h6M11 8v6M16 16l4 4", lens) + '</button></div></div>' +
        '<div class="panel-foot"><button type="button" class="link alt"></button><button type="button" class="primary"></button></div>';
      var close = box.querySelector(".close"), canvas = box.querySelector("canvas"), range = box.querySelector("input");
      var alt = box.querySelector(".alt"), done = box.querySelector(".primary");
      done.dataset.hook = "frame-done";
      close.setAttribute("aria-label", document.body.dataset.close || "Close");
      box.querySelector("h2").textContent = d.title;
      canvas.setAttribute("aria-label", d.title);
      range.setAttribute("aria-label", d.zoom);
      box.querySelectorAll("[data-z]").forEach(function (b) { b.setAttribute("aria-label", d.zoom + (b.dataset.z > 0 ? " +" : " −")); });
      alt.textContent = shape === "poster" ? d.whole : d.cancel;
      done.textContent = d.done;
      document.body.appendChild(scrim);
      document.body.appendChild(box);
      root.classList.add("sheeted");

      var ctx = canvas.getContext("2d");
      var W, H, hole, base, zoom = 1, cx = img.width / 2, cy = img.height / 2;
      var ratio = shape === "circle" ? 1 : 2 / 3;
      function layout() {
        var dpr = window.devicePixelRatio || 1;
        W = canvas.clientWidth;
        H = canvas.clientHeight;
        canvas.width = Math.round(W * dpr);
        canvas.height = Math.round(H * dpr);
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
        var hh = H - 32, hw = hh * ratio;
        if (hw > W - 32) {
          hw = W - 32;
          hh = hw / ratio;
        }
        hole = { w: hw, h: hh };
        base = Math.max(hw / img.width, hh / img.height);
        draw();
      }
      function clamp() {
        var k = base * zoom, hw = hole.w / 2 / k, hh = hole.h / 2 / k;
        cx = Math.min(Math.max(cx, hw), img.width - hw);
        cy = Math.min(Math.max(cy, hh), img.height - hh);
      }
      function draw() {
        clamp();
        var k = base * zoom;
        ctx.clearRect(0, 0, W, H);
        ctx.drawImage(img, W / 2 - cx * k, H / 2 - cy * k, img.width * k, img.height * k);
        ctx.beginPath();
        ctx.rect(0, 0, W, H);
        if (shape === "circle") {
          ctx.arc(W / 2, H / 2, hole.w / 2, 0, Math.PI * 2, true);
        } else {
          ctx.roundRect ? ctx.roundRect(W / 2 + hole.w / 2, H / 2 - hole.h / 2, -hole.w, hole.h, 10) :
            ctx.rect(W / 2 + hole.w / 2, H / 2 - hole.h / 2, -hole.w, hole.h);
        }
        ctx.fillStyle = "rgba(10, 8, 6, 0.62)";
        ctx.fill("evenodd");
        ctx.lineWidth = 2;
        ctx.strokeStyle = "rgba(255, 255, 255, 0.9)";
        ctx.beginPath();
        if (shape === "circle") {
          ctx.arc(W / 2, H / 2, hole.w / 2, 0, Math.PI * 2);
        } else if (ctx.roundRect) {
          ctx.roundRect(W / 2 - hole.w / 2, H / 2 - hole.h / 2, hole.w, hole.h, 10);
        } else {
          ctx.rect(W / 2 - hole.w / 2, H / 2 - hole.h / 2, hole.w, hole.h);
        }
        ctx.stroke();
      }
      function setZoom(z) {
        zoom = Math.min(Math.max(z, 1), 4);
        range.value = zoom;
        draw();
      }

      var pointers = {}, spread = 0;
      function gap() {
        var p = Object.keys(pointers).map(function (k) { return pointers[k]; });
        return p.length < 2 ? 0 : Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y);
      }
      canvas.addEventListener("pointerdown", function (ev) {
        canvas.setPointerCapture(ev.pointerId);
        pointers[ev.pointerId] = { x: ev.clientX, y: ev.clientY };
        spread = gap();
      });
      canvas.addEventListener("pointermove", function (ev) {
        var p = pointers[ev.pointerId];
        if (!p) return;
        var n = Object.keys(pointers).length, k = base * zoom;
        if (n === 1) {
          cx -= (ev.clientX - p.x) / k;
          cy -= (ev.clientY - p.y) / k;
        }
        p.x = ev.clientX;
        p.y = ev.clientY;
        if (n === 2) {
          var g = gap();
          if (spread) setZoom(zoom * g / spread);
          spread = g;
        }
        draw();
      });
      function up(ev) {
        delete pointers[ev.pointerId];
        spread = gap();
      }
      canvas.addEventListener("pointerup", up);
      canvas.addEventListener("pointercancel", up);
      canvas.addEventListener("wheel", function (ev) {
        ev.preventDefault();
        setZoom(zoom * Math.exp(-ev.deltaY * 0.0015));
      }, { passive: false });
      range.addEventListener("input", function () { setZoom(Number(range.value)); });
      box.querySelectorAll("[data-z]").forEach(function (b) {
        b.addEventListener("click", function () { setZoom(zoom * (b.dataset.z > 0 ? 1.15 : 1 / 1.15)); });
      });
      canvas.addEventListener("keydown", function (ev) {
        var step = 12 / (base * zoom), moves = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] };
        if (moves[ev.key]) {
          cx += moves[ev.key][0];
          cy += moves[ev.key][1];
          draw();
        } else if (ev.key === "+" || ev.key === "=") {
          setZoom(zoom * 1.15);
        } else if (ev.key === "-") {
          setZoom(zoom / 1.15);
        } else {
          return;
        }
        ev.preventDefault();
      });

      function shut(result) {
        document.removeEventListener("keydown", keys, true);
        window.removeEventListener("resize", layout);
        root.classList.remove("sheeted");
        scrim.remove();
        box.remove();
        field.querySelector("summary, .image-pick").focus();
        resolve(result);
      }
      function keys(ev) {
        if (ev.key === "Escape") {
          ev.stopPropagation();
          shut(undefined);
        }
      }
      document.addEventListener("keydown", keys, true);
      window.addEventListener("resize", layout);
      scrim.addEventListener("click", function () { shut(undefined); });
      close.addEventListener("click", function () { shut(undefined); });
      alt.addEventListener("click", function () { shut(shape === "poster" ? null : undefined); });
      done.addEventListener("click", function () {
        var k = base * zoom, hw = hole.w / 2 / k, hh = hole.h / 2 / k;
        shut({ x: (cx - hw) / img.width, y: (cy - hh) / img.height, w: 2 * hw / img.width, h: 2 * hh / img.height });
      });
      layout();
      close.focus();
    });
  }
})();
