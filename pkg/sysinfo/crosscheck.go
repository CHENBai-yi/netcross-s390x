package sysinfo

// Cross-checking the three s390x views of a capability.
//
// A mainframe capability such as the vector facility shows up in three
// independent places:
//
//   - the `features` token on /proc/cpuinfo's features line. On s390x the
//     kernel generates that line from elf_hwcap, the same word it passes as
//     AT_HWCAP, so it describes what the running kernel advertises to user
//     space.
//   - the AT_HWCAP bit in the ELF auxiliary vector. This is the machine-
//     readable form of the same elf_hwcap word.
//   - the STFLE facility bitmap printed on /proc/cpuinfo's `facilities` line,
//     decoded here as a FacilitySet. STFLE reports the facilities the LPAR or
//     machine model actually installed, independent of kernel version and
//     configuration.
//
// The two views legitimately disagree. An older kernel may not know a newer
// facility, so STFLE has the bit but elf_hwcap never advertises it (and the
// `features` line therefore does not name it). A kernel may mask a facility it
// knows about (booting with "novx" clears HWCAP_S390_VXRS even though STFLE
// 129 is installed). Conversely some capabilities live in only one view at all:
// HWCAP_S390_SIE is derived from SCLP SIE-format-2 support (sclp.has_sief2),
// not from any STFLE bit, and HWCAP_S390_DFP additionally requires the PFPO
// facility (44), so STFLE 42 alone is not enough.
//
// Because none of those situations is a fault, CrossCheck only reports. It
// never panics, never mutates the profile, and never "corrects" one view to
// match another. A non-empty Audit is a prompt to look at the kernel and
// machine model, not an error.
//
// A capability is either STFLE-expressible -- it has a facility number that
// the bitmap can carry -- or HWCAP-only. Only the STFLE-expressible rows are
// compared against the bitmap and counted in Checked, because an HWCAP-only
// capability has no STFLE bit to disagree with; it is recorded in
// Audit.HWCAPOnly instead. Conflating the two classes (as this package once did
// by modelling SIE as STFLE bit 5) manufactures a contradiction out of a
// modelling error, which is exactly what the HWCAPOnly flag prevents.

import (
	"fmt"
	"strings"
)

// Contradiction records one capability whose features/HWCAP and STFLE
// descriptions disagree. Each value field is "present" or "absent" so a
// rendered line is self-describing.
type Contradiction struct {
	Subject    string `json:"subject"`
	Features   string `json:"features"`
	Facilities string `json:"facilities"`
	HWCAP      string `json:"hwcap"`
	Detail     string `json:"detail"`
}

// String renders a contradiction as one human-readable line.
func (c Contradiction) String() string {
	return fmt.Sprintf("%s: features=%s facilities=%s hwcap=%s (%s)",
		c.Subject, c.Features, c.Facilities, c.HWCAP, c.Detail)
}

// Audit is the result of CrossCheck. Checked is the number of STFLE-expressible
// capabilities that had a features token and were therefore fully compared;
// Contradictions holds only the rows where the STFLE and HWCAP views disagreed.
// HWCAPOnly lists the capabilities that exist only in the kernel view and have
// no STFLE bit to compare against; they are neither counted nor checked.
type Audit struct {
	Checked        int             `json:"checked"`
	Contradictions []Contradiction `json:"contradictions,omitempty"`
	HWCAPOnly      []string        `json:"hwcap_only,omitempty"`
}

// String renders the audit summary followed by one line per contradiction.
func (a Audit) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "capability audit: %d checked, %d contradictions", a.Checked, len(a.Contradictions))
	if len(a.HWCAPOnly) > 0 {
		fmt.Fprintf(&b, ", %d hwcap-only (%s)", len(a.HWCAPOnly), strings.Join(a.HWCAPOnly, ", "))
	}
	for _, c := range a.Contradictions {
		b.WriteString("\n  ")
		b.WriteString(c.String())
	}
	return b.String()
}

// capability is one row of the cross-check table.
//
// Feature is the token on /proc/cpuinfo's `features` line. Facility is the
// z/Architecture STFLE facility number that installs the capability (the same
// number /proc/cpuinfo prints on its `facilities` line), not a HWCAP bit
// number. HWCAPOnly marks a capability that has no STFLE representation at all:
// its Facility is then meaningless and the row is listed rather than compared.
// HWCAP is the AT_HWCAP token; Note is extra context shown only when the row
// contradicts.
type capability struct {
	Name      string
	Feature   string
	Facility  int
	HWCAP     string
	HWCAPOnly bool
	Note      string
}

// capabilities is deliberately data, not a switch: adding a capability is one
// line and the report order stays stable.
//
// The facility numbers were checked against QEMU's
// target/s390x/cpu_features_def.h.inc (the canonical STFL assignment used to
// build guest facility lists) and against Linux v5.15's setup_hwcaps():
//
//	vx   129  HWCAP bit 11
//	vxd  134  HWCAP bit 12
//	vxe  135  HWCAP bit 13
//	vxe2 148  HWCAP bit 15
//	dfp   42  HWCAP bit 6
//	gs   133  HWCAP bit 14
//	sort 150  HWCAP bit 17
//	nnpa 165  HWCAP bit 20
//
// sie is HWCAP-only. The kernel derives HWCAP_S390_SIE from SCLP SIE-format-2
// support (sclp.has_sief2), not from an STFLE bit; STFLE bit 5 is canonically
// the IDTE region-table-clearing facility (see FacilitySet.HasIDTERegionTable),
// so there is no STFLE number that could ever be compared against it. The row
// records that fact instead of manufacturing a contradiction.
var capabilities = []capability{
	{Name: "sie", Feature: "sie", HWCAP: "sie", HWCAPOnly: true,
		Note: "HWCAP_S390_SIE reflects SCLP SIE-format-2 support; SIE is not an STFLE facility"},
	{Name: "vx", Feature: "vx", Facility: 129, HWCAP: "vx",
		Note: "HWCAP_VXRS reflects MACHINE_HAS_VX, which booting with novx clears"},
	{Name: "vxd", Feature: "vxd", Facility: 134, HWCAP: "vxd"},
	{Name: "vxe", Feature: "vxe", Facility: 135, HWCAP: "vxe"},
	{Name: "vxe2", Feature: "vxe2", Facility: 148, HWCAP: "vxe2"},
	{Name: "dfp", Feature: "dfp", Facility: 42, HWCAP: "dfp",
		Note: "HWCAP_DFP also requires the PFPO facility (STFLE 44)"},
	{Name: "gs", Feature: "gs", Facility: 133, HWCAP: "gs",
		Note: "HWCAP_GS reflects MACHINE_HAS_GS"},
	{Name: "sort", Feature: "sort", Facility: 150, HWCAP: "sort"},
	{Name: "nnpa", Feature: "nnpa", Facility: 165, HWCAP: "nnpa"},
}

// presence renders a boolean as the word used in Contradiction values.
func presence(v bool) string {
	if v {
		return "present"
	}
	return "absent"
}

// contradictionDetail explains the direction of a disagreement and appends the
// row's note when it has one.
func contradictionDetail(c capability, facilities, hwcap bool) string {
	var b strings.Builder
	switch {
	case hwcap && !facilities:
		fmt.Fprintf(&b, "AT_HWCAP advertises %q but STFLE facility %d is clear", c.HWCAP, c.Facility)
	case !hwcap && facilities:
		fmt.Fprintf(&b, "STFLE facility %d is installed but AT_HWCAP does not advertise %q", c.Facility, c.HWCAP)
	}
	if c.Note != "" {
		b.WriteString("; ")
		b.WriteString(c.Note)
	}
	return b.String()
}

// CrossCheck compares the features, STFLE facility and HWCAP views of every
// capability in the table.
//
// An STFLE-expressible capability is compared only when its token is present on
// the features line: without that token there are not three representations to
// compare, and a synthetic or partial profile should not produce noise. Checked
// counts those fully compared rows. A row is reported only when the STFLE bit
// and the HWCAP bit disagree; agreement of all three produces nothing.
//
// HWCAP-only capabilities are handled separately: when their token is present
// they are recorded in Audit.HWCAPOnly, never counted and never contradicted,
// because there is no STFLE bit they could disagree with.
func CrossCheck(p HardwareProfile, h HWCAP) Audit {
	features := p.FeatureSet
	if features == nil && p.Features != "" {
		// HardwareProfile built by hand rather than by ParseCPUInfo.
		features = ParseFeatures(p.Features)
	}

	var a Audit
	for _, c := range capabilities {
		if !features.Has(c.Feature) {
			continue
		}
		if c.HWCAPOnly {
			a.HWCAPOnly = append(a.HWCAPOnly, c.Name)
			continue
		}

		a.Checked++

		facilityOK := p.Facilities.Has(c.Facility)
		hwcapOK := h.Has(c.HWCAP)
		if facilityOK == hwcapOK {
			continue
		}

		a.Contradictions = append(a.Contradictions, Contradiction{
			Subject:    c.Name,
			Features:   presence(true),
			Facilities: presence(facilityOK),
			HWCAP:      presence(hwcapOK),
			Detail:     contradictionDetail(c, facilityOK, hwcapOK),
		})
	}
	return a
}
