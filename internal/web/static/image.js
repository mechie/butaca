"use strict";
// Image fields and their framer (app.js has what the scripts share).
(function () {
  var B = window.butaca;
  var root = B.root, each = B.each, el = B.el, icon = B.icon, paths = B.paths;
  var lens = function () {
    return B.svg("circle", { cx: "11", cy: "11", r: "6.5" });
  };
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
    // What the field showed, put back when a pick is undone.
    var shown = Array.prototype.slice.call(now.childNodes);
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
      now.replaceChildren.apply(now, shown);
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
        now.replaceChildren.apply(now, shown);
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
      now.replaceChildren(c);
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
      var close = el("button", { type: "button", "class": "close" }, [icon(paths.close)]);
      var canvas = el("canvas", { tabindex: "0" });
      var range = el("input", { type: "range", min: "1", max: "4", step: "0.01", value: "1" });
      var alt = el("button", { type: "button", "class": "link alt" }), done = el("button", { type: "button", "class": "primary" });
      box.append(el("span", { "class": "grab" }), close,
        el("div", { "class": "sheet-body" }, [el("h2"), canvas, el("div", { "class": "zoom" }, [
          el("button", { type: "button", "data-z": "-1" }, [icon("M8 11h6M16 16l4 4", lens())]),
          range,
          el("button", { type: "button", "data-z": "1" }, [icon("M8 11h6M11 8v6M16 16l4 4", lens())]),
        ])]),
        el("div", { "class": "panel-foot" }, [alt, done]));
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
