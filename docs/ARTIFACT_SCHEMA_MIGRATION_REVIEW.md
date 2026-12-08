# Artifact schema migration and concurrency decisions

> Status: design review only. This note narrows the proposed schema constraints against the current SQLite schema on `feature/memory-import-apply`. It does not create or migrate Artifact tables.

## 1. Existing parent keys are sufficient

The current schema has:

- `jobs.id` as a primary key; `workspace_id` is a required column.
- `steps(job, id)` as a composite primary key.
- No declared foreign key from `steps.job` to `jobs.id`.
- `session_events.id` as a primary key; event-to-job ownership is inferred from exact session ID or the `job_id + ":"` prefix convention.

A future `artifact_refs` table can enforce job and step provenance without adding columns to the existing tables:

- Create a unique index on `jobs(workspace_id, id)`. It is logically redundant because `jobs.id` is already unique, but SQLite requires a matching unique parent key for the composite reference.
- Use a composite foreign key `artifact_refs(workspace_id, job_id) -> jobs(workspace_id, id)`.
- Use `artifact_refs(job_id, step_id) -> steps(job, id)`; the existing steps primary key already supplies the parent uniqueness.
- Add a CHECK requiring `step_id` to be NULL whenever `job_id` is NULL. A non-NULL step then necessarily has a non-NULL job and must resolve to that job's step.
- Use RESTRICT semantics for job/step deletion while artifact refs exist.

This avoids adding `workspace_id` to `steps` solely for Artifact support. The two foreign keys jointly prove that the job belongs to the stated workspace and that the step belongs to that job.

## 2. Event provenance is intentionally different

Do not add a foreign key from `artifact_refs.event_id` to `session_events.id`.

Event retention permanently deletes old session events. Artifact provenance is intentionally allowed to outlive that retention. During capture, if the event row still exists, validate its session/job ownership using the same exact-or-prefix rule used by export and retention. If it has already been pruned, preserve the supplied event ID as historical provenance; do not recreate the event.

This means an absent event ID is an opaque historical claim, not a currently verifiable relational link. The API and documentation should say so explicitly. Existing references remain valid after retention.

## 3. Migration sequence

1. The Memory Import and PR #9 branches both now carry the `foreign_keys(ON)` DSN option and multi-connection enforcement test. Preserve this connection-level setting when the branches are integrated; neither branch is merged into `main` yet.
2. Create the unique `jobs(workspace_id, id)` index. Since `jobs.id` is already a primary key, duplicate pairs cannot exist; still fail startup if index creation reports an unexpected error.
3. Create the new Artifact tables with the composite foreign keys and CHECK constraints. No rewrite of existing jobs or steps is required for these references.
4. Before enabling any future foreign key from an existing table, run an explicit orphan audit and fail migration with actionable diagnostics rather than deleting or rewriting historical rows.
5. Verify `PRAGMA foreign_keys=1` on multiple simultaneously held pooled connections. The existing PR #9 `TestOpenEnablesForeignKeyEnforcement` does this by opening four connections and attempting an invalid insert.
6. Run `PRAGMA foreign_key_check` after migration and in migration-focused tests.

The current production pool is configured for one connection, but the DSN must still enable foreign keys on every connection. Pool size is an implementation setting, not a substitute for connection-level enforcement.

## 4. Capture and garbage-collection serialization

SQLite permits only one writer at a time. Capture and last-reference GC must each perform all decisions and mutations inside a single write transaction.

Capture:

1. Validate workspace/job/step and any still-present event ownership.
2. Insert the blob with `ON CONFLICT DO NOTHING` (never `INSERT OR REPLACE`).
3. Read back and verify the existing/new blob's size and digest.
4. Insert the ref.
5. Commit.

GC:

1. Delete the requested ref using both workspace ID and ref ID.
2. Delete the matching workspace-scoped blob only if no refs remain for that same workspace/hash.
3. Commit.

A deferred transaction may encounter `SQLITE_BUSY` or `SQLITE_BUSY_SNAPSHOT` when upgrading a stale read transaction to a writer. That is a safe failure, not permission to continue using stale state. Roll back and, if desired, retry the entire idempotent operation from the beginning with a bounded retry policy. Never retry only the final DELETE or INSERT outside the original transaction.

The unique blob key should be workspace-scoped if the design requires isolation between workspaces. A global content hash key would make cross-workspace deduplication and deletion semantics more complex and is not justified by the current design.

## 5. Export snapshot rule

The current V3 exporter opens one read-only transaction and performs its jobs, steps, and event queries through that transaction. V4 must use that same transaction object for artifact refs and blob bytes.

Do not query blob bytes through `s.DB` while the rest of the export uses `tx`: a separate pooled connection can observe a different committed state. With all related data in one SQLite database and one read transaction, a concurrent capture or GC is observed consistently as either before or after the export snapshot.

The exporter must keep the read transaction open until all blob bytes have been consumed and written into the archive stream. Do not first collect all blob payloads into memory.

## 6. Required race tests

- Capture vs GC of the same blob: success outcomes are complete capture or complete deletion; no dangling refs and no deletion of a blob with a committed ref.
- Two captures of identical content in one workspace: one blob row, two refs.
- Identical content in two workspaces: two workspace-scoped blob rows under the current isolation model.
- Export snapshot vs GC: exported refs always resolve to blob bytes in the same snapshot.
- Export snapshot vs capture: export reflects one coherent snapshot, not a mix of transaction states.
- Event pruning vs capture: if retention wins first, capture follows the documented pruned-event provenance rule; if capture wins first, the new ref survives later retention.
- Trigger/constraint error after blob insertion but before ref insertion: transaction rollback leaves neither partial blob nor partial ref.
- Four simultaneously held pooled connections all report foreign keys enabled; invalid parent inserts fail.

No race outcome should rely on sleeps or scheduler timing. Use explicit transaction barriers/test hooks where possible, and assert final database invariants.

## 7. Current test-only concurrency probes in PR #9

The following tests now exercise the SQLite behaviors above using explicitly named probe tables, not production Artifact tables or Store APIs:

- `TestArtifactConcurrentCapturesShareOneBlob`: two Store handles concurrently publish identical workspace-scoped bytes; one blob and two refs remain.
- `TestArtifactWorkspaceScopedBlobsAndConcurrentGC`: identical digests remain separate per workspace; concurrent last-ref GC attempts are idempotent and cannot collect another workspace's blob.
- `TestArtifactCaptureRacingLastReferenceGC`: a stale GC snapshot cannot delete a blob after a concurrent capture commits a new ref; the whole GC operation retries from a fresh snapshot.
- `TestArtifactCaptureRefFailureRollsBackBlob`: a ref-publication failure after blob insertion rolls the transaction back completely.
- `TestArtifactEventRetentionRacingCapture`: both serialized writer orderings preserve the documented pruned-event provenance rule.
- `TestArtifactExportSnapshotSurvivesConcurrentGC` and `TestArtifactExportSnapshotExcludesConcurrentCapture`: export snapshots remain coherent across concurrent GC and Capture commits.
- `TestArtifactWALSnapshotAllowsConcurrentWriter` and `TestArtifactWALSlowExportSinkAllowsConcurrentWriters`: a reader snapshot remains stable while writers commit; a slow destination can delay checkpoint progress, which recovers after the reader closes.

These are regression probes for SQLite semantics and proposed lifecycle invariants. They do not prove a future Artifact implementation uses the same transaction boundaries, and they do not satisfy the V4 parser/import/export implementation gates by themselves.


## 8. Step dependency storage compatibility

The live DAG API represents dependencies as an ordered `[]string`, but the current SQLite `steps.depends_on` column is a comma-joined string:

- `SaveStep` writes `strings.Join(dependsOn, ",")`.
- `LoadSteps` reads with `strings.Split(value, ",")`.
- Therefore a dependency ID containing a comma cannot round-trip. For legacy rows, the original element boundaries are already lost and cannot be reconstructed reliably.

Do not change the meaning of existing values by guessing whether a string is CSV or JSON. The compatibility migration must add an explicit discriminator:

```sql
ALTER TABLE steps
  ADD COLUMN depends_on_format TEXT NOT NULL DEFAULT 'legacy_csv';
```

Migration and runtime rules:

1. Existing rows receive `legacy_csv` by SQLite's constant default. Do not rewrite their `depends_on` text or infer boundaries.
2. Every new `SaveStep` writes `depends_on_format='json_array'` and stores `json.Marshal(dependsOn)`. Empty dependencies are stored as `[]`, not NULL or an ambiguous empty string.
3. `LoadSteps` decodes only `json_array` as a JSON string array and only `legacy_csv` with the historical comma-split rule. An unknown format is an error; never silently treat it as either encoding.
4. JSON decoding must reject non-array values, non-string members, and trailing non-whitespace data. The JSON array order is authoritative.
5. V4 export always emits `depends_on` as an ordered JSON array. For `json_array` rows, decode exactly. For `legacy_csv` rows, preserve the historical split result; no exporter can recover commas that were already ambiguous in old storage.
6. V2/V3 compatibility export preserves `legacy_csv` values using the historical interpretation. A `json_array` row can be converted back to comma-joined form only if no dependency ID contains a comma; otherwise return an explicit lossy-export error instead of silently corrupting the graph.
7. Import into the live store writes `json_array` format. The import validator already treats dependencies as a list, so no archive schema needs to encode this SQLite implementation detail.

This is an additive, idempotent schema migration. Startup should inspect `PRAGMA table_info(steps)` (matching the existing `ensureStepInputColumn` pattern), add the column only when absent, and leave all historical values untouched. Tests must cover: migration of a pre-existing comma-delimited row; ordered JSON values including a comma-containing ID; empty arrays; unknown format; malformed JSON; V2/V3 lossy-export rejection; and repeated Open calls.

The discriminator is necessary because a magic string prefix would collide with previously valid legacy dependency text, while attempting to parse all existing values as JSON would change the interpretation of historical rows. This migration is independent of Artifact Blob/Ref tables and should land with the live SQLite Store compatibility work before V4 export is implemented.
