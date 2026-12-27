# P7-B Exit Review — 2026-12-24

## Decision

**P7-B — Deterministic derived-memory lifecycle core: CLOSED.**

This closure is limited to the deterministic lifecycle and SQLite persistence boundary described below. It does not claim that Loom has a complete automatic memory admission, consolidation, retrieval, or export/import workflow.

Code branch: `integration/runtime-artifact-v1-stack`  
Exact code head: `bd6ee42ff7c92db1ae3ecc57a25ae823e5e49f65`  
Documentation branch: `docs/loom-master-plan`

## Exact-head verification

The exact-head workflow set for `bd6ee42` completed:

- PR Standard run `51516703199`: SUCCESS — Go checks (including race tests), Chromium browser E2E, six cross-builds, and PR #54/#106 merge-tree audit.
- Push Standard run `51516697649`: SUCCESS — Go checks, Chromium browser E2E, and six cross-builds. Merge-tree audit skipped by design on push.
- PR Host Runtime run `51516703180`: SUCCESS — real Linux Bubblewrap and macOS Seatbelt.
- Push Host Runtime run `51516697642`: Linux Bubblewrap SUCCESS; macOS Seatbelt skipped by workflow design.

Earlier exact-head failures were corrected before this head:
- `fa40c1a` failed the formatting gate due to one extra blank line in a Go test file. No behavioral test failure was reported on that head.
- `ecc3e53` corrected the formatting defect.
- The final review then added a fail-closed invariant: every `SupersedesIDs` reference in the planner's snapshot must resolve to a record in that snapshot. Missing parents could otherwise under-compute erasure descendants. Regression coverage exercises both `unavailable` and `erase` modes.
- `5b014a9` added the dangling-parent regression test; `bd6ee42` implemented the guard.

## Accepted scope and evidence

1. Typed, validated derived-memory records with workspace-bound SessionEvent/Artifact provenance, explicit lifecycle status, immutable input semantics, revision and supersession metadata.
2. Exact duplicate consolidation only: byte-identical content, same workspace and kind, deterministic source union, conflict rejection for inconsistent source timestamps, and append-only parent links. No semantic similarity merge.
3. SQLite persistence with workspace-scoped identity, append-only update trigger, active-source existence/ownership checks, persisted payload/index consistency validation, and load/reopen validation.
4. Lineage writes require existing current heads, consistent revision progression, and creation timestamps no earlier than every parent update. Multi-parent merge and rejected competing branches are covered.
5. Deterministic budget accounting measures serialized bytes and record counts, identifies protected records, and reports pressure without implicit eviction or fabricated token estimates.
6. Source invalidation distinguishes unavailable provenance from explicit erasure. Erasure includes all supersession descendants; the planner rejects duplicate IDs, invalid input, cross-workspace lineage, cycles, and dangling parent references.
7. SQLite integration applies invalidation inside the source owner's immediate transaction:
   - SessionEvent retention creates provenance-incomplete successors before deleting eligible raw events; projection/FTS cleanup remains in the same transaction.
   - Artifact Ref deletion erases dependent derived lineage before deleting the source ref/blob.
   - Workspace Artifact deletion erases all dependent artifact lineage atomically.
   - Workspace purge removes workspace-derived records atomically.
8. Injected failure tests verify rollback of derived changes and source deletion. Database reopen and persisted-projection mismatch tests cover durable integrity.

## Deferred items (not P7-B blockers)

- Automatic admission from Agent sessions and connection to the full memory write/retrieval path.
- Selective candidate clustering, semantic/model-assisted consolidation, compression, and fact-preservation checks (P7-C).
- Correction/conflict workflow and complete versioned derived-memory export/import semantics (P7-D).
- Labelled corpus evaluation, retrieval ranking calibration, and evidence-backed utility measurement (P7-E).
- External user-copied exports, backups, snapshots, and files outside Loom's control are not covered by local SQLite erasure. Do not claim otherwise.
- Real Provider quality, latency, and cost were not evaluated; no paid Provider calls were made for this phase.

## Review disposition

No additional P7-B blocker was found in the bounded review of lineage validation, source invalidation, erasure descendant closure, retention/Artifact/purge transaction boundaries, rollback, and persisted-record integrity.

P7-C may begin with a strict deterministic-first design. Candidate generation must remain separate from merge decisions; semantic similarity alone must never authorize merge or deletion. CI should use deterministic fake/local judges. Any real paid Provider call requires separate explicit approval. Preserve original evidence and keep compression/rewrite operations auditable and rebuildable.

PR #126 and PR #112 remain Draft/Open/unmerged. No merge or main-branch modification is part of this phase closure.
