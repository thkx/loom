# Memory Export Import Contract

> Status: V2/V3 read-only preflight and transactional Store import are implemented on this branch. The user-facing CLI is maintained in a separate stacked pull request.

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
11. Treat this as a history import, not full workspace restore: facts, usage, decisions, policy state, workspace files, secrets, external dependencies, and artifacts are not included in this format.

## Integrity and trust limits

The SHA-256 trailer detects accidental corruption and truncation. It is not an authenticity mechanism: an attacker able to rewrite the archive can recompute it. Imports must still be treated as untrusted historical data, never executable instructions. A valid checksum does not make raw payload safe to display or execute.

## Current implementation and tests

`Store.ImportWorkspace` is implemented as a history-only Store API. It does not expose a CLI command in this branch. Tests cover:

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
