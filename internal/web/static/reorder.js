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
    // Beside a form, whose page can't reload without losing what's typed.
    var beside = !!document.querySelector("main form[data-task]");
    // Drops reach the server one at a time, in the order they were made.
    var dropped = Promise.resolve();
    var waiting = [];
    var unsaved = 0; // those waiting and those on their way, but for any given up on
    var made = 0; // all of them so far
    var skips = 0; // times one was given up on
    var stale = false; // one failed, so the list may not be as it's saved
    var untold = false; // … and it hasn't been said
    var asks = 0; // times asSaved has asked for the page
    var leaving = false;
    function save(move) {
      var mine = skips;
      return fetch(move.url, {
        method: "POST", body: new URLSearchParams(move.body), credentials: "same-origin", keepalive: true, headers: { "Butaca-Go": "1" },
      }).then(function (r) {
        // One given up on comes among others, and the rows may be new.
        if (!r.ok || mine !== skips) throw new Error(r.status);
        // As on the server, whichever others fail.
        saved.splice(saved.indexOf(move.li), 1);
        saved.splice(move.above ? saved.indexOf(move.above) : saved.length, 0, move.li);
      }).catch(function () {
        stale = true;
        if (mine === skips) untold = true;
      }).then(function () {
        try {
          sessionStorage.setItem("changed", String(Date.now()));
        } catch (e) {}
        if (beside) B.drew();
        if (mine === skips) unsaved--; // one given up on isn't counted
        if (unsaved) return;
        window.removeEventListener("beforeunload", leave);
        B.drops = null;
        // Later when leaving, as it would cancel that; by then the page is
        // gone, unless leaving was called off.
        if (stale) setTimeout(recover, leaving ? 5000 : 0);
      });
    }
    // recover draws the list as the server has it, unless a drop on its way
    // is going to: beside a form on its own, else with the page.
    function recover() {
      if (!stale || unsaved) return;
      if (beside) asSaved();
      else if (list.querySelector(".dragging")) setTimeout(recover, 500);
      else location.reload();
    }
    // asSaved draws the list alone as the server has it, or if it can't be
    // reached as it last was (until the next drop that's saved, which asks
    // again), once no row is being dragged or saved; and says so, if a drop
    // wasn't saved after all.
    function asSaved() {
      var tell = function (what) {
        if (untold) B.say(what);
        untold = false;
      };
      var moving = function () {
        return unsaved || list.querySelector(".dragging");
      };
      var menu = function (li) { return li.querySelector(".row-menu[open]"); };
      var order = function () {
        return rows().map(function (li) { return li.dataset.id; }).join();
      };
      if (moving()) {
        setTimeout(function () { asSaved(); }, 500);
        return;
      }
      // A drop made meanwhile isn't in the page that comes.
      var before = made, mine = ++asks;
      B.fetchPage(location.href, 5000).then(function (doc) {
        if (mine !== asks) return;
        var there = doc.querySelector("ol[data-reorder]");
        if (!there) throw new Error("no list");
        if (moving() || made !== before) return asSaved();
        stale = false;
        var shown = order(), at = document.activeElement;
        var on = list.contains(at) && at.closest("li").dataset.id;
        var open = rows().filter(menu).map(function (li) { return li.dataset.id; });
        list.textContent = "";
        B.each(there.children, function (li) {
          list.appendChild(document.adoptNode(li));
        });
        saved = rows();
        saved.forEach(function (li) {
          if (open.indexOf(li.dataset.id) >= 0) li.querySelector(".row-menu").open = true;
          if (li.dataset.id === on) B.refocus(at, li);
        });
        if (order() === shown) untold = false;
        tell(document.body.dataset.failed);
      }).catch(function (err) {
        if (err.message === "moved" || mine !== asks) return;
        if (moving() || made !== before) return asSaved();
        var at = list.contains(document.activeElement) && document.activeElement;
        saved.forEach(function (li) {
          list.appendChild(li);
        });
        if (at) at.focus({ preventScroll: true });
        ends();
        tell(document.body.dataset.offline);
      });
    }
    // ends turns off, on the first row alone, the buttons that move up.
    function ends() {
      rows().forEach(function (r, i) {
        r.querySelectorAll("button[value=top], button[value=up]").forEach(function (b) {
          b.disabled = i === 0;
        });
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
      if (B.drops) B.drops = dropped; // should the page stay after all
    }
    window.addEventListener("pagehide", leave);
    window.addEventListener("pageshow", function (ev) {
      if (!ev.persisted) return;
      leaving = false;
      recover();
    });
    // queue sends a drop once those before it are answered, unless it has
    // been queued again meanwhile (skipDrop).
    function queue(drop) {
      var mine = skips;
      dropped = dropped.then(function () {
        return mine === skips && waiting[0] === drop ? save(waiting.shift()) : null; // or leave sent it
      });
      if (beside) B.drops = dropped;
    }
    // One that's never answered is given up on: those behind it, and those
    // to come, don't wait for it. It may be saved yet, so the list is drawn
    // again once they are, or (unskip) if the page isn't left after all.
    if (beside) {
      B.skipDrop = function () {
        skips++;
        stale = true;
        dropped = Promise.resolve();
        B.drops = null;
        unsaved = waiting.length;
        if (!unsaved) window.removeEventListener("beforeunload", leave);
        waiting.forEach(queue);
      };
      B.unskip = function () {
        untold = false; // Save says it failed
        if (stale && !unsaved) asSaved();
      };
    }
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
    var saved = rows(); // in the order last saved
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
        ends();
        var drop = { url: li.dataset.move, body: body, li: li, above: next && next.dataset.id ? next : null };
        waiting.push(drop);
        unsaved++;
        made++;
        window.addEventListener("beforeunload", leave);
        queue(drop);
      }
      list.addEventListener("pointermove", move);
      list.addEventListener("pointerup", end);
      list.addEventListener("pointercancel", end);
    }
  }
})();
