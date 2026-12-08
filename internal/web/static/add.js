"use strict";
// Add's search (app.js has what the scripts share).
(function () {
  var B = window.butaca;
  var root = B.root, each = B.each, busy = B.busy, fetchPage = B.fetchPage, redraw = B.redraw;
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
})();
