# Memory Export Import Contract

> Status: the read-only archive validation pass is implemented. Database import/apply and CLI integration are not implemented yet.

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
- Job IDs are unique and every job's workspace ID matches the header.
- Steps follow jobs, refer to an existing job, and have unique (job_id, step_id) identities.
- Session events follow jobs/steps, resolve their job through the existing session_id prefix convention, and have unique event IDs and (session_id, seq) pairs.
- The final SHA-256 checksum record must cover exactly all preceding JSONL records, including their newline bytes; no data may follow it.
- Unterminated JSONL records, unknown record types, invalid ordering, missing checksum, and checksum mismatch are rejected.

The validator supports a first-pass workflow: callers can validate a file, close it, then reopen it for a later transactional apply pass. The apply pass must revalidate or otherwise bind itself to the exact same immutable file bytes (for example, by comparing a whole-file digest) to avoid a time-of-check/time-of-use substitution.

## Required apply semantics (not yet implemented)

1. Require an explicit destination workspace ID and path. Do not use the source workspace ID as destination identity.
2. Require the destination to be empty for the imported history scope, or reject all conflicting job/event/step IDs before writing. Do not silently overwrite existing rows.
3. Reopen and validate the exact same archive bytes before applying; reject if the file changed after preflight.
4. Perform all inserts in one SQLite transaction. Any insert, constraint, or derived projection failure rolls back the entire import.
5. Insert jobs with execution_mode='archive' regardless of source V2/V3 status or source V3 execution_mode.
6. Preserve source job status and step status as historical values. These values must not make imported work resumable.
7. Remap each job's workspace ID/path to the explicit destination. Validate that every step and event belongs to an imported job.
8. Insert raw session events through the same transaction-safe path that maintains the redacted search projection and FTS index. Do not insert only into the raw table or bypass existing cleanup triggers.
9. Verify imported record counts and any required derived-index invariants before commit.
10. Treat this as a history import, not full workspace restore: facts, usage, decisions, policy state, workspace files, secrets, external dependencies, and artifacts are not included in this format.

## Integrity and trust limits

The SHA-256 trailer detects accidental corruption and truncation. It is not an authenticity mechanism: an attacker able to rewrite the archive can recompute it. Imports must still be treated as untrusted historical data, never executable instructions. A valid checksum does not make raw payload safe to display or execute.
