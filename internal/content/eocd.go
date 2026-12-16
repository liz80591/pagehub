package content

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"pagehub/internal/domain"
)

var errNotZip = errors.New("not a zip archive")

const (
	eocdLen       = 22
	zip64LocLen   = 20
	zip64RecLen   = 56
	maxCommentLen = 65535
)

func unsafeArchive(msg string) error { return domain.E(domain.CodeUnsafeArchive, msg) }

// checkEOCD parses the End of Central Directory (and zip64 locator/record)
// itself before archive/zip sees the file (§16.1, Codex review P1): claimed
// entries over maxEntries, a central directory over maxCD bytes, or a central
// directory outside the file are rejected. Bounding the directory size also
// bounds how many records archive/zip will parse, whatever the claimed count.
func checkEOCD(r io.ReaderAt, size int64, maxEntries, maxCD uint64) error {
	if size < eocdLen {
		return errNotZip
	}
	tail := int64(eocdLen + maxCommentLen)
	if tail > size {
		tail = size
	}
	buf := make([]byte, tail)
	if _, err := r.ReadAt(buf, size-tail); err != nil && err != io.EOF {
		return err
	}
	// Last signature whose comment length reaches exactly the end of file.
	pos := -1
	for i := len(buf) - eocdLen; i >= 0; i-- {
		if !bytes.Equal(buf[i:i+4], []byte("PK\x05\x06")) {
			continue
		}
		if int(binary.LittleEndian.Uint16(buf[i+20:])) == len(buf)-i-eocdLen {
			pos = i
			break
		}
	}
	if pos < 0 {
		return errNotZip
	}
	eocdAt := size - tail + int64(pos)
	e := buf[pos:]
	entries := uint64(binary.LittleEndian.Uint16(e[10:]))
	cdSize := uint64(binary.LittleEndian.Uint32(e[12:]))
	cdOffset := uint64(binary.LittleEndian.Uint32(e[16:]))
	limit := uint64(eocdAt) // central directory must end before this

	if entries == 0xffff || cdSize == 0xffffffff || cdOffset == 0xffffffff {
		if eocdAt < zip64LocLen {
			return unsafeArchive("zip64 結構不完整。")
		}
		loc := make([]byte, zip64LocLen)
		if _, err := r.ReadAt(loc, eocdAt-zip64LocLen); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(loc) != 0x07064b50 {
			return unsafeArchive("zip64 結構不完整。")
		}
		recAt := binary.LittleEndian.Uint64(loc[8:])
		if recAt > uint64(eocdAt-zip64LocLen) || uint64(eocdAt-zip64LocLen)-recAt < zip64RecLen {
			return unsafeArchive("zip64 結構不完整。")
		}
		rec := make([]byte, zip64RecLen)
		if _, err := r.ReadAt(rec, int64(recAt)); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(rec) != 0x06064b50 {
			return unsafeArchive("zip64 結構不完整。")
		}
		entries = binary.LittleEndian.Uint64(rec[32:])
		cdSize = binary.LittleEndian.Uint64(rec[40:])
		cdOffset = binary.LittleEndian.Uint64(rec[48:])
		limit = recAt
	}
	if entries > maxEntries {
		return unsafeArchive("壓縮檔內項目過多。")
	}
	if cdSize > maxCD {
		return unsafeArchive("壓縮檔目錄過大。")
	}
	if cdOffset > limit || cdSize > limit-cdOffset {
		return unsafeArchive("壓縮檔目錄位置不合法。")
	}
	return nil
}
