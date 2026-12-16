package httpadmin

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"pagehub/internal/domain"
	"pagehub/internal/service"
)

const (
	multipartOverhead = 4 << 20
	maxFieldBytes     = 8 << 10
	uploadDeadline    = 5 * time.Minute
)

type spooled struct {
	name string // original (raw) filename
	path string
	size int64
}

type upload struct {
	fields map[string]string
	file   *spooled  // "file"
	files  []spooled // "files" (multi-file, API only)
}

func badReq(msg string) error { return domain.E(domain.CodeInvalidRequest, msg) }

// rawFilename reads filename from Content-Disposition without the basename
// step Part.FileName applies, so "detail/sales.html" keeps its directory
// (§16.2 item 6).
func rawFilename(p interface{ FormName() string }, header string) (string, bool) {
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return "", false
	}
	name, ok := params["filename"]
	return name, ok
}

// parseUpload spools a multipart body. allowed lists the accepted text
// fields; allowMulti permits repeated "files" parts. Unknown fields,
// repeated singletons and mixing file/files are refused (§18.3).
func (s *server) parseUpload(w http.ResponseWriter, r *http.Request, actor domain.Actor, allowed map[string]bool, allowMulti bool) (*upload, func(), error) {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(uploadDeadline))
	lim := s.Svc.Limits()
	r.Body = http.MaxBytesReader(w, r.Body, lim.RawBytes+multipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, nil, badReq("請以 multipart/form-data 上傳。")
	}
	dir, release, err := s.Svc.NewSpool(r.Context(), actor)
	if err != nil {
		return nil, nil, err
	}
	up := &upload{fields: map[string]string{}}
	var raw int64
	fail := func(err error) (*upload, func(), error) {
		release()
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return nil, nil, domain.E(domain.CodeUploadTooLarge, "上傳檔案超過大小上限。")
		}
		return nil, nil, err
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(badReqOr(err, "multipart 格式錯誤。"))
		}
		field := part.FormName()
		filename, isFile := rawFilename(part, part.Header.Get("Content-Disposition"))
		if isFile {
			switch {
			case field == "file" && up.file == nil && len(up.files) == 0:
			case field == "files" && allowMulti && up.file == nil:
			default:
				part.Close()
				return fail(badReq("檔案欄位只能是一個 file，或多個 files，不可混用。"))
			}
			if len(up.files) >= lim.Files {
				part.Close()
				return fail(domain.E(domain.CodeUploadTooLarge, "檔案數量超過上限。"))
			}
			p := filepath.Join(dir, strconv.Itoa(len(up.files)+1))
			n, err := spoolPart(p, part, lim.RawBytes-raw)
			part.Close()
			if err != nil {
				return fail(err)
			}
			raw += n
			sp := spooled{name: filename, path: p, size: n}
			if field == "file" {
				up.file = &sp
			} else {
				up.files = append(up.files, sp)
			}
			continue
		}
		if !allowed[field] {
			part.Close()
			return fail(badReq("不認得的欄位：" + field))
		}
		if _, dup := up.fields[field]; dup {
			part.Close()
			return fail(badReq("欄位重複：" + field))
		}
		b, err := io.ReadAll(io.LimitReader(part, maxFieldBytes+1))
		part.Close()
		if err != nil {
			return fail(badReqOr(err, "欄位讀取失敗。"))
		}
		if len(b) > maxFieldBytes {
			return fail(badReq("欄位過長：" + field))
		}
		up.fields[field] = string(b)
	}
	if up.file == nil && len(up.files) == 0 {
		return fail(badReq("沒有上傳任何檔案。"))
	}
	return up, release, nil
}

func badReqOr(err error, msg string) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return err
	}
	return badReq(msg)
}

func spoolPart(path string, r io.Reader, left int64) (int64, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(r, left+1))
	if err != nil {
		return n, err
	}
	if n > left {
		return n, domain.E(domain.CodeUploadTooLarge, "上傳檔案超過大小上限。")
	}
	return n, nil
}

// source turns spooled parts into a service.Source. close releases files.
func (u *upload) source() (service.Source, func(), error) {
	if u.file != nil {
		f, err := os.Open(u.file.path)
		if err != nil {
			return service.Source{}, nil, err
		}
		return service.Source{Name: u.file.name, File: f, Size: u.file.size}, func() { f.Close() }, nil
	}
	i := 0
	var cur *os.File
	closeCur := func() {
		if cur != nil {
			cur.Close()
			cur = nil
		}
	}
	return service.Source{Parts: func() (string, io.Reader, error) {
		closeCur()
		if i >= len(u.files) {
			return "", nil, io.EOF
		}
		sp := u.files[i]
		i++
		f, err := os.Open(sp.path)
		if err != nil {
			return "", nil, err
		}
		cur = f
		return sp.name, f, nil
	}}, closeCur, nil
}

// boolField parses "true"/"false"; absent is false.
func boolField(v string, present bool) (bool, error) {
	if !present {
		return false, nil
	}
	switch v {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, badReq("overwrite 只接受 true 或 false。")
}

func revisionField(v string, present bool) (*int64, error) {
	if !present || v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return nil, badReq("expected_revision 必須是正整數。")
	}
	return &n, nil
}
