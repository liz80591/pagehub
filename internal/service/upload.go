package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"pagehub/internal/content"
	"pagehub/internal/domain"
	"pagehub/internal/storage"
)

// Source is uploaded content: either one file (Name, File, Size) or a
// multi-file iterator Parts yielding site-relative paths until io.EOF.
type Source struct {
	Name  string
	File  io.ReaderAt
	Size  int64
	Parts func() (string, io.Reader, error)
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// admission is one admitted analysis. Its tmp directory id stays registered
// as in-flight until it is either handed off to an uploads row or released;
// both happen under admitMu, the same lock the quota check and the sweeper's
// tmp scan hold, so no interleaving can lose or double-count it.
type admission struct {
	s    *Service
	id   string
	once sync.Once
}

// reserve admits one analysis: concurrency, per-user pending count and the
// total temporary space (actual tmp/operations/trash usage plus worst-case
// in-flight reservations).
func (s *Service) reserve(ctx context.Context, a domain.Actor, countPending bool) (*admission, error) {
	select {
	case s.sem <- struct{}{}:
	default:
		return nil, domain.E(domain.CodeServerBusy, "伺服器忙碌中，請稍後再試。")
	}
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	fail := func(err error) (*admission, error) { <-s.sem; return nil, err }

	var pending int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM uploads WHERE user_id = ? AND expires_at > ?`, a.UserID, s.ms()).Scan(&pending); err != nil {
		return fail(internal(err))
	}
	if err := s.step("admit-counted"); err != nil {
		return fail(err)
	}
	var reserved int64
	for _, f := range s.inflight {
		if f.user == a.UserID {
			pending++
		}
		reserved += f.size
	}
	if countPending && pending >= s.cfg.MaxUserUploads {
		return fail(domain.E(domain.CodeUploadQuotaExceeded, "待發佈的上傳太多，請先發佈或等一小時後自動清除。"))
	}
	used, err := s.scratchUsage()
	if err != nil {
		return fail(internal(err))
	}
	if used+reserved+s.cfg.Limits.ExpandedBytes > s.cfg.MaxTmpBytes {
		return fail(domain.E(domain.CodeServerBusy, "伺服器暫存空間已滿，請稍後再試。"))
	}
	id := newID()
	s.inflight[id] = inflight{user: a.UserID, size: s.cfg.Limits.ExpandedBytes}
	return &admission{s: s, id: id}, nil
}

// handoff runs fn (which records the upload) and retires the in-flight
// entry atomically with respect to reserve and the sweeper.
func (ad *admission) handoff(fn func() error) error {
	ad.s.admitMu.Lock()
	defer ad.s.admitMu.Unlock()
	if err := fn(); err != nil {
		return err
	}
	delete(ad.s.inflight, ad.id)
	return nil
}

// release retires the in-flight entry (if still present) and frees the slot.
func (ad *admission) release() {
	ad.once.Do(func() {
		ad.s.admitMu.Lock()
		delete(ad.s.inflight, ad.id)
		ad.s.admitMu.Unlock()
		<-ad.s.sem
	})
}

// scratchUsage sums bytes under tmp (excluding in-flight dirs, which are
// counted by their reservation), operations and trash. Caller holds admitMu.
func (s *Service) scratchUsage() (int64, error) {
	var total int64
	for _, sub := range []string{storage.TmpDir, storage.OperationsDir, storage.TrashDir} {
		ents, err := os.ReadDir(s.dir(sub))
		if err != nil {
			return 0, err
		}
		for _, e := range ents {
			if _, busy := s.inflight[e.Name()]; busy && sub == storage.TmpDir {
				continue
			}
			filepath.WalkDir(s.dir(sub, e.Name()), func(_ string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if info, err := d.Info(); err == nil {
						total += info.Size()
					}
				}
				return nil
			})
		}
	}
	return total, nil
}

func (s *Service) prepare(dst string, src Source) (*content.Prepared, error) {
	if src.Parts != nil {
		return content.PrepareFiles(dst, src.Parts, s.cfg.Limits)
	}
	return content.PrepareSingle(dst, src.Name, src.File, src.Size, s.cfg.Limits)
}

func toAnalysis(id string, expires time.Time, p *content.Prepared) domain.UploadAnalysis {
	return domain.UploadAnalysis{
		UploadID: id, ExpiresAt: expires, SizeBytes: p.SizeBytes, FileCount: p.FileCount,
		IgnoredCount: p.IgnoredCount, StrippedPrefix: p.StrippedPrefix, Big5ConvertedCount: p.Big5ConvertedCount,
		Candidates: p.Candidates, SelectedEntry: p.SelectedEntry, Title: p.Title,
	}
}

// CreateUpload is step one of the web flow: analyse content into a private
// tmp directory and remember it for one hour.
func (s *Service) CreateUpload(ctx context.Context, a domain.Actor, src Source) (domain.UploadAnalysis, error) {
	if err := s.writable(); err != nil {
		return domain.UploadAnalysis{}, err
	}
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return domain.UploadAnalysis{}, err
	}
	ad, err := s.reserve(ctx, a, true)
	if err != nil {
		return domain.UploadAnalysis{}, err
	}
	defer ad.release()
	dst := s.dir(storage.TmpDir, ad.id)
	p, err := s.prepare(dst, src)
	if err != nil {
		return domain.UploadAnalysis{}, mapPrepareErr(err)
	}
	if err := s.step("upload-prepared"); err != nil {
		os.RemoveAll(dst)
		return domain.UploadAnalysis{}, err
	}
	// The analysis took a while: re-check the account before recording it.
	if a, _, err = s.authorize(ctx, s.db, a); err != nil {
		os.RemoveAll(dst)
		return domain.UploadAnalysis{}, err
	}
	expires := s.now().Add(s.cfg.UploadTTL)
	b, _ := json.Marshal(p)
	name := src.Name
	if src.Parts != nil {
		name = "(multiple files)"
	}
	err = ad.handoff(func() error {
		_, err := s.db.ExecContext(ctx, `INSERT INTO uploads(id, user_id, original_name, analysis_json, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			ad.id, a.UserID, name, string(b), expires.UnixMilli(), s.ms())
		return err
	})
	if err != nil {
		os.RemoveAll(dst)
		return domain.UploadAnalysis{}, internal(err)
	}
	return toAnalysis(ad.id, expires, p), nil
}

func mapPrepareErr(err error) error {
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return err
	}
	return internal(err)
}

// loadUpload returns the actor's unexpired upload. Someone else's upload is
// reported as not found, so ids reveal nothing.
func (s *Service) loadUpload(ctx context.Context, q querier, a domain.Actor, id string) (*content.Prepared, error) {
	var owner, expires int64
	var analysis string
	err := q.QueryRowContext(ctx, `SELECT user_id, analysis_json, expires_at FROM uploads WHERE id = ?`, id).Scan(&owner, &analysis, &expires)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != a.UserID) {
		return nil, domain.E(domain.CodeNotFound, "找不到這個上傳，請重新上傳。")
	}
	if err != nil {
		return nil, internal(err)
	}
	if expires <= s.ms() {
		return nil, domain.E(domain.CodeUploadExpired, "上傳已過期，請重新上傳。")
	}
	if ok, _ := exists(s.dir(storage.TmpDir, id)); !ok {
		return nil, domain.E(domain.CodeUploadExpired, "上傳內容已不存在，請重新上傳。")
	}
	var p content.Prepared
	if err := json.Unmarshal([]byte(analysis), &p); err != nil {
		return nil, internal(err)
	}
	return &p, nil
}

// spoolOverhead is reserved on top of RawBytes for multipart framing.
const spoolOverhead = 4 << 20

// NewSpool admits receiving one request body into a private scratch
// directory under tmp/. Admission happens before any byte is written: a
// receive slot, the per-user pending count, the temporary-space quota and
// free disk space (Codex M2 review). The directory is protected from the
// sweeper and counted against the quota until release.
func (s *Service) NewSpool(ctx context.Context, a domain.Actor) (string, func(), error) {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return "", nil, err
	}
	select {
	case s.recv <- struct{}{}:
	default:
		return "", nil, domain.E(domain.CodeServerBusy, "伺服器忙碌中，請稍後再試。")
	}
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	fail := func(err error) (string, func(), error) { <-s.recv; return "", nil, err }
	size := s.cfg.Limits.RawBytes + spoolOverhead
	var mine int
	var reserved int64
	for _, f := range s.inflight {
		if f.user == a.UserID {
			mine++
		}
		reserved += f.size
	}
	if mine >= s.cfg.MaxUserUploads {
		return fail(domain.E(domain.CodeUploadQuotaExceeded, "同時進行的上傳太多，請等前一個完成。"))
	}
	used, err := s.scratchUsage()
	if err != nil {
		return fail(internal(err))
	}
	if used+reserved+size > s.cfg.MaxTmpBytes {
		return fail(domain.E(domain.CodeServerBusy, "伺服器暫存空間已滿，請稍後再試。"))
	}
	if free, err := content.FreeBytes(s.dir(storage.TmpDir)); err != nil || free < uint64(size)+uint64(s.cfg.Limits.ReserveBytes) {
		return fail(domain.E(domain.CodeStorageUnavailable, "伺服器磁碟空間不足，請通知管理者。"))
	}
	id := "spool-" + newID()
	dir := s.dir(storage.TmpDir, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fail(internal(err))
	}
	s.inflight[id] = inflight{user: a.UserID, size: size}
	var once sync.Once
	return dir, func() {
		once.Do(func() {
			os.RemoveAll(dir)
			s.admitMu.Lock()
			delete(s.inflight, id)
			s.admitMu.Unlock()
			<-s.recv
		})
	}, nil
}

// Limits returns the content limits in force.
func (s *Service) Limits() content.Limits { return s.cfg.Limits }

// DiscardUpload deletes one of the actor's pending uploads (a replaced file
// choice). Unknown or someone else's ids are ignored. It holds the content
// lock so it cannot interleave with a publish consuming the same upload; the
// row goes first, so a crash leaves only a directory the sweeper removes.
func (s *Service) DiscardUpload(ctx context.Context, a domain.Actor, id string) error {
	a, _, err := s.authorize(ctx, s.db, a)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM uploads WHERE id = ? AND user_id = ?`, id, a.UserID)
	if err != nil {
		return internal(err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		os.RemoveAll(s.dir(storage.TmpDir, id))
	}
	return nil
}
