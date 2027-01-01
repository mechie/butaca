"use strict";
// People fields as chips (app.js has what the scripts share).
(function () {
  var B = window.butaca;
  var each = B.each, icon = B.icon, paths = B.paths;
  var popups = 0;
  B.enhancers.push(peopleFields);
  peopleFields(document);
  // A field that names people (data-people="role") becomes chips, one
  // per person. Typing suggests people and aliases (an alias for several
  // people becomes a chip for each) and says when a name would be someone
  // new; the empty field offers the role's usual picks. The form still
  // sends one comma-separated field, as it does without JavaScript, and
  // the server reads the names the same way.
  function peopleFields(scope) {
    each(scope.querySelectorAll("input[data-people]"), peopleField);
  }

  function peopleField(input) {
    var list = document.getElementById(input.getAttribute("list"));
    if (!list || input.dataset.chips) return;
    input.dataset.chips = "1";
    // As the server compares names (store.SameName): capital by capital, so
    // that ς is σ, but ß isn't ss, nor ı an i (ﬅ and ﬆ share a capital).
    var one = function (was, s) { return Array.from(s).length === 1 ? s : was; };
    var low = function (s) {
      return Array.from(s.trim().replace(/\s+/g, " ").normalize("NFD"), function (c) {
        if (c === "ı") return c;
        if (c === "ﬆ") return "ﬅ";
        c = one(c, c.toUpperCase());
        return one(c, c.toLowerCase());
      }).join("").normalize();
    };
    // As names are looked for: without their accents, or the dot in
    // "Marcel·la". Two names alike so are still two people's.
    var plain = function (s) {
      return low(s).normalize("NFD").replace(/[\u0300-\u036f·]/g, "") || low(s);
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
    // The very name comes before one with other capitals, which two people
    // saved apart can differ by.
    var personFor = function (s) {
      var alike = people.filter(function (p) { return low(p) === low(s); });
      s = s.trim().replace(/\s+/g, " ");
      return alike.indexOf(s) < 0 ? alike[0] : s;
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
      return chosen.some(function (c) { return c.name === name; });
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
    var names = function () {
      return chosen.map(function (c) { return c.name; }).concat(input.value.trim() || []).join(", ");
    };
    // Untouched, the field is sent as it came: its chips can read a name in
    // it as two, or as an alias.
    var came = input.value, touched = false;
    if (input.form) {
      input.form.addEventListener("formdata", function (ev) {
        if (input.disabled) return;
        ev.formData.set(input.name, touched || input.value.trim() ? names() : came);
      });
    }
    var drawChips = function () {
      chips.textContent = "";
      chosen.forEach(function (c, i) {
        var chip = document.createElement("span");
        chip.className = "chip removable person-chip" + (c.isNew ? " new" : "") + (c.again ? " again" : "");
        chip.dataset.hook = c.isNew ? "new-person-chip" : "person-chip";
        c.again = false;
        var name = document.createElement("span");
        name.className = "clip";
        name.textContent = c.name;
        chip.appendChild(name);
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
        x.appendChild(icon(paths.close));
        x.addEventListener("click", function () {
          chosen.splice(i, 1);
          touched = true;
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
        var c = chosen.filter(function (c) { return c.name === name || c.isNew && low(c.name) === low(name); })[0];
        if (c) {
          c.again = true;
        } else {
          chosen.push({ name: name, isNew: !!o.isNew });
          touched = true;
        }
      });
      drawChips();
    };

    var options = [], active = -1, drawn; // drawn: the text options are for
    var starts = function (s, q) {
      return plain(s).split(" ").concat(plain(s)).some(function (w) { return w.indexOf(q) === 0; });
    };
    var suggest = function (text) {
      if (/ and | & |[\/+]/.test(text)) return [];
      var q = low(text), out = [];
      // How near a name is to the one typed: 3 the very same, 2 in other
      // capitals, 1 with other accents, 0 longer.
      var near = function (s) {
        return s === text ? 3 : low(s) === q ? 2 : plain(s) === plain(q) ? 1 : 0;
      };
      var known = aliasFor(text) || personFor(text) || chosen.some(function (c) { return near(c.name) >= 2; });
      // Someone with a chip already is offered only when they're the one
      // typed: picking them shows their chip, where leaving them out would
      // pick the next name that starts the same.
      var offer = function (o, typed) {
        o.near = near(typed);
        if (o.names.every(has) && o.near < (known ? 2 : 1)) return;
        // A name is offered once: whoever it's nearer to as typed, else as
        // the server reads it, an alias for several people before a person.
        var same = out.filter(function (p) {
          return p.label === o.label || (p.alias || o.alias) && low(p.label) === low(o.label);
        })[0];
        if (!same) out.push(o);
        else if (!o.alias && !same.alias) same.near = Math.max(same.near, o.near);
        else if (o.near > same.near || o.near === same.near && o.alias) out[out.indexOf(same)] = o;
      };
      // An alias for one person suggests that person.
      aliases.forEach(function (a) {
        if (!starts(a.label, plain(q))) return;
        if (a.names.length === 1) offer({ label: a.names[0], names: a.names }, a.label);
        else offer({ label: a.label, names: a.names, alias: true }, a.label);
      });
      // Of people named as typed, only the one it's read as.
      people.forEach(function (p) {
        if (starts(p, plain(q)) && (low(p) !== q || !aliasFor(text) && p === personFor(text))) offer({ label: p, names: [p] }, p);
      });
      chosen.forEach(function (c) {
        if (c.isNew) offer({ label: c.name, names: [c.name] }, c.name);
      });
      var rank = function (o) {
        var u = usual.indexOf(o.label);
        return o.near * -1000 + (u < 0 ? usual.length : u);
      };
      out = out.map(function (o, i) { return [rank(o), i, o]; }).sort(function (a, b) {
        return a[0] - b[0] || a[1] - b[1];
      }).map(function (x) { return x[2]; }).slice(0, 6);
      if (!known) out.push(exact(text));
      return out;
    };
    var draw = function () {
      var text = input.value.trim();
      var typed = text !== "";
      drawn = text;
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
          el.appendChild(icon(paths.plus));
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
    // Typed names end at a comma, which picks as Enter does; pasted lists
    // come apart the same way.
    var split = function () {
      var parts = input.value.split(/[,;]/);
      if (parts.length < 2) return;
      var last = parts.pop();
      if (parts.length === 1 && !last.trim() && drawn === parts[0].trim() && options[active]) {
        add(options[active]);
      } else {
        addTyped(parts.join(","));
      }
      input.value = last.replace(/^\s+/, "");
    };
    input.addEventListener("input", function () {
      split();
      active = input.value.trim() ? 0 : -1;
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
        touched = true;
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
    input.addEventListener("focus", function () {
      active = input.value.trim() ? 0 : -1;
      draw();
    });
    // What's typed and left is sent as it is. Turning it into chips here
    // would move the page under the finger that's tapping Save.
    input.addEventListener("blur", function () {
      active = -1;
      pop.hidden = true;
      input.setAttribute("aria-expanded", "false");
    });

    addTyped(came);
    input.value = "";
    drawChips();
    touched = false;
  }
})();
