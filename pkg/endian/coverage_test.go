package endian

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

// These tests target the error and edge-case paths of the codec. Each asserts
// the specific error value, not merely that some error occurred: the point of
// the latching Buffer is that a caller can tell ErrShortBuffer from
// ErrLengthOverflow and act differently, so the tests must distinguish them.

// --- buffer.go -----------------------------------------------------------

func TestNewWriterClampsNegativeCapacity(t *testing.T) {
	w := NewWriter(-5)
	if w.Cap() != 0 || w.Len() != 0 {
		t.Fatalf("NewWriter(-5) cap/len = %d/%d, want 0/0", w.Cap(), w.Len())
	}
	w.PutUint8(1)
	if !bytes.Equal(w.Bytes(), []byte{1}) {
		t.Fatalf("write after clamped capacity = % X, want 01", w.Bytes())
	}
}

func TestPutBytes32RejectsOversizePayload(t *testing.T) {
	w := NewWriter(0)
	w.PutBytes32(make([]byte, MaxVarintPayload+1))
	if !errors.Is(w.Err(), ErrLengthTooLarge) {
		t.Fatalf("want ErrLengthTooLarge, got %v", w.Err())
	}
	if len(w.Bytes()) != 0 {
		t.Fatalf("oversize PutBytes32 wrote %d bytes, want none", len(w.Bytes()))
	}
}

func TestPutRawIsNoOpAfterLatchedError(t *testing.T) {
	w := NewWriter(0)
	w.PutBytes(make([]byte, 0x10000)) // exceeds the uint16 prefix, latches an error
	if !errors.Is(w.Err(), ErrLengthTooLarge) {
		t.Fatalf("precondition: want ErrLengthTooLarge, got %v", w.Err())
	}
	w.PutRaw([]byte{0xAA, 0xBB})
	if len(w.Bytes()) != 0 {
		t.Fatalf("PutRaw after a latched error appended %d bytes", len(w.Bytes()))
	}
}

func TestReadBytes32DeclaredOverCap(t *testing.T) {
	// 0x01000001 = MaxVarintPayload+1 with no body: must fail on the cap
	// check, not by trying to allocate or by reading the buffer.
	r := NewBuffer([]byte{0x01, 0x00, 0x00, 0x01})
	if got := r.ReadBytes32(); got != nil {
		t.Fatalf("got % X, want nil", got)
	}
	if !errors.Is(r.Err(), ErrLengthOverflow) {
		t.Fatalf("want ErrLengthOverflow, got %v", r.Err())
	}
	if !strings.Contains(r.Err().Error(), "cap") {
		t.Fatalf("error %q does not report the cap check", r.Err())
	}
}

func TestReadBytes32DeclaredBeyondRemaining(t *testing.T) {
	// Declares 8 bytes (inside the cap) but only 3 follow.
	r := NewBuffer([]byte{0x00, 0x00, 0x00, 0x08, 0xAA, 0xBB, 0xCC})
	if got := r.ReadBytes32(); got != nil {
		t.Fatalf("got % X, want nil", got)
	}
	if !errors.Is(r.Err(), ErrLengthOverflow) {
		t.Fatalf("want ErrLengthOverflow, got %v", r.Err())
	}
	if !strings.Contains(r.Err().Error(), "remaining") {
		t.Fatalf("error %q does not report the remaining-bytes check", r.Err())
	}
}

func TestReadBytes32ShortPrefix(t *testing.T) {
	r := NewBuffer([]byte{0x00, 0x00})
	if got := r.ReadBytes32(); got != nil {
		t.Fatalf("got % X, want nil", got)
	}
	if !errors.Is(r.Err(), ErrShortBuffer) {
		t.Fatalf("want ErrShortBuffer, got %v", r.Err())
	}
}

func TestNegativeWidthReadLatchesNegativeLength(t *testing.T) {
	r := NewBuffer([]byte{1, 2, 3})
	if got := r.FixedBytes(-1); got != nil {
		t.Fatalf("FixedBytes(-1) = % X, want nil", got)
	}
	if !errors.Is(r.Err(), ErrNegativeLength) {
		t.Fatalf("want ErrNegativeLength, got %v", r.Err())
	}
	// View reports the same latched error through its ([]byte, error) shape.
	r2 := NewBuffer([]byte{1, 2, 3})
	if _, err := r2.View(-1); !errors.Is(err, ErrNegativeLength) {
		t.Fatalf("View(-1) = %v, want ErrNegativeLength", err)
	}
}

func TestRawReadsWithoutPrefix(t *testing.T) {
	r := NewBuffer([]byte{0x00, 0x01, 0xAA, 0xBB})
	if got := r.Raw(2); !bytes.Equal(got, []byte{0x00, 0x01}) {
		t.Fatalf("Raw(2) = % X, want 00 01", got)
	}
	if got := r.Raw(2); !bytes.Equal(got, []byte{0xAA, 0xBB}) {
		t.Fatalf("Raw(2) second read = % X, want AA BB", got)
	}
	if err := r.Err(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

type fixedMarshaler struct{ err error }

func (m fixedMarshaler) MarshalBE(w *Buffer) error { return m.err }

func TestMarshalPropagatesMarshalerError(t *testing.T) {
	sentinel := errors.New("marshal refused")
	if _, err := Marshal(fixedMarshaler{err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("want the marshaler error, got %v", err)
	}
}

type latchedMarshaler struct{}

func (latchedMarshaler) MarshalBE(w *Buffer) error {
	w.PutString(strings.Repeat("x", 0x10000)) // latches ErrLengthTooLarge
	return nil
}

func TestMarshalPropagatesLatchedError(t *testing.T) {
	if _, err := Marshal(latchedMarshaler{}); !errors.Is(err, ErrLengthTooLarge) {
		t.Fatalf("want ErrLengthTooLarge from the latched buffer, got %v", err)
	}
}

type latchedUnmarshaler struct{}

func (latchedUnmarshaler) UnmarshalBE(r *Buffer) error {
	_ = r.Uint64() // a 1-byte buffer latches ErrShortBuffer
	return nil
}

func TestUnmarshalPropagatesLatchedError(t *testing.T) {
	if err := Unmarshal([]byte{0x01}, latchedUnmarshaler{}); !errors.Is(err, ErrShortBuffer) {
		t.Fatalf("want ErrShortBuffer from the latched buffer, got %v", err)
	}
}

// --- wire.go -------------------------------------------------------------

func TestChecksumTruncatesOversizeHeader(t *testing.T) {
	// Checksum accepts a caller-truncated header: a slice longer than 16 is
	// cut to 16, a shorter one is used as-is, and neither path panics.
	long := bytes.Repeat([]byte{0xA5}, 20)
	if got, want := Checksum(long, nil), Checksum(long[:16], nil); got != want {
		t.Fatalf("Checksum(20-byte header) = 0x%08x, want first 16 bytes = 0x%08x", got, want)
	}
	short := []byte{0x01, 0x02, 0x03}
	payload := []byte("payload")
	want := crc32.Update(crc32.Update(0, castagnoli, short), castagnoli, payload)
	if got := Checksum(short, payload); got != want {
		t.Fatalf("Checksum(short header) = 0x%08x, want 0x%08x", got, want)
	}
}

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

func TestWriteToPropsagatesWriteError(t *testing.T) {
	sentinel := errors.New("sink closed")
	if _, err := (Frame{Type: MsgControl}).WriteTo(errWriter{err: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("want the writer error, got %v", err)
	}
}

func TestWriteToPropsagatesEncodeError(t *testing.T) {
	f := Frame{Type: MsgBenchBatch, Payload: make([]byte, MaxPayload+1)}
	if _, err := f.WriteTo(io.Discard); !errors.Is(err, ErrFrameTooBig) {
		t.Fatalf("want ErrFrameTooBig, got %v", err)
	}
}

func TestReadFrameBadMagic(t *testing.T) {
	bad := append([]byte(nil), knownFrame...)
	bad[0] = 'X'
	if _, err := ReadFrame(bytes.NewReader(bad)); !errors.Is(err, ErrBadMagic) {
		t.Fatalf("want ErrBadMagic, got %v", err)
	}
}

func TestReadFrameBadVersion(t *testing.T) {
	bad := append([]byte(nil), knownFrame...)
	bad[4] = 99
	if _, err := ReadFrame(bytes.NewReader(bad)); !errors.Is(err, ErrBadVersion) {
		t.Fatalf("want ErrBadVersion, got %v", err)
	}
}

func TestReadFrameDeclaredLengthTooBig(t *testing.T) {
	hdr := append([]byte(nil), knownFrame[:HeaderSize]...)
	binary.BigEndian.PutUint32(hdr[12:16], MaxPayload+1)
	if _, err := ReadFrame(bytes.NewReader(hdr)); !errors.Is(err, ErrFrameTooBig) {
		t.Fatalf("want ErrFrameTooBig, got %v", err)
	}
}

func TestReadFrameChecksumMismatch(t *testing.T) {
	bad := append([]byte(nil), knownFrame...)
	bad[HeaderSize] ^= 0xFF
	if _, err := ReadFrame(bytes.NewReader(bad)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("want ErrChecksum, got %v", err)
	}
}

func TestRecordStringFallsThroughOnOddWidths(t *testing.T) {
	// A latency record that is not exactly 8 bytes cannot be a nanosecond
	// count; it must fall back to the generic hex rendering, not panic.
	if got := (Record{Tag: TagLatencyNs, Value: []byte("x")}).String(); got != "0x0002=x" {
		t.Errorf("short latency record = %q, want 0x0002=x", got)
	}
	if got := (Record{Tag: TagStatus, Value: []byte("y")}).String(); got != "0x0003=y" {
		t.Errorf("short status record = %q, want 0x0003=y", got)
	}
	ts := make([]byte, 8)
	binary.BigEndian.PutUint64(ts, 12345)
	if got := (Record{Tag: TagTimestamp, Value: ts}).String(); got != "timestamp_ns=12345" {
		t.Errorf("timestamp record = %q, want timestamp_ns=12345", got)
	}
	if got := (Record{Tag: TagTimestamp, Value: []byte("z")}).String(); got != "0x0005=z" {
		t.Errorf("short timestamp record = %q, want 0x0005=z", got)
	}
}

// --- order.go ------------------------------------------------------------

func TestDetectWireOrderBothLengthsImplausible(t *testing.T) {
	b := make([]byte, HeaderSize)
	copy(b[0:4], Magic) // intact magic, but no length reading fits
	binary.BigEndian.PutUint32(b[12:16], 0xFFFFFFFF)
	if got := DetectWireOrder(b); got != OrderUnknown {
		t.Fatalf("DetectWireOrder = %s, want unknown", got)
	}
	a := AuditWireOrder(b)
	if a.Order != OrderUnknown {
		t.Errorf("Audit order = %s, want unknown", a.Order)
	}
	if a.LengthPlausible {
		t.Errorf("LengthPlausible = true, want false")
	}
	if !strings.Contains(a.Reason, "neither") {
		t.Errorf("Reason = %q, want the neither-magic explanation", a.Reason)
	}
}

func TestDetectWireOrderReversedMagicWithBigEndianLength(t *testing.T) {
	// The magic reads "SRCN" (a host-order write), yet the length field is
	// only plausible big-endian. The length witness must still classify it.
	b := make([]byte, HeaderSize)
	copy(b[0:4], reversedMagic)
	binary.BigEndian.PutUint32(b[12:16], 7) // the LE read 0x07000000 > MaxPayload
	if got := DetectWireOrder(b); got != OrderBigEndian {
		t.Fatalf("DetectWireOrder = %s, want big-endian", got)
	}
	a := AuditWireOrder(b)
	if a.MagicOK {
		t.Errorf("MagicOK = true, want false for %q", reversedMagic)
	}
	if !strings.Contains(a.Reason, "reversed but payload length") {
		t.Errorf("Reason = %q, want the reversed-magic big-endian explanation", a.Reason)
	}
}

func TestAuditWireOrderUnknownReasonAndString(t *testing.T) {
	a := AuditWireOrder(make([]byte, HeaderSize)) // NUL magic, zero length
	if a.Order != OrderUnknown {
		t.Fatalf("order = %s, want unknown", a.Order)
	}
	if !strings.Contains(a.Reason, "neither") {
		t.Errorf("Reason = %q, want the neither-magic explanation", a.Reason)
	}
	line := a.String()
	if !strings.Contains(line, "wire order unknown") || !strings.Contains(line, "magic ok=false") {
		t.Errorf("String() = %q, want the wire-order summary", line)
	}
}

func TestHintUnknown(t *testing.T) {
	if h := (OrderAudit{Order: OrderUnknown}).Hint(); !strings.Contains(h, "no wire order detected") {
		t.Errorf("unknown Hint() = %q, want the no-order sentence", h)
	}
}

// --- ebcdic.go ------------------------------------------------------------

func TestCodePageRenderMasksNonPrintingAndHoles(t *testing.T) {
	// EBCDIC controls decode to non-printing runes; Render must show '.'
	// rather than emit raw control bytes into a log.
	out := CP037.Render([]byte{0x00, 0x01, 0x02, 0x03})
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("Render of 4 bytes = %d lines, want 1", len(lines))
	}
	line := lines[0]
	text := line[strings.Index(line, "|")+1 : len(line)-1]
	if want := "...." + strings.Repeat(" ", 12); text != want {
		t.Errorf("control-byte text column = %q, want %q", text, want)
	}

	// An unassigned byte is also masked, and must not panic.
	tbl := *CP037.table
	tbl[0x00] = noRune
	cp := newCodePage("HOLE", &tbl)
	out = cp.Render([]byte{0x00})
	text = strings.Split(strings.TrimSuffix(out, "\n"), "\n")[0]
	text = text[strings.Index(text, "|")+1 : len(text)-1]
	if want := "." + strings.Repeat(" ", 15); text != want {
		t.Errorf("hole text column = %q, want a dot then padding", text)
	}

	// Printable non-ASCII runes (the cent sign at 0x4A) are emitted as text.
	out = CP037.Render([]byte{0x4A})
	if !strings.Contains(out, "|¢") {
		t.Errorf("cent sign not rendered in the text column: %q", out)
	}
	if n := utf8.RuneCountInString(out); n == 0 {
		t.Errorf("Render output is empty")
	}
}
