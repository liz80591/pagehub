package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"pagehub/internal/content"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"pagehub/internal/domain"
)

// waitDone waits briefly for a goroutine; it may be blocked by design.
func waitDone(ch chan struct{}, d time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(d):
		return false
	}
}

func TestOpRowCreationIsAtomic(t *testing.T) {
	e := newEnv(t)
	before := snapshot(t, e)
	e.svc.hook = hookAt("op-insert", errors.New("update failed"))
	_, err := e.publish(e.wang, "p", map[string]string{"index.html": "x"}, false)
	if err == nil {
		t.Fatal("publish succeeded despite op insert failure")
	}
	if got := snapshot(t, e); got != before {
		t.Fatalf("state changed:\n%s", got)
	}
}

func TestOperationIgnoresRequestCancellation(t *testing.T) {
	e := newEnv(t)
	u := e.upload(e.wang, map[string]string{"index.html": "x"})
	cctx, cancel := context.WithCancel(ctx)
	e.svc.hook = func(step string) error {
		if step == "move-target" {
			cancel() // client went away mid-protocol
		}
		return nil
	}
	if _, err := e.svc.Publish(cctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p"}); err != nil {
		t.Fatalf("publish aborted by cancellation: %v", err)
	}
	assertClean(t, e)
}

func TestCommitAckLostButCommitted(t *testing.T) {
	sc := scenarios()[1] // overwrite
	after := expectedAfter(t, sc)
	e := newEnv(t)
	sc.setup(e)
	e.svc.hook = hookAt("commit-result", errors.New("connection lost after commit"))
	if err := sc.run(e); err != nil {
		t.Fatalf("committed publish reported failure: %v", err)
	}
	if got := snapshot(t, e); got != after {
		t.Fatalf("state:\n%s\nwant:\n%s", got, after)
	}
	assertClean(t, e)
}

func TestSweepDoesNotRaceUploadHandoff(t *testing.T) {
	e := newEnv(t)
	var res domain.UploadAnalysis
	var upErr error
	done := make(chan struct{})
	var once sync.Once
	e.svc.hook = func(step string) error {
		if step == "sweep-listed" {
			once.Do(func() {
				go func() {
					defer close(done)
					res, upErr = e.svc.CreateUpload(ctx, e.wang, parts(map[string]string{"index.html": "x"}))
				}()
				waitDone(done, 300*time.Millisecond)
			})
		}
		return nil
	}
	if err := e.svc.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if upErr != nil {
		t.Fatal(upErr)
	}
	if ok, _ := exists(filepath.Join(e.dir, "tmp", res.UploadID)); !ok {
		t.Fatal("sweeper deleted an upload completed during the sweep")
	}
}

func TestQuotaHandoffIsAtomic(t *testing.T) {
	e := newEnv(t)
	e.upload(e.wang, map[string]string{"index.html": "1"})
	e.upload(e.wang, map[string]string{"index.html": "2"})
	release := make(chan struct{})
	bDone := make(chan struct{})
	var mu sync.Mutex
	stage := 0
	e.svc.hook = func(step string) error {
		mu.Lock()
		s := stage
		mu.Unlock()
		switch {
		case step == "upload-prepared" && s == 0: // B pauses before handing off
			mu.Lock()
			stage = 1
			mu.Unlock()
			<-release
		case step == "admit-counted" && s == 1: // A counted the DB; now B finishes
			mu.Lock()
			stage = 2
			mu.Unlock()
			close(release)
			waitDone(bDone, 300*time.Millisecond)
		}
		return nil
	}
	go func() {
		defer close(bDone)
		e.svc.CreateUpload(ctx, e.wang, parts(map[string]string{"index.html": "B"}))
	}()
	for {
		mu.Lock()
		s := stage
		mu.Unlock()
		if s == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err := e.svc.CreateUpload(ctx, e.wang, parts(map[string]string{"index.html": "A"}))
	<-bDone
	wantCode(t, err, domain.CodeUploadQuotaExceeded)
	if n := e.count(`SELECT count(*) FROM uploads WHERE user_id = ?`, e.wang.UserID); n != 3 {
		t.Fatalf("pending uploads = %d", n)
	}
}

func TestPublishDirectReauthorizesUnderLock(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.lee, "lees", "orig")
	e.svc.hook = func(step string) error {
		if step == "direct-prepared" {
			e.db.Exec(`UPDATE users SET role = 'user' WHERE id = ?`, e.admin.UserID)
		}
		return nil
	}
	_, err := e.svc.PublishDirect(ctx, e.admin, parts(map[string]string{"index.html": "pwn"}), PublishCommand{Path: "lees", Overwrite: true})
	wantCode(t, err, domain.CodePathConflict)
	if e.site("lees/index.html") != "orig" {
		t.Fatal("demoted admin overwrote the page")
	}
	e.svc.hook = func(step string) error {
		if step == "direct-prepared" {
			e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.wang.UserID)
		}
		return nil
	}
	_, err = e.svc.PublishDirect(ctx, e.wang, parts(map[string]string{"index.html": "x"}), PublishCommand{Path: "new"})
	wantCode(t, err, domain.CodeUnauthorized)
	e.db.Exec(`UPDATE users SET disabled = 0 WHERE id = ?`, e.wang.UserID)
	e.svc.hook = func(step string) error {
		if step == "upload-prepared" {
			e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.wang.UserID)
		}
		return nil
	}
	_, err = e.svc.CreateUpload(ctx, e.wang, parts(map[string]string{"index.html": "x"}))
	wantCode(t, err, domain.CodeUnauthorized)
}

func TestQueuedWriteAfterBreakRefused(t *testing.T) {
	e := newEnv(t)
	e.mustPublish(e.wang, "p", "x")
	id := e.pageID("p")
	e.svc.mu.Lock()
	errc := make(chan error, 1)
	go func() { errc <- e.svc.DeletePage(ctx, e.wang, id, nil) }()
	time.Sleep(50 * time.Millisecond) // DeletePage is waiting for the lock
	e.svc.fatal(errors.New("rollback failed elsewhere"))
	e.svc.mu.Unlock()
	wantCode(t, <-errc, domain.CodeStorageUnavailable)
	if !e.svc.Broken() {
		t.Fatal("Broken() = false")
	}
	wantCode(t, e.svc.TransferPages(ctx, e.admin, TransferCommand{PageIDs: []int64{id}, ToUserID: e.lee.UserID}), domain.CodeStorageUnavailable)
}

func TestSweepStopsOnPartialUploadList(t *testing.T) {
	e := newEnv(t)
	a := e.upload(e.wang, map[string]string{"index.html": "1"})
	b := e.upload(e.lee, map[string]string{"index.html": "2"})
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.svc.hook = func(step string) error {
		if step == "sweep-row" {
			cancel()
		}
		return nil
	}
	e.svc.Sweep(cctx) // error expected; must not delete anything
	for _, id := range []string{a.UploadID, b.UploadID} {
		if ok, _ := exists(filepath.Join(e.dir, "tmp", id)); !ok {
			t.Fatalf("upload %s deleted on a partial listing", id)
		}
	}
}

func TestTmpQuotaCountsLeftovers(t *testing.T) {
	e := newEnv(t)
	e.svc.cfg.MaxTmpBytes = e.svc.cfg.Limits.ExpandedBytes + 4096
	os.MkdirAll(filepath.Join(e.dir, "trash", "9"), 0o700)
	os.WriteFile(filepath.Join(e.dir, "trash", "9", "big"), make([]byte, 8192), 0o600)
	_, err := e.svc.CreateUpload(ctx, e.wang, parts(map[string]string{"index.html": "x"}))
	wantCode(t, err, domain.CodeServerBusy)
}

func TestIllegalCombinationsPreserved(t *testing.T) {
	cases := []struct {
		name string
		row  string
		dirs []string
	}{
		{"publish new with old in trash", `(31, 'publish', 'n', 0, '[]', 0)`, []string{"trash/31/old"}},
		{"delete with staged new", `(32, 'delete', 'd', 1, '[]', 0)`, []string{"sites/d", "operations/32/new"}},
		{"folder create with old", `(33, 'folder_create', 'f', 0, '["f"]', 0)`, []string{"sites/f", "trash/33/old"}},
		{"folder create with new", `(34, 'folder_create', 'g', 0, '["g"]', 0)`, []string{"sites/g", "operations/34/new"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.db.Exec(`INSERT INTO fs_operations(id, kind, target_path, had_old, created_ancestors_json, created_at) VALUES ` + c.row)
			for _, d := range c.dirs {
				os.MkdirAll(filepath.Join(e.dir, d), 0o700)
				os.WriteFile(filepath.Join(e.dir, d, "f"), []byte("keep"), 0o600)
			}
			err := e.svc.Recover(ctx)
			if err == nil || !strings.Contains(err.Error(), "manual inspection") {
				t.Fatalf("Recover = %v", err)
			}
			for _, d := range c.dirs {
				if b, _ := os.ReadFile(filepath.Join(e.dir, d, "f")); string(b) != "keep" {
					t.Fatalf("%s was cleaned up", d)
				}
			}
		})
	}
}

func TestENOSPCMapsToStorageUnavailable(t *testing.T) {
	e := newEnv(t)
	u := e.upload(e.wang, map[string]string{"index.html": "x"})
	e.svc.hook = hookAt("move-target", fmt.Errorf("rename: %w", syscall.ENOSPC))
	_, err := e.svc.Publish(ctx, e.wang, PublishCommand{UploadID: u.UploadID, Path: "p"})
	wantCode(t, err, domain.CodeStorageUnavailable)
}

func TestSpoolSurvivesSweepUntilReleased(t *testing.T) {
	e := newEnv(t)
	dir, release, err := e.svc.NewSpool(ctx, e.wang)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Sweep(ctx)
	if ok, _ := exists(dir); !ok {
		t.Fatal("sweeper removed an active spool")
	}
	release()
	if ok, _ := exists(dir); ok {
		t.Fatal("release left the spool")
	}
}

// Codex M2 P1: receiving a body is admitted like an analysis — receive
// slots, per-user count, temporary-space quota and free disk — before any
// byte is written.
func TestSpoolAdmission(t *testing.T) {
	e := newEnv(t)
	var releases []func()
	defer func() {
		for _, r := range releases {
			r()
		}
	}()
	for i := 0; i < e.svc.cfg.MaxUserUploads; i++ {
		_, rel, err := e.svc.NewSpool(ctx, e.wang)
		if err != nil {
			t.Fatal(i, err)
		}
		releases = append(releases, rel)
	}
	_, _, err := e.svc.NewSpool(ctx, e.wang)
	wantCode(t, err, domain.CodeUploadQuotaExceeded)

	for i := len(releases); i < e.svc.cfg.MaxReceives; i++ {
		_, rel, err := e.svc.NewSpool(ctx, e.lee)
		if err != nil {
			t.Fatal(i, err)
		}
		releases = append(releases, rel)
	}
	_, _, err = e.svc.NewSpool(ctx, e.admin)
	wantCode(t, err, domain.CodeServerBusy)
}

func TestSpoolQuotaAndDisk(t *testing.T) {
	e := newEnv(t)
	e.svc.cfg.MaxTmpBytes = e.svc.cfg.Limits.RawBytes // no room for one body plus overhead
	_, _, err := e.svc.NewSpool(ctx, e.wang)
	wantCode(t, err, domain.CodeServerBusy)

	e2 := newEnv(t)
	restore := content.SetFreeBytesForTest(func(string) (uint64, error) { return 1 << 20, nil })
	defer restore()
	_, _, err = e2.svc.NewSpool(ctx, e2.wang)
	wantCode(t, err, domain.CodeStorageUnavailable)
}

func TestSpoolRequiresActiveUser(t *testing.T) {
	e := newEnv(t)
	e.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, e.wang.UserID)
	_, _, err := e.svc.NewSpool(ctx, e.wang)
	wantCode(t, err, domain.CodeUnauthorized)
}

// Picking another file discards the previous pending upload, so changing
// one's mind does not use up the per-user quota for an hour.
func TestDiscardUpload(t *testing.T) {
	e := newEnv(t)
	a := e.upload(e.wang, map[string]string{"a.html": "x"})
	if err := e.svc.DiscardUpload(ctx, e.lee, a.UploadID); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM uploads WHERE id = ?`, a.UploadID) != 1 {
		t.Fatal("another user discarded the upload")
	}
	if err := e.svc.DiscardUpload(ctx, e.wang, a.UploadID); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM uploads WHERE id = ?`, a.UploadID) != 0 {
		t.Fatal("row kept")
	}
	if ok, _ := exists(e.svc.dir("tmp", a.UploadID)); ok {
		t.Fatal("dir kept")
	}
	if err := e.svc.DiscardUpload(ctx, e.wang, "nope"); err != nil {
		t.Fatal("unknown id should be a no-op:", err)
	}
}
