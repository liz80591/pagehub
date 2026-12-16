// pagehub admin UI helpers. No inline handlers: the admin CSP forbids them.
(function () {
  "use strict";
  function fmt(d) {
    var p = function (n) { return (n < 10 ? "0" : "") + n; };
    return d.getFullYear() + "-" + p(d.getMonth() + 1) + "-" + p(d.getDate()) + " " + p(d.getHours()) + ":" + p(d.getMinutes());
  }
  document.querySelectorAll("time[datetime]").forEach(function (el) {
    var d = new Date(el.getAttribute("datetime"));
    if (!isNaN(d)) el.textContent = fmt(d);
  });
  document.addEventListener("click", function (ev) {
    var b = ev.target.closest("[data-copy]");
    if (!b) return;
    ev.preventDefault();
    var text = b.getAttribute("data-copy");
    var done = function () { var t = b.textContent; b.textContent = "已複製"; setTimeout(function () { b.textContent = t; }, 1200); };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(done);
    } else {
      var ta = document.createElement("textarea");
      ta.value = text; document.body.appendChild(ta); ta.select();
      try { document.execCommand("copy"); done(); } finally { document.body.removeChild(ta); }
    }
  });
  document.addEventListener("submit", function (ev) {
    var f = ev.target;
    var msg = f.getAttribute("data-confirm");
    if (msg && !window.confirm(msg)) { ev.preventDefault(); return; }
    f.querySelectorAll("button[type=submit],button:not([type])").forEach(function (b) { b.disabled = true; });
  });
})();
// AI page: install-command tabs.
(function () {
  "use strict";
  var tabs = document.querySelectorAll(".tab[data-tab]");
  if (!tabs.length) return;
  tabs.forEach(function (t) {
    t.addEventListener("click", function () {
      var k = t.getAttribute("data-tab");
      tabs.forEach(function (o) { o.classList.toggle("on", o === t); });
      document.querySelectorAll("[data-pane]").forEach(function (p) { p.classList.toggle("hidden", p.getAttribute("data-pane") !== k); });
      document.querySelectorAll("[data-copy-" + k + "]").forEach(function (b) { b.setAttribute("data-copy", b.getAttribute("data-copy-" + k)); });
    });
  });
})();
