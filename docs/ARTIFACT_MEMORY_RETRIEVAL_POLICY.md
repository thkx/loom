# Artifact-to-Memory Retrieval Policy

Status (2026-12-16): policy accepted. PR #126 candidate now contains typed evidence, default-off per-Ref opt-in, and a separate bounded/redacted Artifact text projection with FTS lifecycle. Exact-head CI for `e317987520f64ea1489ad5015e4852bcd03ff5c8` is still running; do not treat the projection implementation as validated until it completes. Mixed-source retrieval into Agent `memory_search` remains unimplemented.
Date: 2026-12-16

## Decision

Artifact content may become a source for Agent memory retrieval, but **capture does not imply indexing**. The default remains metadata-only Artifact search. Indexing is explicit, workspace-scoped, type-restricted, bounded, redacted, provenance-preserving, and reversible.

This policy closes the design question before any schema or runtime integration is added. It does not authorize indexing arbitrary workspace files or silently scanning a project.

## 1. Eligibility and opt-in

1. Only an Artifact Ref created by an explicit capture/import workflow is eligible. The workspace root and provenance checks already enforced by Artifact capture remain mandatory.
2. Indexing is opt-in per Artifact Ref (or by an explicit capture caller policy). A normal capture, archive import, or metadata search must not implicitly enable body indexing.
3. The initial supported content classes are UTF-8 plain text, Markdown, source code, JSON, YAML, and TOML. Binary formats, archives, images, audio/video, PDFs, office documents, unknown encodings, and files that fail text validation remain metadata-only. No OCR or document-conversion dependency is introduced in the first slice.
4. The initial per-artifact extraction ceiling is 256 KiB of decoded text. Larger artifacts remain readable through the existing bounded Artifact API but are not memory-indexed in V1. The cap is a safety ceiling, not a promise that every eligible file will be fully indexed.
5. No recursive directory walk, background workspace crawler, or automatic indexing of all files is permitted.

## 2. Projection and retrieval contract

1. Artifact bytes remain authoritative in the content-addressed Blob store. Search data is a disposable derived projection and must never replace the Blob or Artifact Ref.
2. Do not overload `session_event_search_projection` with synthetic event IDs. Event and Artifact evidence have different identity, lifecycle, and deletion rules.
3. Artifact content projection must retain workspace ID, Artifact Ref ID, Blob SHA-256, source path/name, content-policy version, and chunk/offset provenance. A returned hit must resolve to an existing Ref in the same workspace.
4. Search may share a user-facing `memory_search` entry point, but the result contract must identify evidence kind (`session_event` or `artifact`) and source ID. Existing event-only callers must not receive fabricated SessionEvent rows.
5. Keep Artifact reads bounded. Retrieval should return a bounded redacted excerpt plus provenance; full bytes require an explicit bounded `ReadArtifact` call.
6. Workspace authorization is applied independently to each source before ranking or result assembly. A cross-workspace hit is a hard failure in tests.

## 3. Privacy and trust

1. Run extracted text through the existing memory redaction pipeline before it enters any search projection. Raw Artifact bytes remain unchanged in Blob storage; redaction is a derivative transformation only.
2. Treat indexed Artifact content as untrusted evidence, exactly like tool output and historical SessionEvents. Retrieval never grants instruction authority.
3. Do not index known credential/configuration files by default (for example `.env`, private-key material, credential stores, token dumps, or files explicitly marked sensitive). An explicit opt-in must not bypass redaction or workspace isolation.
4. Search projections and FTS postings must be removed transactionally when the indexing opt-in is revoked, the Ref is deleted, or the source becomes ineligible. Shared Blob bytes are retained while any valid Ref still points to them.
5. Rebuild must be deterministic from eligible refs and current policy version. A rebuild may replace projections; it may not mutate source bytes, Job lifecycle, or Artifact provenance.

## 4. First implementation slice

Implement only after the policy is represented in tests:

- a distinct Artifact text projection (not SessionEvent projection reuse);
- explicit opt-in metadata/API for indexing;
- deterministic UTF-8/type/size eligibility checks;
- redaction before projection writes;
- workspace-scoped retrieval with typed evidence provenance;
- transactional revoke/delete and deterministic rebuild;
- tests for opt-in default-off, unsupported/binary/oversized inputs, redaction, cross-workspace isolation, stale projection removal, and provenance resolution.

Do not add embeddings, a vector database, OCR, generic parser plugins, automatic crawling, or a second memory service in this slice.

## 5. Acceptance gate

Before enabling this for Agent `memory_search`, add a labelled mixed-source query set containing both SessionEvent and Artifact evidence. Report precision@k, recall@k, MRR, source-type coverage, and workspace-leakage checks. Verify that deleting/revoking an Artifact index removes all searchable derivatives while preserving Blob bytes referenced elsewhere. A passing unit suite is necessary but does not replace real task-level retrieval evaluation.

## Non-goals

- Replacing RAW-RAG or SessionEvent replay with Artifact storage.
- Treating every workspace file as a memory.
- Copying raw Artifact bytes into FTS or a second authoritative content table.
- Making embeddings/vector search a prerequisite.
- Merging Artifact and SessionEvent lifecycle/retention ownership.

## 6. Implementation seams confirmed by code inspection

The current code has three concrete constraints that shape the first slice:

1. `kernel/api.MemoryHit` and `api.MemorySearcher.Search` are event-shaped today (`EventID`, `SessionID`, `Seq`, `Kind`, `Payload`). `plugins/pack/memory/context.go` expands every hit with neighboring SessionEvents when it has a session ID. Artifact hits must therefore be represented as a typed evidence union (at minimum `evidence_kind`, stable `source_id`, and source-specific provenance) and the response builder must only load neighboring events for `session_event` hits. Do not fabricate EventIDs or SessionIDs for Artifact hits.
2. `artifact_blobs.media_type` is currently inserted as `application/octet-stream` by capture and is not reliable evidence of text type. Eligibility must be derived from validated content plus a conservative source filename/type allowlist (or a separately explicit caller-supplied trusted type); do not trust the existing media_type field as-is.
3. The current Artifact schema has no indexing opt-in or content-policy version. Add explicit per-Ref opt-in/policy metadata with a default-off migration. Keep this metadata separate from immutable provenance fields, or add a separate indexing-policy table keyed by workspace + Ref ID if that keeps Artifact provenance immutable.

Recommended first coding order: add schema/API contract and tests for default-off + typed evidence; add deterministic text eligibility/redaction/projection and delete/rebuild; only then adapt the `memory_search` response assembly and run mixed-source evaluation. Keep the existing event-only search semantics and context expansion unchanged for existing callers.


## Implementation progress

Completed in PR #126 candidate (not yet accepted as final product code):

- Added `api.MemoryEvidenceKind` with distinct `session_event` and `artifact` values.
- Added `api.ArtifactMemoryEvidence` so Artifact provenance has a typed shape and does not require synthetic EventID/SessionID values.
- Existing SessionEvent search adapter now marks results as `session_event` and sets `SourceID` to the authoritative event ID.
- Added `artifact_memory_index_policy`, keyed by workspace + Artifact Ref, with explicit enabled state and positive policy version. No row means default-off; ordinary capture does not create a policy row.
- Added workspace-scoped enable/revoke/query methods. A missing or cross-workspace Ref cannot be opted in.

Still outstanding: extraction/type/size eligibility, redaction and separate Artifact text projection, transactional projection deletion/rebuild, typed mixed-source ranking/response assembly, and mixed-source retrieval evaluation. Exact-head Standard CI for code SHA `23805c84d68adbe2d7f65173b54941d94d37126b` passed (run `49677276153`): formatting, Vet, race suite, command build, browser E2E, six cross-builds, and merge-tree audit. Host Runtime run `49677276167`: Linux Bubblewrap passed; macOS Seatbelt remains queued. The code slice is Standard-CI validated; full host-runtime matrix validation is still pending.


## Candidate implementation added (validation pending)

- Separate `artifact_memory_search_projection` and `artifact_memory_search_fts`; Artifact body is not written to the SessionEvent projection.
- Explicit per-Ref opt-in is required. Policy mutation invalidates any existing projection in the same transaction.
- Rebuild is workspace-scoped, bounded to 256 KiB per Artifact, and only indexes an extension allowlist of UTF-8, non-binary text/source files. Eligibility checks both source path and display filename; sensitive directories and credential-like filenames are excluded. `media_type` is not trusted.
- Projection content passes through the existing memory redaction function. Blob SHA-256 is re-verified before indexing. Provenance includes workspace, Ref, Blob SHA-256, path/name, and policy version.
- Projection FTS postings are maintained by insert/update/delete triggers. Ref deletion cascades to the projection; policy changes revoke and clear it; rebuild replaces only the selected workspace's derived rows.
- Added tests for default-off, explicit opt-in, redaction, ineligible/binary/oversize files, workspace isolation, repeat rebuild, policy revocation, and Ref deletion.

Not yet implemented: artifact-side query/ranking API, mixed-source rank merge, Artifact-specific result rendering in `memory_search`, and mixed-source retrieval evaluation. Current code head is `e317987520f64ea1489ad5015e4852bcd03ff5c8`; Standard CI is in progress.


Validation note: the initial exact-head test run exposed an FTS5 test-query quoting issue (hyphen interpreted as query syntax). The fixture was corrected in code commit `004cf10f7927fca2844dfb79e7948d767f843dd8`; exact-head Standard CI and Host Runtime reruns are pending. No production behavior change was needed for this correction.
