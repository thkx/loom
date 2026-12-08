# Artifact Archive V4 Import Contract

Status: implementation contract for the production importer.

The exporter in `plugins/store/sqlite/artifact_export_v4.go` is the wire-format
source of truth. Import code must consume this format; older full-archive
streaming tests are historical prototypes and are not a compatible parser
specification.

## Framing

- Magic: the eight bytes `LOOMAR4\\n`.
- Each record: a 4-byte big-endian metadata length, that many UTF-8 JSON
  metadata bytes, an 8-byte big-endian payload length, then exactly that many
  opaque payload bytes.
- Trailer: the 4-byte big-endian marker `0xffffffff`, followed by SHA-256 of
  the magic and every complete record frame. The marker and digest are not
  included in the digest.
- The archive must end immediately after the 32-byte digest. Truncation and
  trailing bytes are errors.

## Record order and metadata

Records occur in these ordered groups; empty groups are valid:

1. `header`: `header.workspace_id`, optional `workspace_path`,
   `exported_at_ms`.
2. `job`: `id`, `task`, `status`, `execution_mode`, `workspace_id`,
   optional `workspace_path`, `spent`, optional `error` and `result`,
   `created_at_unix_s`, optional `ended_at_unix_s`.
3. `step`: `job_id`, `step_id`, optional `agent`, `input`, `status`,
   optional `output` and `error`, structured string-array `depends_on`,
   `updated_at_unix_s`.
4. `session_event`: `event_id`, `session_id`, `seq`, `kind`, `time_ms`,
   `payload_size_bytes`; payload is the exact opaque event payload.
5. `artifact_blob`: lowercase 64-character hex `sha256`, `size_bytes`,
   `media_type`; payload is the raw blob and must match both declared size
   and SHA-256.
6. `artifact_ref`: `id`, optional `job_id`, `step_id`, `event_id`,
   `source_path`, `file_name`, `sha256`, `captured_at_ms`.

Each envelope has exactly `type` and its matching nested object. Unknown
record types, unexpected envelope members, and records outside the order above
must be rejected.

## Integrity and ownership

- Header workspace ID is required; every Job must name that same workspace.
- Job IDs and Step IDs must be nonblank and unique. Step and Ref ownership must
  resolve to records in this archive.
- Event session ownership is derived from the prefix before the first colon;
  that Job must exist. Event IDs and (session ID, sequence) pairs are unique.
- Ref IDs are unique. Every Ref must point to an included Blob. Every Blob must
  be referenced by at least one Ref; do not silently import orphan blobs.
- A Ref's optional Step requires its Job and the corresponding Step. A Ref's
  optional Event requires its Job; if that Event is included, its owning Job
  must match. A pruned historical Event may remain opaque provenance.
- Source paths must pass the same normalized relative POSIX path validation as
  capture. File names must be nonblank.
- Preserve Event payload bytes exactly. Preserve `depends_on` as a structured
  string array; do not round-trip through the legacy comma-separated encoding.

## Import execution model

1. Copy the input to a private temporary spool, with an explicit caller-selected
   archive byte limit. Remove the spool on every exit path.
2. Preflight the complete archive before opening the destination write
   transaction. Validate framing, JSON shape, ordering, identities, ownership,
   payload sizes, per-Blob hashes, aggregate budgets, trailer digest, and EOF.
3. Rewind and replay the same spool inside one SQLite transaction. Recompute
   validation during replay and compare the archive digest and summary with
   preflight before commit.
4. Reject a nonempty destination workspace and collisions with globally unique
   Job IDs or related historical records.
5. Insert Jobs, Steps, raw Events and search projections, Blobs, and Refs in the
   same transaction. Verify persisted counts and Ref/Blob closure before
   commit. Any failure rolls the whole import back.

## Resource limits

Do not reuse the old fixture-only limits as production defaults. The importer
must expose explicit limits for archive bytes, metadata bytes, record count,
identity bytes, per-event payload bytes, aggregate event payload bytes,
per-Blob bytes, and aggregate Blob bytes. Reject zero or invalid limits.
Keep Event and Blob budgets separate so a large binary artifact cannot consume
the entire event-history budget (or vice versa). The API's default policy must
be chosen and documented separately after expected workloads are measured.

## Timestamp units

- Header export time, Event time, and Ref capture time are milliseconds.
- Job creation/end and Step update times are Unix seconds.
- Do not infer units from field names or normalize them to one unit in storage.
