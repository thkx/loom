# Artifact V4 wire-contract consistency review

> Status: review findings and proposed decisions only. This document does not freeze the V4 format or add a production parser, exporter, schema, or API.

## Scope reviewed

Reviewed the current candidate grammar in `RAW_ARTIFACT_CAPTURE.md`, the two-pass integration requirements in `ARTIFACT_IMPORT_INTEGRATION.md`, and the test-only full-record encoder/reader/walker in:

- `plugins/store/sqlite/artifact_blob_full_archive_test.go`
- `plugins/store/sqlite/artifact_blob_full_archive_stream_test.go`
- shared framing/metadata helpers in `plugins/store/sqlite/artifact_blob_bench_test.go`

The current branch head is documentation plus test/benchmark experiments. The full-record walker is not a production V4 implementation.

## Consistent and already exercised

| Concern | Current candidate behavior | Review |
|---|---|---|
| Version selection | Exact `LOOMAR4\\n` magic | Consistent with the rule that the magic is the sole version selector. A malformed archive after magic must remain a V4 error; no JSONL fallback. |
| Frame envelope | 4-byte big-endian metadata length, UTF-8 JSON metadata, 8-byte big-endian payload length, raw payload | Matches the framing proposal. |
| Trailer | `0xffffffff` marker then raw 32-byte SHA-256 | Marker and digest are excluded from the digest; magic and every frame byte are included. |
| Stream termination | Required trailer, digest verification, then physical EOF | Reader rejects truncation and trailing bytes. |
| Metadata ambiguity | Strict UTF-8, JSON nesting limit, duplicate and Unicode SimpleFold-equivalent key rejection | Stronger than ordinary JSON decoding; consistent across the shared metadata validator and full-record walker. |
| Record order | header → jobs → steps → events → blobs → refs | Enforced by the full-record test walker. |
| Blob integrity | Lowercase 64-character SHA-256, declared size equals frame payload length, actual payload hash matches | Enforced by the full-record test walker. |
| Ref closure | Ref must resolve to a preceding Blob; duplicate ref IDs and unreferenced Blobs are rejected | Enforced by the full-record test walker. |
| Provenance | Job/step edges must resolve; an event ID may remain opaque if retention removed the event; if present, a supplied job must match | Consistent with the retention design. |
| Workspace isolation | One source workspace per archive; import remaps to the explicitly selected destination | Specified by the import design, not implemented by the test walker. |
| Late integrity failure | The test-only replay probe writes rows in a transaction and proves a bad final checksum rolls the transaction back | Demonstrates the pattern, not the production Store lifecycle. |

## Gaps to close before freezing the contract

### 1. Canonical metadata versus exact-byte integrity

The metadata validator rejects invalid UTF-8, malformed JSON, duplicate/fold-equivalent keys, excessive nesting, and trailing JSON. It does **not** require canonical JSON byte serialization: key order, insignificant whitespace, and equivalent escape spellings can differ.

The archive checksum covers exact bytes, so integrity is not ambiguous. The open question is deterministic representation and long-term compatibility.

**Recommendation:** require the V4 exporter to emit deterministic JSON (stable field order, no insignificant whitespace, stable escaping and integer formatting), but let the importer accept any otherwise-valid JSON that passes the strict ambiguity/field checks. The checksum continues to cover exact received bytes. This avoids rejecting semantically equivalent third-party archives while keeping Loom exports reproducible. Document this distinction explicitly.

### 2. Unknown-field and schema-evolution policy

The test-only record validator uses an exact field allowlist and rejects unknown fields. This is safe for a closed V4 schema but prevents adding fields without changing the compatibility contract.

**Recommendation:** keep V4 records closed and reject unknown fields. Any incompatible field or semantic expansion requires a new archive version/magic. Do not silently ignore fields. If optional extension data is ever needed, design an explicitly versioned extension envelope rather than weakening the allowlist.

### 3. Identity syntax and size limits are not uniform yet

The probe rejects `:` and NUL in job IDs, validates lowercase SHA-256 for Blob identities, and validates source paths. Other IDs (notably ref IDs and event IDs) are currently checked mainly for non-emptiness/duplication. The resource-budget proposal defines identity byte/cardinality ceilings but not a common character grammar.

**Recommendation:** define one bounded opaque-ID rule for job, step, event, ref, and session identifiers, with explicit exceptions only where an existing Loom ID convention requires them. Continue to treat source paths separately as normalized relative POSIX paths. Apply per-field byte limits and aggregate retained-identity/cardinality limits before inserting into maps. Do not normalize IDs silently.

### 4. Timestamp contract needs one unambiguous rule

The candidate uses field-specific units: Job/Step timestamps are Unix seconds (matching current persisted values); Session Event timestamps are Unix milliseconds; Header export time and Artifact Ref capture time are proposed Unix milliseconds. The full-record probe's event timestamp check is intentionally compatible with the existing V3 importer: it rejects the instant represented by Go's zero time, not Unix epoch zero.

**Recommendation:** specify each timestamp's unit in its field name and schema: `created_at_unix_s`, `ended_at_unix_s`, and `updated_at_unix_s` preserve current Job/Step integer seconds; `time_ms` preserves Session Event milliseconds; `exported_at_ms` and `captured_at_ms` are V4 milliseconds. Preserve the existing session-event-specific Go-zero-time exclusion only where V3 compatibility requires it; Unix epoch `0` remains valid. Never multiply Job/Step values by 1,000.

### 5. Event ownership must follow the real session-ID convention

The Go ownership parser is now centralized on PR #14's `feature/memory-import-apply` branch:
- DAG execution creates child IDs as `jobID + ":" + stepID` (`plugins/orchestrate/dag/dag.go`).
- `kernel/eventlog.JobIDFromSessionID` implements root-session ownership and splits DAG child IDs at the first colon only; step IDs may themselves contain colons.
- V3 import validation now calls that helper instead of parsing the delimiter independently.
- V3 export retains its indexable SQLite `instr(session_id, ':')` / `substr(...)` ownership expression. A regression test on PR #14 verifies that root and nested child sessions are both exported, and checks the SQL export behavior against the shared helper's expected ownership.
- The helper and its root/nested-session tests are included in PR #14 head `fb82671`; CI run [47941537956](https://github.com/thkx/loom/actions/runs/47941537956) passed all 7 jobs, including race tests and all six platform cross-builds.
- `session.NewID()` currently generates 6 random bytes encoded as 12 lowercase hex characters, so generated job IDs cannot contain the delimiter. Step IDs are not governed by that job-ID format.

**Remaining recommendation:** retain the shared helper as the Go parsing authority and keep the SQL expression only where necessary for query/index behavior, with regression tests that preserve equivalent first-colon semantics. Keep job-ID validation compatible with V3's actual contract (non-empty, no colon/NUL, bounded), rather than requiring all historical/imported IDs to match the current random generator's 12-hex format. For a ref whose event still exists, validate event ownership against the ref's job when job_id is supplied. For an event already removed by retention, preserve event_id as opaque historical provenance and do not invent the missing event.

### 6. Resource accounting in the test walker is intentionally weaker than the proposed contract

The full-record walker currently has one per-frame payload limit and one combined aggregate-payload counter for event and Blob payloads. The production proposal requires independent per-event, aggregate-event, per-Blob, and aggregate-Blob limits, with an optional additional combined limit. The probe also does not account for Go map/bucket overhead or transient decoded metadata.

**Recommendation:** retain this as a documented experiment boundary. Production code must implement independent counters with checked addition and enforce them in both preflight and apply. Do not copy the probe's single aggregate counter into the production importer.

### 7. Platform-safe allocation checks

The full-record walker checks the payload against its configured archive/payload bounds, but its retained-payload test path converts uint64 payload length directly to int for allocation. The separate single-frame reader already checks the platform int ceiling. Production code must apply the same check before every length-to-int conversion and must reject invalid limit configurations that overflow when adding the one-byte archive-limit sentinel.

**Recommendation:** use a shared checked-length helper for metadata and any materialized payload. Keep the production preflight payload path streaming and do not allocate by untrusted length. Apply per-Blob bounds before SQLite binding; the selected driver still materializes a complete `[]byte` BLOB value.

### 8. Test-only closure semantics are not the complete production contract

The probe validates record order and closure, but it does not implement destination workspace remapping, global identity collision checks, SQLite foreign-key ownership, Store admission control, concurrent import serialization, or export/capture/GC lifecycle races. The probe's SQLite sink table is deliberately not the production Artifact schema.

**Recommendation:** do not infer production readiness from the probe. Those behaviors remain separate production acceptance gates in the integration contract.

## Proposed frozen V4 grammar (subject to final approval)

1. Magic: exact bytes `LOOMAR4\\n`; no second version field.
2. Frame: `uint32_be(metadata_length)`, metadata bytes, `uint64_be(payload_length)`, payload bytes.
3. Metadata: strict UTF-8 JSON object; duplicate and Unicode-fold-equivalent keys rejected; depth bounded; exact record-specific field allowlist; exporter output deterministic; importer accepts non-canonical but unambiguous JSON.
4. Record sequence: exactly one header first; then zero or more jobs; then zero or more steps; then zero or more session events; then zero or more unique Blobs; then zero or more refs. No record may appear after refs begin.
5. Payloads: only event and Blob records may carry payload bytes. Event metadata size must equal frame size. Blob metadata size and lowercase SHA-256 must match frame size and actual bytes. Empty Blob payloads are valid and hash as SHA-256(empty).
6. Closure: every ref resolves to one Blob in the same archive; each Blob is referenced at least once; job/step references resolve and obey ownership; absent historical event IDs remain opaque provenance.
7. Trailer: `uint32_be(0xffffffff)`, then the raw 32-byte SHA-256 of magic plus every exact frame byte, then physical EOF. No bytes may follow.
8. Resource limits: independent total archive, per-frame and aggregate metadata, per-event and aggregate event payload, per-Blob and aggregate Blob payload, record count, per-field identity, aggregate identity/cardinality, spool reservation, SQLite/WAL headroom, and concurrent-import limits. Numeric values remain open until end-to-end evidence supports them.

## Session-event payload byte semantics (2026-12-08)

The current API declares `SessionEvent.Payload` as `json.RawMessage`, and the normal `eventlog.Logger` path creates it with `json.Marshal`. However, the SQLite `Store.AppendEvent` path binds the supplied bytes directly as TEXT and does not call `json.Valid` or enforce UTF-8. The redaction projection attempts JSON decoding, but deliberately falls back to text redaction when decoding fails. Therefore the storage boundary does not guarantee that every historical payload is valid JSON or valid UTF-8.

**V4 decision:** treat session-event payload frames as opaque stored bytes. Preserve the exact bytes; validate only the declared frame length and archive integrity digest. Do not parse, normalize, UTF-8-repair, or JSON-remarshal event payloads during export/import. The redacted search projection remains derived data and is rebuilt separately using the existing JSON-aware-then-text-fallback redaction behavior.

This is deliberately different from V4 metadata, which remains strict UTF-8 JSON with duplicate-key and depth checks. It preserves unusual historical event bytes and avoids changing replay provenance. New event producers should continue to use the Logger's JSON-marshaled path; the archive format does not retroactively impose a stronger constraint on existing stored rows.

## Exit criteria before production implementation

- Reconcile the timestamp rule and identity grammar with existing Loom IDs and session ownership helpers.
- Freeze deterministic-export / permissive-import metadata behavior and strict unknown-field policy.
- Specify numeric resource limits from representative end-to-end fixtures; no current synthetic benchmark is sufficient by itself.
- Implement a production V4 parser/writer with preflight and same-spool replay, destination remapping, transactional Blob/ref apply, and independent resource counters.
- Prove V2/V3 compatibility, V4 round-trip, malformed/truncated/oversized rejection, rollback, cancellation, concurrency, and snapshot/GC behavior.
- Keep PR #9 design-only until those gates are met.



## Follow-up against the live V2/V3 implementation

The cross-branch check was performed against the Memory Import/Export stack on `feature/memory-import-apply` (PR #14's branch), because those files are not present on the PR #9 design branch itself.

- V3 export adds `execution_mode` to each job and writes version 3. The importer accepts V2 and V3; V3's `execution_mode` is provenance only and imported jobs are always written with `execution_mode='archive'`.
- Correction recorded below: Job and Step timestamps are stored as Unix seconds; only session-event timestamps are stored as Unix milliseconds. V3 exports the former as integer seconds and converts the latter to RFC3339.
- V3 event identity validation requires non-empty event/session IDs, non-negative sequence, unique event IDs, and unique `(session_id, seq)`. It checks the session's owning job using the first-colon rule.
- V3 identity budget is 1 KiB per retained identity field and 64 MiB aggregate retained identity bytes. The V4 proposal may refine this, but should not silently relax compatibility protections.
- PR #14 now provides `eventlog.JobIDFromSessionID` as the shared Go parser, and V3 import validation uses it. The SQL exporter keeps its SQL-side first-colon expression for query efficiency; a regression test covers root and nested child sessions so the SQL result remains aligned with the helper's ownership rule. The DAG runtime still creates child IDs using the documented delimiter convention.
- V3's current importer treats job IDs as non-empty and disallows colon/NUL; current runtime-generated job IDs happen to be 12 lowercase hex characters. V4 should preserve the broader accepted archive contract, not narrow it to today's generator format.
- The event zero-time rule is intentionally narrower than a generic timestamp validity rule: Unix millisecond zero is valid; only the integer corresponding to Go's zero time is rejected for session events.

These findings refine the review recommendations above; they do not change the status of the V4 document as a candidate contract.

## Verification refresh on 2026-12-08

The shared session-ownership implementation has advanced beyond the initial `fb82671` review snapshot. PR #14 includes commit `595196382aa13132c0febe85758d0d60a62b5cee` (`5951963`), which retains the helper and adds the million-record performance report to `docs/MEMORY_IMPORT.md`. Its CI run [47943061269](https://github.com/thkx/loom/actions/runs/47943061269) passed, and its full-import performance workflow [47943050755](https://github.com/thkx/loom/actions/runs/47943050755) also passed; the resulting profile artifact was inspected and summarized in the Memory Import document. A repeat performance run is now executing against the report-only head `534648c` (workflow [47943791476](https://github.com/thkx/loom/actions/runs/47943791476)); its result is not yet available. The earlier performance run [47941530492](https://github.com/thkx/loom/actions/runs/47941530492) also passed.

PR #9's latest benchmark commit `43cec2e` completed successfully: CI [47942432601](https://github.com/thkx/loom/actions/runs/47942432601) and artifact benchmark [47942432596](https://github.com/thkx/loom/actions/runs/47942432596) both passed. The artifact was inspected and its runner-specific results were added to `docs/RAW_ARTIFACT_CAPTURE_BENCHMARKS.md`. The benchmark documentation was subsequently refreshed in `b1ddc9e`, and the latest review update is `71041a7`. CI for `b1ddc9e` was superseded before the benchmark completed; the benchmark run was cancelled by the next branch update, not failed. CI for `71041a7` passed (workflow [47944021265](https://github.com/thkx/loom/actions/runs/47944021265)). The most recent completed artifact benchmark remains [47942432596](https://github.com/thkx/loom/actions/runs/47942432596) on `43cec2e`; benchmark code has not changed since that successful run.

No V4 wire-contract gate is removed by these verification results. In particular, identity grammar, strict unknown-field policy, independent production resource counters, spool/WAL reservation, concurrency/admission control, and production lifecycle/GC interactions remain unresolved. PR #9 remains design-only; no production V4 parser/importer has been started.

## Current branch evidence and compatibility decision record (2026-12-08)

The session ownership implementation is now at PR #14 head `534648cf31e8da25b3a531fc6051fb5f9c5d6570` (`534648c`), not the earlier `fb82671` snapshot. The implementation itself is unchanged from the tested shared-helper commits; the latest commit adds repeat performance-profile evidence. CI for `5951963` passed (run [47943061269](https://github.com/thkx/loom/actions/runs/47943061269)); its full-import performance workflow [47943050755](https://github.com/thkx/loom/actions/runs/47943050755) also passed and its profile artifact was inspected. A second performance run on the report-only head `534648c` is in progress.

PR #9's benchmark document update `4e8ec64` was superseded by a documentation-only follow-up `b1ddc9e` that refreshed this cross-branch evidence. The six platform cross-build jobs for `b1ddc9e` passed; Go checks were still running archive-reader fuzzing at last inspection, and the artifact benchmark was also still running. Do not mark this documentation head green until both workflows finish.

### Compatibility decisions and remaining gates

| Concern | Compatibility-preserving candidate | Still requires |
| --- | --- | --- |
| Job ID | Preserve V3 acceptance: non-empty, no colon or NUL, bounded bytes; do not require today's 12-hex generator format | Explicit maximum bytes and tests against historical imports |
| Step ID | Treat as opaque, non-empty, bounded identity; allow colon because it is the suffix after the first session delimiter | Confirm NUL policy and historical fixtures |
| Event/session/ref IDs | Opaque, non-empty, bounded identities; do not normalize or case-fold values | Confirm legacy data constraints and per-kind limits |
| JSON metadata | Strict UTF-8; reject duplicate and Unicode SimpleFold-equivalent keys, excessive depth, trailing data, and unknown envelope/record fields; accept non-canonical but unambiguous JSON | No extension namespace in V4; any new semantics require an explicitly specified versioned extension or a new archive version |
| Export determinism | Fixed record ordering and field order; omission-only optional fields; stable escaping and number formatting; exact integer time values with field-specific units; finite binary64 `spent` round-trips unchanged | Finalize the production encoder and golden byte fixtures |
| Time | Signed int64 with explicit units: Job/Step Unix seconds, Event Unix milliseconds, Header/Ref Unix milliseconds; epoch 0 is valid | Preserve exact source integers and validate ranges; V3 event export maps stored millisecond zero to Unix epoch, not Go zero-time omission |

The unknown-field rule is intentionally stricter than the current V2/V3 Go struct decoder, which ignores unknown JSON members. V4 is a new wire version, so silent acceptance of fields with unrecognized semantics would make independent implementations disagree about what has been validated. V4 has no implicit extension namespace: additions must be explicitly specified and versioned, rather than accepted accidentally by a struct decoder.

The identity candidate deliberately separates identifiers from filesystem paths. IDs are opaque protocol identities and must not be path-cleaned, Unicode-normalized, trimmed, or lowercased; source paths have their own normalized relative POSIX-path grammar. Limits must be checked before retaining values in maps and must include aggregate retained identity bytes and cardinality, not just per-field lengths.

These are review candidates, not a production contract. No numeric V4 resource limit is inferred from the synthetic BLOB/archive benchmarks. In particular, archive bytes, aggregate event payload, aggregate Blob payload, record count, metadata, identities, temporary spool reservation, SQLite/WAL headroom, and concurrent imports remain separate dimensions.
## Verification status correction (2026-12-08)

This section supersedes the older in-progress wording above. PR #9 CI for `71041a7` is green across Go checks (including race/fuzz stages) and all six cross-build targets: [47944021265](https://github.com/thkx/loom/actions/runs/47944021265). The `b1ddc9e` artifact benchmark was cancelled when `71041a7` was pushed; it did not fail. The benchmark implementation is unchanged from the successful `43cec2e` run [47942432596](https://github.com/thkx/loom/actions/runs/47942432596), so the previously inspected measurements remain the latest completed evidence, not a fresh run on `71041a7`.

PR #14 CI on `534648c` passed [47943806755](https://github.com/thkx/loom/actions/runs/47943806755). Its repeat full-import performance workflow [47943791476](https://github.com/thkx/loom/actions/runs/47943791476) is still in progress; no repeat artifact or result should be claimed until it completes.

## Candidate record-field matrix (2026-12-08; test-fixture-derived, not frozen)

This matrix makes the current full-record fixture's field contract reviewable in one place. It is derived from `validateFullArtifactRecordFields` and the archive walker on this branch; it is **not** evidence that these are the final production names or semantics. “Optional” means the member may be omitted. The current validator rejects a present JSON `null` because it does not match the declared type.

| Record | Required members | Optional members | Payload |
|---|---|---|---|
| Envelope | `type`, exactly one matching nested object | none | none |
| `header` | `workspace_id` (non-empty string), `exported_at_ms` (int64) | `workspace_path` (non-empty string) | forbidden |
| `job` | `id`, `execution_mode`, `workspace_id` (non-empty strings); `task`, `status` (strings); `spent` (finite JSON number); `created_at_unix_s` (int64) | `workspace_path`, `error`, `result` (non-empty strings); `ended_at_unix_s` (int64) | forbidden |
| `step` | `job_id`, `step_id` (non-empty strings); `input`, `status` (strings); `updated_at_unix_s` (int64) | `agent`, `output`, `error` (non-empty strings); `depends_on` (ordered array of non-empty strings) | forbidden |
| `session_event` | `event_id`, `session_id` (non-empty strings); `kind` (string); `seq`, `time_ms`, `payload_size_bytes` (int64) | none | raw event bytes; length must equal `payload_size_bytes` |
| `artifact_blob` | `sha256`, `media_type` (non-empty strings); `size_bytes` (int64) | none | raw Blob bytes; size and SHA-256 must match |
| `artifact_ref` | `id`, `source_path`, `file_name`, `sha256` (non-empty strings); `captured_at_ms` (int64) | `job_id`, `step_id`, `event_id` (non-empty strings when present) | forbidden |

### Review findings from the matrix
### Step dependency storage compatibility decision

The current runtime type is `dag.Step.DependsOn []string`. SQLite persistence currently does `strings.Join(dependsOn, ",")` in `SaveStep` and `strings.Split(dep, ",")` in `LoadSteps`. Therefore a dependency ID containing a comma cannot round-trip through the existing storage representation. This is not merely a wire-format preference: V4's ordered string array would be silently corrupted if import continued to join it into the legacy column.

**Recommended storage migration before V4 Apply:**

1. Add `depends_on_format TEXT NOT NULL DEFAULT 'legacy_csv'` to `steps`. Existing rows retain the default and are interpreted exactly as they are today; do not attempt to infer whether a legacy comma was data or a separator.
2. New writes serialize the ordered `[]string` as JSON and set `depends_on_format='json_array'`. Empty dependencies use the JSON representation of an empty array for new rows, so nil/empty semantics must be deliberately normalized and tested.
3. Reads switch on the discriminator: `legacy_csv` uses the existing comma split; `json_array` strictly decodes a JSON string array; unknown formats fail with a contextual integrity error rather than guessing.
4. V4 wire `depends_on` remains an ordered array. V4 import writes the structured representation without joining.
5. V2/V3 compatibility export must render the historical comma-delimited string for legacy rows and join structured rows only when every dependency ID is representable without a comma. If a structured dependency contains a comma, V2/V3 export must return an explicit lossy-representation error instead of emitting an archive that cannot round-trip. V4 remains lossless.
6. Migration tests must prove old rows keep their exact current interpretation, new comma-containing IDs round-trip, order is preserved, empty lists behave consistently, unknown discriminators fail closed, and V2/V3 export refuses lossy structured dependencies.

This adds one small discriminator rather than a magic prefix in the data column. A prefix could collide with an existing legacy value because no prefix namespace was reserved. No migration should rewrite existing dependency values or guess their original boundaries.


1. The current fixture uses a closed envelope: exactly two top-level members, `type` plus the matching nested object (`header`, `job`, `step`, `event`, `blob`, or `ref`). Unknown envelope or record members fail closed.
2. Optional members are omission-only in this fixture. A producer must not emit explicit `null` unless the contract is deliberately changed to define null semantics.
3. `spent` is the only non-integer numeric member in the current matrix. Current persistence is SQLite REAL / Go float64; the V4 semantic value should be finite IEEE-754 binary64 and the JSON decimal must round-trip to the same value. Do not silently round or change it to an integer duration.
4. The wire matrix now proposes `depends_on` as an ordered array of non-empty step IDs. This is intentional: the runtime model is `[]string`, while the current SQLite representation is lossy comma-delimited text. The storage compatibility decision below must be implemented before V4 import can safely persist arbitrary dependency IDs.
5. The matrix does not yet define semantic enums for job/step status or event kind, maximum string lengths, path byte limits, or a common identity grammar. The current fixture only checks `execution_mode` against `live|archive`; that check should be reconciled with the rule that imported jobs are always applied as archive history.
6. Integer members must remain signed int64 on decode. Length/size members additionally require non-negative validation before conversion or allocation. The current in-memory fixture has a few weaker checks than this production requirement, so its acceptance behavior must not be copied verbatim.

### Decisions still required before freezing

- Compare every candidate member against the actual persisted Job, Step, Event, Blob, and Ref models and SQL columns; explicitly mark fields as provenance-only, remapped, derived, or omitted on import.
- Align the test-only fixture with the runtime Step model: `depends_on` is an ordered list on V4 wire, with explicit legacy/new storage decoding.
- Decide the representation and precision of `spent`; do not silently round a fractional value.
- Define omitted-vs-null behavior, enum policy, and whether optional empty strings are permitted.
- Define path normalization and byte limits separately from opaque ID limits.
- Define event payload semantics: whether `payload_size_bytes` describes the exact raw stored event payload and whether a missing/retained event reference remains valid historical provenance.
- Keep the fixture-derived matrix provisional until the model/SQL comparison and V3 compatibility review are complete.

## Verification status refresh (2026-12-08)

This section supersedes the stale in-progress status statements above.

- PR #9 head `2f7698164a06b6aa42f3e99b6ce314e74cf85985`: CI run [47944593386](https://github.com/thkx/loom/actions/runs/47944593386) passed all 7 jobs, including Go checks and six platform cross-builds. Artifact baseline run [47944593364](https://github.com/thkx/loom/actions/runs/47944593364) also passed. This benchmark run is the latest successful run on the current design branch head.
- PR #14 head `4aba82cfd6dbec8a3102dbaa8b84c6401d558e0f`: CI run [47944727665](https://github.com/thkx/loom/actions/runs/47944727665) passed all 7 jobs. Full-import performance run [47944721244](https://github.com/thkx/loom/actions/runs/47944721244) passed its Linux amd64 million-record benchmark job.
- The repeat import performance evidence and its interpretation are recorded on PR #14 in `docs/MEMORY_IMPORT.md`. Runner CPU models differ; wall-clock timings are not a controlled cross-run comparison.
- These checks validate the current test/code branches only. PR #9 remains a design/test-only branch; the candidate field matrix above does not freeze V4. PR #14 remains open and unmerged. No PR was merged by this update.


## Cross-check against the persisted V2/V3 models (2026-12-08)

The field matrix above now has a direct comparison against the live Memory Export structs and SQLite schema on PR #14's `feature/memory-import-apply` branch:

- **Job:** persisted/exported fields are `id`, `task`, `status`, `execution_mode`, `workspace_id`, `workspace_path`, `spent` (SQLite REAL / Go float64), `error`, `result`, `created_at`, and nullable `ended_at`. The earlier candidate's `created_at_ms` / `ended_at_ms` labels were incorrect: the current Store writes these values as Unix seconds. The revised V4 names `created_at_unix_s` / `ended_at_unix_s` make the existing unit explicit and avoid silently multiplying historical values by 1,000. Import always writes `execution_mode='archive'`; the source value is provenance, not authority.
- **Step:** persisted/exported fields are `job_id`, `step_id`, nullable `agent`, `input`, `status`, nullable `output`, `error`, `depends_on`, and `updated_at`. SQLite currently stores `depends_on` as comma-separated text, while the DAG API exposes `[]string`. The preferred V4 wire representation is an ordered JSON string array. To store new lists losslessly without ambiguous sentinel prefixes, add a small explicit encoding-version column for `steps.depends_on`; default legacy rows to the existing comma-split interpretation and write new rows with the structured encoding. V2/V3 export/import must retain their current string semantics. Already persisted legacy values containing commas cannot be reconstructed unambiguously; export only the list that the current reader interprets.
- **Session event:** the persisted row is `eventlog.Row`: ID, session ID, integer sequence, kind, `time.Time`, and payload as `json.RawMessage`; SQLite stores timestamp as Unix milliseconds and payload as text. V3 JSONL converts time to RFC3339 and serializes payload as a JSON string. V4's proposed `time_ms` avoids that timestamp round-trip; its raw payload frame should contain the exact stored payload bytes (the UTF-8 bytes of the stored JSON text), not a re-marshaled JSON value. The proposed `payload_size_bytes` must count those exact bytes.
- **Blob/ref:** no production Artifact Blob/Ref table or model exists on the reviewed branch. Their candidate fields remain proposals and cannot be cross-validated against persisted columns yet.

This comparison supports a concrete direction: use an ordered JSON string array for V4 `depends_on`, backed by an explicit storage encoding-version column for new rows. Keep legacy unversioned comma-delimited rows readable as-is; their original dependency boundaries are unrecoverable if a value contained commas. Event payload bytes remain exact stored bytes, with UTF-8/JSON validity policy stated separately rather than silently re-encoding.

The comparison is based on the current `memoryExportJob`, `memoryExportStep`, `memoryExportEvent`, `session_events` table, `jobs` / `steps` schema, `eventlog.Row`, and DAG `StepRow` definitions. It does not imply that the proposed Blob/Ref records already exist in production.


## Step dependency encoding: compatibility finding and proposed direction (2026-12-08)

A direct code review confirms the delimiter ambiguity is real, not hypothetical:

- `dag.New` rejects duplicate IDs, missing dependencies, and cycles, but does not reject commas in step IDs or dependency IDs.
- `Store.SaveStep` serializes `[]string` with `strings.Join(dependsOn, ",")`.
- `Store.LoadSteps` deserializes with `strings.Split(dep, ",")`.
- The SQLite schema stores only that comma-delimited text. There is no escaping or version marker.

Therefore `["compile,linux", "test"]` and `["compile", "linux", "test"]` collapse to the same stored text. Once written by the current Store, the original list cannot be recovered. This is a pre-existing persistence limitation, not a V4 parser problem.

### Proposed compatibility direction (not yet implemented)

1. **V4 wire:** represent `depends_on` as an ordered JSON string array. An array preserves the DAG model and removes delimiter ambiguity for new V4 archives.
2. **SQLite storage:** add an explicit `depends_on_format` discriminator. Existing rows default to legacy comma-delimited decoding; new rows use structured JSON-array decoding. Do not use a magic prefix, because legacy values were never reserved against collisions.
3. **V2/V3 compatibility:** keep the V2/V3 wire field as its existing comma-delimited string. Legacy rows export their stored string unchanged. Structured rows are joined only if every dependency ID contains no comma; otherwise V2/V3 export returns an explicit lossy-representation error. The V2/V3 importer continues to preserve the legacy string exactly as before.
4. **V4 translation:** V4 export decodes either storage format into an ordered array; V4 import writes the structured JSON-array representation. For legacy rows, V4 can preserve only the list currently produced by the legacy comma split. If a legacy ID originally contained a comma, its original boundary is already irrecoverable and must not be guessed.
5. **Tests before adoption:** cover empty dependencies, one and multiple dependencies, commas and reserved-prefix-looking values in IDs, legacy rows, new encoded rows, V3 export/import round trips, V4 array round trips, and mixed legacy/new rows in one job.

The prefix and exact encoding remain undecided; it must be collision-proof for arbitrary legacy strings or use a separate schema/version discriminator. A future schema migration may be cleaner than embedding a marker in the text column. The key decision is the boundary: V4 should carry structured dependency values, while V2/V3 behavior remains byte/semantic compatible.

## Verification status refresh (2026-12-08, latest design and CLI heads)

- PR #9 head `e959a65474949b396e2fbea26b24c6d86fc60797`: CI [47945910990](https://github.com/thkx/loom/actions/runs/47945910990) passed all 7 jobs; Artifact Benchmark [47945911027](https://github.com/thkx/loom/actions/runs/47945911027) passed.
- PR #27 head `5407028fda4d4edad634d167fe362ac2eef9ac2b`: refreshed CLI CI [47946134127](https://github.com/thkx/loom/actions/runs/47946134127) passed all 7 jobs. Its branch is 1 commit ahead and 0 behind PR #14 head `4aba82cf`.
- PR #14 head `4aba82cf`: CI [47944727665](https://github.com/thkx/loom/actions/runs/47944727665) and Memory Import Performance [47944721244](https://github.com/thkx/loom/actions/runs/47944721244) passed.
- All three PRs remain open and unmerged; PR #27 remains Draft. These are hosted CI/benchmark results, not native macOS runtime acceptance.

## Identity, ownership, and resource-accounting decision pass (2026-12-08)

This section narrows the remaining V4 decisions against the actual V2/V3 import validator and the shared session-owner helper. It is a compatibility-oriented proposal, not a frozen production contract.

### 1. Identity values are opaque protocol data

Use the following common rules for V4 identity strings:

- Decode metadata as strict UTF-8 before interpreting any identity.
- Reject an empty or all-Unicode-whitespace identity, but do not trim, case-fold, lowercase, Unicode-normalize, path-clean, or otherwise rewrite a non-empty value.
- Reject NUL in all identity values. SQLite text operations and prefix/length checks do not provide a safe identity model for embedded NUL.
- Keep the existing job-ID delimiter restriction: a job ID must not contain colon because the first colon separates a DAG child session's owning job from its step suffix. Also reject NUL.
- Step IDs may contain colon; JobIDFromSessionID splits only the first colon and treats the rest as an opaque step suffix.
- Do not require runtime-generated job IDs to match the current 12-character lowercase-hex generator. Historical V2/V3 imports accept a broader non-empty job-ID domain subject to the delimiter/NUL restrictions and byte budget.
- Apply the same opaque-value treatment to event IDs, session IDs, and ref IDs. The session ID is interpreted only for ownership extraction; its suffix is not normalized.
- Blob identity is the exception: it is exactly 64 lowercase hexadecimal characters representing SHA-256. Do not case-fold or normalize it.

The NUL rule is intentionally stricter for V4 than the current V2/V3 validator's explicit checks on some non-job identity fields. V2/V3 behavior remains unchanged. A V4 exporter encountering legacy rows that cannot be represented safely must fail with a record-specific diagnostic rather than silently rewriting an ID.

### 2. Uniqueness is scoped by the persisted model

| Identity | Required uniqueness / key scope | Ownership rule |
|---|---|---|
| Header workspace | Exactly one source workspace per archive | Every Job's source workspace must equal this value |
| Job ID | Unique across the archive | Job belongs to the header source workspace |
| Step ID | Unique within its Job; key is (job_id, step_id) | Step's Job must exist in this archive |
| Event ID | Unique across the archive | Its session must resolve to a Job in the archive |
| Event sequence | Unique by (session_id, seq) | Sequence is non-negative |
| Blob | Unique by (source_workspace_id, sha256) | Digest and byte length must match the payload |
| Ref ID | Unique within the source workspace/archive | Every Ref resolves to one Blob in the same archive |

Do not impose global uniqueness on step IDs: the persisted SQLite key is composite (job, id). Do not deduplicate Blobs globally across workspaces: the lifecycle design deliberately scopes Blob identity and garbage collection by workspace.

### 3. Ref provenance closure

- A non-empty job_id must resolve to a Job in this archive.
- A non-empty step_id requires job_id and must resolve under that same Job. A step without a job is invalid.
- If event_id is supplied and that Event is present in the archive, then when job_id is also supplied its owning Job (derived from the Event's session_id using first-colon semantics) must equal the Ref's Job.
- An event_id absent from the archive remains opaque historical provenance. It may refer to an event removed by retention; import must not recreate it or require a live Event row.
- Every Ref must resolve to exactly one preceding Blob with the same digest. Duplicate Ref IDs fail. Every Blob must be referenced by at least one Ref; reject unreferenced payloads rather than silently importing storage with no provenance.
- Ref source_path is not an identity. Validate it separately as a normalized, non-empty, workspace-relative POSIX path that cannot escape the workspace. Do not apply path normalization to IDs. file_name is display metadata and must not be used as a filesystem path.

The archive is single-source-workspace. Import maps that source workspace to the explicitly selected destination workspace. Job and Step IDs are retained, not silently rewritten; collisions with existing destination history must reject the import atomically. This keeps session-ID ownership stable and makes any future ID-remapping feature an explicit, separately versioned decision.

### 4. Resource accounting must match across both passes

Preflight and apply replay must use the same validation/accounting implementation. Preflight validates and hashes the immutable private spool before opening the destination write transaction; apply rechecks framing, metadata, closure, and all counters while replaying that same spool. A mismatch or cancellation rolls back the whole apply transaction.

Maintain independent checked counters for:

1. Total archive bytes, including magic, all frame prefixes, metadata, payloads, trailer, and digest.
2. Per-frame metadata bytes and aggregate metadata bytes.
3. Per-Event payload bytes and aggregate Event payload bytes.
4. Per-Blob payload bytes and aggregate unique-Blob payload bytes.
5. Optional combined Event-plus-Blob payload bytes, in addition to—not instead of—the two independent aggregates.
6. Total record count and per-record-type counts.
7. Per-identity-field bytes, aggregate retained identity bytes, and identity/map cardinality.
8. Per-import spool reservation, aggregate reserved spool bytes, and active import count.
9. Destination SQLite growth and WAL/checkpoint headroom.
10. Per-Store concurrent import admission.

All additions must be overflow-checked before mutation. Check frame lengths before allocation, and check both configured bounds and platform int bounds before any length-to-int conversion. The preflight path streams Event/Blob payloads into hashers and the spool; it must not allocate a payload-sized buffer. Apply must enforce each per-Blob limit before the SQLite driver binds the complete []byte, because the current modernc SQLite path copies the entire payload into a native buffer. Do not describe the importer as constant-memory merely because archive reads are streamed.

The current V2/V3 ceilings (512 MiB archive, 8 MiB JSONL line, 1,000,000 records, 1 KiB per retained identity field, 64 MiB aggregate identity bytes, JSON depth 1,000) are verified compatibility baselines only. V4 must not inherit the JSONL line ceiling as a binary payload limit. The identity ceilings may be retained as conservative starting candidates, but V4's complete numeric budget—including metadata, Event/Blob payloads, spool reservation, WAL headroom, and concurrency—must be selected from representative end-to-end fixtures and supported deployment profiles. Synthetic microbenchmarks alone are insufficient.

### 5. Workspace remapping and database admission

- Validate that the header source workspace is non-empty and that every Job names exactly that source workspace.
- Resolve the destination workspace explicitly before opening the write transaction; do not accept an implicit default destination.
- Preserve Job/Step/Event/Ref IDs as archive identities. Before replay, preflight destination collision checks must cover all persisted primary/unique keys that the import will write. A collision rejects the import; no overwrite or replace semantics.
- Map every imported Job to the selected destination workspace. Ref and Blob rows, once implemented, must use the same destination workspace key; never retain the source workspace ID as a destination ownership key.
- Reserve spool capacity and an import slot before consuming an unbounded stream. Release reservations on every success, error, and cancellation path.
- Serialize conflicting imports at the Store admission boundary, while retaining SQLite transaction constraints as the final integrity boundary. Do not rely only on a process-global mutex if multiple Store handles/processes can target the same database.

### 6. Exit checks added by this pass

Before V4 production code begins, tests must demonstrate:

- Empty/all-whitespace, NUL, colon-in-job, colon-in-step, Unicode, and boundary-length identity behavior.
- Duplicate Job, (job, step), Event ID, (session, seq), Blob digest, and Ref ID rejection at the correct scope.
- Event-present ownership match/mismatch and Event-pruned opaque provenance.
- Ref-to-Blob closure, unreferenced Blob rejection, cross-workspace isolation, and destination Job-ID collision rollback.
- Independent Event/Blob aggregate limits, checked-add overflow, platform-int conversion rejection, and limits checked before allocation or SQLite binding.
- Concurrent import admission and spool reservation release on cancellation/failure.
- V2/V3 import/export compatibility unchanged, including existing identity and session-owner semantics.

This pass reduces ambiguity in the identity and closure model. It does not select numeric V4 payload/WAL limits and does not authorize a production V4 parser, writer, schema, or API yet.

## Persisted event-sequence invariant cross-check (2026-12-08)

A further comparison with the current SQLite Store exposes a mismatch between the documented append-only event invariant and the database constraint:

- `session_events.id` is the primary key.
- `idx_session_events_session` is a non-unique index on `(session_id, seq)`.
- `AppendEvent` writes the raw row and redacted projection in one transaction, but the table has no `UNIQUE(session_id, seq)` constraint.
- The `AppendEvent` comment says a duplicate `(session_id, seq)` should fail, but a different event ID with the same session and sequence is currently accepted by SQLite.
- V2/V3 import validation independently rejects duplicate `(session_id, seq)` pairs in an archive, so imported archives are stricter than ordinary runtime writes.

This is a real persisted-model gap, not just a V4 wire concern. A duplicate sequence can make `LoadEvents` ordering ambiguous and can invalidate replay/resume assumptions even though both event IDs are unique.

### Recommended correction before V4 depends on this invariant

1. Add a Store-level integrity audit for existing duplicate `(session_id, seq)` groups before creating a unique index. The audit must report the affected session and sequence without deleting or rewriting historical rows.
2. Add a unique index on `(session_id, seq)` only after the audit is clean. Do not silently pick a winner or renumber events during Open/migration.
3. Add a test proving that two distinct event IDs with the same session and sequence cannot both be appended, while equal sequence values in different sessions remain valid.
4. Keep the V2/V3 import duplicate-sequence validation; add a regression test that the database constraint is the final integrity boundary, not a substitute for archive preflight.
5. For databases that already contain duplicates, fail with an actionable integrity error or provide an explicit repair workflow. Do not make ordinary startup mutate historical event order.

The exact rollout choice (fail-open versus fail-closed for legacy databases with duplicates) should be decided as a compatibility/migration policy before changing Store.Open. The safe default is to preserve the data and surface the conflict, not auto-repair it.

V4's uniqueness rule should remain `(session_id, seq)` and should be enforced at both archive preflight and the destination database boundary. This finding should be addressed in the shared Memory Import/Store line before a production V4 importer is built on top of it.

### Implementation follow-up (2026-12-08)

The event-sequence gap identified above has now been addressed on the shared Store/Memory Import branch in PR #14:

- `ensureSessionEventSequenceConstraint` audits legacy rows for duplicate `(session_id, seq)` groups before installing a unique SQLite index.
- Existing duplicate groups are preserved and reported as an actionable startup integrity error. Startup does not delete, rewrite, or renumber historical events.
- The legacy non-unique index is removed after the unique index is installed.
- Tests cover rejection of a second event with a distinct ID but duplicate session sequence, acceptance of the same sequence in a different session, and preservation of duplicate legacy rows when Store.Open refuses to proceed.
- Implementation head `2288b246618f077e94b41266a4dbcb90ea76be25`; CI [47950168114](https://github.com/thkx/loom/actions/runs/47950168114) passed all seven jobs, including race tests and six cross-build targets.
- The million-record Memory Import performance workflow [47950157972](https://github.com/thkx/loom/actions/runs/47950157972) is still pending at the time of this note.

This closes the identified runtime/database enforcement gap on the PR #14 branch, subject to the pending performance workflow and final review. It does not freeze all V4 uniqueness semantics or imply Blob/Ref production storage exists.

## Persisted time-unit and numeric-precision correction (2026-12-08)

A source-code cross-check found and corrects an earlier field-matrix error. The previous statement that Job and Step timestamps are stored as integer milliseconds was wrong.

- Job `created_at` is written by `JobStart` using `time.Now().Unix()`; `ended_at` is written by `JobEnd` using `time.Now().Unix()`. These are Unix seconds.
- Step `updated_at` is written by `SaveStep` using `time.Now().Unix()`. This is Unix seconds.
- Session event `ts` is written by `appendEventTxExec` using `Time.UnixMilli()` and read back using `time.UnixMilli()`. This is Unix milliseconds.
- V3 export copies Job/Step integer values directly into JSON fields `created_at`, `ended_at`, and `updated_at`; it does not convert them to milliseconds. Event export converts the stored millisecond value to `time.Time` and encodes it as RFC3339.

The candidate V4 Job/Step field names are therefore corrected to `created_at_unix_s`, `ended_at_unix_s`, and `updated_at_unix_s`. Event `time_ms` remains milliseconds. Header `exported_at_ms` and Ref `captured_at_ms` are proposed V4 wire units, not claims about existing Job/Step storage. Any exporter must preserve the source units; multiplying Job/Step values by 1,000 would corrupt historical timestamps.

### `spent` precision

The current Job model stores `spent` in SQLite `REAL` and Go `float64`; it is not an integer duration. V4 should retain a finite IEEE-754 binary64 semantic value unless a separately versioned migration deliberately changes the model. Producers should emit a JSON decimal that round-trips to the same binary64 value; readers must reject non-finite or out-of-range values rather than silently clamp or round them. Do not replace this field with integer milliseconds without first changing and migrating the persisted model.

### Event payload representation

`eventlog.Row.Payload` is `json.RawMessage`; the Logger creates it with `json.Marshal`, and the SQLite append path binds those exact bytes. V3 export scans the stored payload into a Go string and JSON-encodes that string, so V3's wire value is a JSON string containing the original payload bytes, not a nested JSON object. V4's raw payload frame should preserve the exact bytes returned from the stored row and must not re-marshal them. The V4 contract still needs to state whether malformed/non-UTF-8 raw payloads are rejected; the storage append path itself does not establish a universal JSON-validity guarantee for every possible direct caller.

These corrections are design-review findings grounded in the current Store write paths and V3 exporter. They supersede the earlier incorrect Job/Step millisecond statement and the earlier matrix labels; no V2/V3 wire behavior changes.

## 2026-12-08 review consolidation

The timestamp, `spent`, and `depends_on` findings above supersede earlier provisional statements in this document. The contract direction is now:

- Job/Step timestamps remain signed Unix seconds; Session Event timestamps remain signed Unix milliseconds. Header and Ref timestamps are proposed Unix milliseconds.
- `spent` remains a finite IEEE-754 binary64 semantic value, encoded as a JSON number that round-trips exactly to the same float64.
- V4 `depends_on` is an ordered JSON string array. New SQLite rows need an explicit encoding-version discriminator (rather than a magic string prefix); legacy rows retain their current comma-split interpretation. V2/V3 wire semantics do not change.
- The V4 production codec/importer remains blocked on the remaining open contract items and end-to-end resource measurements. These are design decisions, not authorization to implement a partial writer or importer.


The existing Store implementation confirms the migration shape: `SaveStep` currently uses `strings.Join(dependsOn, ",")`; `LoadSteps` uses `strings.Split(dep, ",")`. A schema discriminator is the minimal collision-free way to distinguish new structured rows from old rows. A magic prefix is not safe because legacy dependency values were not reserved against such a prefix. This does not recover commas already lost by legacy persistence; it only makes new writes lossless.


## Runtime DAG identity cross-check (2026-12-08)

A source review found that the archive validator's identity contract was stricter than the live DAG constructor:

- V2/V3 import validation rejects empty/all-whitespace Step IDs, NUL in Step IDs, and Job IDs containing colon or NUL.
- `dag.New` previously rejected duplicate Step IDs and invalid dependencies, but accepted empty/whitespace IDs, NUL, and colon in Job IDs.
- DAG child sessions are constructed as `jobID + ":" + stepID`; `eventlog.JobIDFromSessionID` splits only the first colon. An empty Step ID could therefore create a malformed `jobID:` session, while a colon in Job ID makes ownership ambiguous.
- Colon remains valid in Step IDs because it is part of the opaque suffix after the first separator.

### Correction on the shared Memory Import/DAG branch

Commit `fe599cfda44b9fb45ce281261b0fe577e62e67c2` now validates IDs in `dag.New` before execution:

- Job ID must be non-empty/non-whitespace and contain neither colon nor NUL.
- Step ID must be non-empty/non-whitespace and contain no NUL.
- Step IDs containing colon remain accepted.
- Tests cover empty/whitespace values, Job-ID colon/NUL, Step-ID NUL, and colon-containing Step IDs.
- Standard CI [47965570072](https://github.com/thkx/loom/actions/runs/47965570072) passed all 7 jobs, including race tests and six platform cross-builds.

This is a runtime admission check, not a migration or rewrite. Existing persisted rows are not modified; if historical rows contain invalid IDs, resume/export must surface them rather than silently normalize them. PR #14 contains the implementation; PR #9 remains design-only. The V4 identity rule remains compatibility-oriented and does not require Job IDs to match the current random 12-hex generator.
