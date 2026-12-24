"use strict";
// Lists sorted by hand (app.js has what the scripts share).
(function () {
  var B = window.butaca;
  var still = B.still;
  if (window.fetch) {
    document.querySelectorAll("ol[data-reorder]").forEach(reorder);
  }
  // Drag a row by its handle; on drop, tell the server which row it now
  // sits above (or, at the end of a list still growing, below), at the
  // row's data-move URL. Pointer events cover touch and mouse. The list captures
  // the pointer, not the handle: moving the row in the DOM would release
  // the handle's capture and lose the rest of the gesture.
  function reorder(list) {
    // Drops reach the server one at a time, in the order they were made.
    var dropped = Promise.resolve();
    var waiting = [];
    var unsaved = 0; // those waiting and those on their way
    var stale = false; // one failed, so the list isn't as it's saved
    var leaving = false;
    function save(move) {
      return fetch(move.url, {
        method: "POST", body: new URLSearchParams(move.body), credentials: "same-origin", keepalive: true, headers: { "Butaca-Go": "1" },
      }).then(function (r) {
        if (!r.ok) throw new Error(r.status);
        try {
          sessionStorage.setItem("changed", String(Date.now()));
        } catch (e) {}
      }).catch(function () {
        stale = true;
      }).then(function () {
        if (--unsaved) return;
        window.removeEventListener("beforeunload", leave);
        // Later when leaving, as it would cancel that; by then the page is
        // gone, unless leaving was called off.
        if (stale) setTimeout(function () {
          if (!unsaved) location.reload();
        }, leaving ? 5000 : 0);
      });
    }
    // A page being left runs nothing later, so what waits its turn goes now.
    // Two sent at once may swap, which beats losing one. By pagehide the
    // browser may cancel them, but phones can skip beforeunload.
    // That one is listened to only while drops are being saved: Firefox
    // keeps no page that does for Back.
    function leave() {
      leaving = true;
      dropped = Promise.all([dropped].concat(waiting.splice(0).map(save)));
    }
    window.addEventListener("pagehide", leave);
    var rows = function () {
      return Array.prototype.slice.call(list.querySelectorAll("li[data-id]"));
    };
    // Every row gets a handle, also those a long list adds as it's
    // scrolled (app.js's grow).
    var handles = function () {
      rows().forEach(function (li) {
        if (li.querySelector(":scope > .handle")) return;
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
    };
    handles();
    if (window.MutationObserver) new MutationObserver(handles).observe(list, { childList: true });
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
        // Under the last row of a list that shows only its first rows,
        // the row goes after that one, not to the bottom of the rest.
        var prev = li.previousElementSibling;
        var more = list.parentNode.querySelector("a[data-grow]");
        var body = next && next.dataset.id ? { before: next.dataset.id }
          : more && prev && prev.dataset.id ? { after: prev.dataset.id } : { move: "bottom" };
        rows().forEach(function (r, i) {
          r.querySelectorAll("button[value=top], button[value=up]").forEach(function (b) {
            b.disabled = i === 0;
          });
        });
        var drop = { url: li.dataset.move, body: body };
        waiting.push(drop);
        unsaved++;
        window.addEventListener("beforeunload", leave);
        dropped = dropped.then(function () {
          return waiting[0] === drop ? save(waiting.shift()) : null; // or leave sent it
        });
      }
      list.addEventListener("pointermove", move);
      list.addEventListener("pointerup", end);
      list.addEventListener("pointercancel", end);
    }
  }
})();
