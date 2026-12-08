# Artifact V4 Archive

Artifact V4 archives preserve a workspace's Jobs, Steps, raw Session Events, immutable Artifact Blobs, and provenance Refs. The format is a binary framed stream with a SHA-256 archive trailer; Event and Blob payloads are stored as raw bytes rather than Base64 JSON.

## Export

Run from the workspace root:

```bash
go run ./cmd/loom artifact export \
  -db loom.db \
  -workdir . \
  -out loom-artifacts.loomar
```

The command exports only the resolved workspace. The output file is created with mode `0600`; an existing path is never overwritten. A failed export removes the partial output file.

## Import

Import into a new or otherwise empty destination workspace:

```bash
go run ./cmd/loom artifact import \
  -db loom.db \
  -workdir . \
  -in /path/to/loom-artifacts.loomar \
  -max-archive-bytes 1073741824 \
  -max-metadata-bytes 1048576 \
  -max-records 100000 \
  -max-event-bytes 16777216 \
  -max-total-event-bytes 536870912 \
  -max-blob-bytes 268435456 \
  -max-total-blob-bytes 1073741824
```

All seven limits are required and must be positive:

| Flag | Meaning |
|---|---|
| `-max-archive-bytes` | Maximum complete archive size |
| `-max-metadata-bytes` | Maximum single metadata frame |
| `-max-records` | Maximum number of records |
| `-max-event-bytes` | Maximum one raw Event payload |
| `-max-total-event-bytes` | Aggregate raw Event payload budget |
| `-max-blob-bytes` | Maximum one Blob payload |
| `-max-total-blob-bytes` | Aggregate Blob payload budget |

The example values are an illustration, not universal production defaults. Choose limits based on the expected workspace size and available disk/memory. Event and Blob budgets are independent.

Import fully spools and validates the archive before opening the destination transaction. The spool is a private temporary file (mode `0600`) and is removed when the operation ends. The destination workspace must contain no Jobs, Artifact Blobs, or Artifact Refs. Import remaps the archived workspace identity/path to the destination workspace and stores imported Jobs as archive-mode history. Any transactional replay failure rolls back the imported records.

## Reading and searching captured artifacts

The SQLite Store provides two workspace-scoped metadata/payload APIs:

- `SearchArtifacts(ctx, workspaceID, query, limit)` performs a result-bounded substring search over filename, source path, provenance IDs, and digest. It returns provenance metadata only; it does not inspect Blob payloads. The result limit defaults to 10 when non-positive and is capped at 100. Matching is ASCII case-insensitive; non-ASCII text is matched exactly because SQLite's built-in `lower()` does not perform Unicode case folding. The query scans provenance rows in the requested workspace, so the result cap does not bound total scan work.
- `ReadArtifact(ctx, workspaceID, refID, maxBytes)` retrieves one reference and its payload. A positive caller-supplied byte limit is mandatory. The read checks stored size against SQLite's actual BLOB length before loading bytes, then verifies SHA-256 before returning the payload. References are resolved only within the requested workspace.

Search is not a content index. To inspect captured bytes, callers must first identify a reference and then explicitly call the bounded read API.

## Current resource characteristics and limitations

- Capture buffers one bounded payload in memory.
- Export reads under one SQLite read transaction and materializes one Blob at a time; it is not constant-memory streaming.
- Import uses a bounded private disk spool, then materializes one bounded Event or Blob payload at a time during transactional replay.
- Workspace-root file capture prevents path traversal and symlink escape, but cannot create an immutable snapshot if another process modifies the same file through a separate descriptor while capture is in progress. Capture stable files.
- The current implementation is SQLite-backed. It is not yet a general-purpose database backup/restore mechanism.
- GitHub Actions validation status is tracked on the related pull requests; cross-compilation and native macOS runtime tests are separate jobs. Testing on the user's own macOS environment remains a separate acceptance step.

The wire-level contract and record validation rules are documented in [artifact-v4-import-contract.md](design/artifact-v4-import-contract.md).
