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

// reserve admits one analysis: concurrency, per-user pending count and the
// total temporary space (counting in-flight work at its worst case).
func (s *Service) reserve(ctx context.Context, a domain.Actor, countPending bool) (string, func(), error) {
	select {
	case s.sem <- struct{}{}:
	default:
		return "", nil, domain.E(domain.CodeServerBusy, "伺服器忙碌中，請稍後再試。")
	}
	releaseSem := func() { <-s.sem }

	var pending int
	var used int64
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM uploads WHERE user_id = ? AND expires_at > ?`, a.UserID, s.ms()).Scan(&pending)
	if err == nil {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(sum(json_extract(analysis_json, '$.size_bytes')), 0) FROM uploads`).Scan(&used)
	}
	if err != nil {
		releaseSem()
		return "", nil, internal(err)
	}
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	for _, f := range s.inflight {
		if f.user == a.UserID {
			pending++
		}
		used += f.size
	}
	if countPending && pending >= s.cfg.MaxUserUploads {
		releaseSem()
		return "", nil, domain.E(domain.CodeUploadQuotaExceeded, "待發佈的上傳太多，請先發佈或等一小時後自動清除。")
	}
	if used+s.cfg.Limits.ExpandedBytes > s.cfg.MaxTmpBytes {
		releaseSem()
		return "", nil, domain.E(domain.CodeServerBusy, "伺服器暫存空間已滿，請稍後再試。")
	}
	id := newID()
	s.inflight[id] = inflight{user: a.UserID, size: s.cfg.Limits.ExpandedBytes}
	return id, func() {
		s.inflightMu.Lock()
		delete(s.inflight, id)
		s.inflightMu.Unlock()
		releaseSem()
	}, nil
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
	id, release, err := s.reserve(ctx, a, true)
	if err != nil {
		return domain.UploadAnalysis{}, err
	}
	defer release()
	dst := s.dir(storage.TmpDir, id)
	p, err := s.prepare(dst, src)
	if err != nil {
		return domain.UploadAnalysis{}, mapPrepareErr(err)
	}
	expires := s.now().Add(s.cfg.UploadTTL)
	b, _ := json.Marshal(p)
	name := src.Name
	if src.Parts != nil {
		name = "(multiple files)"
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO uploads(id, user_id, original_name, analysis_json, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, a.UserID, name, string(b), expires.UnixMilli(), s.ms()); err != nil {
		os.RemoveAll(dst)
		return domain.UploadAnalysis{}, internal(err)
	}
	return toAnalysis(id, expires, p), nil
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
