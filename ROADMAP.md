# NetCross-s390x network measurement roadmap

This route is limited to latency, throughput, jitter, IPv4/IPv6 reachability,
big-endian wire compatibility, Prometheus exposition, and their tests. Each
item must produce a reviewable code, test, documentation, or reproducible
measurement change. The scheduler is a forward queue: it never backfills
missed days or creates placeholder commits.

## Status at 2026-12-09

Items 1–4 are already implemented in the current history:

1. [x] Preserve raw per-request samples when aggregating multiple targets so the
   all-target latency/phase percentiles and RFC 3550 jitter are exact.
2. [x] Add explicit aggregate (`target="all"`) Prometheus series for latency,
   jitter, throughput, success rate, and phase tails.
3. [x] Add duration-window tests for worker-pool stop behavior and request
   counts, including context cancellation and deadline boundaries.
4. [x] Add IPv4/IPv6 reachability error labels and tests for family-specific dial
   failures, keeping forced `tcp4`/`tcp6` semantics observable.

## Ordered work queue

5. [x] Add wire-frame golden vectors for header/TLV compatibility and malformed
   length/checksum rejection across architectures. (Completed 2026-12-10)
6. [ ] SKIPPED (2026-12-11): Prometheus label escaping was not completed because
   the prior gateway run reported all accounts ineligible; forward-queue policy
   forbids backfilling this item.
7. [x] Add throughput accounting tests covering request body drain, timeout, and
   failed-request exclusion from successful latency distributions. (Completed 2026-12-12)
8. [ ] Add a bounded baseline comparison for latency/jitter regressions with
   JSON and text output tests.
9. [ ] Refresh benchmark documentation from reproducible native s390x runs and
   record the exact command/configuration used.
10. [ ] Run the full native and cross-architecture gates, then update release
    compatibility notes without changing the wire format.

## Execution schedule through 2026-12-24

- 2026-12-10: item 5, wire/TLV golden vectors and malformed-frame rejection.
- 2026-12-11: item 6, Prometheus label escaping and error-label coverage.
- 2026-12-12: item 7, throughput accounting and failed-request handling.
- 2026-12-13: item 8, bounded latency/jitter regression baseline.
- 2026-12-14: item 9, native s390x benchmark refresh and reproducibility record.
- 2026-12-15: item 10, complete native/cross-architecture gates and release notes.
- 2026-12-16–2026-12-24: only fix real failures, close review gaps, or add
  narrowly scoped network-measurement tests backed by an observed defect.

Every run must start from the current repository state, keep ci15 isolated from
ci17 and infrastructure, run the relevant Go gates, leave a clean worktree,
and push only a real reviewable change when credentials and repository flow are
available.
