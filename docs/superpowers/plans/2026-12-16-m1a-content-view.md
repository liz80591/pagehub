# M1a 上傳分析與唯讀瀏覽 Implementation Plan

> Executed inline (superpowers:executing-plans), TDD per task, Codex review at the end.

**Goal:** `content.Prepare` turns a single HTML, a zip, or a multi-file upload into a safe private directory plus an analysis; `httpview` serves registered pages read-only.

**Spec:** `docs/design.md` §6.3, §15.5, §16, §18.1.

## Global Constraints

- Go 1.24; x/text v0.34.0, x/net v0.50.0, x/crypto v0.48.0, x/term v0.40.0, x/sys v0.41.0 (newest requiring Go ≤ 1.24).
- Limits (MiB): raw ≤ 50, expanded ≤ 200, files ≤ 2000, dir entries ≤ 2000, central directory ≤ 4 MiB, asset depth ≤ 32, asset path ≤ 1024 bytes, title ≤ 200 runes.
- Files 0600, dirs 0700; never inherit zip permission bits.
- One shared `content.CleanAssetPath` for extraction, entry matching, and view lookup (§16.3).
- View: GET/HEAD only, no cookies, no listing, folders 404, ETag-only conditional requests (ServeContent with zero modtime).

## Tasks

1. **Paths** — `internal/content/paths.go`: `ValidatePagePath(string) (string, error)` (1–4 segments `[a-z0-9][a-z0-9_-]{0,63}`); `CleanAssetPath(string) (string, error)` (reject NUL/control, backslash, absolute, drive/UNC, empty/`.`/`..` segments, invalid UTF-8, > 32 segments, > 1024 bytes; return NFC); `classifyJunk(path) (ignore bool, rejectHidden bool)`.
2. **EOCD pre-check** — `internal/content/eocd.go`: `checkEOCD(r io.ReaderAt, size int64, maxEntries uint64, maxCD uint64) error` handling zip64 locator/record; error code `unsafe_archive`.
3. **Prepare** — `internal/content/prepare.go`: `Prepare(dst string, in Input, lim Limits) (*Prepared, error)`; Input = single file (name + path to spooled temp) or multi parts (name + reader). Big5 strict decode, strip single top-level dir (zip only), collisions (dup / case-fold / file-vs-dir), os.Root writes, streaming byte limits, fsync, entry selection, title via x/net/html.
4. **View lookup store** — `internal/store/nodes.go`: `LongestPage(ctx, prefixes []string) (PageRef, bool, error)`.
5. **View handler** — `internal/httpview`: help page, 404 page, page routing (308 add slash, 302 entry redirect, subdir index, encoded slash/backslash/NUL/dot rejection), content-type by extension, nosniff, no-cache, ETag `"<rev>-<sha1(asset)[:16]>"`, RLock only around lookup+open.

## Review Focus

1. zip whose central directory claims few entries but local headers disagree — sizes must be enforced on real bytes read.
2. macOS-made zip without UTF-8 flag containing UTF-8 Chinese names, and Windows Big5 zip — both must land with correct NFC names.
3. Asset URL with NFD encoding of a Chinese filename must find the NFC file.
4. `/<page>/%2e%2e/` and `/<page>/..%2f` must never escape the page directory.
5. Overwritten file with identical size and timestamp must not get a 304 from a stale ETag (revision changes).
