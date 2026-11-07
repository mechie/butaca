"use strict";
// Butaca works without JavaScript. This script installs the service worker,
// tells the server the device's time zone (in the "tz" cookie), so
// "today" is the date where the user is, not where the server is, brings
// a strip's current tab into view, fits forms' fields to the types picked,
// saves settings as they change, lets the rows of a backlog or a
// year ranking be dragged (the buttons do the same without it), and
// fills in a slow provider's search results (a link does without it).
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
  // A provider is still searching: fetch the page until it has answered.
  // New rows go at the end, so nothing moves under a thumb about to tap.
  if (document.querySelector("[data-search-pending]")) {
    var searchTries = 0;
    var showAgain = function () {
      var a = document.querySelector("[data-search-again]");
      if (a) a.hidden = false;
    };
    var fillResults = function (doc) {
      var here = document.querySelector("[data-search-results]"), there = doc.querySelector("[data-search-results]");
      var list = here.querySelector(".results");
      if (!list || !list.children.length) {
        here.replaceWith(document.adoptNode(there));
        return;
      }
      var shown = {};
      Array.prototype.forEach.call(list.children, function (li) { shown[li.dataset.result] = true; });
      Array.prototype.forEach.call(there.querySelectorAll("[data-result]"), function (li) {
        if (!shown[li.dataset.result]) list.appendChild(document.adoptNode(li));
      });
      var pager = here.querySelector(".pager"), newPager = there.querySelector(".pager");
      if (pager) pager.remove();
      if (newPager) here.appendChild(document.adoptNode(newPager));
    };
    var pollSearch = function () {
      fetch(location.href).then(function (r) {
        if (!r.ok) throw new Error(r.status);
        return r.text();
      }).then(function (text) {
        var doc = new DOMParser().parseFromString(text, "text/html");
        document.querySelector("[data-search-status]").replaceWith(document.adoptNode(doc.querySelector("[data-search-status]")));
        fillResults(doc);
        if (!document.querySelector("[data-search-pending]")) return;
        if (++searchTries < 20) {
          document.querySelector("[data-search-again]").hidden = true;
          setTimeout(pollSearch, 1000);
        } else {
          showAgain();
        }
      }).catch(showAgain);
    };
    document.querySelector("[data-search-again]").hidden = true;
    pollSearch();
  }
  // A strip that scrolls sideways shows its current tab: centre it.
  Array.prototype.forEach.call(document.querySelectorAll("nav.strip [aria-current]"), function (a) {
    var nav = a.parentNode, r = a.getBoundingClientRect(), n = nav.getBoundingClientRect();
    nav.scrollLeft += r.left - n.left - (n.width - r.width) / 2;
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
  var list = document.querySelector("ol[data-reorder]");
  if (list && window.fetch) {
    reorder(list);
  }
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/sw.js");
  }

  // Drag a row by its handle; on drop, tell the server which row it now
  // sits above, at the row's data-move URL. Pointer events cover touch and mouse. The list captures
  // the pointer, not the handle: moving the row in the DOM would release
  // the handle's capture and lose the rest of the gesture.
  function reorder(list) {
    var rows = function () {
      return Array.prototype.slice.call(list.querySelectorAll("li[data-id]"));
    };
    rows().forEach(function (li) {
      var h = document.createElement("span");
      h.className = "handle";
      h.setAttribute("aria-hidden", "true");
      h.textContent = "\u283f";
      li.insertBefore(h, li.firstChild);
      h.addEventListener("pointerdown", function (ev) {
        drag(ev, li);
      });
    });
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
          list.insertBefore(li, e.clientY < b.top + b.height / 2 ? r : r.nextSibling);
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
        var body = new URLSearchParams({ js: "1" });
        if (next && next.dataset.id) {
          body.set("before", next.dataset.id);
        } else {
          body.set("move", "bottom");
        }
        fetch(li.dataset.move, { method: "POST", body: body, credentials: "same-origin" })
          .then(function (r) {
            if (!r.ok) throw new Error(r.status);
            rows().forEach(function (r, i) {
              r.querySelectorAll("button[value=top], button[value=up]").forEach(function (b) {
                b.disabled = i === 0;
              });
            });
          })
          .catch(function () {
            location.reload();
          });
      }
      list.addEventListener("pointermove", move);
      list.addEventListener("pointerup", end);
      list.addEventListener("pointercancel", end);
    }
  }
})();
