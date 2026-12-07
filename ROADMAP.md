# NetCross-s390x 10-day network measurement roadmap

This route is limited to latency, throughput, jitter, IPv4/IPv6 reachability,
big-endian wire compatibility, Prometheus exposition, and their tests. Each
item is intended to produce a reviewable code or test change.

1. Preserve raw per-request samples when aggregating multiple targets so the
   all-target latency/phase percentiles and RFC 3550 jitter are exact rather
   than silently empty or reconstructed from summaries. Add deterministic tests.
2. Add explicit aggregate (`target="all"`) Prometheus series for latency,
   jitter, throughput, success rate, and phase tails.
3. [done] Add duration-window tests for worker-pool stop behavior and request
   counts, including context cancellation and deadline boundaries.
4. Add IPv4/IPv6 reachability error labels and tests for family-specific dial
   failures, keeping forced `tcp4`/`tcp6` semantics observable.
5. Add wire-frame golden vectors for header/TLV compatibility and malformed
   length/checksum rejection across architectures.
6. Add Prometheus label escaping tests for target names and error reasons.
7. Add throughput accounting tests covering request body drain, timeout, and
   failed-request exclusion from successful latency distributions.
8. Add a bounded baseline comparison for latency/jitter regressions with JSON
   and text output tests.
9. Refresh the benchmark documentation from reproducible native s390x runs and
   record the exact command/configuration used.
10. Run the full native and cross-architecture gates, then update the release
    compatibility notes without changing the wire format.
