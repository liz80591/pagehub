// Publish screen (§8.4): upload + analysis, folder tree, live path check,
// entry choice, publish. Served from 'self' (CSP: no inline script).
(function () {
  "use strict";
  var root = document.getElementById("publish");
  if (!root) return;
  var $ = function (id) { return document.getElementById(id); };
  var csrf = root.dataset.csrf;
  var viewBase = root.dataset.viewBase;
  var maxBytes = Number(root.dataset.maxMb) * 1024 * 1024;
  var lockedPath = root.dataset.lockedPath || "";
  var lockedRev = root.dataset.revision || "";

  var st = { upload: null, uploading: false, folder: "", check: null, seq: 0, busy: false, nodes: [] };
  var preFolder = new URLSearchParams(location.search).get("folder");
  if (preFolder) st.folder = preFolder;

  function fmtBytes(n) {
    if (n >= 1048576) return (n / 1048576).toFixed(1) + " MB";
    if (n >= 1024) return Math.round(n / 1024) + " KB";
    return n + " B";
  }
  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function note(id, kind, text) {
    var n = $(id);
    if (!n) return;
    if (!kind) { n.className = "note hidden"; n.textContent = ""; return; }
    n.className = "note " + kind;
    n.textContent = text;
  }
  function slug(filename) {
    var s = filename.replace(/\.[^.]*$/, "").toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/-+/g, "-");
    s = s.replace(/^[^a-z0-9]+/, "").replace(/-+$/, "").slice(0, 64);
    return s;
  }
  function errMsg(body, fallback) { return (body && body.message) || fallback; }

  async function call(url, opts) {
    opts = opts || {};
    opts.credentials = "same-origin";
    opts.headers = Object.assign({ "X-CSRF-Token": csrf, "Accept": "application/json" }, opts.headers || {});
    var res;
    try { res = await fetch(url, opts); } catch (e) { return { ok: false, network: true, body: null }; }
    var body = null;
    try { body = await res.json(); } catch (e) {
      // A cut-off or non-JSON body is never success (Codex M3).
      return { ok: false, network: res.ok, status: res.status, body: null };
    }
    if (res.status === 401) { location.href = "/login"; }
    return { ok: res.ok && body !== null && typeof body === "object", status: res.status, body: body };
  }

  // ---- 1. file ----
  var fileInput = $("file"), drop = $("drop");
  fileInput.addEventListener("change", function () {
    var f = fileInput.files[0];
    fileInput.value = ""; // so choosing the same file again fires change
    if (f) upload(f);
  });
  $("file-change").addEventListener("click", function () { fileInput.value = ""; fileInput.click(); });
  ["dragenter", "dragover"].forEach(function (t) {
    drop.addEventListener(t, function (e) { e.preventDefault(); drop.classList.add("over"); });
  });
  ["dragleave", "drop"].forEach(function (t) {
    drop.addEventListener(t, function (e) { e.preventDefault(); drop.classList.remove("over"); });
  });
  drop.addEventListener("drop", function (e) {
    var f = e.dataTransfer && e.dataTransfer.files[0];
    if (f) upload(f);
  });

  async function upload(file) {
    try { await doUpload(file); } catch (e) {
      st.uploading = false; st.upload = null;
      drop.classList.remove("hidden"); $("file-card").classList.add("hidden");
      note("file-note", "bad", "上傳結果無法讀取，請再試一次。");
      update();
    }
  }

  async function doUpload(file) {
    var lower = file.name.toLowerCase();
    if (!/\.(html|zip)$/.test(lower)) { note("file-note", "bad", "只接受 .html 或 .zip 檔案。"); return; }
    if (file.size > maxBytes) { note("file-note", "bad", "檔案超過 " + fmtBytes(maxBytes) + " 上限。"); return; }
    var prev = st.upload && st.upload.upload_id;
    st.upload = null; st.uploading = true; update();
    drop.classList.add("hidden"); $("file-card").classList.add("hidden");
    note("file-note", "info", "上傳並檢查中…");
    var fd = new FormData();
    if (prev) fd.append("replace", prev); // free the earlier choice's quota slot
    fd.append("file", file, file.name);
    var r = await call("/uploads", { method: "POST", body: fd });
    st.uploading = false;
    if (!r.ok) {
      drop.classList.remove("hidden");
      note("file-note", "bad", r.network ? "網路錯誤，請再試一次。" : errMsg(r.body, "上傳失敗。"));
      update();
      return;
    }
    var a = r.body;
    if (!a.upload_id || !Array.isArray(a.candidates)) throw new Error("bad analysis");
    st.upload = a;
    var isZip = /\.zip$/.test(lower);
    $("file-kind").textContent = isZip ? "ZIP" : "HTML";
    $("file-name").textContent = file.name;
    var meta = fmtBytes(file.size);
    if (isZip) {
      meta += " · 解壓後 " + fmtBytes(a.size_bytes) + " / " + a.file_count + " 個檔案";
      if (a.stripped_prefix) meta += " · 已剝除頂層資料夾 " + a.stripped_prefix;
    }
    if (a.title) meta += " · 標題：" + a.title;
    $("file-meta").textContent = meta;
    $("file-card").classList.remove("hidden");
    var ok = "✓ 檢查通過";
    if (a.big5_converted_count) ok += " · " + a.big5_converted_count + " 個中文檔名已從 Big5 轉換";
    if (a.ignored_count) ok += " · 略過 " + a.ignored_count + " 個系統檔（如 __MACOSX、.DS_Store）";
    note("file-note", "ok", ok);
    // Entry choice only when it could not be chosen automatically.
    var box = $("entry-box"), sel = $("entry");
    sel.textContent = "";
    if (!a.selected_entry && a.candidates.length) {
      sel.appendChild(el("option", null, "請選擇入口頁…")).value = "";
      a.candidates.forEach(function (c) {
        var o = el("option", null, c.path + (c.title ? " — " + c.title : ""));
        o.value = c.path;
        sel.appendChild(o);
      });
      box.classList.remove("hidden");
    } else {
      box.classList.add("hidden");
    }
    var name = $("name");
    if (name && !name.value) { name.value = slug(file.name); }
    schedule();
    update();
  }
  $("entry").addEventListener("change", update);

  // ---- 2. where ----
  function currentPath() {
    if (lockedPath) return lockedPath;
    var n = ($("name").value || "").trim();
    if (!n) return "";
    return (st.folder ? st.folder + "/" : "") + n;
  }

  async function loadTree(select) {
    var r = await call("/folders");
    var tree = $("tree");
    if (!r.ok) { tree.textContent = r.network ? "網路錯誤，無法載入資料夾。" : errMsg(r.body, "無法載入資料夾。"); return; }
    st.nodes = r.body.nodes;
    if (select != null) st.folder = select;
    if (st.folder && !st.nodes.some(function (n) { return n.kind === "folder" && n.path === st.folder; })) st.folder = "";
    renderTree();
  }

  function renderTree() {
    var tree = $("tree");
    tree.textContent = "";
    var top = el("button", "n" + (st.folder === "" ? " sel" : ""), "🏠 最上層（不放資料夾）");
    top.type = "button";
    top.addEventListener("click", function () { pick(""); });
    tree.appendChild(top);
    st.nodes.forEach(function (n) {
      var row;
      var pad = (n.depth + 1) * 18 + 8;
      if (n.kind === "folder") {
        row = el("button", "n" + (st.folder === n.path ? " sel" : ""));
        row.type = "button";
        row.appendChild(document.createTextNode((n.empty ? "📁 " : "📂 ") + n.name + "/"));
        row.appendChild(el("span", "m", n.empty ? "空" : n.pages + " 頁"));
        row.addEventListener("click", function () { pick(n.path); });
      } else {
        row = el("div", "n pg");
        row.appendChild(document.createTextNode("📄 " + n.name));
        row.appendChild(el("span", "m", n.mine ? "你的頁面" : (n.owner_name || "")));
      }
      row.style.paddingLeft = pad + "px";
      tree.appendChild(row);
    });
    var add = el("button", "n new", "＋ 在「" + (st.folder ? st.folder + "/" : "最上層") + "」底下新增資料夾");
    add.type = "button";
    add.addEventListener("click", newFolder);
    tree.appendChild(add);
    $("folder-prefix").textContent = st.folder ? st.folder + "/" : "";
  }

  function pick(folder) { st.folder = folder; renderTree(); schedule(); }

  async function newFolder() {
    var name = window.prompt("新資料夾名稱（小寫英數、-、_）：", "");
    if (name == null) return;
    name = name.trim();
    if (!name) return;
    var path = (st.folder ? st.folder + "/" : "") + name;
    var r = await call("/folders", {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ path: path, csrf_token: csrf }).toString()
    });
    if (!r.ok) { window.alert(r.network ? "網路錯誤，請再試一次。" : errMsg(r.body, "無法建立資料夾。")); return; }
    await loadTree(r.body.path);
    schedule();
  }

  var timer = null;
  function schedule() {
    clearTimeout(timer);
    st.check = null;
    update();
    var p = currentPath();
    if (!p) { note("path-note", null); return; }
    timer = setTimeout(function () { check(p); }, 250);
  }

  async function check(p) {
    var seq = ++st.seq;
    var r = await call("/path-check?path=" + encodeURIComponent(p));
    if (seq !== st.seq || p !== currentPath()) return; // stale
    if (!r.ok) {
      note("path-note", "bad", r.network ? "網路錯誤，無法檢查路徑。" : errMsg(r.body, "無法檢查路徑。"));
      return;
    }
    st.check = r.body;
    var c = r.body;
    if (lockedPath && c.status !== "mine" && c.status !== "admin_override") {
      // The page was deleted or changed hands: never turn an update into a
      // new page silently (Codex M3).
      st.check = null;
      note("path-note", "bad", "原頁面已被刪除或已不屬於你，無法更新。請回「我的頁面」確認後重新發佈。");
      update();
      return;
    }
    var kinds = { free: "ok", mine: "warn", admin_override: "warn" };
    var text = c.status === "free" ? "✓ 路徑可用：" + c.url : c.message;
    if (c.status === "admin_override" && c.owner) text = "這是 " + c.owner.display_name + " 的頁面；你可以管理者身分覆蓋，擁有者不變。";
    note("path-note", kinds[c.status] || "bad", text);
    update();
  }
  if (!lockedPath) {
    $("name").addEventListener("input", schedule);
    loadTree();
  }

  // ---- 3. publish ----
  var go = $("go");
  var labels = { free: "發佈", mine: "覆蓋並發佈", admin_override: "以管理者身分覆蓋" };
  function needEntry() { return st.upload && !st.upload.selected_entry && st.upload.candidates.length > 0; }
  function update() {
    var c = st.check;
    var ready = st.upload && c && labels[c.status] && !st.busy && !st.uploading && (!needEntry() || $("entry").value);
    go.disabled = !ready;
    go.textContent = st.busy ? "發佈中…" : (c && labels[c.status]) || "發佈";
    go.classList.toggle("danger-fill", !!(c && c.status !== "free" && labels[c.status]));
    go.classList.toggle("primary", !(c && c.status !== "free" && labels[c.status]));
  }

  go.addEventListener("click", async function () {
    var c = st.check;
    if (go.disabled || !c) return;
    st.busy = true; update();
    note("go-note", null);
    var overwrite = lockedPath ? true : c.status !== "free";
    var rev = lockedPath ? lockedRev : (c.revision != null ? String(c.revision) : "");
    var form = new URLSearchParams({
      csrf_token: csrf, upload_id: st.upload.upload_id, path: c.path,
      entry: needEntry() ? $("entry").value : "", overwrite: overwrite ? "true" : "false",
      expected_revision: overwrite ? rev : ""
    });
    var r = await call("/publish", {
      method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded" }, body: form.toString()
    });
    st.busy = false;
    if (r.ok && r.body && r.body.redirect) { location.href = r.body.redirect; return; }
    var msg = r.network ? "網路錯誤：不確定是否已發佈，請到「我的頁面」確認後再試。" : errMsg(r.body, "發佈失敗。");
    if (r.body && (r.body.error === "upload_expired" || r.body.error === "not_found")) {
      st.upload = null;
      fileInput.value = "";
      $("file-card").classList.add("hidden");
      drop.classList.remove("hidden");
      note("file-note", "bad", "上傳已過期或已使用，請重新選擇檔案。");
    }
    $("go-note").className = "note bad";
    $("go-note").textContent = msg;
    schedule();
  });

  update();
  if (lockedPath) schedule();
})();
