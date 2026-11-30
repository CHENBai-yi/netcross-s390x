package sysinfo

// s390x kernel HWCAP decoding from the ELF auxiliary vector.
//
// /proc/self/auxv is a stream of native-endian (type, value) pairs the kernel
// writes into every new process. The two entries this package needs are
// AT_HWCAP (16) and AT_HWCAP2 (26). On s390x AT_HWCAP is the same 64-bit
// elf_hwcap word the kernel prints on /proc/cpuinfo's `features` line and uses
// to pick instruction implementations in glibc and in Go's internal/cpu, so
// decoding it exposes what the running kernel actually advertises to user
// space, as opposed to the raw machine model reported by STFLE.
//
// The bit numbers below are the s390x ABI values from
// arch/s390/include/asm/elf.h (HWCAP_NR_*), verified against Linux v5.15
// (Ubuntu 5.15.0-204 headers on the target host). They are NOT the STFLE
// facility numbers: HWCAP bit 11 is the base vector facility (STFLE 129),
// HWCAP bit 22 is SIE, and so on. Reusing a facility number as an HWCAP bit
// index would silently decode the wrong capability, which is why the two
// number spaces are kept in separate files and separate tables.
//
// The kernel sets HWCAP_S390_SIE from SCLP SIE-format-2 support
// (sclp.has_sief2) rather than from an STFLE bit, and HWCAP_S390_DFP requires
// both STFLE 42 (DFP) and STFLE 44 (PFPO). Those asymmetries are exactly what
// crosscheck.go audits rather than "fixes".
//
// AT_HWCAP2 is parsed and stored because it is part of the auxv ABI, but
// s390x defines no bits in it today, so it contributes no names.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ELF auxiliary vector entry types used here. The values are the generic
// Linux values from include/uapi/linux/auxvec.h; s390x does not override
// AT_HWCAP or AT_HWCAP2.
const (
	atNull   = 0  // AT_NULL: terminates the vector
	atHWCAP  = 16 // AT_HWCAP: kernel user-space capability mask
	atHWCAP2 = 26 // AT_HWCAP2: secondary mask (unused on s390x today)
)

// defaultAuxvPath is the kernel's per-process auxiliary vector.
const defaultAuxvPath = "/proc/self/auxv"

// Auxv is a decoded ELF auxiliary vector: the (type, value) pairs the kernel
// passed to this process, with the terminating AT_NULL entry removed.
//
// The map is keyed by the generic ELF AT_* type numbers. Use Lookup for
// explicit access, or HWCAP/HWCAP2 for the two words this package decodes.
type Auxv struct {
	entries map[uint64]uint64
}

// Lookup returns the value of the first AT_* entry of the given type.
func (a Auxv) Lookup(typ uint64) (uint64, bool) {
	if a.entries == nil {
		return 0, false
	}
	v, ok := a.entries[typ]
	return v, ok
}

// Len returns the number of non-AT_NULL entries that were present.
func (a Auxv) Len() int { return len(a.entries) }

// HWCAP returns the AT_HWCAP word, or zero when the entry was absent.
func (a Auxv) HWCAP() uint64 {
	v, _ := a.Lookup(atHWCAP)
	return v
}

// HWCAP2 returns the AT_HWCAP2 word, or zero when the entry was absent.
func (a Auxv) HWCAP2() uint64 {
	v, _ := a.Lookup(atHWCAP2)
	return v
}

// readAuxWord reads one 8-byte auxv word in the given byte order. A clean EOF
// before any byte is returned as io.EOF so the caller can distinguish "the
// vector ended without AT_NULL" from "the vector was cut mid-entry".
func readAuxWord(r io.Reader, order binary.ByteOrder, what string) (uint64, error) {
	var b [8]byte
	n, err := io.ReadFull(r, b[:])
	if err != nil {
		if err == io.EOF && n == 0 {
			return 0, io.EOF
		}
		return 0, fmt.Errorf("auxv: truncated %s: %w", what, err)
	}
	return order.Uint64(b[:]), nil
}

// ParseAuxv parses an auxv stream using the host's native byte order.
//
// The ELF auxiliary vector is native-endian by definition, so this is the
// function to use for a real /proc/self/auxv. ParseAuxvWithOrder exists so the
// same stream can be exercised in both byte orders in tests.
func ParseAuxv(r io.Reader) (Auxv, error) {
	return ParseAuxvWithOrder(r, binary.NativeEndian)
}

// ParseAuxvWithOrder parses pairs of 8-byte native-endian words terminated by
// an AT_NULL (type 0) pair.
//
// The stream must end with AT_NULL: a file truncated after a whole number of
// pairs, or cut in the middle of a pair, is an error rather than a partial
// result, because a missing terminator can mean the reader consumed a short
// buffer and the remaining entries would be silently lost.
func ParseAuxvWithOrder(r io.Reader, order binary.ByteOrder) (Auxv, error) {
	if r == nil {
		return Auxv{}, errors.New("auxv: nil reader")
	}
	if order == nil {
		return Auxv{}, errors.New("auxv: nil byte order")
	}

	a := Auxv{entries: make(map[uint64]uint64)}
	for {
		typ, err := readAuxWord(r, order, "entry type")
		if err == io.EOF {
			return Auxv{}, errors.New("auxv: missing AT_NULL terminator")
		}
		if err != nil {
			return Auxv{}, err
		}

		val, err := readAuxWord(r, order, "entry value")
		if err == io.EOF {
			return Auxv{}, fmt.Errorf("auxv: truncated entry value: %w", io.ErrUnexpectedEOF)
		}
		if err != nil {
			return Auxv{}, err
		}

		if typ == atNull {
			return a, nil
		}
		a.entries[typ] = val
	}
}

// ReadAuxv opens path and parses it as an ELF auxiliary vector in the host's
// native byte order. An empty path means /proc/self/auxv.
func ReadAuxv(path string) (Auxv, error) {
	if path == "" {
		path = defaultAuxvPath
	}
	f, err := os.Open(path)
	if err != nil {
		return Auxv{}, fmt.Errorf("auxv: open %s: %w", path, err)
	}
	defer f.Close()

	a, err := ParseAuxv(f)
	if err != nil {
		return Auxv{}, fmt.Errorf("auxv: read %s: %w", path, err)
	}
	return a, nil
}

// GetHWCAP reads /proc/self/auxv and decodes AT_HWCAP and AT_HWCAP2.
func GetHWCAP() (HWCAP, error) {
	a, err := ReadAuxv("")
	if err != nil {
		return HWCAP{}, err
	}
	return DecodeHWCAP(a), nil
}

// DecodeHWCAP decodes the AT_HWCAP/AT_HWCAP2 words already read into an Auxv.
func DecodeHWCAP(a Auxv) HWCAP { return NewHWCAP(a.HWCAP(), a.HWCAP2()) }

// HWCAP is the decoded s390x AT_HWCAP (elf_hwcap) mask.
//
// The field names follow the Linux HWCAP_NR_* names, except EDAT: the kernel
// enum calls bit 7 HWCAP_NR_HPAGE but /proc/cpuinfo and glibc render that bit
// as "edat", so Names and String use the user-visible spelling. Each boolean
// says whether the corresponding bit was set in AT_HWCAP. Raw and Raw2 keep
// the undecoded words so callers can see bits this package does not name.
type HWCAP struct {
	Raw  uint64 `json:"raw"`
	Raw2 uint64 `json:"raw2,omitempty"`

	ESAN3    bool `json:"esan3,omitempty"`
	ZARCH    bool `json:"zarch,omitempty"`
	STFLE    bool `json:"stfle,omitempty"`
	MSA      bool `json:"msa,omitempty"`
	LDISP    bool `json:"ldisp,omitempty"`
	EIMM     bool `json:"eimm,omitempty"`
	DFP      bool `json:"dfp,omitempty"`
	EDAT     bool `json:"edat,omitempty"`
	ETF3EH   bool `json:"etf3eh,omitempty"`
	HighGPRS bool `json:"highgprs,omitempty"`
	TE       bool `json:"te,omitempty"`
	VX       bool `json:"vx,omitempty"`
	VXD      bool `json:"vxd,omitempty"`
	VXE      bool `json:"vxe,omitempty"`
	GS       bool `json:"gs,omitempty"`
	VXE2     bool `json:"vxe2,omitempty"`
	VXP      bool `json:"vxp,omitempty"`
	SORT     bool `json:"sort,omitempty"`
	DFLT     bool `json:"dflt,omitempty"`
	VXP2     bool `json:"vxp2,omitempty"`
	NNPA     bool `json:"nnpa,omitempty"`
	PCIMIO   bool `json:"pcimio,omitempty"`
	SIE      bool `json:"sie,omitempty"`
}

// hwcapFeature ties one printable /proc/cpuinfo feature token to its HWCAP bit
// and to the struct field that holds it. Keeping the names, bit numbers and
// accessors in one table prevents Names, Has and NewHWCAP from drifting apart.
type hwcapFeature struct {
	name string
	bit  uint
	get  func(HWCAP) bool
	set  func(*HWCAP)
}

// hwcapFeatures is ordered by HWCAP bit (0..22), which is also the order the
// kernel uses for the /proc/cpuinfo `features` line.
var hwcapFeatures = []hwcapFeature{
	{"esan3", 0, func(h HWCAP) bool { return h.ESAN3 }, func(h *HWCAP) { h.ESAN3 = true }},
	{"zarch", 1, func(h HWCAP) bool { return h.ZARCH }, func(h *HWCAP) { h.ZARCH = true }},
	{"stfle", 2, func(h HWCAP) bool { return h.STFLE }, func(h *HWCAP) { h.STFLE = true }},
	{"msa", 3, func(h HWCAP) bool { return h.MSA }, func(h *HWCAP) { h.MSA = true }},
	{"ldisp", 4, func(h HWCAP) bool { return h.LDISP }, func(h *HWCAP) { h.LDISP = true }},
	{"eimm", 5, func(h HWCAP) bool { return h.EIMM }, func(h *HWCAP) { h.EIMM = true }},
	{"dfp", 6, func(h HWCAP) bool { return h.DFP }, func(h *HWCAP) { h.DFP = true }},
	{"edat", 7, func(h HWCAP) bool { return h.EDAT }, func(h *HWCAP) { h.EDAT = true }},
	{"etf3eh", 8, func(h HWCAP) bool { return h.ETF3EH }, func(h *HWCAP) { h.ETF3EH = true }},
	{"highgprs", 9, func(h HWCAP) bool { return h.HighGPRS }, func(h *HWCAP) { h.HighGPRS = true }},
	{"te", 10, func(h HWCAP) bool { return h.TE }, func(h *HWCAP) { h.TE = true }},
	{"vx", 11, func(h HWCAP) bool { return h.VX }, func(h *HWCAP) { h.VX = true }},
	{"vxd", 12, func(h HWCAP) bool { return h.VXD }, func(h *HWCAP) { h.VXD = true }},
	{"vxe", 13, func(h HWCAP) bool { return h.VXE }, func(h *HWCAP) { h.VXE = true }},
	{"gs", 14, func(h HWCAP) bool { return h.GS }, func(h *HWCAP) { h.GS = true }},
	{"vxe2", 15, func(h HWCAP) bool { return h.VXE2 }, func(h *HWCAP) { h.VXE2 = true }},
	{"vxp", 16, func(h HWCAP) bool { return h.VXP }, func(h *HWCAP) { h.VXP = true }},
	{"sort", 17, func(h HWCAP) bool { return h.SORT }, func(h *HWCAP) { h.SORT = true }},
	{"dflt", 18, func(h HWCAP) bool { return h.DFLT }, func(h *HWCAP) { h.DFLT = true }},
	{"vxp2", 19, func(h HWCAP) bool { return h.VXP2 }, func(h *HWCAP) { h.VXP2 = true }},
	{"nnpa", 20, func(h HWCAP) bool { return h.NNPA }, func(h *HWCAP) { h.NNPA = true }},
	{"pcimio", 21, func(h HWCAP) bool { return h.PCIMIO }, func(h *HWCAP) { h.PCIMIO = true }},
	{"sie", 22, func(h HWCAP) bool { return h.SIE }, func(h *HWCAP) { h.SIE = true }},
}

// NewHWCAP decodes raw AT_HWCAP and AT_HWCAP2 words. It is exported so callers
// that obtained the words another way (and tests that build synthetic masks)
// do not have to go through /proc/self/auxv.
func NewHWCAP(hwcap, hwcap2 uint64) HWCAP {
	h := HWCAP{Raw: hwcap, Raw2: hwcap2}
	for _, f := range hwcapFeatures {
		if hwcap&(1<<f.bit) != 0 {
			f.set(&h)
		}
	}
	return h
}

// Names returns the enabled capability names in ascending HWCAP bit order.
// The order is stable and matches the kernel's /proc/cpuinfo `features` line;
// AT_HWCAP2 currently contributes no names on s390x.
func (h HWCAP) Names() []string {
	out := make([]string, 0, len(hwcapFeatures))
	for _, f := range hwcapFeatures {
		if f.get(h) {
			out = append(out, f.name)
		}
	}
	return out
}

// Has reports whether the named capability is enabled. Names are the tokens
// the kernel prints on the `features` line ("vx", "vxe2", "sie", ...); an
// unknown name returns false rather than panicking.
func (h HWCAP) Has(name string) bool {
	for _, f := range hwcapFeatures {
		if f.name == name {
			return f.get(h)
		}
	}
	return false
}

// String renders the enabled capability names in bit order, space-separated,
// in the same shape as the /proc/cpuinfo `features` value.
func (h HWCAP) String() string { return strings.Join(h.Names(), " ") }
