package sysinfo

// Coverage tests for branches that the fixtures in sysinfo_test.go and the
// feature tests do not reach. The hard-to-hit kernel-table paths
// (GetHardwareProfile's /proc/cpuinfo open failure, GetHWCAP's auxv read
// failure, DetectDualStack's open/parse/InterfaceAddrs failures) are
// intentionally left alone: reaching them would require seam APIs that the
// production code does not need.

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuxvZeroValueLookup(t *testing.T) {
	var a Auxv
	if v, ok := a.Lookup(atHWCAP); ok || v != 0 {
		t.Errorf("zero Auxv Lookup = 0x%x, %t; want 0, false", v, ok)
	}
	if a.Len() != 0 {
		t.Errorf("zero Auxv Len() = %d, want 0", a.Len())
	}
	if a.HWCAP() != 0 || a.HWCAP2() != 0 {
		t.Errorf("zero Auxv HWCAP=0x%x HWCAP2=0x%x, want 0, 0", a.HWCAP(), a.HWCAP2())
	}
}

func TestReadAuxvRejectsMalformedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auxv")
	if err := os.WriteFile(path, []byte("not an auxv"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err := ReadAuxv(path)
	if err == nil {
		t.Fatal("ReadAuxv accepted a malformed file")
	}
	if !strings.Contains(err.Error(), "read") {
		t.Errorf("error = %q, want it to identify the read failure", err)
	}
}

func TestParseAuxvTruncatedBeforeValue(t *testing.T) {
	// A complete 8-byte type word and then EOF: the value half of the pair is
	// missing, which is different from a partial value word.
	var w [8]byte
	binary.BigEndian.PutUint64(w[:], atHWCAP)
	_, err := ParseAuxvWithOrder(bytes.NewReader(w[:]), binary.BigEndian)
	if err == nil {
		t.Fatal("expected a truncation error")
	}
	if !strings.Contains(err.Error(), "truncated") {
		t.Errorf("error = %q, want it to mention truncation", err)
	}
}

func TestParseCPUInfoTypeAndUnknownLines(t *testing.T) {
	// `type` is the only key mapped to Virtualization; a line without a colon
	// and non-numeric/out-of-range facility tokens must all be tolerated.
	input := "type            : guest\n" +
		"garbage-without-colon\n" +
		"machine         : 8561\n" +
		"facilities      : 1 2 zz 300 -4 42\n"

	p := ParseCPUInfo(strings.NewReader(input))
	if p.Virtualization != "guest" {
		t.Errorf("Virtualization = %q, want guest", p.Virtualization)
	}
	if p.MachineType != "8561" {
		t.Errorf("MachineType = %q, want 8561", p.MachineType)
	}
	if p.Facilities.Count() != 3 {
		t.Errorf("Facilities.Count() = %d, want 3 (1, 2, 42)", p.Facilities.Count())
	}
	for _, n := range []int{1, 2, 42} {
		if !p.Facilities.Has(n) {
			t.Errorf("Has(%d) = false, want true", n)
		}
	}
	for _, n := range []int{300, 4} {
		if p.Facilities.Has(n) {
			t.Errorf("Has(%d) = true, want false", n)
		}
	}
}

func TestParseIfInet6ScannerError(t *testing.T) {
	// One line longer than bufio.Scanner's 64 KiB token limit makes Scan stop
	// with ErrTooLong; the parser must return that error instead of silently
	// reporting a partial result.
	_, err := ParseIfInet6(strings.NewReader(strings.Repeat("a", 70*1024)))
	if err == nil {
		t.Fatal("expected the scanner token-too-long error")
	}
}
