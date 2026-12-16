# M1b 發佈、覆蓋、刪除與復原 Implementation Plan

> Executed inline, TDD, Codex review at the end.

**Goal:** `internal/service` implements CheckPath, CreateUpload, Publish (two-step and direct), DeletePage, CreateFolder, PreviewDeleteFolder/DeleteFolder, TransferPages, listings, Recover and Sweep, with the fs_operations protocol of §15.

**Spec:** `docs/design.md` §6.1–6.3, §12.1, §14, §15, §16.1, §18.

## Global Constraints

- Every namespace/owner/content mutation holds `contentMu.Lock()`; prepare/extract/fsync of new content happens before taking it.
- Inside the lock: re-read the actor's user row (role, disabled, must_change_password) — never trust the handler's copy.
- fs_operations row is committed before `sites/` changes and deleted in the business transaction; row present ⇒ roll back, row absent ⇒ garbage only.
- Rollback failure or an undecidable commit ⇒ service marks itself broken, refuses content writes, and calls `OnFatal` (app shuts down; next start recovers).
- Revisions come from `revision_seq`; owner and created_at survive overwrite (admin overwrite keeps owner).
- Upload ids: 128-bit random hex; one successful use; expired after 1 h; per-user ≤ 3 pending, total tmp ≤ 2 GiB, ≤ 2 concurrent analyses.

## Tasks

1. Path status (`status.go`): `pathStatus(q, actor, path)` shared by CheckPath and the locked write paths.
2. Uploads (`upload.go`): CreateUpload with quotas, in-flight tracking, uploads row; loadUpload ownership/expiry.
3. Publish (`publish.go`): two-step and direct; hook points `op-row, move-new, mkdir-ancestors, move-old, move-target, commit, after-commit`.
4. Delete/folders/transfer (`nodes.go`), with subtree fingerprint.
5. Recovery and sweep (`recover.go`): states of §15.3, illegal combination stops startup; §15.3.1 cleanup table.
6. Fault injection tests: every hook point in crash mode (no in-process rollback, then Recover) and error mode (in-process rollback); crash during recovery then Recover again.
7. App wiring: Recover before listeners; sweeper every 10 minutes; OnFatal cancels serve.

## Review Focus

1. Two concurrent publishes to the same free path: exactly one wins, the other gets path_conflict.
2. Overwrite where the upload belongs to another user: not_found (no information leak).
3. Delete-folder confirmation after someone published inside: revision_conflict.
4. Stray directory under sites/ with no node at a free target: publish must refuse, not merge.
5. Crash after commit but before cleanup: new content stays, trash removed by the sweeper.
