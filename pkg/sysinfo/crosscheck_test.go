package sysinfo

import (
	"strings"
	"testing"
)

func auditProfile(features string, facilities ...int) HardwareProfile {
	return HardwareProfile{
		Features:   features,
		FeatureSet: ParseFeatures(features),
		Facilities: NewFacilitySet(facilities),
	}
}

func agreedHWCAP() HWCAP {
	return HWCAP{
		SIE: true, VX: true, VXD: true, VXE: true, VXE2: true,
		DFP: true, GS: true, SORT: true, NNPA: true,
	}
}

func TestCrossCheckAgreement(t *testing.T) {
	features := "sie vx vxd vxe vxe2 dfp gs sort nnpa"
	facilities := []int{5, 42, 129, 133, 134, 135, 148, 150, 165}

	a := CrossCheck(auditProfile(features, facilities...), agreedHWCAP())
	if a.Checked != 9 {
		t.Errorf("Checked = %d, want 9", a.Checked)
	}
	if len(a.Contradictions) != 0 {
		t.Fatalf("unexpected contradictions:\n%s", a.String())
	}
	if got := a.String(); !strings.Contains(got, "9 checked, 0 contradictions") {
		t.Errorf("String() = %q, want a clean summary", got)
	}
}

func TestCrossCheckRealWorldSIE(t *testing.T) {
	// This is the development host's shape: the kernel advertises HWCAP_SIE
	// and prints "sie" on the features line, while the STFLE bitmap has a
	// hole at bit 5. The audit must report it, with all three values.
	a := CrossCheck(auditProfile("sie vx", 129), HWCAP{SIE: true, VX: true})
	if a.Checked != 2 {
		t.Errorf("Checked = %d, want 2", a.Checked)
	}
	if len(a.Contradictions) != 1 {
		t.Fatalf("got %d contradictions, want 1:\n%s", len(a.Contradictions), a.String())
	}

	c := a.Contradictions[0]
	if c.Subject != "sie" {
		t.Errorf("Subject = %q, want sie", c.Subject)
	}
	if c.Features != "present" || c.Facilities != "absent" || c.HWCAP != "present" {
		t.Errorf("values = features=%q facilities=%q hwcap=%q, want present/absent/present",
			c.Features, c.Facilities, c.HWCAP)
	}

	line := a.String()
	for _, want := range []string{"sie", "features=present", "facilities=absent", "hwcap=present", "facility 5"} {
		if !strings.Contains(line, want) {
			t.Errorf("rendered audit %q does not contain %q", line, want)
		}
	}
}

func TestCrossCheckHWCAPNewerThanFacilities(t *testing.T) {
	// HWCAP and features know vxe2 (HWCAP bit 15) but the STFLE bitmap does
	// not install facility 148.
	a := CrossCheck(auditProfile("vxe2"), HWCAP{VXE2: true})
	if a.Checked != 1 || len(a.Contradictions) != 1 {
		t.Fatalf("Checked=%d contradictions=%d, want 1 and 1", a.Checked, len(a.Contradictions))
	}
	c := a.Contradictions[0]
	if c.Subject != "vxe2" || c.Facilities != "absent" || c.HWCAP != "present" {
		t.Errorf("got %+v, want vxe2 facilities=absent hwcap=present", c)
	}
	if !strings.Contains(c.Detail, "facility 148") {
		t.Errorf("Detail = %q, want it to name facility 148", c.Detail)
	}
}

func TestCrossCheckFacilityWithoutHWCAP(t *testing.T) {
	// The other direction: STFLE installs the facility but the kernel does not
	// advertise the HWCAP bit (older kernel or a masking boot option).
	a := CrossCheck(auditProfile("nnpa", 165), HWCAP{})
	if len(a.Contradictions) != 1 {
		t.Fatalf("got %d contradictions, want 1:\n%s", len(a.Contradictions), a.String())
	}
	c := a.Contradictions[0]
	if c.Subject != "nnpa" || c.Facilities != "present" || c.HWCAP != "absent" {
		t.Errorf("got %+v, want nnpa facilities=present hwcap=absent", c)
	}
	if !strings.Contains(c.Detail, "does not advertise") {
		t.Errorf("Detail = %q, want the HWCAP-missing direction", c.Detail)
	}
}

func TestCrossCheckSkipsAbsentFeature(t *testing.T) {
	// sie is true in HWCAP and false in facilities, but the features line does
	// not name it. Without all three representations the row is not audited.
	a := CrossCheck(auditProfile("vx", 129), HWCAP{VX: true, SIE: true})
	if a.Checked != 1 {
		t.Errorf("Checked = %d, want 1 (only vx)", a.Checked)
	}
	if len(a.Contradictions) != 0 {
		t.Fatalf("unexpected contradiction:\n%s", a.String())
	}
	if strings.Contains(a.String(), "sie") {
		t.Errorf("audit mentions sie despite it being absent from features: %s", a.String())
	}
}

func TestCrossCheckParsesFeaturesFallback(t *testing.T) {
	// A HardwareProfile built by hand may have Features but no FeatureSet.
	p := HardwareProfile{Features: "vx", Facilities: NewFacilitySet(nil)}
	a := CrossCheck(p, HWCAP{VX: true})
	if a.Checked != 1 || len(a.Contradictions) != 1 {
		t.Fatalf("Checked=%d contradictions=%d, want 1 and 1:\n%s", a.Checked, len(a.Contradictions), a.String())
	}
	if a.Contradictions[0].Subject != "vx" {
		t.Errorf("Subject = %q, want vx", a.Contradictions[0].Subject)
	}
}

func TestContradictionString(t *testing.T) {
	c := Contradiction{
		Subject:    "vx",
		Features:   "present",
		Facilities: "absent",
		HWCAP:      "present",
		Detail:     "detail text",
	}
	line := c.String()
	for _, want := range []string{"vx:", "features=present", "facilities=absent", "hwcap=present", "detail text"} {
		if !strings.Contains(line, want) {
			t.Errorf("String() = %q, missing %q", line, want)
		}
	}
}

func TestCrossCheckLiveHost(t *testing.T) {
	// Informational: the live profile must audit without panicking and find at
	// least one comparable capability. The specific contradictions are a
	// property of this kernel/LPAR and are only logged.
	p := GetHardwareProfile()
	h, err := GetHWCAP()
	if err != nil {
		t.Skipf("AT_HWCAP unavailable on this host: %v", err)
	}

	var a Audit
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("CrossCheck panicked on the live profile: %v", r)
			}
		}()
		a = CrossCheck(p, h)
	}()

	if a.Checked == 0 {
		t.Fatalf("live profile audited 0 capabilities (features=%q)", p.Features)
	}
	t.Logf("live audit: %s", a.String())
}
