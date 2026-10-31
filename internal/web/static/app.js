"use strict";
// Butaca works without JavaScript. This script installs the service worker,
// tells the server the device's time zone (in the "tz" cookie), so
// "today" is the date where the user is, not where the server is, brings
// a strip's current tab into view, and lets the rows of a backlog or a
// year ranking be dragged (the buttons do the same without it).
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
  // A strip that scrolls sideways shows its current tab: centre it.
  Array.prototype.forEach.call(document.querySelectorAll("nav.strip [aria-current]"), function (a) {
    var nav = a.parentNode, r = a.getBoundingClientRect(), n = nav.getBoundingClientRect();
    nav.scrollLeft += r.left - n.left - (n.width - r.width) / 2;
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
