package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/CHENBai-yi/netcross-s390x/pkg/endian"
	"github.com/CHENBai-yi/netcross-s390x/pkg/exporter"
	"github.com/CHENBai-yi/netcross-s390x/pkg/netbench"
	"github.com/CHENBai-yi/netcross-s390x/pkg/sysinfo"
)

func TestParseTargets(t *testing.T) {
	tests := []struct {
		name  string
		spec  string
		want  []exporter.Target
		fails bool
	}{
		{
			name: "full url with path and query",
			spec: "https://example.com:8443/path?q=1",
			want: []exporter.Target{{URL: "https://example.com:8443/path?q=1", TCP: "example.com:8443", Name: "example.com:8443"}},
		},
		{
			name: "bare host:port",
			spec: "1.1.1.1:443",
			want: []exporter.Target{{URL: "https://1.1.1.1:443", TCP: "1.1.1.1:443", Name: "1.1.1.1:443"}},
		},
		{
			name: "bare host gets default port",
			spec: "dns.google",
			want: []exporter.Target{{URL: "https://dns.google:443", TCP: "dns.google:443", Name: "dns.google"}},
		},
		{
			name: "whitespace and empty entries skipped",
			spec: " 1.1.1.1:443 , , 8.8.8.8 ",
			want: []exporter.Target{
				{URL: "https://1.1.1.1:443", TCP: "1.1.1.1:443", Name: "1.1.1.1:443"},
				{URL: "https://8.8.8.8:443", TCP: "8.8.8.8:443", Name: "8.8.8.8"},
			},
		},
		{
			name:  "all empty spec fails",
			spec:  " , , ",
			fails: true,
		},
		{
			name:  "unparseable entry fails",
			spec:  "http://",
			fails: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTargets(tt.spec)
			if tt.fails {
				if err == nil {
					t.Fatalf("parseTargets(%q) = %v, want error", tt.spec, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTargets(%q): %v", tt.spec, err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d targets, want %d: %+v", len(got), len(tt.want), got)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("target %d = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestOptionsValidate(t *testing.T) {
	base := func() options {
		return options{format: "text", concurrency: 1, requests: 1, timeoutSec: 1, pollInterval: 1}
	}
	tests := []struct {
		name    string
		mutate  func(*options)
		wantErr string
	}{
		{"ok", func(o *options) {}, ""},
		{"bad format", func(o *options) { o.format = "bogus" }, "invalid -format"},
		{"json shorthand promotes", func(o *options) { o.jsonOutput = true }, ""},
		{"zero concurrency", func(o *options) { o.concurrency = 0 }, "-concurrency must be >= 1"},
		{"zero requests", func(o *options) { o.requests = 0 }, "-requests must be >= 1"},
		{"zero timeout", func(o *options) { o.timeoutSec = 0 }, "-timeout must be >= 1 second"},
		{"zero interval", func(o *options) { o.pollInterval = 0 }, "-interval must be >= 1 second"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := base()
			tt.mutate(&o)
			err := o.validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validate() = %v, want nil", err)
				}
				if tt.name == "json shorthand promotes" && o.format != "json" {
					t.Errorf("format = %q after -json promotion, want json", o.format)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validate() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestTruncate(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exact12chars", 12, "exact12chars"},
		{"a-very-long-target-name", 10, "a-very-..."},
		{"abcdef", 3, "abc"},
		{"abcdef", 2, "ab"},
	}
	for _, c := range cases {
		if got := truncate(c.in, c.n); got != c.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestYesNo(t *testing.T) {
	if yesNo(true) != "yes" {
		t.Errorf("yesNo(true) = %q, want yes", yesNo(true))
	}
	if yesNo(false) != "-" {
		t.Errorf("yesNo(false) = %q, want -", yesNo(false))
	}
}

func TestMsOrDash(t *testing.T) {
	if got := msOrDash(0); got != "-" {
		t.Errorf("msOrDash(0) = %q, want -", got)
	}
	if got := msOrDash(-time.Second); got != "-" {
		t.Errorf("msOrDash(negative) = %q, want -", got)
	}
	if got := msOrDash(1500 * time.Microsecond); got != "1.50 ms" {
		t.Errorf("msOrDash(1.5ms) = %q, want 1.50 ms", got)
	}
}

// syntheticResults builds two deterministic per-target results plus their
// aggregate, with no network involved.
func syntheticResults() ([]netbench.ConcurrentResult, []netbench.DualStackResult, netbench.ConcurrentResult) {
	results := []netbench.ConcurrentResult{
		{
			Target: "alpha", Requests: 10, Succeeded: 10, RPS: 42.5, SuccessRate: 100,
			Latency: netbench.Percentiles{Count: 10, P50: 12.5, P90: 20, P99: 25},
			TCP:     netbench.Percentiles{P50: 1.2},
			TLS:     netbench.Percentiles{P50: 2.3},
			TTFB:    netbench.Percentiles{P50: 8.1},
			Other:   netbench.Percentiles{P50: 0.9},
		},
		{
			Target: "beta", Requests: 10, Succeeded: 8, Failed: 2, RPS: 30.0, SuccessRate: 80,
			Latency: netbench.Percentiles{Count: 10, P50: 30, P90: 40, P99: 50},
			TCP:     netbench.Percentiles{P50: 3},
			TLS:     netbench.Percentiles{P50: 4},
			TTFB:    netbench.Percentiles{P50: 20},
			Other:   netbench.Percentiles{P50: 3},
			Errors:  map[string]int{"timeout": 2},
		},
	}
	dual := []netbench.DualStackResult{
		{Target: "alpha", HasIPv4: true, HasIPv6: false, IPv4RTT: 5 * time.Millisecond},
		{Target: "beta", HasIPv4: true, HasIPv6: true, IPv4RTT: 6 * time.Millisecond, IPv6RTT: 7 * time.Millisecond},
	}
	return results, dual, netbench.AggregateTotal(results)
}

func syntheticProfile() sysinfo.HardwareProfile {
	hw := sysinfo.NewHWCAP(0xffffffff, 0)
	audit := sysinfo.Audit{Checked: 8, HWCAPOnly: []string{"sie"}}
	return sysinfo.HardwareProfile{
		Arch:            "s390x",
		NumCPU:          2,
		MachineType:     "9175",
		Facilities:      sysinfo.NewFacilitySet([]int{129, 133, 134, 135, 148, 165}),
		HWCAP:           &hw,
		CapabilityAudit: &audit,
	}
}

func TestEmitJSON(t *testing.T) {
	results, dual, total := syntheticResults()
	var buf bytes.Buffer
	if err := emitJSON(syntheticProfile(), sysinfo.DualStack{}, results, dual, total, &buf); err != nil {
		t.Fatalf("emitJSON: %v", err)
	}

	var got map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	for _, key := range []string{"version", "timestamp", "hardware", "endian", "dual_stack", "report", "targets", "dual_targets", "capabilities", "capability_audit"} {
		if _, ok := got[key]; !ok {
			t.Errorf("JSON output missing key %q", key)
		}
	}
	if got["version"] != version {
		t.Errorf("version = %v, want %v", got["version"], version)
	}
	caps, ok := got["capabilities"].([]interface{})
	if !ok || len(caps) == 0 {
		t.Errorf("capabilities = %v, want a non-empty array", got["capabilities"])
	}
	audit, ok := got["capability_audit"].(map[string]interface{})
	if !ok {
		t.Fatalf("capability_audit = %v, want an object", got["capability_audit"])
	}
	if audit["checked"].(float64) != 8 {
		t.Errorf("capability_audit.checked = %v, want 8", audit["checked"])
	}
}

func TestEmitPrometheus(t *testing.T) {
	results, dual, _ := syntheticResults()
	var buf bytes.Buffer
	emitPrometheus(results, dual, &buf)
	out := buf.String()
	for _, want := range []string{
		"# HELP netcross_system_info",
		"netcross_probes_total 20",
		"netcross_probe_success{target=\"alpha\"} 1",
		"netcross_probe_success{target=\"beta\"} 0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prometheus output missing %q", want)
		}
	}
}

func TestEmitText(t *testing.T) {
	results, dual, total := syntheticResults()
	var buf bytes.Buffer
	emitText(syntheticProfile(), sysinfo.DualStack{}, results, dual, total, options{
		requests: 10, concurrency: 1, timeoutSec: 5,
	}, &buf)
	out := buf.String()
	for _, want := range []string{
		"alpha",
		"beta",
		"Summary: 20 requests | 18 ok | 2 failed",
		"Errors : timeout=2",
		"Kernel HWCAP",
		"Capability audit",
		"1 hwcap-only (sie)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q\n%s", want, out)
		}
	}
}

func TestAuditEmpty(t *testing.T) {
	if !auditEmpty(sysinfo.Audit{}) {
		t.Error("auditEmpty(zero) = false, want true")
	}
	if auditEmpty(sysinfo.Audit{Checked: 1}) {
		t.Error("auditEmpty(checked) = true, want false")
	}
}

func TestRunVersion(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"-version"}, &out, &errb)
	if code != 0 {
		t.Fatalf("run(-version) = %d, want 0; stderr=%s", code, errb.String())
	}
	s := out.String()
	if !strings.Contains(s, "NetCross-s390x v"+version) {
		t.Errorf("version output missing version line: %q", s)
	}
	if !strings.Contains(s, "Runtime:") {
		t.Errorf("version output missing Runtime line: %q", s)
	}
}

func TestRunUnknownFlag(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"-no-such-flag"}, &out, &errb)
	if code != 2 {
		t.Fatalf("run(unknown flag) = %d, want 2", code)
	}
	if errb.Len() == 0 {
		t.Error("unknown flag produced no stderr output")
	}
}

func TestRunBadFormat(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"-format", "bogus"}, &out, &errb)
	if code != 2 {
		t.Fatalf("run(-format bogus) = %d, want 2", code)
	}
	if !strings.Contains(errb.String(), "invalid -format") {
		t.Errorf("stderr = %q, want an invalid -format message", errb.String())
	}
}

// buildFrameHex encodes a frame carrying TLV records and returns it as a hex
// string, so the -inspect tests exercise the real codec.
func buildFrameHex(t *testing.T) string {
	t.Helper()
	payload, err := endian.EncodeTLV([]endian.Record{
		{Tag: endian.TagTarget, Value: []byte("1.1.1.1:443")},
		{Tag: endian.TagStatus, Value: []byte{0x00, 0xc8}},
	})
	if err != nil {
		t.Fatalf("EncodeTLV: %v", err)
	}
	f := endian.Frame{Type: endian.MsgProbeResp, Sequence: 7, Payload: payload}
	raw, err := f.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return hex.EncodeToString(raw)
}

func TestRunInspectValid(t *testing.T) {
	hexStr := buildFrameHex(t)
	var out, errb bytes.Buffer
	code := run([]string{"-inspect", hexStr}, &out, &errb)
	if code != 0 {
		t.Fatalf("run(-inspect valid) = %d, want 0; stderr=%s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{
		"sequence=7",
		"probe_response",
		"crc: ok",
		"tlv: 2 record(s)",
		"0x0001=1.1.1.1:443",
		"status=200",
		"payload as EBCDIC CP037",
		"payload as printable ASCII",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("inspect output missing %q\n%s", want, s)
		}
	}
}

func TestRunInspectBadCRC(t *testing.T) {
	hexStr := buildFrameHex(t)
	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		t.Fatalf("decode test hex: %v", err)
	}
	// Corrupt a payload byte so the stored CRC no longer matches.
	raw[endian.HeaderSize] ^= 0xff
	bad := hex.EncodeToString(raw)

	var out, errb bytes.Buffer
	code := run([]string{"-inspect", bad}, &out, &errb)
	if code != 1 {
		t.Fatalf("run(-inspect bad crc) = %d, want 1", code)
	}
	if !strings.Contains(out.String(), "crc: MISMATCH") {
		t.Errorf("output missing CRC mismatch verdict:\n%s", out.String())
	}
}

func TestRunInspectGarbage(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"-inspect", "zzzz-not-hex"}, &out, &errb)
	if code != 2 {
		t.Fatalf("run(-inspect garbage) = %d, want 2", code)
	}
	if errb.Len() == 0 {
		t.Error("garbage hex produced no stderr output")
	}
}

func TestReadInspectInputHexForms(t *testing.T) {
	// Whitespace, underscores and 0x prefixes must all be tolerated.
	base := "4e4352530101"
	for _, form := range []string{
		"4e 43 52 53 01 01",
		"0x4e 0x43 0x52 0x53 0x01 0x01",
		"4e43_5253_0101",
	} {
		got, err := readInspectInput(form)
		if err != nil {
			t.Fatalf("readInspectInput(%q): %v", form, err)
		}
		if hex.EncodeToString(got) != base {
			t.Errorf("readInspectInput(%q) = %x, want %s", form, got, base)
		}
	}
	if _, err := readInspectInput("abc"); err == nil {
		t.Error("odd-length hex accepted, want error")
	}
}
