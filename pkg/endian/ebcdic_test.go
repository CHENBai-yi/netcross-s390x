package endian

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// The two golden strings below are the 256 rune code points produced by
// CPython's built-in codecs, one four-hex-digit field per byte position:
//
//	python3 -c 'print("".join("%04X" % ord(c) for c in bytes(range(256)).decode("cp037")))'
//
// Pinning the whole table (rather than spot-checking a few characters) means
// any single-entry transcription or codec regression fails this test loudly.
const cp037Golden = "0000000100020003009C00090086007F0097008D008E000B000C000D000E000F0010001100120013009D008500080087001800190092008F001C001D001E001F00800081008200830084000A0017001B00880089008A008B008C0005000600070090009100160093009400950096000400980099009A009B00140015009E001A002000A000E200E400E000E100E300E500E700F100A2002E003C0028002B007C002600E900EA00EB00E800ED00EE00EF00EC00DF00210024002A0029003B00AC002D002F00C200C400C000C100C300C500C700D100A6002C0025005F003E003F00F800C900CA00CB00C800CD00CE00CF00CC0060003A002300400027003D002200D800610062006300640065006600670068006900AB00BB00F000FD00FE00B100B0006A006B006C006D006E006F00700071007200AA00BA00E600B800C600A400B5007E0073007400750076007700780079007A00A100BF00D000DD00DE00AE005E00A300A500B700A900A700B600BC00BD00BE005B005D00AF00A800B400D7007B00410042004300440045004600470048004900AD00F400F600F200F300F5007D004A004B004C004D004E004F00500051005200B900FB00FC00F900FA00FF005C00F70053005400550056005700580059005A00B200D400D600D200D300D5003000310032003300340035003600370038003900B300DB00DC00D900DA009F"

const cp500Golden = "0000000100020003009C00090086007F0097008D008E000B000C000D000E000F0010001100120013009D008500080087001800190092008F001C001D001E001F00800081008200830084000A0017001B00880089008A008B008C0005000600070090009100160093009400950096000400980099009A009B00140015009E001A002000A000E200E400E000E100E300E500E700F1005B002E003C0028002B0021002600E900EA00EB00E800ED00EE00EF00EC00DF005D0024002A0029003B005E002D002F00C200C400C000C100C300C500C700D100A6002C0025005F003E003F00F800C900CA00CB00C800CD00CE00CF00CC0060003A002300400027003D002200D800610062006300640065006600670068006900AB00BB00F000FD00FE00B100B0006A006B006C006D006E006F00700071007200AA00BA00E600B800C600A400B5007E0073007400750076007700780079007A00A100BF00D000DD00DE00AE00A200A300A500B700A900A700B600BC00BD00BE00AC007C00AF00A800B400D7007B00410042004300440045004600470048004900AD00F400F600F200F300F5007D004A004B004C004D004E004F00500051005200B900FB00FC00F900FA00FF005C00F70053005400550056005700580059005A00B200D400D600D200D300D5003000310032003300340035003600370038003900B300DB00DC00D900DA009F"

// goldenTable renders a code page's 256 rune assignments in the same format as
// the golden constants, with "----" marking an unassigned position.
func goldenTable(c *CodePage) string {
	var sb strings.Builder
	for _, r := range c.table {
		if r == noRune {
			sb.WriteString("----")
			continue
		}
		fmt.Fprintf(&sb, "%04X", r)
	}
	return sb.String()
}

func TestCodePageGoldenTables(t *testing.T) {
	cases := []struct {
		cp   *CodePage
		want string
	}{
		{CP037, cp037Golden},
		{CP500, cp500Golden},
	}
	for _, c := range cases {
		if got := goldenTable(c.cp); got != c.want {
			t.Errorf("%s: 256-entry table does not match the Python codec golden\n got %s\nwant %s",
				c.cp.Name, got, c.want)
		}
	}
	if CP037.Name != "CP037" || CP500.Name != "CP500" {
		t.Fatalf("code page names = %q/%q, want CP037/CP500", CP037.Name, CP500.Name)
	}
}

func TestCodePageKnownVectors(t *testing.T) {
	wantHello := []byte{0xC8, 0xC5, 0xD3, 0xD3, 0xD6}
	wantDigits := []byte{0xF0, 0xF1, 0xF2, 0xF3, 0xF4, 0xF5, 0xF6, 0xF7, 0xF8, 0xF9}
	for _, cp := range []*CodePage{CP037, CP500} {
		got, err := cp.Encode("HELLO")
		if err != nil {
			t.Fatalf("%s Encode(HELLO): %v", cp.Name, err)
		}
		if !bytes.Equal(got, wantHello) {
			t.Errorf("%s Encode(HELLO) = % X, want % X", cp.Name, got, wantHello)
		}
		got, err = cp.Encode("0123456789")
		if err != nil {
			t.Fatalf("%s Encode(digits): %v", cp.Name, err)
		}
		if !bytes.Equal(got, wantDigits) {
			t.Errorf("%s Encode(digits) = % X, want % X", cp.Name, got, wantDigits)
		}
		if b, err := cp.Encode(" "); err != nil || !bytes.Equal(b, []byte{0x40}) {
			t.Errorf("%s Encode(space) = % X, %v, want 40", cp.Name, b, err)
		}
		if b, err := cp.Encode("A"); err != nil || !bytes.Equal(b, []byte{0xC1}) {
			t.Errorf("%s Encode(A) = % X, %v, want C1", cp.Name, b, err)
		}
		if s, err := cp.Decode(wantHello); err != nil || s != "HELLO" {
			t.Errorf("%s Decode(C8 C5 D3 D3 D6) = %q, %v, want HELLO", cp.Name, s, err)
		}
		if s, err := cp.Decode([]byte{0x40}); err != nil || s != " " {
			t.Errorf("%s Decode(0x40) = %q, %v, want space", cp.Name, s, err)
		}
		if s, err := cp.Decode([]byte{0xC1}); err != nil || s != "A" {
			t.Errorf("%s Decode(0xC1) = %q, %v, want A", cp.Name, s, err)
		}
	}
}

func TestCodePageNationalDifferences(t *testing.T) {
	// The offsets where CP037 and CP500 disagree, derived from CPython:
	//   python3 -c 'a=bytes(range(256)).decode("cp037");b=bytes(range(256)).decode("cp500");print([hex(i) for i in range(256) if a[i]!=b[i]])'
	// Both pages are US EBCDIC for letters and digits; they differ only on
	// the national-character positions.
	wantOffsets := []byte{0x4A, 0x4F, 0x5A, 0x5F, 0xB0, 0xBA, 0xBB}
	var gotOffsets []byte
	for i := 0; i < 256; i++ {
		if CP037.table[i] != CP500.table[i] {
			gotOffsets = append(gotOffsets, byte(i))
		}
	}
	if !bytes.Equal(gotOffsets, wantOffsets) {
		t.Fatalf("CP037/CP500 differing offsets = % X, want % X", gotOffsets, wantOffsets)
	}

	// Pin the actual character at every differing position, not just that
	// "they differ": a wrong-but-different mapping must fail too.
	pairs := []struct {
		off  byte
		cp37 rune
		cp50 rune
	}{
		{0x4A, '¢', '['},
		{0x4F, '|', '!'},
		{0x5A, '!', ']'},
		{0x5F, '¬', '^'},
		{0xB0, '^', '¢'},
		{0xBA, '[', '¬'},
		{0xBB, ']', '|'},
	}
	for _, p := range pairs {
		if CP037.table[p.off] != p.cp37 {
			t.Errorf("CP037[0x%02X] = U+%04X, want U+%04X", p.off, CP037.table[p.off], p.cp37)
		}
		if CP500.table[p.off] != p.cp50 {
			t.Errorf("CP500[0x%02X] = U+%04X, want U+%04X", p.off, CP500.table[p.off], p.cp50)
		}
	}
	// The same difference must be visible through the public Decode path.
	if s, _ := CP037.Decode([]byte{0x4A}); s != "¢" {
		t.Errorf("CP037.Decode(0x4A) = %q, want ¢", s)
	}
	if s, _ := CP500.Decode([]byte{0x4A}); s != "[" {
		t.Errorf("CP500.Decode(0x4A) = %q, want [", s)
	}
}

func TestCodePageRoundTripAllBytes(t *testing.T) {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	for _, cp := range []*CodePage{CP037, CP500} {
		s, err := cp.Decode(all)
		if err != nil {
			t.Fatalf("%s Decode(all 256 bytes): %v", cp.Name, err)
		}
		if n := utf8.RuneCountInString(s); n != 256 {
			t.Fatalf("%s Decode produced %d runes, want 256", cp.Name, n)
		}
		back, err := cp.Encode(s)
		if err != nil {
			t.Fatalf("%s Encode(decoded): %v", cp.Name, err)
		}
		if !bytes.Equal(back, all) {
			for i := range all {
				if back[i] != all[i] {
					t.Fatalf("%s round trip differs at byte 0x%02X: got 0x%02X", cp.Name, i, back[i])
				}
			}
		}
	}
}

func TestCodePageDecodeUnmappedByte(t *testing.T) {
	// CP037 and CP500 are complete by construction, so exercise the error
	// contract on a copy with holes: the decoder must name the first
	// unassigned byte and its offset.
	tbl := *CP037.table
	tbl[0x00] = noRune
	tbl[0x05] = noRune
	cp := newCodePage("PARTIAL", &tbl)

	_, err := cp.Decode([]byte{0xC1, 0x00})
	if !errors.Is(err, ErrUnmappedByte) {
		t.Fatalf("Decode over a hole = %v, want ErrUnmappedByte", err)
	}
	if !strings.Contains(err.Error(), "0x00") || !strings.Contains(err.Error(), "offset 1") {
		t.Fatalf("error %q does not name the byte and offset", err)
	}

	// The first unassigned byte wins even when a later one is also a hole.
	_, err = cp.Decode([]byte{0xC1, 0x05, 0x00})
	if !errors.Is(err, ErrUnmappedByte) || !strings.Contains(err.Error(), "0x05") ||
		!strings.Contains(err.Error(), "offset 1") {
		t.Fatalf("first unmapped byte not reported: %v", err)
	}

	// Lossy decoding substitutes U+FFFD and keeps going.
	got := cp.DecodeLossy([]byte{0xC1, 0x00, 0xC2})
	want := "A" + string(utf8.RuneError) + "B"
	if got != want {
		t.Fatalf("DecodeLossy = %q, want %q", got, want)
	}
}

func TestCodePageEncodeUnmappedRune(t *testing.T) {
	for _, cp := range []*CodePage{CP037, CP500} {
		out, err := cp.Encode("A\u6771B") // 東: not in any single-byte EBCDIC page
		if !errors.Is(err, ErrUnmappedRune) {
			t.Fatalf("%s Encode(unmapped rune) = %v, want ErrUnmappedRune", cp.Name, err)
		}
		if out != nil {
			t.Errorf("%s Encode returned % X alongside an error, want nil", cp.Name, out)
		}
		if !strings.Contains(err.Error(), "U+6771") || !strings.Contains(err.Error(), "at byte offset 1") {
			t.Errorf("%s error %q does not name the rune and offset", cp.Name, err)
		}
	}
	// The euro sign is not in CP037 either; it is a cp1140 character.
	if _, err := CP037.Encode("€"); !errors.Is(err, ErrUnmappedRune) {
		t.Fatalf("Encode(€) = %v, want ErrUnmappedRune", err)
	}
}

func TestCodePageNilAndEmpty(t *testing.T) {
	var nilCP *CodePage
	if _, err := nilCP.Decode([]byte{0x40}); !errors.Is(err, ErrNoCodePage) {
		t.Errorf("nil Decode = %v, want ErrNoCodePage", err)
	}
	if _, err := nilCP.Encode("A"); !errors.Is(err, ErrNoCodePage) {
		t.Errorf("nil Encode = %v, want ErrNoCodePage", err)
	}
	if got := nilCP.DecodeLossy([]byte{0x40}); got != "" {
		t.Errorf("nil DecodeLossy = %q, want empty", got)
	}
	if got := nilCP.Render([]byte{0x40}); got != "" {
		t.Errorf("nil Render = %q, want empty", got)
	}

	empty := &CodePage{Name: "EMPTY"}
	if _, err := empty.Decode([]byte{0x40}); !errors.Is(err, ErrNoCodePage) {
		t.Errorf("empty Decode = %v, want ErrNoCodePage", err)
	}
}

func TestCodePageRenderShape(t *testing.T) {
	enc, err := CP037.Encode("HELLO")
	if err != nil {
		t.Fatalf("Encode(HELLO): %v", err)
	}
	out := CP037.Render(enc)
	if !strings.HasSuffix(out, "\n") {
		t.Fatal("Render output does not end with a newline")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("Render of 5 bytes = %d lines, want 1", len(lines))
	}
	line := lines[0]
	// Fixed-width layout: 8 offset + 2 gap + 16 hex cells (3 each, plus one
	// group gap) + '|' + 16 text cells + '|'.
	const wantLineLen = 8 + 2 + 16*3 + 1 + 1 + 16 + 1
	if len(line) != wantLineLen {
		t.Fatalf("line length = %d, want %d (line=%q)", len(line), wantLineLen, line)
	}
	if !strings.HasPrefix(line, "00000000  ") {
		t.Errorf("offset column = %q, want 8-digit 00000000", line[:10])
	}
	if !strings.Contains(line, "C8 C5 D3 D3 D6") {
		t.Errorf("hex column does not contain the EBCDIC bytes: %q", line)
	}
	// Exactly two '|' delimiters; the text column is padded to 16 cells.
	if n := strings.Count(line, "|"); n != 2 {
		t.Fatalf("text column delimiters = %d, want 2", n)
	}
	text := line[strings.Index(line, "|")+1 : len(line)-1]
	if n := utf8.RuneCountInString(text); n != 16 {
		t.Errorf("text column width = %d runes, want 16", n)
	}
	if !strings.HasPrefix(text, "HELLO") {
		t.Errorf("text column = %q, want it to start with HELLO", text)
	}

	// A 20-byte payload spans two lines with offsets 16 apart, and the
	// short second line is padded rather than re-flowed.
	out = CP037.Render(bytes.Repeat([]byte{0xC1}, 20))
	lines = strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("Render of 20 bytes = %d lines, want 2", len(lines))
	}
	if !strings.HasPrefix(lines[0], "00000000  ") || !strings.HasPrefix(lines[1], "00000010  ") {
		t.Fatalf("offsets = %q / %q, want 00000000 / 00000010", lines[0][:8], lines[1][:8])
	}
	for i, l := range lines {
		if len(l) != wantLineLen {
			t.Errorf("line %d length = %d, want %d", i, len(l), wantLineLen)
		}
	}
	text = lines[1][strings.Index(lines[1], "|")+1 : len(lines[1])-1]
	if want := "AAAA" + strings.Repeat(" ", 12); text != want {
		t.Errorf("short-line text column = %q, want %q", text, want)
	}

	if got := CP037.Render(nil); got != "" {
		t.Errorf("Render(nil) = %q, want empty", got)
	}
}
