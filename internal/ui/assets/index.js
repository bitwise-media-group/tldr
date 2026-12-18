/*
 * Copyright 2026 BitWise Media Group Ltd
 * SPDX-License-Identifier: MIT
 *
 * The directory's behaviour, on top of the server-rendered A to Z list:
 *   - the address search: type a site's name or anything it covers; "/"
 *     focuses it from anywhere, arrow keys pick a match, Enter opens it,
 *     Escape clears it;
 *   - the order (A to Z, or recently published, grouped by age) and the
 *     Stale filter;
 *   - the History drawer: a site's deploys from /_/sites/<site>/deploys.json,
 *     site.json's pointer beside the live one, what cleanup keeps, and the
 *     commands to roll back. It only ever writes out commands; it never moves
 *     a pointer itself.
 */
(function () {
  "use strict";

  var DAY = 864e5;
  var dir = document.getElementById("tldr-dir");
  var input = document.getElementById("tldr-q");
  var clear = document.getElementById("tldr-clear");
  var hint = document.getElementById("tldr-hint");
  var count = document.getElementById("tldr-count");
  var recent = document.getElementById("tldr-recent");
  var none = document.getElementById("tldr-none");
  var items = Array.prototype.slice.call(dir.querySelectorAll("li[data-name]"));
  var total = items.length;

  // Each highlightable element's text, so a search can redraw its marks.
  items.forEach(function (li) {
    li.querySelectorAll("[data-hit]").forEach(function (el) {
      el.dataset.text = el.textContent;
    });
  });
  document.getElementById("tldr-controls").hidden = false;
  dir.querySelectorAll("[data-history]").forEach(function (b) {
    b.hidden = false;
  });

  var state = { q: "", sort: "name", stale: false, active: 0 };
  var shown = [];

  function esc(s) {
    return s.replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  function mark(text, q) {
    if (!q) return esc(text);
    var lower = text.toLowerCase();
    var out = "";
    var at = 0;
    for (var i = lower.indexOf(q); i >= 0; i = lower.indexOf(q, at)) {
      out += esc(text.slice(at, i)) + '<mark class="tldr-hit">' + esc(text.slice(i, i + q.length)) + "</mark>";
      at = i + q.length;
    }
    return out + esc(text.slice(at));
  }

  function letter(title) {
    var c = title.charAt(0);
    return /[a-z]/i.test(c) ? c.toUpperCase() : "#";
  }

  function groups(list, now) {
    if (state.q) return [{ key: "Matches", word: true, items: list }];
    if (state.sort === "name") {
      var out = [];
      list.forEach(function (li) {
        var k = letter(li.dataset.title);
        if (!out.length || out[out.length - 1].key !== k) out.push({ key: k, items: [] });
        out[out.length - 1].items.push(li);
      });
      return out;
    }
    var buckets = [
      ["Today", 1],
      ["This week", 7],
      ["This month", 30],
      ["Earlier", 90],
      ["Not republished in 90 days", Infinity],
    ].map(function (b, i) {
      return { key: b[0], max: b[1], word: true, stale: i === 4, items: [] };
    });
    list.forEach(function (li) {
      var days = (now - Number(li.dataset.updated)) / DAY;
      for (var i = 0; i < buckets.length; i++) {
        if (days < buckets[i].max) {
          buckets[i].items.push(li);
          break;
        }
      }
    });
    return buckets.filter(function (b) {
      return b.items.length;
    });
  }

  function render() {
    var q = state.q;
    var list = items.filter(function (li) {
      return (!q || li.dataset.search.indexOf(q) >= 0) && (!state.stale || li.hasAttribute("data-stale"));
    });
    list.sort(
      state.sort === "name"
        ? function (a, b) {
            return a.dataset.title.toLowerCase().localeCompare(b.dataset.title.toLowerCase());
          }
        : function (a, b) {
            return Number(b.dataset.updated) - Number(a.dataset.updated);
          },
    );
    // A typed path prefix floats the site it names to the top.
    if (q) {
      list.sort(function (a, b) {
        return (b.dataset.name.indexOf(q) === 0 ? 1 : 0) - (a.dataset.name.indexOf(q) === 0 ? 1 : 0);
      });
    }
    var gs = groups(list, Date.now());
    shown = [];
    dir.textContent = "";
    gs.forEach(function (g) {
      var sec = document.createElement("section");
      sec.className = "tldr-group";
      sec.setAttribute("aria-label", g.key);
      var h = document.createElement("h2");
      h.className = "tldr-group__key" + (g.word ? " tldr-group__key--word" : "") + (g.stale ? " tldr-group__key--stale" : "");
      h.textContent = g.key;
      var ul = document.createElement("ul");
      ul.className = "tldr-rows";
      g.items.forEach(function (li) {
        ul.appendChild(li);
        shown.push(li);
      });
      sec.appendChild(h);
      sec.appendChild(ul);
      dir.appendChild(sec);
    });
    items.forEach(function (li) {
      li.querySelectorAll("[data-hit]").forEach(function (el) {
        el.innerHTML = mark(el.dataset.text, q);
      });
    });
    state.active = Math.min(state.active, Math.max(shown.length - 1, 0));
    paintActive();

    count.textContent = q || state.stale ? shown.length + " of " + total + " sites" : total + (total === 1 ? " site" : " sites");
    recent.hidden = !!q;
    clear.hidden = !input.value;
    none.hidden = shown.length > 0;
    document.getElementById("tldr-none-q").textContent = input.value.trim();
    document.querySelectorAll("[data-sort]").forEach(function (b) {
      b.setAttribute("aria-pressed", String(b.dataset.sort === state.sort));
    });
    document.querySelectorAll("[data-stale]").forEach(function (b) {
      b.setAttribute("aria-pressed", String((b.dataset.stale === "only") === state.stale));
    });
  }

  function paintActive() {
    var current = state.q ? shown[state.active] : null;
    items.forEach(function (li) {
      var row = li.firstElementChild;
      if (li === current) row.setAttribute("data-active", "true");
      else row.removeAttribute("data-active");
    });
    hint.textContent = "";
    if (current) {
      hint.append("Enter opens ");
      var s = document.createElement("strong");
      s.textContent = current.dataset.path;
      hint.append(s, ". Arrow keys pick another match.");
      input.setAttribute("aria-activedescendant", current.id);
      current.scrollIntoView({ block: "nearest" });
    } else {
      input.removeAttribute("aria-activedescendant");
      if (state.q) hint.textContent = "No site matches. Try fewer letters, or part of a description.";
    }
  }

  input.addEventListener("input", function () {
    state.q = input.value.trim().toLowerCase().replace(/^\/+/, "");
    state.active = 0;
    render();
  });
  input.addEventListener("keydown", function (e) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      state.active = Math.min(state.active + 1, shown.length - 1);
      paintActive();
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      state.active = Math.max(state.active - 1, 0);
      paintActive();
    } else if (e.key === "Enter" && state.q && shown[state.active]) {
      window.location.href = shown[state.active].dataset.path;
    } else if (e.key === "Escape") {
      input.value = "";
      input.dispatchEvent(new Event("input"));
    }
  });
  clear.addEventListener("click", function () {
    input.value = "";
    input.dispatchEvent(new Event("input"));
    input.focus();
  });
  document.getElementById("tldr-reset").addEventListener("click", function () {
    input.value = "";
    state.stale = false;
    input.dispatchEvent(new Event("input"));
  });
  document.querySelectorAll("[data-sort]").forEach(function (b) {
    b.addEventListener("click", function () {
      state.sort = b.dataset.sort;
      render();
    });
  });
  document.querySelectorAll("[data-stale]").forEach(function (b) {
    b.addEventListener("click", function () {
      state.stale = b.dataset.stale === "only";
      render();
    });
  });
  document.addEventListener("keydown", function (e) {
    var t = document.activeElement;
    if (e.key !== "/" || drawer || (t && /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
    e.preventDefault();
    input.focus();
  });

  // ---------- the History drawer ----------
  var drawer = null;

  var STATE = {
    partial: "Newer than the live deploy and never pointed at: an upload in flight, or one that failed.",
    live: "Live. site.json points here.",
    kept: "Kept for rollback.",
    older: "A rollback target.",
    gone: "Deleted by the next cleanup.",
  };
  var MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  function when(iso) {
    var d = new Date(iso);
    var p = function (n) {
      return String(n).padStart(2, "0");
    };
    return d.getUTCDate() + " " + MONTHS[d.getUTCMonth()] + " " + d.getUTCFullYear() + ", " + p(d.getUTCHours()) + ":" + p(d.getUTCMinutes()) + " UTC";
  }

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  var ICON_COPY =
    '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>';
  var ICON_CHECK =
    '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>';
  var ICON_X =
    '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg>';

  function code(text, copy) {
    var box = el("div", "tldr-code");
    if (copy) {
      var b = el("button", "tldr-icon-btn tldr-code__copy");
      b.type = "button";
      b.setAttribute("aria-label", "Copy");
      b.innerHTML = ICON_COPY;
      b.addEventListener("click", function () {
        if (navigator.clipboard) navigator.clipboard.writeText(text);
        b.innerHTML = ICON_CHECK;
        b.setAttribute("aria-label", "Copied");
        setTimeout(function () {
          b.innerHTML = ICON_COPY;
          b.setAttribute("aria-label", "Copy");
        }, 1400);
      });
      box.appendChild(b);
    }
    var pre = el("pre");
    pre.textContent = text;
    box.appendChild(pre);
    return box;
  }

  function closeDrawer() {
    if (!drawer) return;
    drawer.scrim.remove();
    drawer.aside.remove();
    document.removeEventListener("keydown", drawer.onKey);
    if (drawer.back) drawer.back.focus();
    drawer = null;
  }

  function openDrawer(li, button) {
    closeDrawer();
    var scrim = el("div", "tldr-scrim");
    var aside = el("aside", "tldr-drawer");
    aside.setAttribute("role", "dialog");
    aside.setAttribute("aria-modal", "true");
    aside.setAttribute("aria-labelledby", "tldr-history-title");

    var head = el("div", "tldr-drawer__head");
    var titles = el("div");
    titles.style.flex = "1";
    titles.style.minWidth = "0";
    var h2 = el("h2", null, li.dataset.title);
    h2.id = "tldr-history-title";
    titles.append(h2, el("p", null, li.dataset.path));
    var open = el("a", "tldr-btn tldr-btn--primary", "Open site");
    open.href = li.dataset.path;
    var close = el("button", "tldr-icon-btn");
    close.type = "button";
    close.setAttribute("aria-label", "Close");
    close.innerHTML = ICON_X;
    close.addEventListener("click", closeDrawer);
    head.append(titles, open, close);

    var body = el("div", "tldr-drawer__body");
    body.append(el("p", "tldr-drawer__note", "Loading the deploys…"));
    aside.append(head, body);
    scrim.addEventListener("click", closeDrawer);
    document.body.append(scrim, aside);

    var onKey = function (e) {
      if (e.key === "Escape") closeDrawer();
      // Keep Tab inside the drawer.
      if (e.key === "Tab") {
        var f = aside.querySelectorAll("a[href], button:not([disabled])");
        var first = f[0];
        var last = f[f.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    document.addEventListener("keydown", onKey);
    drawer = { scrim: scrim, aside: aside, onKey: onKey, back: button };
    close.focus();

    fetch("/_/sites/" + encodeURIComponent(li.dataset.name) + "/deploys.json", {
      credentials: "same-origin",
      headers: { Accept: "application/json" },
    })
      .then(function (r) {
        if (!r.ok) throw new Error(r.status === 401 ? "Your sign-in has expired. Reload the page to sign in again." : "The server answered " + r.status + ".");
        return r.json();
      })
      .then(function (data) {
        if (!drawer || drawer.aside !== aside) return;
        fill(body, data);
      })
      .catch(function (err) {
        if (!drawer || drawer.aside !== aside) return;
        body.textContent = "";
        body.append(el("p", "tldr-drawer__note", "Couldn’t load the deploys. " + err.message));
      });
  }

  function fill(body, data) {
    body.textContent = "";
    body.append(el("h3", null, "Deploys"));
    var note =
      "Newest first. Each publish uploads a whole new deploy, then moves the pointer in one write." +
      (data.keep >= 0 ? " Cleanup keeps the live deploy and the newest " + data.keep + " others." : "");
    body.append(el("p", "tldr-drawer__note", note));

    var ledger = el("ol", "tldr-ledger");
    var rollback = el("div");
    var pressed = null;
    data.deploys.forEach(function (d) {
      var row = el("li", "tldr-deploy tldr-deploy--" + d.state);
      var ptr = el("span", "tldr-deploy__ptr");
      ptr.setAttribute("aria-hidden", "true");
      if (d.state === "live") {
        ptr.innerHTML = 'site.json<svg width="10" height="10" viewBox="0 0 10 10"><path d="M1 1 8 5 1 9Z" fill="currentColor"/></svg>';
      }
      row.append(
        ptr,
        el("span", "tldr-deploy__when", when(d.time)),
        el("span", "tldr-deploy__id", d.id),
        el("span", "tldr-deploy__state", STATE[d.state] || ""),
      );
      if (d.rollback && data.rollback) {
        var act = el("span", "tldr-deploy__act");
        var b = el("button", "tldr-btn", "Roll back here");
        b.type = "button";
        b.setAttribute("aria-pressed", "false");
        b.addEventListener("click", function () {
          if (pressed) pressed.setAttribute("aria-pressed", "false");
          rollback.textContent = "";
          if (pressed === b) {
            pressed = null;
            return;
          }
          pressed = b;
          b.setAttribute("aria-pressed", "true");
          var sha = d.id.slice(d.id.indexOf("-") + 1);
          rollback.append(
            el("h3", null, "Roll back to " + sha),
            el(
              "p",
              "tldr-drawer__note",
              "Point site.json at the older deploy. Every replica serves it within the pointer TTL, and cleanup never deletes the live deploy, however old it is.",
            ),
            code(data.rollback.split("{deploy}").join(d.id), true),
          );
        });
        act.append(b);
        row.append(act);
      }
      ledger.append(row);
    });
    body.append(ledger, rollback);

    body.append(el("h3", null, "site.json"));
    if (data.pointer_key) {
      var key = el("p", "tldr-drawer__note");
      key.append(el("code", null, data.pointer_key));
      body.append(key);
    }
    body.append(code(JSON.stringify(data.pointer, null, 2), false));
  }

  dir.addEventListener("click", function (e) {
    var b = e.target.closest("[data-history]");
    if (!b) return;
    openDrawer(b.closest("li[data-name]"), b);
  });
})();
