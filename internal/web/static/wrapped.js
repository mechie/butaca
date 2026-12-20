"use strict";
// Wrapped (wrapped.html) as a story, and its cards' pictures shared.
// Without this script the page is the cards stacked, and each card's
// sheet downloads its picture. With it:
//
//   data-story         the page: plays as a story, a card at a time, full
//                      screen. Each card gives way to the next when its
//                      progress mark has filled (app.css, story-time),
//                      except the last. The right two thirds go on, the
//                      left third back; so do a sideways swipe and the
//                      arrow keys. The URL's fragment follows the card.
//   data-story-pause   stops and starts the time (data-pause and data-play
//                      name it); on the last card, plays from the first.
//                      The time also waits under a held finger, an open
//                      sheet, the keyboard's focus in the card, and while
//                      the page is out of sight or being left; it starts
//                      stopped with reduced motion
//   data-story-close   the link out, as are swiping down and Escape
//   data-story-deck    the cards (section.story-card), with
//   data-story-bar     the progress marks and those two; the rest of the
//                      page is inert, focus goes to each card's heading as
//                      it shows, and
//   data-story-live    says which card it is, for screen readers
//   data-story-prev, data-story-next
//                      buttons for the keyboard, seen only when focused
//   data-share         a card's GET form for its picture: shared through
//                      the phone's share menu where it takes files (the
//                      button then reads data-share-label), else downloaded
//   data-share-all     the last card's button for every picture: shared
//                      as files where the share menu takes several, fetched
//                      one at a time, and downloaded as the zip (its
//                      formaction) instead if they take too long for the
//                      share menu to open
//   data-hide-names    the checkboxes that draw people as initials; kept
//                      in step, remembered on this device, and the previews
//                      follow them; busy while a preview or a share is
(function () {
  var page = document.querySelector("[data-story]");
  if (!page) return;
  var deck = page.querySelector("[data-story-deck]");
  var bar = deck.querySelector("[data-story-bar]");
  var cards = [].slice.call(deck.querySelectorAll(".story-card"));
  var marks = bar.querySelectorAll("li");
  var pause = bar.querySelector("[data-story-pause]");
  var live = bar.querySelector("[data-story-live]");
  var root = document.documentElement;
  var at = 0;

  // The current card's open share sheet: one left open on another card,
  // out of sight, doesn't hold up the story.
  var sheet = function () {
    return cards[at].querySelector("details[open]");
  };
  var paused = !!window.matchMedia && matchMedia("(prefers-reduced-motion: reduce)").matches;
  var held = false; // under a finger
  var leaving = false; // a link was followed: the card is the one to come back to
  var time = function () {
    var still = paused || at === cards.length - 1;
    page.classList.toggle("paused", still);
    pause.setAttribute("aria-label", still ? pause.dataset.play : pause.dataset.pause);
    page.classList.toggle("waiting", paused || held || leaving || document.hidden || !!sheet() ||
      !!cards[at].querySelector("a:focus-visible, summary:focus-visible"));
  };
  var show = function (n) {
    at = Math.max(0, Math.min(cards.length - 1, n));
    cards.forEach(function (c, k) {
      c.classList.toggle("current", k === at);
    });
    [].forEach.call(marks, function (m, k) {
      m.classList.toggle("seen", k <= at);
      m.classList.toggle("now", k === at);
    });
    if (history.replaceState) history.replaceState(history.state, "", "#" + cards[at].id);
    var of = cards[at].querySelector(".story-of");
    var title = cards[at].querySelector("h2");
    live.textContent = (of ? of.textContent + ": " : "") + (title ? title.textContent : "");
    if (title && !bar.contains(document.activeElement)) title.focus({ preventScroll: true });
    time();
  };
  var close = function () {
    bar.querySelector("[data-story-close]").click();
  };

  deck.addEventListener("click", function (ev) {
    if (ev.target.closest("a[href]")) {
      leaving = true;
      time();
      return;
    }
    if (sheet()) return;
    if (ev.target.closest("[data-story-pause]")) {
      if (at === cards.length - 1) {
        paused = false;
        return show(0);
      }
      paused = !paused;
      return time();
    }
    if (ev.target.closest("[data-story-prev]")) return show(at - 1);
    if (ev.target.closest("[data-story-next]")) return show(at + 1);
    if (ev.target.closest("button, summary, details, input, label, form")) return;
    var box = cards[at].getBoundingClientRect();
    show(ev.clientX < box.left + box.width / 3 ? at - 1 : at + 1);
  });
  // A swipe or a hold isn't a tap as well. (One that scrolls can't be.)
  var noTap = function (ev) {
    if (ev.cancelable) ev.preventDefault();
  };
  var start = null;
  deck.addEventListener("touchstart", function (ev) {
    start = ev.touches.length === 1 ? { x: ev.touches[0].clientX, y: ev.touches[0].clientY, at: Date.now() } : null;
    held = true;
    leaving = false;
    time();
  }, { passive: true });
  ["touchend", "touchcancel"].forEach(function (type) {
    deck.addEventListener(type, function (ev) {
      held = ev.touches.length > 0;
      time();
    });
  });
  // Holding a cover waits too, rather than opening its link's menu.
  deck.addEventListener("contextmenu", function (ev) {
    if (held && !sheet()) ev.preventDefault();
  });
  deck.addEventListener("touchend", function (ev) {
    if (!start || sheet()) return;
    var long = Date.now() - start.at > 400;
    var dx = ev.changedTouches[0].clientX - start.x;
    var dy = ev.changedTouches[0].clientY - start.y;
    start = null;
    if (Math.abs(dx) > 50 && Math.abs(dx) > Math.abs(dy)) {
      noTap(ev);
      show(dx < 0 ? at + 1 : at - 1);
    } else if (dy > 90 && dy > Math.abs(dx)) {
      noTap(ev);
      close();
    } else if (long && !ev.target.closest("button, summary, [data-story-bar]")) {
      noTap(ev);
    }
  });
  // The current card's mark has filled.
  bar.addEventListener("animationend", function () {
    show(at + 1);
  });
  document.addEventListener("visibilitychange", time);
  deck.addEventListener("focusin", time);
  deck.addEventListener("focusout", function () {
    setTimeout(time); // once the focus has moved
  });
  window.addEventListener("pageshow", function () {
    leaving = false;
    time();
  });
  document.addEventListener("keydown", function (ev) {
    if (ev.altKey || ev.ctrlKey || ev.metaKey) return;
    var shown = sheet();
    if (shown) {
      if (ev.key !== "Escape") return;
      var summary = shown.querySelector("summary");
      // Shut as a tap would, sliding; a second tap would turn it back.
      if (shown.dataset.folding !== "shut") summary.click();
      summary.focus();
    } else if (ev.key === "ArrowRight") show(at + 1);
    else if (ev.key === "ArrowLeft") show(at - 1);
    else if (ev.key === "Escape") close();
    else return;
    ev.preventDefault();
  });
  // The other cards are out of sight, so their lazy covers and photos
  // would wait for their card and then blink in: they all load now. (Not
  // the share previews: drawn on demand.)
  [].forEach.call(deck.querySelectorAll(".story-pic img"), function (img) {
    img.loading = "eager";
  });
  // What's behind the story: every sibling of the deck and its ancestors.
  for (var el = deck; el && el !== document.body; el = el.parentElement) {
    [].forEach.call(el.parentElement.children, function (sib) {
      if (sib !== el) sib.inert = true;
    });
  }
  page.classList.add("playing");
  root.classList.add("story-open");
  bar.hidden = false;
  show(Math.max(0, cards.findIndex(function (c) {
    return "#" + c.id === location.hash;
  })));

  // Hiding names: every checkbox says the same, and is remembered.
  var boxes = [].slice.call(page.querySelectorAll("[data-hide-names]"));
  var withNames = function (form, action) {
    var q = new URLSearchParams(new FormData(form)).toString();
    return action + (q ? "?" + q : "");
  };
  // Not `disabled`: that leaves names=hide out of the form, which would
  // share the names.
  var locked = function () {
    return !!page.querySelector("form[data-sent], details[open] .story-preview.stale");
  };
  var lock = function () {
    var on = locked();
    boxes.forEach(function (b) {
      if (on) b.closest("label").setAttribute("aria-busy", "true");
      else b.closest("label").removeAttribute("aria-busy");
    });
  };
  // The open sheet's picture loads at once, dimmed until it's the one
  // asked for; the others' wait for their sheet. One that failed is
  // tried again.
  var preview = function (form) {
    var img = form.querySelector("img");
    var url = withNames(form, form.action);
    img.loading = form.closest("details").open ? "eager" : "lazy";
    if (img.src === url && !img.dataset.failed) return;
    delete img.dataset.failed;
    img.classList.add("stale");
    img.src = url;
  };
  // A share menu's file is fetched once its preview shows, so the menu
  // opens straight from the tap (it needs the tap to be recent) and the
  // server draws the picture once.
  var prefetch = function (form) {
    var img = form.querySelector("img");
    var shows = img.complete && img.naturalWidth > 0 && !img.classList.contains("stale");
    if (shareOne && shows && form.closest("details").open) fetchFile(withNames(form, form.action)).catch(function () {});
  };
  var previews = function () {
    each(page.querySelectorAll("form[data-share]"), preview);
  };
  var each = function (list, f) {
    [].forEach.call(list, f);
  };
  try {
    var kept = localStorage.getItem("butaca.wrapped.hideNames");
    if (kept !== null) boxes.forEach(function (b) {
      b.checked = kept === "1";
    });
  } catch (e) {}
  each(page.querySelectorAll("form[data-share] img"), function (img) {
    var done = function () {
      img.classList.remove("stale");
      lock();
    };
    img.addEventListener("load", function () {
      done();
      prefetch(img.closest("form"));
    });
    img.addEventListener("error", function () {
      done();
      img.dataset.failed = "1";
    });
  });
  previews();
  boxes.forEach(function (b) {
    b.addEventListener("click", function (ev) {
      if (locked()) ev.preventDefault();
    });
    b.addEventListener("change", function () {
      boxes.forEach(function (o) {
        o.checked = b.checked;
      });
      try {
        localStorage.setItem("butaca.wrapped.hideNames", b.checked ? "1" : "0");
      } catch (e) {}
      files = {}; // the redrawn preview may show newer data than these
      previews();
      lock();
    });
  });

  // Sharing: the pictures fetched so far, by address.
  var files = {};
  var name = function (r, url) {
    var m = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") || "");
    return m ? m[1] : url.split("?")[0].split("/").pop();
  };
  var get = function (url) {
    return fetch(url, { credentials: "same-origin" }).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.blob().then(function (b) {
        return new File([b], name(r, url), { type: b.type });
      });
    });
  };
  var fetchFile = function (url) {
    if (files[url]) return files[url];
    var got = get(url);
    files[url] = got;
    got.catch(function () {
      if (files[url] === got) delete files[url];
    });
    return got;
  };
  var probe = typeof File === "function" && [new File([""], "x.jpg", { type: "image/jpeg" })];
  var canShare = function (list) {
    try {
      return !!(navigator.canShare && navigator.share && navigator.canShare({ files: list }));
    } catch (e) {
      return false;
    }
  };
  var shareOne = probe && canShare(probe);
  var shareMany = probe && canShare(probe.concat(probe));
  if (shareOne) each(page.querySelectorAll("form[data-share] button:not([data-share-all])"), function (b) {
    b.textContent = page.dataset.shareLabel;
  });
  if (shareMany) each(page.querySelectorAll("[data-share-all]"), function (b) {
    b.textContent = page.dataset.shareAllLabel;
  });
  each(deck.querySelectorAll("details"), function (d) {
    d.addEventListener("toggle", function () {
      var form = d.querySelector("form[data-share]");
      preview(form);
      lock();
      time();
      prefetch(form);
    });
  });
  var save = function (f) {
    var a = document.createElement("a");
    a.href = URL.createObjectURL(f);
    a.download = f.name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(function () {
      URL.revokeObjectURL(a.href);
    }, 40000);
  };
  var shared = function (list, fallback, idle) {
    navigator.share({ files: list }).then(idle, function (e) {
      if (e && e.name === "AbortError") return idle();
      fallback();
    });
  };
  // Capturing, so app.js doesn't take a download for a page loading.
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    if (form.dataset.share === undefined) return;
    ev.preventDefault();
    if (form.dataset.sent) return;
    form.dataset.sent = "1";
    lock();
    var button = ev.submitter || form.querySelector("button");
    window.butaca.busy(button, true);
    var idle = function () {
      delete form.dataset.sent;
      lock();
      window.butaca.busy(button, false);
    };
    var one = button.dataset.shareAll === undefined;
    var url = withNames(form, one ? form.action : button.formAction);
    var download = function () {
      (one ? fetchFile : get)(url).then(function (f) {
        save(f);
        idle();
      }, function () {
        idle();
        location.assign(url);
      });
    };
    if (one) {
      if (!shareOne) return download();
      fetchFile(url).then(function (f) {
        shared([f], download, idle);
      }, download);
      return;
    }
    if (!shareMany) return download();
    // One at a time, as the server draws one or two at once; the share
    // menu needs a recent tap, so past a few seconds it's the zip (the
    // pictures fetched so far stay, for the next tap).
    var list = [];
    var over = false;
    var finish = function (all) {
      if (over) return;
      over = true;
      clearTimeout(slow);
      if (all && canShare(list)) shared(list, download, idle);
      else download();
    };
    var slow = setTimeout(finish, 4000);
    var urls = [].map.call(page.querySelectorAll("form[data-share]"), function (f) {
      return withNames(f, f.action);
    });
    urls.reduce(function (done, one) {
      return done.then(function () {
        if (over) throw new Error("slow");
        return fetchFile(one).then(function (f) {
          list.push(f);
        });
      });
    }, Promise.resolve()).then(function () {
      finish(true);
    }, function () {
      finish(false);
    });
  }, true);
})();
