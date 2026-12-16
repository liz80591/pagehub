package content

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"

	"pagehub/internal/domain"
)

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func isCode(err error, code domain.ErrorCode) bool {
	var ae *domain.AppError
	return errors.As(err, &ae) && ae.Code == code
}

func TestCheckEOCDAcceptsNormalZip(t *testing.T) {
	z := makeZip(t, map[string]string{"index.html": "<title>x</title>", "a/b.css": "x"})
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); err != nil {
		t.Fatalf("checkEOCD: %v", err)
	}
}

func TestCheckEOCDRejectsTooManyEntries(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 2001; i++ {
		files[fmt.Sprintf("f%d.txt", i)] = ""
	}
	z := makeZip(t, files) // tiny file, many entries
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Fatalf("err = %v; want unsafe_archive", err)
	}
}

func eocdOffset(z []byte) int { return bytes.LastIndex(z, []byte("PK\x05\x06")) }

func TestCheckEOCDRejectsForgedHeader(t *testing.T) {
	base := makeZip(t, map[string]string{"index.html": "x"})
	cases := map[string]func(z []byte){
		"claimed entries": func(z []byte) {
			o := eocdOffset(z)
			binary.LittleEndian.PutUint16(z[o+8:], 3000)
			binary.LittleEndian.PutUint16(z[o+10:], 3000)
		},
		"cd size beyond file": func(z []byte) {
			binary.LittleEndian.PutUint32(z[eocdOffset(z)+12:], 1<<30)
		},
		"cd offset beyond file": func(z []byte) {
			binary.LittleEndian.PutUint32(z[eocdOffset(z)+16:], 1<<30)
		},
		"cd too large": func(z []byte) {
			binary.LittleEndian.PutUint32(z[eocdOffset(z)+12:], 5<<20)
		},
	}
	for name, mutate := range cases {
		z := append([]byte(nil), base...)
		mutate(z)
		if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
			t.Errorf("%s: err = %v; want unsafe_archive", name, err)
		}
	}
}

func TestCheckEOCDRejectsNotZip(t *testing.T) {
	b := []byte("<html>not a zip</html>")
	if err := checkEOCD(bytes.NewReader(b), int64(len(b)), 2000, 4<<20); !errors.Is(err, errNotZip) {
		t.Fatalf("err = %v; want errNotZip", err)
	}
}

// zip64: the 32-bit EOCD fields say "see zip64" and the zip64 record claims
// a huge entry count.
func TestCheckEOCDZip64(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("junk") // stands in for local headers + central directory (empty here)
	cdOffset := uint64(4)
	rec := b.Len()
	w := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	w(uint32(0x06064b50))
	w(uint64(44))
	w(uint16(45))
	w(uint16(45))
	w(uint32(0))
	w(uint32(0))
	w(uint64(1 << 40)) // entries this disk
	w(uint64(1 << 40)) // entries total
	w(uint64(0))       // cd size
	w(cdOffset)
	w(uint32(0x07064b50)) // locator
	w(uint32(0))
	w(uint64(rec))
	w(uint32(1))
	w(uint32(0x06054b50)) // EOCD
	w(uint16(0xffff))
	w(uint16(0xffff))
	w(uint16(0xffff))
	w(uint16(0xffff))
	w(uint32(0xffffffff))
	w(uint32(0xffffffff))
	w(uint16(0))
	z := b.Bytes()
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Fatalf("err = %v; want unsafe_archive", err)
	}
}

func threeEntryZip(t *testing.T) []byte {
	return makeZip(t, map[string]string{"a.html": "a", "b.html": "b", "c.html": "c"})
}

func TestCheckEOCDRejectsAmbiguousEnd(t *testing.T) {
	base := threeEntryZip(t)
	// Trailing byte after the EOCD.
	z := append(append([]byte(nil), base...), 'X')
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Errorf("trailing byte: %v", err)
	}
	// A second EOCD hidden in the first one's comment, plus one trailing byte:
	// archive/zip would pick the inner one.
	o := eocdOffset(base)
	inner := make([]byte, 22)
	copy(inner, base[o:o+22])
	binary.LittleEndian.PutUint16(inner[8:], 6000)
	binary.LittleEndian.PutUint16(inner[10:], 6000)
	binary.LittleEndian.PutUint16(inner[20:], 0)
	z = append([]byte(nil), base[:o+22]...)
	binary.LittleEndian.PutUint16(z[o+20:], uint16(len(inner)+1))
	z = append(append(z, inner...), 'X')
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Errorf("double EOCD: %v", err)
	}
}

func TestCheckEOCDScansActualRecords(t *testing.T) {
	base := threeEntryZip(t)
	o := eocdOffset(base)
	cdOff := binary.LittleEndian.Uint32(base[o+16:])
	first := 46 + int(binary.LittleEndian.Uint16(base[cdOff+28:])) + int(binary.LittleEndian.Uint16(base[cdOff+30:])) + int(binary.LittleEndian.Uint16(base[cdOff+32:]))

	// Claims 1 entry and a directory of one record: more records follow.
	z := append([]byte(nil), base...)
	binary.LittleEndian.PutUint16(z[o+8:], 1)
	binary.LittleEndian.PutUint16(z[o+10:], 1)
	binary.LittleEndian.PutUint32(z[o+12:], uint32(first))
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Errorf("hidden records: %v", err)
	}
	// Claimed count disagrees with the records present (low 16 bits match trick).
	z = append([]byte(nil), base...)
	binary.LittleEndian.PutUint16(z[o+8:], 2)
	binary.LittleEndian.PutUint16(z[o+10:], 2)
	if err := checkEOCD(bytes.NewReader(z), int64(len(z)), 2000, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Errorf("count mismatch: %v", err)
	}
	// Actual records over the cap even if the claim is small is caught by the scan.
	if err := checkEOCD(bytes.NewReader(base), int64(len(base)), 2, 4<<20); !isCode(err, domain.CodeUnsafeArchive) {
		t.Errorf("cap: %v", err)
	}
}
