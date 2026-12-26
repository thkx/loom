# Memory Export Import Contract

> Status: V2/V3 read-only preflight, transactional Store import, and explicit-destination CLI are integrated in the cumulative candidate. Artifact V4 remains a separate archive contract.

## Goals

Import is a history migration operation, not job restoration. Imported jobs must never become executable work.

- Accept supported Memory Export V2 and V3 JSONL archives.
- Validate the entire archive before destination database mutation.
- Reject malformed records, duplicate identities and JSON keys, invalid provenance, cross-workspace records, broken references, checksum errors, and trailing data.
- Preserve source execution_mode only as provenance. The destination execution mode is always archive.
- Scope import to an explicitly selected destination workspace; never trust the source workspace ID as the destination identity.

## Implemented preflight

`validateMemoryExport` performs a streaming read-only pass. It retains identity sets needed for duplicate/reference checks and returns the validated header, record counts, and content digest; it does not retain raw event payloads or write to SQLite.

Validation includes:

- Header type, supported version (2 or 3), and non-empty source workspace ID.
- V3 job execution mode must be live or archive; V2 may omit it.
- Duplicate JSON object keys are rejected before struct decoding, including ASCII case variants and Unicode SimpleFold aliases that Go's `encoding/json` treats as equivalent field names.
- JSON nesting depth is capped at 1,000.
- Job IDs are unique, cannot contain the reserved session separator or NUL, and every job's workspace ID matches the header.
- Steps follow jobs, refer to an existing job, and have unique (job_id, step_id) identities.
- Session events follow jobs/steps, resolve their job through the session_id prefix convention, and have unique event IDs and (session_id, seq) pairs. Event IDs and session IDs must be non-empty and event timestamps/sequences valid.
- The final SHA-256 checksum record must cover exactly all preceding JSONL records, including their newline bytes; no data may follow it.
- Resource bounds: the import spool is limited to 512 MiB total, each JSONL record to 8 MiB, and the archive to 1,000,000 records including the header. Oversized input is rejected before destination writes.
- Each retained identity field is limited to 1 KiB and aggregate retained identity bytes (including the source workspace ID) are limited to 64 MiB. These are defensive ceilings, not measured capacity guarantees; identity-map allocation overhead is additional.
- Unterminated JSONL records, unknown record types, invalid ordering, missing checksum, and checksum mismatch are rejected.

The Store import copies the caller's input into a private temporary spool, validates that spool, then rewinds and replays the same bytes inside the destination transaction. The second pass revalidates the archive and compares its content digest, header, and record counts with preflight before commit. This avoids depending on a caller-controlled stream or a mutable source file between passes.

## Implemented transactional apply

1. Require an explicit destination workspace ID and path. Do not use the source workspace ID as destination identity. The destination workspace must contain no existing jobs.
2. Before inserting each incoming job, check its ID against existing global `jobs` and orphaned rows in legacy job-scoped tables: `facts`, `usage`, `decisions`, legacy `events`, `steps`, and matching `session_events` session IDs. Checks run in bounded batches of 256 IDs inside the write transaction. Database constraints remain the final guard for other uniqueness conflicts; no rows are overwritten.
3. Copy the input into a private temporary spool, validate it, then replay and revalidate that same spool while applying. Compare content digest, header, and record counts before commit.
4. Perform all inserts in one SQLite transaction. Any parse, checksum, insert, constraint, or derived projection failure rolls back the entire import.
5. Insert jobs with `execution_mode='archive'` regardless of source V2/V3 status or source V3 execution_mode.
6. Preserve source job status and step status as historical values. These values must not make imported work resumable.
7. Remap each job's workspace ID/path to the explicit destination. Validate that every step and event belongs to an imported job.
8. Insert raw session events and redacted search projections through the shared transaction-scoped append path. FTS remains synchronized through the existing projection triggers.
9. Verify imported job/step/event counts and projection count before commit.
10. Check context cancellation during spooling, validation, record replay, and immediately before commit. Cancellation cannot interrupt a source Reader already blocked inside its own Read call; cancellation racing with the final commit cannot be made absolutely atomic with the commit operation.
11. Treat this as a history import, not a full workspace or memory backup: facts, usage, decisions, policy state, workspace files, secrets, external dependencies, and artifacts are not included in this format. In particular, this archive does not export or import DerivedMemory records, their claim/lineage data, memory-governance events (Pin/Unpin, Correction, Clarification, Retraction, Conflict), or derived-memory ID reservations. Artifact V4 is a separate raw-artifact archive contract; it does not turn Memory Export V2/V3 into a complete workspace backup or transfer DerivedMemory governance state.

## Explicit exclusions and operational boundary

Memory Export V2/V3 is intentionally history-only. It must not be described as a complete backup, a portable long-term-memory snapshot, or a governance-state restore. DerivedMemory and governance state remain local to the source database and are not recreated by importing V2/V3. A future portable derived-memory format requires a separately versioned contract for workspace/source identity remapping, claim and lineage provenance, reservation collision handling, and the trust/disposition of imported governance history. Do not copy governance events into a destination as immediately authoritative policy merely because the archive checksum is valid; the checksum provides corruption detection, not authenticated authorship.

Artifact V4 is separate and covers raw Artifact archive data. It does not implicitly export Artifact Memory indexing policy/projections or DerivedMemory governance. Local workspace purge/erasure cannot reach independent external copies of exported archives; manage those copies under their own retention and access controls.

## Integrity and trust limits

The SHA-256 trailer detects accidental corruption and truncation. It is not an authenticity mechanism: an attacker able to rewrite the archive can recompute it. Imports must still be treated as untrusted historical data, never executable instructions. A valid checksum does not make raw payload safe to display or execute.

## Current implementation and tests

`Store.ImportWorkspace` is exposed as a history-only Store API and through `loom memory import`, which requires an explicit existing destination workspace and archive path. Memory Export writes V3 execution provenance; the validator/importer retains V2 compatibility. Tests cover:

- V3 export/import and V2 legacy import where the source has no `execution_mode`.
- Forced `archive` mode while preserving source job/step statuses as historical values.
- Destination workspace ID/path remapping.
- Raw event preservation and redacted search projection/FTS availability.
- Immediate `LoadSteps` readback after import, including empty optional step fields; imported empty strings remain empty strings rather than SQL NULL.
- Full transaction rollback when projection insertion fails.
- Rejection of a non-empty destination workspace, corrupted archives, duplicate JSON keys, excessive JSON nesting, oversized records/identities, invalid references, and identity collisions.
- Cancellation before import and during input spooling.
- Concurrent imports through two independent Store handles targeting the same destination: exactly one complete import succeeds, with no partial state from the losing attempt.
- Cross-layer Export V3 → Import → Recover → Resume rejection → event retention, confirming imported job/step history remains unchanged while raw events and search projections are pruned consistently.

A dedicated Linux amd64 workflow exercises full Store import at 30,001, 300,001, and 1,000,000 records and collects CPU/heap profiles. The million-record case is a synthetic single-run benchmark, not a capacity guarantee. Sampled Go heap is not process RSS; cumulative allocation is not peak memory. See the current PR validation report for the exact runner, Go version, and measured results.

## Destination collision protection

An empty jobs table alone is not sufficient to establish an unused destination history scope: older Loom databases can contain orphaned job-scoped rows because several legacy tables do not enforce a foreign key to `jobs`. During the apply transaction, each incoming job ID is checked against existing `jobs`, `facts`, `usage`, `decisions`, legacy `events`, `steps`, and matching `session_events` session IDs. Session ownership is represented by an exact ID or an ID followed by the reserved colon separator. The lookup uses an indexed binary range from `jobID + ':'` (inclusive) to `jobID + ';'` (exclusive), and the validator rejects colon and NUL in job IDs so the range is unambiguous. Any collision aborts the transaction instead of silently attaching old data to the imported job.

## Million-record performance evidence (Linux amd64)

The dedicated `Memory Import Performance` workflow completed successfully for commit `fb826719c43f4523f24e206dbdb139fd9d2c2620` (run [47941530492](https://github.com/thkx/loom/actions/runs/47941530492)). Runner: Intel Xeon Platinum 8370C, Linux amd64. The archive is synthetic and contains one header plus equal counts of jobs, steps, and session events; it is not a representative production corpus.

The end-to-end spool, preflight, transactional apply, and verification benchmark reported:

| Records | Time | Throughput | Total Go allocations | Sampled peak Go heap |
|---:|---:|---:|---:|---:|
| 30,001 | 2.18 s | 2.20 MB/s | 72.0 MB | 5.9 MB |
| 300,001 | 21.75 s | 2.21 MB/s | 694.8 MB | 46.1 MB |
| 1,000,000 | 70.60 s | 2.28 MB/s | 2.36 GB | 170.8 MiB |

A separately captured one-million-record CPU/heap profile run took 70.95 s, reported 2.36 GB cumulative Go allocations, and sampled 176.0 MiB peak Go heap. The sampled heap is approximate (1 ms polling can miss short-lived peaks); it is not process RSS. The post-run in-use heap profile was only about 1 MiB after collection and must not be interpreted as peak memory.

Profile interpretation:
- The import's record walker has 88.8% cumulative allocation attribution because it encloses record decoding and callbacks; this is not 88.8% exclusive cost in the walker itself.
- Notable allocation contributors include SQL argument conversion/binding, reflection-backed JSON values, the JSON scanner, redaction, and SQLite result handling.
- CPU samples are materially SQLite-heavy: SQLite VDBE execution accounts for about 46% cumulative CPU, with FTS5 merge about 8%; Linux syscall time is also visible. This suggests database/index work is a substantial part of end-to-end cost, not just JSON parsing.
- The one-record decoder microbenchmark compared the current byte scanner with a token-walk baseline. Byte scan: about 5.57–5.58 µs, 496 B/op, 31 allocs/op. Token walk: about 6.13–6.24 µs, 1,898 B/op, 73 allocs/op. This supports retaining the current scanner; it does not justify replacing it with a more complex parser.

These measurements establish a reproducible baseline, not a capacity or SLA guarantee. Before optimizing, use a representative archive and separate preflight-only, apply-only, SQLite/FTS, and redaction costs; preserve all duplicate-key, Unicode-fold, nesting, checksum, rollback, and cancellation guarantees. No production optimization is implied by this benchmark report.

### Repeat profile on commit `5951963`

The follow-up performance workflow [47943050755](https://github.com/thkx/loom/actions/runs/47943050755) also completed successfully and uploaded its CPU/heap profiles. CI for the same commit [47943061269](https://github.com/thkx/loom/actions/runs/47943061269) passed.

On the same Intel Xeon Platinum 8370C Linux amd64 runner:
- One-million-record end-to-end benchmark: **68.19 s**, 2.36 MB/s, **2.363 GB** cumulative Go allocations, and **181.4 MB** sampled peak Go heap.
- Separate one-million-record CPU/heap profile run: **67.99 s**, 2.37 MB/s, **2.365 GB** cumulative Go allocations, and **183.5 MB** sampled peak Go heap.
- The 30,001 / 300,001 record cases reported 5.9 MB / 48.0 MB sampled peak heap and 71.9 MB / 694.7 MB cumulative Go allocations respectively.
- Decoder comparison repeated the same result: byte scan ~5.51 µs, 496 B/op, 31 allocs/op; token walk ~6.04 µs, 1,898 B/op, 73 allocs/op.

The second CPU profile again shows SQLite as a major CPU consumer: `modernc.org/sqlite/lib._sqlite3VdbeExec` accounts for **45.61% cumulative CPU**; Linux `Syscall6` is **8.11% flat CPU**. Allocation attribution shows `database/sql.driverArgsConnLocked` at 16.35% flat allocation, the JSON scanner at 9.55%, SQLite binding at 4.40%, redaction at 3.85% plus additional downstream redaction allocations, and `appendEventTxExec` at 25.20% cumulative allocation. The walker remains a broad cumulative parent (89.49%), not an exclusive allocation hotspot. These percentages describe this synthetic profile and should not be treated as isolated costs.

As expected, the post-GC in-use heap profile is approximately 1 MiB; it is not peak memory. The sampled peak is approximate and not process RSS. This repeat supports the earlier interpretation: database execution, SQL argument binding/results, JSON decoding, and redaction all contribute; no single parser-only optimization is justified. Any future optimization should be isolated behind correctness-preserving benchmarks and rerun with the full import acceptance suite.
### Repeat profile on commit `534648c` (different runner class)

The documentation-only follow-up commit `534648c` triggered another complete performance workflow, [47943791476](https://github.com/thkx/loom/actions/runs/47943791476), which passed and uploaded artifact `16115517498`. CI for the same head [47943806755](https://github.com/thkx/loom/actions/runs/47943806755) also passed.

This run used an AMD EPYC 7763 64-Core Processor Linux amd64 runner, not the Intel Xeon Platinum 8370C runner used by the previous two runs. Its absolute wall-clock throughput must therefore not be compared as a code regression or improvement.

| Records | Time | Throughput | Total Go allocations | Sampled peak Go heap |
|---:|---:|---:|---:|---:|
| 30,001 | 2.45 s | 1.96 MB/s | 71.8 MB | 5.9 MiB |
| 300,001 | 26.03 s | 1.85 MB/s | 695.0 MB | 44.4 MiB |
| 1,000,000 | 84.39 s | 1.91 MB/s | 2.363 GB | 176.2 MiB |

The separate one-million-record profile run took 85.01 s, reported 2.364 GB cumulative Go allocations, and sampled 177.1 MiB peak Go heap. Compared with the prior Intel-runner profiles, cumulative allocation remains effectively stable (about 2.36 GB) and sampled peak heap remains in the same approximate 170–185 MiB band. The lower throughput is not directly attributable to a code change because the runner CPU differs.

The repeated decoder microbenchmark measured byte scan at 5.48–5.50 µs, 496 B/op, 31 allocs/op; token walk measured 6.35–7.06 µs, 1,898 B/op, 73 allocs/op. The same relative allocation advantage remains.

Profile interpretation on this runner:
- SQLite VDBE execution accounted for 48.12% cumulative CPU; Linux `Syscall6` accounted for 12.76% flat CPU. This again indicates the end-to-end import is materially database/syscall bound.
- Allocation profile: `database/sql.driverArgsConnLocked` 16.21% flat; `reflect.unsafe_New` 12.42%; JSON scanner `value` 9.05%; SQLite binding 4.42%; `redactMemoryValue` 4.06% plus downstream redaction. `walkMemoryExport` accounts for 89.08% cumulative allocation as a broad parent, not an exclusive cost; `appendEventTxExec` accounts for 25.15% cumulative.
- Post-GC in-use heap was about 1.5 MiB and is not a peak-memory measure. Sampled peak heap is approximate and is not process RSS.

Across three successful performance runs on two runner classes, the useful stable signal is the roughly 2.36 GB cumulative Go allocation volume for the synthetic one-million-record import and a sampled peak Go heap around 170–185 MiB. These figures are benchmark evidence only, not production capacity or an SLA. Keep optimization deferred until a representative corpus is available; any future optimization must isolate SQL argument conversion, result handling, redaction, and FTS/SQLite work without weakening validation or transaction guarantees.