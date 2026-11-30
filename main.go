package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/CHENBai-yi/netcross-s390x/pkg/endian"
	"github.com/CHENBai-yi/netcross-s390x/pkg/exporter"
	"github.com/CHENBai-yi/netcross-s390x/pkg/netbench"
	"github.com/CHENBai-yi/netcross-s390x/pkg/sysinfo"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "0.3.0"

// defaultTargets is the probe set used when -targets is not supplied. All
// three are anycast resolvers, so the measurement reflects the path from this
// host rather than one origin's capacity.
var defaultTargets = []exporter.Target{
	{URL: "https://1.1.1.1", TCP: "1.1.1.1:443", Name: "cloudflare-dns"},
	{URL: "https://8.8.8.8", TCP: "8.8.8.8:443", Name: "google-dns"},
	{URL: "https://9.9.9.9", TCP: "9.9.9.9:443", Name: "quad9-dns"},
}

type options struct {
	jsonOutput   bool
	timeoutSec   int
	listenAddr   string
	pollInterval int
	showVersion  bool

	concurrency int
	requests    int
	ipv6        bool
	format      string
	targets     string
	insecure    bool
	inspect     string
}

// main is the only place that calls os.Exit. All behaviour lives in run so a
// test can drive it with synthetic arguments and capture its output.
func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run parses args against its own FlagSet, dispatches the requested mode and
// returns the process exit code: 0 for success, 2 for a usage error, 1 for a
// runtime failure. Nothing below main exits the process, so a test can call
// run directly.
func run(args []string, stdout, stderr io.Writer) int {
	var o options
	fs := flag.NewFlagSet("netcross", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&o.jsonOutput, "json", false, "Output results in JSON format (shorthand for -format json)")
	fs.IntVar(&o.timeoutSec, "timeout", 5, "Per-request timeout in seconds")
	fs.StringVar(&o.listenAddr, "listen", "", "Serve Prometheus metrics on address (e.g. :9100)")
	fs.IntVar(&o.pollInterval, "interval", 15, "Poll interval for metrics exporter in seconds")
	fs.BoolVar(&o.showVersion, "version", false, "Print version information and exit")
	fs.IntVar(&o.concurrency, "concurrency", 1, "Number of concurrent in-flight requests per target")
	fs.IntVar(&o.requests, "requests", 10, "Requests per target")
	fs.BoolVar(&o.ipv6, "ipv6", false, "Force IPv6 (tcp6) for all probes")
	fs.StringVar(&o.format, "format", "text", "Output format: text|json|prometheus")
	fs.StringVar(&o.targets, "targets", "", "Comma-separated host:port or URL targets (default: built-in resolver set)")
	fs.BoolVar(&o.insecure, "insecure", false, "Skip TLS certificate verification")
	fs.StringVar(&o.inspect, "inspect", "", "Decode NetCross wire frames from a hex string or @file and exit")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if o.showVersion {
		fmt.Fprintf(stdout, "NetCross-s390x v%s (IBM LinuxONE & Multi-Arch Edition)\n", version)
		fmt.Fprintf(stdout, "Runtime: %s\n", endian.Info())
		return 0
	}

	// -inspect runs standalone: it never touches the network and does not need
	// the probe flags to be valid.
	if o.inspect != "" {
		return runInspect(o.inspect, stdout, stderr)
	}

	if err := o.validate(); err != nil {
		fmt.Fprintf(stderr, "netcross: %v\n", err)
		return 2
	}

	targets := defaultTargets
	if o.targets != "" {
		var err error
		targets, err = parseTargets(o.targets)
		if err != nil {
			fmt.Fprintf(stderr, "netcross: %v\n", err)
			return 2
		}
	}

	timeout := time.Duration(o.timeoutSec) * time.Second
	profile := sysinfo.GetHardwareProfile()
	dual := sysinfo.DetectDualStack()

	// Mode 1: Prometheus exporter daemon.
	if o.listenAddr != "" {
		return runDaemon(o, targets, dual, stdout, stderr)
	}

	// Mode 2: one-shot prober.
	return runProbe(o, targets, profile, dual, timeout, stdout, stderr)
}

func (o *options) validate() error {
	switch o.format {
	case "text", "json", "prometheus":
	default:
		return fmt.Errorf("invalid -format %q (want text, json or prometheus)", o.format)
	}
	if o.jsonOutput {
		o.format = "json"
	}
	if o.concurrency < 1 {
		return fmt.Errorf("-concurrency must be >= 1, got %d", o.concurrency)
	}
	if o.requests < 1 {
		return fmt.Errorf("-requests must be >= 1, got %d", o.requests)
	}
	if o.timeoutSec < 1 {
		return fmt.Errorf("-timeout must be >= 1 second, got %d", o.timeoutSec)
	}
	if o.pollInterval < 1 {
		return fmt.Errorf("-interval must be >= 1 second, got %d", o.pollInterval)
	}
	return nil
}

// parseTargets accepts "host:port" or "url" entries. A bare host:port gets an
// https:// URL and a name equal to the host:port; a full URL keeps its scheme
// and derives the TCP target from its authority.
func parseTargets(spec string) ([]exporter.Target, error) {
	var out []exporter.Target
	for _, raw := range strings.Split(spec, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		t := exporter.Target{}
		if i := strings.Index(raw, "://"); i >= 0 {
			t.URL = raw
			rest := raw[i+3:]
			if j := strings.IndexAny(rest, "/?#"); j >= 0 {
				rest = rest[:j]
			}
			t.TCP = netbench.NormalizeHostPort(rest, 443)
			t.Name = rest
		} else {
			hostport := netbench.NormalizeHostPort(raw, 443)
			t.TCP = hostport
			t.URL = "https://" + hostport
			t.Name = raw
		}
		if t.TCP == "" {
			return nil, fmt.Errorf("cannot parse target %q", raw)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("-targets contained no usable entries")
	}
	return out, nil
}

func runDaemon(o options, targets []exporter.Target, dual sysinfo.DualStack,
	stdout, stderr io.Writer) int {

	fmt.Fprintln(stdout, "==================================================")
	fmt.Fprintln(stdout, "  NetCross-s390x Prometheus Exporter Daemon Mode  ")
	fmt.Fprintln(stdout, "==================================================")
	fmt.Fprintf(stdout, "Version      : v%s\n", version)
	fmt.Fprintf(stdout, "Architecture : %s\n", endian.Info())
	fmt.Fprintf(stdout, "Addressing   : %s\n", dual.Summary())
	fmt.Fprintf(stdout, "Serving      : http://%s/metrics\n", o.listenAddr)
	fmt.Fprintf(stdout, "Poll Interval: %d seconds\n", o.pollInterval)
	fmt.Fprintf(stdout, "Concurrency  : %d\n", o.concurrency)
	fmt.Fprintf(stdout, "Targets      : %d\n", len(targets))
	fmt.Fprintln(stdout, "--------------------------------------------------")

	family := netbench.Family("")
	if o.ipv6 {
		family = netbench.FamilyIPv6
		if !dual.IPv6Global {
			fmt.Fprintln(stdout, "[warn] -ipv6 requested but no global IPv6 address is bound;")
			fmt.Fprintln(stdout, "       probes will fail rather than fall back to IPv4.")
		}
	}

	exp := exporter.NewExporterWithOptions(exporter.Options{
		Targets:            targets,
		Interval:           time.Duration(o.pollInterval) * time.Second,
		Requests:           o.requests,
		Concurrency:        o.concurrency,
		Timeout:            time.Duration(o.timeoutSec) * time.Second,
		InsecureSkipVerify: o.insecure,
		Family:             family,
	})
	exp.Start()
	defer exp.Stop()

	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", exp.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	if err := http.ListenAndServe(o.listenAddr, mux); err != nil {
		fmt.Fprintf(stderr, "netcross: %v\n", err)
		return 1
	}
	return 0
}

func runProbe(o options, targets []exporter.Target, profile sysinfo.HardwareProfile,
	dual sysinfo.DualStack, timeout time.Duration, stdout, stderr io.Writer) int {

	family := netbench.Family("")
	if o.ipv6 {
		family = netbench.FamilyIPv6
	}

	cfg := netbench.Config{
		Requests:           o.requests,
		Concurrency:        o.concurrency,
		Timeout:            timeout,
		InsecureSkipVerify: o.insecure,
	}
	// Bound the whole run: per-target budget times the number of targets, plus
	// slack for the sequential dual-stack probes.
	budget := timeout*time.Duration(o.requests+2)*time.Duration(len(targets)) + 10*time.Second
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	results := make([]netbench.ConcurrentResult, 0, len(targets))
	dualResults := make([]netbench.DualStackResult, 0, len(targets))
	for _, t := range targets {
		var r netbench.ConcurrentResult
		if family != "" {
			r = netbench.RunConcurrentFamily(ctx, t.URL, cfg, family)
		} else {
			r = netbench.RunConcurrent(ctx, t.URL, cfg)
		}
		r.Target = t.Label()
		results = append(results, r)

		d := netbench.ProbeDualStack(ctx, t.TCP, 443, timeout)
		d.Target = t.Label()
		dualResults = append(dualResults, d)
	}
	total := netbench.AggregateTotal(results)

	switch o.format {
	case "json":
		if err := emitJSON(profile, dual, results, dualResults, total, stdout); err != nil {
			fmt.Fprintf(stderr, "netcross: %v\n", err)
			return 1
		}
	case "prometheus":
		emitPrometheus(results, dualResults, stdout)
	default:
		emitText(profile, dual, results, dualResults, total, o, stdout)
	}
	return 0
}

func emitJSON(profile sysinfo.HardwareProfile, dual sysinfo.DualStack,
	results []netbench.ConcurrentResult, dualResults []netbench.DualStackResult,
	total netbench.ConcurrentResult, stdout io.Writer) error {

	// The v0.2 keys (hardware, endian, report) are kept at the top level so
	// existing consumers of `-json` keep parsing; the new detail is additive.
	out := map[string]interface{}{
		"version":      version,
		"timestamp":    time.Now().UTC().Format(time.RFC3339),
		"hardware":     profile,
		"endian":       endian.Info(),
		"dual_stack":   dual,
		"report":       total,
		"targets":      results,
		"dual_targets": dualResults,
	}
	// Surface the decoded AT_HWCAP names and the capability audit as explicit
	// top-level keys, so a JSON consumer does not have to dig into the hardware
	// blob to find them.
	if profile.HWCAP != nil {
		out["capabilities"] = profile.HWCAP.Names()
	}
	if profile.CapabilityAudit != nil {
		out["capability_audit"] = profile.CapabilityAudit
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	fmt.Fprintln(stdout, string(data))
	return nil
}

// emitPrometheus reuses the exporter's renderer so the one-shot output is
// byte-identical to what the daemon serves for the same data. Without that the
// CLI and the daemon would drift and a test against one would say nothing
// about the other.
func emitPrometheus(results []netbench.ConcurrentResult, dualResults []netbench.DualStackResult, stdout io.Writer) {
	exp := exporter.NewExporterWithOptions(exporter.Options{Interval: time.Hour})
	exp.WriteSnapshot(results, dualResults)
	fmt.Fprint(stdout, exp.Render())
}

func emitText(profile sysinfo.HardwareProfile, dual sysinfo.DualStack,
	results []netbench.ConcurrentResult, dualResults []netbench.DualStackResult,
	total netbench.ConcurrentResult, o options, stdout io.Writer) {

	fmt.Fprintln(stdout, "======================================================================")
	fmt.Fprintln(stdout, "  NetCross-s390x: Multi-Arch Network Diagnostics")
	fmt.Fprintln(stdout, "======================================================================")
	fmt.Fprintf(stdout, "Version           : v%s\n", version)
	fmt.Fprintf(stdout, "Arch / Endianness : %s\n", endian.Info())
	fmt.Fprintf(stdout, "CPU Topology      : %d Cores | Machine: %s\n", profile.NumCPU, profile.MachineType)
	fmt.Fprintf(stdout, "Facilities        : %s\n", profile.Facilities.Summary().String())
	if profile.HWCAP != nil {
		fmt.Fprintf(stdout, "Kernel HWCAP      : %s\n", profile.HWCAP.String())
	}
	if profile.CapabilityAudit != nil && !auditEmpty(*profile.CapabilityAudit) {
		fmt.Fprintf(stdout, "Capability audit  : %s\n", profile.CapabilityAudit.String())
	}
	fmt.Fprintf(stdout, "Addressing        : %s\n", dual.Summary())
	fmt.Fprintf(stdout, "Load              : %d requests/target | concurrency %d | timeout %ds\n",
		o.requests, o.concurrency, o.timeoutSec)
	if o.ipv6 {
		fmt.Fprintln(stdout, "Address family    : tcp6 (forced)")
	}
	fmt.Fprintln(stdout, "----------------------------------------------------------------------")

	fmt.Fprintf(stdout, "%-18s %8s %8s %8s %8s %10s\n",
		"TARGET", "OK/REQ", "P50 ms", "P90 ms", "P99 ms", "req/s")
	for _, r := range results {
		fmt.Fprintf(stdout, "%-18s %8s %8.2f %8.2f %8.2f %10.1f\n",
			truncate(r.Target, 18),
			fmt.Sprintf("%d/%d", r.Succeeded, r.Requests),
			r.Latency.P50, r.Latency.P90, r.Latency.P99, r.RPS)
	}

	fmt.Fprintln(stdout, "----------------------------------------------------------------------")
	fmt.Fprintln(stdout, "Latency distribution (end-to-end, milliseconds)")
	for _, r := range results {
		fmt.Fprintf(stdout, "  %-16s %s\n", truncate(r.Target, 16), r.Latency)
	}

	// The phase breakdown is the point of the tool: on a mainframe guest the
	// number that moves is usually TTFB, not the handshake.
	fmt.Fprintln(stdout, "----------------------------------------------------------------------")
	fmt.Fprintln(stdout, "Phase breakdown (p50, milliseconds)")
	fmt.Fprintf(stdout, "  %-16s %10s %10s %10s %10s %10s\n",
		"TARGET", "TCP", "TLS", "TTFB", "OTHER", "TOTAL")
	for _, r := range results {
		fmt.Fprintf(stdout, "  %-16s %10.2f %10.2f %10.2f %10.2f %10.2f\n",
			truncate(r.Target, 16), r.TCP.P50, r.TLS.P50, r.TTFB.P50, r.Other.P50, r.Latency.P50)
	}
	fmt.Fprintln(stdout, "  (OTHER = total minus the four measured phases: request write,")
	fmt.Fprintln(stdout, "   HTTP/2 SETTINGS exchange, and scheduler time)")

	fmt.Fprintln(stdout, "----------------------------------------------------------------------")
	fmt.Fprintln(stdout, "Address family reachability")
	fmt.Fprintf(stdout, "  %-16s %6s %6s %10s %10s\n", "TARGET", "IPv4", "IPv6", "v4 RTT", "v6 RTT")
	for _, d := range dualResults {
		fmt.Fprintf(stdout, "  %-16s %6s %6s %10s %10s\n",
			truncate(d.Target, 16),
			yesNo(d.HasIPv4), yesNo(d.HasIPv6),
			msOrDash(d.IPv4RTT), msOrDash(d.IPv6RTT))
	}

	fmt.Fprintln(stdout, "----------------------------------------------------------------------")
	fmt.Fprintf(stdout, "Summary: %d requests | %d ok | %d failed | %.1f%% success | %.1f req/s aggregate\n",
		total.Requests, total.Succeeded, total.Failed, total.SuccessRate, total.RPS)
	if len(total.Errors) > 0 {
		keys := make([]string, 0, len(total.Errors))
		for k := range total.Errors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, total.Errors[k]))
		}
		fmt.Fprintf(stdout, "Errors : %s\n", strings.Join(parts, " "))
	}
	fmt.Fprintln(stdout, "======================================================================")
}

// runInspect decodes NetCross wire frames from a hex string or @file and
// prints one report per frame. It runs standalone: no network, no probe flags.
// A malformed hex string is a usage error (exit 2); a frame that decodes but
// fails its CRC is a runtime error (exit 1). The per-frame report still prints
// in the CRC-failure case, naming the expected and actual checksum, because
// that is the whole point of inspecting a corrupt capture.
func runInspect(spec string, stdout, stderr io.Writer) int {
	raw, err := readInspectInput(spec)
	if err != nil {
		fmt.Fprintf(stderr, "netcross: %v\n", err)
		return 2
	}

	frames, crcOK, err := scanFrames(raw)
	if err != nil {
		fmt.Fprintf(stderr, "netcross: %v\n", err)
		return 1
	}
	for i, fr := range frames {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		renderFrame(stdout, fr)
	}
	if !crcOK {
		return 1
	}
	return 0
}

// inspectFrame is one parsed frame plus its CRC verdict. It is decoded here
// rather than through endian.DecodeFrames so a checksum failure is reported
// per frame (expected vs actual) instead of aborting the whole decode.
type inspectFrame struct {
	frame    endian.Frame
	crcOK    bool
	expected uint32
	actual   uint32
}

// scanFrames walks b as a stream of frames, decoding each header itself. It
// returns every frame it could parse and whether all of their checksums
// matched. A structural error (bad magic, short header, oversized length)
// aborts with an error; a checksum mismatch does not, so the operator still
// sees the payload.
func scanFrames(b []byte) ([]inspectFrame, bool, error) {
	var out []inspectFrame
	allOK := true
	off := 0
	for off < len(b) {
		if len(b)-off < endian.HeaderSize {
			return out, allOK, fmt.Errorf("frame at offset %d: truncated header (%d bytes)", off, len(b)-off)
		}
		hdr := b[off : off+endian.HeaderSize]
		if string(hdr[0:4]) != endian.Magic {
			return out, allOK, fmt.Errorf("frame at offset %d: bad magic % x", off, hdr[0:4])
		}
		if hdr[4] != endian.Version {
			return out, allOK, fmt.Errorf("frame at offset %d: unsupported version %d", off, hdr[4])
		}
		length := int(binary.BigEndian.Uint32(hdr[12:16]))
		if length > endian.MaxPayload {
			return out, allOK, fmt.Errorf("frame at offset %d: declared payload %d exceeds limit", off, length)
		}
		total := endian.HeaderSize + length
		if len(b)-off < total {
			return out, allOK, fmt.Errorf("frame at offset %d: truncated payload (need %d, have %d)", off, length, len(b)-off-endian.HeaderSize)
		}
		payload := b[off+endian.HeaderSize : off+total]
		expected := binary.BigEndian.Uint32(hdr[16:20])
		actual := endian.Checksum(hdr[0:16], payload)
		fr := inspectFrame{
			frame: endian.Frame{
				Version:  hdr[4],
				Flags:    hdr[5],
				Type:     endian.MessageType(binary.BigEndian.Uint16(hdr[6:8])),
				Sequence: binary.BigEndian.Uint32(hdr[8:12]),
				Payload:  append([]byte(nil), payload...),
			},
			crcOK:    expected == actual,
			expected: expected,
			actual:   actual,
		}
		if !fr.crcOK {
			allOK = false
		}
		out = append(out, fr)
		off += total
	}
	return out, allOK, nil
}

// readInspectInput turns the -inspect argument into raw bytes. A leading '@'
// reads a file of raw bytes; anything else is a hex string that may carry
// "0x" prefixes and whitespace.
func readInspectInput(spec string) ([]byte, error) {
	if strings.HasPrefix(spec, "@") {
		path := strings.TrimPrefix(spec, "@")
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("inspect: read %s: %w", path, err)
		}
		return data, nil
	}
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '	', '\n', '\r', '_':
			return -1
		}
		return r
	}, spec)
	cleaned = strings.ReplaceAll(cleaned, "0x", "")
	cleaned = strings.ReplaceAll(cleaned, "0X", "")
	if cleaned == "" {
		return nil, fmt.Errorf("inspect: empty hex input")
	}
	if len(cleaned)%2 != 0 {
		return nil, fmt.Errorf("inspect: hex input has an odd number of digits (%d)", len(cleaned))
	}
	raw, err := hex.DecodeString(cleaned)
	if err != nil {
		return nil, fmt.Errorf("inspect: %w", err)
	}
	return raw, nil
}

// renderFrame prints one decoded frame: header fields, CRC verdict, decoded
// TLV records when the payload parses as TLV, then the payload rendered as
// EBCDIC CP037 and as printable ASCII side by side.
func renderFrame(w io.Writer, fr inspectFrame) {
	f := fr.frame
	fmt.Fprintf(w, "frame: sequence=%d type=%s flags=0x%02x payload=%d bytes\n",
		f.Sequence, f.Type, f.Flags, len(f.Payload))
	if fr.crcOK {
		fmt.Fprintf(w, "  crc: ok (0x%08x)\n", fr.actual)
	} else {
		fmt.Fprintf(w, "  crc: MISMATCH expected 0x%08x, computed 0x%08x\n", fr.expected, fr.actual)
	}

	if recs, err := endian.DecodeTLV(f.Payload); err == nil && len(recs) > 0 {
		fmt.Fprintf(w, "  tlv: %d record(s)\n", len(recs))
		for _, r := range recs {
			fmt.Fprintf(w, "    - %s\n", r.String())
		}
	} else if err != nil {
		fmt.Fprintf(w, "  tlv: payload is not TLV (%v)\n", err)
	} else {
		fmt.Fprintf(w, "  tlv: empty payload\n")
	}

	if len(f.Payload) == 0 {
		return
	}
	fmt.Fprintln(w, "  payload as EBCDIC CP037:")
	writeIndented(w, endian.CP037.Render(f.Payload))
	fmt.Fprintln(w, "  payload as printable ASCII:")
	writeIndented(w, asciiRender(f.Payload))
}

// writeIndented writes each line of s prefixed with four spaces.
func writeIndented(w io.Writer, s string) {
	for _, line := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if line == "" {
			continue
		}
		fmt.Fprintf(w, "    %s\n", line)
	}
}

// asciiRender renders b as a hex dump with a printable-ASCII text column, so an
// operator can compare it against the EBCDIC column and tell text from binary.
func asciiRender(b []byte) string {
	const perLine = 16
	var sb strings.Builder
	for off := 0; off < len(b); off += perLine {
		end := off + perLine
		if end > len(b) {
			end = len(b)
		}
		chunk := b[off:end]
		fmt.Fprintf(&sb, "%08X  ", off)
		for i := 0; i < perLine; i++ {
			if i == perLine/2 {
				sb.WriteByte(' ')
			}
			if i < len(chunk) {
				fmt.Fprintf(&sb, "%02X ", chunk[i])
			} else {
				sb.WriteString("   ")
			}
		}
		sb.WriteByte('|')
		for _, c := range chunk {
			if c >= 0x20 && c < 0x7f {
				sb.WriteByte(c)
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteString("|\n")
	}
	return sb.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 3 {
		return s[:n]
	}
	return s[:n-3] + "..."
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "-"
}

func msOrDash(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.2f ms", float64(d.Microseconds())/1000.0)
}

// auditEmpty reports whether the audit carries nothing worth printing. The text
// report suppresses the Capability audit line entirely when it does, so a
// profile with no HWCAP (a sandbox that hides auxv) does not print an empty row.
func auditEmpty(a sysinfo.Audit) bool {
	return a.Checked == 0 && len(a.Contradictions) == 0 && len(a.HWCAPOnly) == 0
}
