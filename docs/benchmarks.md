# Architecture Benchmark & Telemetry Report

This report documents actual runtime benchmarks collected natively on **IBM LinuxONE III / z15 hardware (Machine Type: 9175)** running Ubuntu Linux on the `s390x` architecture.

## 1. Mainframe Hardware Environment

| Property | Value |
| :--- | :--- |
| **Processor Architecture** | IBM z/Architecture (`s390x`) |
| **Endianness** | Native Big-Endian (MSB) |
| **Machine Type** | 9175, model 702 (IBM LinuxONE III / z15) |
| **vCPU Cores** | 2 of 208 (206 reserved to the LPAR), z/VM 7.3.0 guest |
| **Kernel** | `5.15.0-56-generic` |
| **Go toolchain** | `go1.23.2 linux/s390x` |
| **Acceleration Facilities** | `zarch`, `stfle`, `msa`, `vx`, `vxe2`, `nnpa`, `dfp` — 92 STFLE facility bits installed |

---

## 2. Real-World Network & Handshake Telemetry

Metrics from `netcross-s390x` probing public global anycast DNS and web
infrastructure, 30 requests per target at concurrency 6, measured on 2026-12-15.
Percentiles are nearest-rank over the successful requests; every value below is
a latency that was actually observed.

| Target Endpoint | P50 | P90 | P99 | Throughput | Status |
| :--- | ---: | ---: | ---: | ---: | :---: |
| `1.1.1.1:443` (Cloudflare) | **87.53 ms** | 104.70 ms | 112.47 ms | 62.0 req/s | HTTP 200 |
| `8.8.8.8:443` (Google DNS) | **62.95 ms** | 95.31 ms | 166.81 ms | 68.1 req/s | HTTP 200 |
| `9.9.9.9:443` (Quad9) | **26.12 ms** | 27.36 ms | 28.61 ms | 224.5 req/s | HTTP 404 |

### Phase breakdown (p50, milliseconds)

| Target | TCP | TLS | TTFB | OTHER | Total |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `1.1.1.1:443` | 7.97 | 9.99 | 34.72 | 33.30 | 87.53 |
| `8.8.8.8:443` | 9.74 | 17.57 | 11.10 | 25.19 | 62.95 |
| `9.9.9.9:443` | 8.04 | 9.56 | 8.14 | 0.04 | 26.12 |

`OTHER` is the residual between the total and the four measured phases — the
request write, the HTTP/2 `SETTINGS` exchange and scheduler time. It is reported
rather than folded into TTFB so the columns remain honest about what was and was
not measured.

Quad9 is the fastest of the three end-to-end despite having a TCP connect and
TLS handshake of the same order as the others (8.04 / 9.56 ms). The entire
difference is in the residual: 0.04 ms against Cloudflare's 33.30 ms, which is
the HTTP/2 connection setup cost paid on the first request to a fresh
connection.

### HTTP/2 requirement

The prober negotiates HTTP/2. Quad9's `9.9.9.9` answers an HTTP/1.1 request with
`505 HTTP Version Not Supported` and speaks only h2, so an HTTP/1.1-only client
reports a healthy anycast resolver as failed:

```console
$ curl -s -o /dev/null -w '%{http_code}\n' --http1.1 https://9.9.9.9
505
$ curl -s -o /dev/null -w '%{http_code}\n' --http2   https://9.9.9.9
404
```

(404 is Quad9's response to `/`; it is a reachable, working endpoint.)

---

## 3. Address-Family Capability

| Property | Value |
| :--- | :--- |
| **IPv4** | 1 non-loopback address (`148.100.85.253`) |
| **IPv6 stack** | enabled — 3 addresses bound |
| **IPv6 global scope** | **one** — `2620:91:0:649:b2:5ff:fe06:f83c/64` on `enc1000`, from router advertisement; `fe80::b2:5ff:fe06:f83c` is link-local on the same device and `::1` is loopback |
| **Preferred family** | `ipv6` |

`netcross_ipv6_enabled` is 1 and `netcross_ipv6_available` is 1. The distinction
still matters and is still separately reported: a check that only asks "is there
an IPv6 address?" sees a link-local, concludes v6 works, and then every probe
stalls through the happy-eyeballs timeout before falling back to IPv4. This host
was in exactly that state before the global prefix was advertised, and the two
metrics are what made the change visible:

```console
$ curl -s http://127.0.0.1:9100/metrics | grep -E '^netcross_(ipv6|ipv4)'
netcross_ipv6_available 1
netcross_ipv6_enabled 1
netcross_ipv6_interfaces 3
netcross_ipv4_available 1
```

`-ipv6` against a v6-capable literal now succeeds, while against an IPv4 literal
it still fails rather than silently falling back:

```console
$ ./netcross -ipv6 -requests 2 -targets '[2606:4700:4700::1111]:443'
Address family    : tcp6 (forced)
TARGET               OK/REQ   P50 ms   P90 ms   P99 ms      req/s
[2606:4700:4700...      2/2    71.53    83.08    83.08       12.9

$ ./netcross -ipv6 -requests 2 -targets 1.1.1.1:443
Address family    : tcp6 (forced)
TARGET               OK/REQ   P50 ms   P90 ms   P99 ms      req/s
1.1.1.1:443             0/2     0.00     0.00     0.00     2268.7
```

---

## 4. Byte-Order Correctness Results

The wire-format tests assert against literal byte vectors rather than only
round-tripping, because a round-trip test passes on a little-endian host that
reads back its own mistakes — which is the exact bug the codec exists to prevent.

```text
$ go test ./pkg/endian/ -run 'BigEndian|KnownBytes|Checksum' -v
--- PASS: TestPutUint16IsBigEndianOnTheWire (0.00s)
--- PASS: TestPutUint32IsBigEndianOnTheWire (0.00s)
--- PASS: TestPutUint64IsBigEndianOnTheWire (0.00s)
--- PASS: TestPutFloat64IsBigEndianIEEE754 (0.00s)
--- PASS: TestPutFloat32IsBigEndianIEEE754 (0.00s)
--- PASS: TestChecksumTruncatesOversizeHeader (0.00s)
--- PASS: TestReadFrameChecksumMismatch (0.00s)
--- PASS: TestDetectWireOrderReversedMagicWithBigEndianLength (0.00s)
--- PASS: TestDetectWireOrderCanonicalIsBigEndian (0.00s)
--- PASS: TestFrameEncodeMatchesKnownBytes (0.00s)
--- PASS: TestFrameDecodeKnownBytes (0.00s)
--- PASS: TestChecksumValueIsStable (0.00s)
--- PASS: TestFrameChecksumDetectsPayloadCorruption (0.00s)
--- PASS: TestFrameChecksumDetectsHeaderCorruption (0.00s)
--- PASS: TestTLVEncodeMatchesKnownBytes (0.00s)
--- PASS: TestGoldenFrameRejectsMalformedLengthAndChecksum (0.00s)
PASS
ok  	github.com/CHENBai-yi/netcross-s390x/pkg/endian	0.002s
```

A frame captured on this guest decodes field-for-field as documented in the
README, and the CRC-32C vector (`f696be2f`) is computed independently of the
package so a wrong polynomial or a wrong covered range would fail the test.

### Codec throughput

```text
$ go test ./pkg/endian/ -run=XXX -bench=. -benchtime=1s
goos: linux
goarch: s390x
pkg: github.com/CHENBai-yi/netcross-s390x/pkg/endian
BenchmarkBufferPutUint64-2   	 191125	      6292 ns/op
BenchmarkBufferGetUint32-2   	 309404	      3953 ns/op
BenchmarkEndianCheck-2       	6344956	       192.1 ns/op
BenchmarkFrameEncode-2       	8314500	       156.8 ns/op	3265.52 MB/s
BenchmarkFrameDecode-2       	7195452	       173.7 ns/op	2947.60 MB/s
PASS
ok  	github.com/CHENBai-yi/netcross-s390x/pkg/endian	6.830s
```

Frame encode sustains **~3.3 GB/s** on a single s390x vCPU including the CRC-32C.
Measured on 2026-12-15 over 10 runs (`-benchtime=1s -count=10`): encode median
3316.24 MB/s (min 3083.50, max 3603.96), decode median 2958.97 MB/s (min
2784.91, max 3061.42). The CRC-32C itself is not this package's code — it is
`hash/crc32`, which dispatches to `crc32_s390x.s` when `cpu.S390X.HasVX` is set
(STFLE facility 129) and falls back to slicing-by-8 otherwise.

---

## 5. Test Suite

247 test and benchmark functions across six packages — 240 `func Test*` and 7
`func Benchmark*`:

| Package | Tests | Benchmarks | Covers |
| :--- | ---: | ---: | :--- |
| `pkg/endian` | 100 | 5 | byte-order vectors, cursor codec, frame/TLV encode-decode, EBCDIC, malformed input |
| `pkg/netbench` | 49 | 1 | worker pool, phase timings, percentiles, jitter, IPv6, error classification |
| `pkg/sysinfo` | 50 | 0 | `/proc/net/if_inet6`, `/proc/cpuinfo`, auxv/HWCAP, STFLE facility bitmap, capability audit |
| `pkg/exporter` | 24 | 1 | metric surface, jitter, backwards compatibility, HELP/TYPE pairing, concurrency |
| `pkg/jitter` | 1 | 0 | RFC 3550 jitter and MOS estimation |
| `main` (root) | 16 | 0 | flag parsing, `-inspect` decoding, output formats |

Recounted on 2026-12-15 with:

```console
$ grep -rh '^func Test' --include=*_test.go . | wc -l
240
$ grep -rh '^func Benchmark' --include=*_test.go . | wc -l
7
```

The suite is 10,063 lines of Go across 16 production files and 17 `_test.go`
files; the whole thing runs in about 1.5 s on the 2-vCPU guest.
