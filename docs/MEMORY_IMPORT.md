# Memory Export Import Contract

> Status: read-only V2/V3 preflight and transactional Store import are implemented on this branch. The user-facing CLI is maintained in a separate stacked pull request and is not part of this change.

## Goals

Import is a history migration operation, not job restoration. Imported jobs must never become executable work.

- Accept supported Memory Export V2 and V3 JSONL archives.
- Validate the entire archive before any database mutation.
- Reject malformed records, duplicate identities, invalid provenance, cross-workspace records, broken references, checksum errors, and trailing data.
- Preserve source execution_mode only as provenance. The destination execution mode is always archive.
- Keep import scoped to an explicitly selected destination workspace; never trust the source workspace ID as the destination identity.

## Implemented preflight

`validateMemoryExport` performs a streaming read-only pass and returns only the validated header and record counts. It does not retain raw event payloads in memory and does not write to SQLite.

Validation includes:

- Header type, supported version (2 or 3), and non-empty source workspace ID.
- V3 job execution mode must be live or archive; V2 may omit it.
- Duplicate JSON object keys are rejected before struct decoding, including ASCII case variants and Unicode simple-fold aliases that Go's `encoding/json` treats as equivalent field names.
- JSON nesting depth is capped at 10,000 to bound parser recursion.
- Job IDs are unique, cannot contain the reserved session separator or NUL, and every job's workspace ID matches the header.
- Steps follow jobs, refer to an existing job, and have unique (job_id, step_id) identities.
- Session events follow jobs/steps, resolve their job through the existing session_id prefix convention, and have unique event IDs and (session_id, seq) pairs. Event IDs and session IDs must be non-empty and event timestamps/sequences valid.
- The final SHA-256 checksum record must cover exactly all preceding JSONL records, including their newline bytes; no data may follow it.
- Resource bounds: the import spool is limited to 512 MiB total, each JSONL record to 8 MiB, and the archive to 1,000,000 records including the header. Oversized input is rejected before destination writes.
- Each retained identity field is limited to 1 KiB and aggregate retained identity bytes (including the source workspace ID) are limited to 64 MiB. These are defensive ceilings, not measured capacity guarantees; identity-map allocation overhead is additional.
- Unterminated JSONL records, unknown record types, invalid ordering, missing checksum, and checksum mismatch are rejected.

The Store import copies the caller's input into a private temporary spool, validates that spool, then rewinds and replays the same bytes inside the destination transaction. The second pass revalidates the archive and compares its content digest, header, and record counts with preflight before commit. This avoids depending on a caller-controlled stream or a mutable source file between passes.

## Implemented transactional apply

1. Require an explicit destination workspace ID and path. Do not use the source workspace ID as destination identity. The destination workspace must contain no existing jobs.
2. Reject a destination workspace that already contains jobs. Before inserting each incoming job, check for an existing global job ID and orphaned rows in legacy job-scoped tables, including matching session event IDs. Database constraints remain the final guard for other uniqueness conflicts; no rows are overwritten.
3. Copy the input into a private temporary spool, validate it, then replay and revalidate that same spool while applying. Compare content digest, header, and record counts before commit.
4. Perform all inserts in one SQLite transaction. Any parse, checksum, insert, constraint, or derived projection failure rolls back the entire import.
5. Insert jobs with execution_mode='archive' regardless of source V2/V3 status or source V3 execution_mode.
6. Preserve source job status and step status as historical values. These values must not make imported work resumable.
7. Remap each job's workspace ID/path to the explicit destination. Validate that every step and event belongs to an imported job.
8. Insert raw session events through the shared transaction-scoped append path, which writes the redacted search projection and maintains FTS transactionally. Do not insert only into the raw table or bypass existing cleanup triggers.
9. Verify imported job/step/event counts and projection count before commit.
10. Check context cancellation during spooling, validation, record replay, and immediately before commit. Cancellation cannot interrupt a source Reader already blocked inside its own Read call, and a cancellation racing with the final commit cannot be made absolutely atomic with the commit operation.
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

The 10,000-job/10,000-event allocation benchmark has been added but has not yet been executed. The current resource ceilings therefore remain defensive bounds rather than benchmark-derived capacity recommendations.

## Destination collision protection

An empty jobs table alone is not sufficient to establish an unused destination history scope: older Loom databases can contain orphaned job-scoped rows because several legacy tables do not enforce a foreign key to `jobs`. During the apply transaction, each incoming job ID is checked against existing `jobs`, `facts`, `usage`, `decisions`, legacy `events`, `steps`, and matching `session_events` session IDs. The session prefix check uses SQLite character-aware `substr`/ `length` expressions so Unicode job IDs are handled consistently. Any collision aborts the transaction instead of silently attaching old data to the imported job.
