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
	cdHeaderLen   = 46
	maxCommentLen = 65535
)

func unsafeArchive(msg string) error { return domain.E(domain.CodeUnsafeArchive, msg) }

// checkEOCD validates the archive's directory structure before archive/zip
// sees it (§16.1, Codex reviews P1). It locates the End of Central Directory
// with the same rule as archive/zip (Go 1.24), follows the zip64 locator
// exactly as archive/zip does, then rejects anything ambiguous: bytes after
// the EOCD comment, a central directory that does not end where the
// EOCD/zip64 record begins (archive/zip would otherwise guess a base
// offset), or a directory whose actual records disagree with the claim.
// Finally it walks the real records, bounded by maxCD bytes and maxEntries
// records. Since archive/zip reads records from the same offset and stops at
// the first non-record signature, its parse is exactly the walked region.
func checkEOCD(r io.ReaderAt, size int64, maxEntries, maxCD uint64) error {
	if size < eocdLen {
		return errNotZip
	}
	tail := min(int64(eocdLen+maxCommentLen), size)
	buf := make([]byte, tail)
	if _, err := r.ReadAt(buf, size-tail); err != nil && err != io.EOF {
		return err
	}
	// archive/zip: last signature whose comment fits in the remaining bytes.
	pos := -1
	for i := len(buf) - eocdLen; i >= 0; i-- {
		if bytes.Equal(buf[i:i+4], []byte("PK\x05\x06")) &&
			int(binary.LittleEndian.Uint16(buf[i+20:]))+eocdLen+i <= len(buf) {
			pos = i
			break
		}
	}
	if pos < 0 {
		return errNotZip
	}
	e := buf[pos:]
	if int(binary.LittleEndian.Uint16(e[20:]))+eocdLen != len(e) {
		return unsafeArchive("壓縮檔結尾有多餘資料。")
	}
	dirEnd := size - tail + int64(pos) // where the central directory must end
	entries := uint64(binary.LittleEndian.Uint16(e[10:]))
	cdSize := uint64(binary.LittleEndian.Uint32(e[12:]))
	cdOffset := uint64(binary.LittleEndian.Uint32(e[16:]))
	if binary.LittleEndian.Uint16(e[4:]) != 0 || binary.LittleEndian.Uint16(e[6:]) != 0 ||
		binary.LittleEndian.Uint16(e[8:]) != binary.LittleEndian.Uint16(e[10:]) {
		return unsafeArchive("不支援分割的壓縮檔。")
	}

	// Same zip64 trigger as archive/zip in Go 1.24.
	if entries == 0xffff || cdSize == 0xffff || cdOffset == 0xffffffff {
		if dirEnd >= zip64LocLen {
			loc := make([]byte, zip64LocLen)
			if _, err := r.ReadAt(loc, dirEnd-zip64LocLen); err != nil {
				return err
			}
			if binary.LittleEndian.Uint32(loc) == 0x07064b50 {
				if binary.LittleEndian.Uint32(loc[4:]) != 0 || binary.LittleEndian.Uint32(loc[16:]) != 1 {
					return unsafeArchive("不支援分割的壓縮檔。")
				}
				recAt := binary.LittleEndian.Uint64(loc[8:])
				if recAt+zip64RecLen > uint64(dirEnd-zip64LocLen) {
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
				dirEnd = int64(recAt)
			}
		}
	}
	if entries > maxEntries {
		return unsafeArchive("壓縮檔內項目過多。")
	}
	if cdSize > maxCD {
		return unsafeArchive("壓縮檔目錄過大。")
	}
	if cdOffset > uint64(dirEnd) || cdOffset+cdSize != uint64(dirEnd) {
		return unsafeArchive("壓縮檔目錄位置不合法。")
	}
	cd := make([]byte, cdSize)
	if _, err := r.ReadAt(cd, int64(cdOffset)); err != nil && !(err == io.EOF && cdSize == 0) {
		return err
	}
	var n uint64
	for off := 0; off < len(cd); {
		if len(cd)-off < cdHeaderLen || binary.LittleEndian.Uint32(cd[off:]) != 0x02014b50 {
			return unsafeArchive("壓縮檔目錄格式錯誤。")
		}
		off += cdHeaderLen + int(binary.LittleEndian.Uint16(cd[off+28:])) +
			int(binary.LittleEndian.Uint16(cd[off+30:])) + int(binary.LittleEndian.Uint16(cd[off+32:]))
		if off > len(cd) {
			return unsafeArchive("壓縮檔目錄格式錯誤。")
		}
		if n++; n > maxEntries {
			return unsafeArchive("壓縮檔內項目過多。")
		}
	}
	if n != entries {
		return unsafeArchive("壓縮檔目錄項目數不符。")
	}
	return nil
}
