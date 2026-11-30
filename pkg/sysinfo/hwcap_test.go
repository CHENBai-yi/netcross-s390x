package sysinfo

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// auxvStream encodes (type, value) pairs in the given byte order. The ELF
// auxiliary vector is native-endian on the wire; building it explicitly in
// both orders is what proves ParseAuxvWithOrder does not assume one.
func auxvStream(order binary.ByteOrder, pairs ...[2]uint64) []byte {
	var buf bytes.Buffer
	var w [8]byte
	for _, p := range pairs {
		order.PutUint64(w[:], p[0])
		buf.Write(w[:])
		order.PutUint64(w[:], p[1])
		buf.Write(w[:])
	}
	return buf.Bytes()
}

var auxvOrders = []struct {
	name  string
	order binary.ByteOrder
}{
	{"big-endian", binary.BigEndian},
	{"little-endian", binary.LittleEndian},
}

func TestParseAuxvDecodesHWCAP(t *testing.T) {
	// vx, nnpa and sie are HWCAP bits 11, 20 and 22.
	hwcap := uint64(1<<11) | (1 << 20) | (1 << 22)
	for _, o := range auxvOrders {
		t.Run(o.name, func(t *testing.T) {
			stream := auxvStream(o.order,
				[2]uint64{3, 0x400000}, // unrelated entries interleaved
				[2]uint64{atHWCAP, hwcap},
				[2]uint64{6, 0x1000},
				[2]uint64{atHWCAP2, 0x42},
				[2]uint64{atNull, 0},
			)
			a, err := ParseAuxvWithOrder(bytes.NewReader(stream), o.order)
			if err != nil {
				t.Fatalf("ParseAuxvWithOrder: %v", err)
			}
			if a.Len() != 4 {
				t.Errorf("Len() = %d, want 4 non-null entries", a.Len())
			}
			if v, ok := a.Lookup(3); !ok || v != 0x400000 {
				t.Errorf("Lookup(3) = 0x%x, %t; want 0x400000, true", v, ok)
			}
			if v, ok := a.Lookup(6); !ok || v != 0x1000 {
				t.Errorf("Lookup(6) = 0x%x, %t; want 0x1000, true", v, ok)
			}
			if a.HWCAP() != hwcap {
				t.Errorf("HWCAP() = 0x%x, want 0x%x", a.HWCAP(), hwcap)
			}
			if a.HWCAP2() != 0x42 {
				t.Errorf("HWCAP2() = 0x%x, want 0x42", a.HWCAP2())
			}

			h := DecodeHWCAP(a)
			if !h.VX || !h.NNPA || !h.SIE {
				t.Errorf("decoded bits: vx=%t nnpa=%t sie=%t, want all true", h.VX, h.NNPA, h.SIE)
			}
			if h.VXE || h.VXE2 || h.DFP {
				t.Errorf("decoded bits: vxe=%t vxe2=%t dfp=%t, want all false", h.VXE, h.VXE2, h.DFP)
			}
			if h.Raw != hwcap || h.Raw2 != 0x42 {
				t.Errorf("Raw=0x%x Raw2=0x%x, want 0x%x and 0x42", h.Raw, h.Raw2, hwcap)
			}
			if got, want := strings.Join(h.Names(), " "), "vx nnpa sie"; got != want {
				t.Errorf("Names() = %q, want %q (bit order)", got, want)
			}
			if h.String() != "vx nnpa sie" {
				t.Errorf("String() = %q", h.String())
			}
			if !h.Has("sie") || h.Has("vxe") || h.Has("nope") {
				t.Errorf("Has: sie=%t vxe=%t nope=%t", h.Has("sie"), h.Has("vxe"), h.Has("nope"))
			}
		})
	}
}

func TestParseAuxvMinimal(t *testing.T) {
	for _, o := range auxvOrders {
		t.Run(o.name, func(t *testing.T) {
			stream := auxvStream(o.order, [2]uint64{atHWCAP, 1 << 1}, [2]uint64{atNull, 0})
			a, err := ParseAuxvWithOrder(bytes.NewReader(stream), o.order)
			if err != nil {
				t.Fatalf("ParseAuxvWithOrder: %v", err)
			}
			if a.Len() != 1 {
				t.Errorf("Len() = %d, want 1", a.Len())
			}
			h := DecodeHWCAP(a)
			if !h.ZARCH || h.Raw != 1<<1 {
				t.Errorf("zarch=%t raw=0x%x, want true / 0x2", h.ZARCH, h.Raw)
			}
			if got := h.Names(); len(got) != 1 || got[0] != "zarch" {
				t.Errorf("Names() = %v, want [zarch]", got)
			}
		})
	}
}

func TestParseAuxvMissingTerminator(t *testing.T) {
	for _, o := range auxvOrders {
		t.Run(o.name, func(t *testing.T) {
			// Complete pair, then EOF with no AT_NULL.
			stream := auxvStream(o.order, [2]uint64{atHWCAP, 1})
			_, err := ParseAuxvWithOrder(bytes.NewReader(stream), o.order)
			if err == nil {
				t.Fatal("expected an error for a stream without AT_NULL")
			}
			if !strings.Contains(err.Error(), "AT_NULL") {
				t.Errorf("error = %q, want it to mention AT_NULL", err)
			}
		})
	}
}

func TestParseAuxvEmptyStream(t *testing.T) {
	_, err := ParseAuxvWithOrder(bytes.NewReader(nil), binary.BigEndian)
	if err == nil || !strings.Contains(err.Error(), "AT_NULL") {
		t.Fatalf("error = %v, want missing AT_NULL", err)
	}
}

func TestParseAuxvTruncated(t *testing.T) {
	base := auxvStream(binary.BigEndian,
		[2]uint64{atHWCAP, 0xff},
		[2]uint64{atNull, 0},
	)
	cases := []struct {
		name string
		cut  int
	}{
		{"mid value word", 4}, // keeps AT_NULL's type, loses half its value
		{"mid type word", 12}, // cuts four bytes into AT_NULL's type
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseAuxvWithOrder(bytes.NewReader(base[:len(base)-c.cut]), binary.BigEndian)
			if err == nil {
				t.Fatal("expected a truncation error")
			}
			if !strings.Contains(err.Error(), "truncated") {
				t.Errorf("error = %q, want it to mention truncation", err)
			}
		})
	}
}

func TestParseAuxvHWCAP2Only(t *testing.T) {
	for _, o := range auxvOrders {
		t.Run(o.name, func(t *testing.T) {
			stream := auxvStream(o.order, [2]uint64{atHWCAP2, 1 << 15}, [2]uint64{atNull, 0})
			a, err := ParseAuxvWithOrder(bytes.NewReader(stream), o.order)
			if err != nil {
				t.Fatalf("ParseAuxvWithOrder: %v", err)
			}
			if a.HWCAP() != 0 {
				t.Errorf("HWCAP() = 0x%x, want 0 when AT_HWCAP is absent", a.HWCAP())
			}
			h := DecodeHWCAP(a)
			if h.Raw != 0 || h.Raw2 != 1<<15 {
				t.Errorf("Raw=0x%x Raw2=0x%x, want 0 and 0x8000", h.Raw, h.Raw2)
			}
			// s390x defines no AT_HWCAP2 bits, so it must not invent names.
			if h.VXE2 {
				t.Error("AT_HWCAP2 bit 15 leaked into the AT_HWCAP vxe2 field")
			}
			if len(h.Names()) != 0 {
				t.Errorf("Names() = %v, want none", h.Names())
			}
		})
	}
}

func TestParseAuxvImmediateTerminator(t *testing.T) {
	a, err := ParseAuxvWithOrder(bytes.NewReader(auxvStream(binary.BigEndian, [2]uint64{atNull, 0})), binary.BigEndian)
	if err != nil {
		t.Fatalf("ParseAuxvWithOrder: %v", err)
	}
	if a.Len() != 0 {
		t.Errorf("Len() = %d, want 0", a.Len())
	}
	if a.HWCAP() != 0 {
		t.Errorf("HWCAP() = 0x%x, want 0", a.HWCAP())
	}
}

func TestParseAuxvRejectsNil(t *testing.T) {
	if _, err := ParseAuxvWithOrder(nil, binary.BigEndian); err == nil {
		t.Error("nil reader accepted")
	}
	if _, err := ParseAuxvWithOrder(bytes.NewReader(nil), nil); err == nil {
		t.Error("nil byte order accepted")
	}
}

func TestReadAuxvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auxv")
	want := uint64(1<<11) | (1 << 22)
	data := auxvStream(binary.NativeEndian, [2]uint64{atHWCAP, want}, [2]uint64{atNull, 0})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	a, err := ReadAuxv(path)
	if err != nil {
		t.Fatalf("ReadAuxv: %v", err)
	}
	if a.HWCAP() != want {
		t.Errorf("HWCAP() = 0x%x, want 0x%x", a.HWCAP(), want)
	}

	if _, err := ReadAuxv(filepath.Join(dir, "missing")); err == nil {
		t.Error("ReadAuxv accepted a missing file")
	}
}

func TestGetHWCAPLive(t *testing.T) {
	h, err := GetHWCAP()
	if err != nil {
		t.Fatalf("GetHWCAP: %v", err)
	}
	t.Logf("AT_HWCAP=0x%x AT_HWCAP2=0x%x names=%q", h.Raw, h.Raw2, h.Names())
	if runtime.GOARCH == "s390x" && !h.Has("zarch") {
		t.Error("s390x always advertises zarch in AT_HWCAP")
	}
}

func TestHWCAPNamesAndHas(t *testing.T) {
	h := HWCAP{ZARCH: true, VX: true, SIE: true}
	if got, want := strings.Join(h.Names(), " "), "zarch vx sie"; got != want {
		t.Errorf("Names() = %q, want %q", got, want)
	}
	if h.String() != "zarch vx sie" {
		t.Errorf("String() = %q", h.String())
	}
	for _, name := range []string{"zarch", "vx", "sie"} {
		if !h.Has(name) {
			t.Errorf("Has(%q) = false", name)
		}
	}
	for _, name := range []string{"vxe", "", "ZARCH"} {
		if h.Has(name) {
			t.Errorf("Has(%q) = true, want false", name)
		}
	}
}

func TestNewHWCAPAllNames(t *testing.T) {
	// Bits 0..22 are every capability s390x currently names.
	h := NewHWCAP(0x7fffff, 0)
	want := "esan3 zarch stfle msa ldisp eimm dfp edat etf3eh highgprs te vx vxd vxe gs vxe2 vxp sort dflt vxp2 nnpa pcimio sie"
	if got := h.String(); got != want {
		t.Errorf("String() = %q\nwant %q", got, want)
	}
}

func TestHWCAPEdatName(t *testing.T) {
	// The kernel enum calls bit 7 HWCAP_NR_HPAGE but prints "edat"; the
	// user-visible spelling is the one that must round-trip.
	h := NewHWCAP(1<<7, 0)
	if !h.EDAT || !h.Has("edat") {
		t.Error("bit 7 must decode to the edat capability")
	}
	if h.Has("hpage") {
		t.Error("Has(hpage) must be false; the printed token is edat")
	}
}

func TestNewHWCAPUnknownBits(t *testing.T) {
	h := NewHWCAP(1<<63, 1<<62)
	if len(h.Names()) != 0 {
		t.Errorf("Names() = %v, want none for unnamed bits", h.Names())
	}
	if h.Raw != 1<<63 || h.Raw2 != 1<<62 {
		t.Errorf("Raw=0x%x Raw2=0x%x; unknown bits must be preserved", h.Raw, h.Raw2)
	}
}
