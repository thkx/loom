# Loom baseline audit (2026-12-09)

Status: initial evidence-backed baseline, not a final architecture verdict.

This document records repository facts checked on 2026-12-09 before further implementation. It deliberately separates verified facts from questions that still require source-level review. It does not authorize merging any pull request.

## 1. Repository and integration state

- Default branch: `main`.
- `main` HEAD at inspection: `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` (`feat: separate redacted RAW-RAG search projection from raw events`).
- The repository had 19 open pull requests at inspection time. Most were Draft and several form stacked branches rather than independent changes.
- PR #29 is based on `feature/memory-import-apply` (the current head of PR #14), not directly on `main`. It contains 205 commits and changes 40 files (+5,511/-216).
- PR #31 is based on `feature/raw-artifact-store-v1` / PR #29. PR #30 is an earlier alternative read-API line based on the same artifact branch.
- PR #28 is an earlier artifact-capture line. PR #29 is the newer artifact-store line.
- PR #23 and PR #27 are overlapping memory-import CLI lines; PR #27 is based on the current PR #14 head.
- PRs #10–#14 form the archive/import sequence: archived-job execution mode, retention, V3 provenance, archive validation, and transactional import.
- PR #25 (stacked-PR CI) is open and non-Draft; PR #26 (independent validation runner) remains Draft.
- No PR was merged or modified as part of this audit.

### Exact-head CI evidence

The following GitHub Actions runs were checked against the exact PR head SHA, not inferred from a branch's general status:

| PR | Head SHA | Run | Result |
|---|---|---:|---|
| #14 | `596820b041fc2aeec3c3f0c6f03f51436779f064` | 47978349130 | success |
| #29 | `2da24671b818fb6233dd7136aa3a950c5065b9fe` | 48195650173 | success |
| #31 | `1c25ad8fcb22d0a560cded742a0949f8ccf1ae4f` | 48185891555 | success |

Passing CI proves the tested commit passed the configured jobs. It does not establish that the design is still necessary, that stacked changes are ready to integrate, or that the user's local acceptance is complete.

## 2. Confirmed architecture facts

### 2.1 RAW memory

- `session_events` is the raw append-only session/execution record used for replay.
- The FTS5 search path uses a separate derived redacted projection; raw payloads are not rewritten by search redaction.
- The current SQLite database is restricted to owner-only file permissions on Unix-like systems, but raw session payloads are not encrypted at rest.
- Memory export preserves raw event payloads. A checksum detects accidental corruption/truncation; it is not encryption or access control.
- Embeddings/vector storage are not currently required by the implemented retrieval path. The RAW-RAG design explicitly makes embeddings optional pending retrieval-quality evidence.

### 2.2 Team / identity foundation versus usable Team Profile

Verified implementation:
- `kernel/api` contains `User` and `IdentityProvider`.
- `kernel/perm.ImplicitIdentity` exists for personal mode.
- `plugins/auth/basic.Provider` exists and uses PBKDF2-HMAC-SHA256 (600,000 default iterations) for password verification.
- SQLite schema contains a `users` table.
- `plugins/frontend/ctl.Server` supports an optional `IdentityProvider` and checks identity on its five control routes when one is supplied.

Verified integration gaps on `main`:
- `cmd/loom/main.go` does not import or construct `plugins/auth/basic`.
- `configureControlServer` constructs `ctl.Server` without setting `Identity`; the CLI therefore does not activate the Team identity provider.
- `main.go` does not select an implementation from `LOOM_AUTH_PROFILE`.
- `ctl.listenLoopback` rejects non-loopback bind addresses. This is appropriate for the unauthenticated local control endpoint, but it is not a remote Team API.
- The SQLite `jobs` schema has no `owner_id`; `JobStart` does not persist an owner. Session-event reads are not owner-filtered.
- `basic.Provider.CanApprove` currently distinguishes only admin/approver from member; it does not implement per-tool or risk-level policy.
- The shared Store abstraction and PostgreSQL backend described in Team Profile design are not implemented as a complete backend seam.

Conclusion: there are useful identity/authentication building blocks, but the current `main` branch does not provide a usable multi-user Team Profile or tenant data isolation. Do not describe Team Profile as complete. Conversely, do not rebuild the identity primitives without first reconciling the existing code and design.

### 2.3 Artifact branch

PR #29 is a substantial SQLite-first implementation covering artifact blobs/refs, capture, archive lifecycle, import/export, and workspace purge. PR #31 adds bounded workspace-scoped read and metadata-only search. Both exact heads passed CI.

This audit does not yet conclude that all of this scope is required. The next review must map each capability to a concrete invariant or user-facing workflow, inspect concurrency and lifecycle interactions, and compare it with simpler filesystem/workspace-based alternatives.

## 3. Initial findings and priority

### Finding A — Integration backlog is currently harder to reason about than the mainline itself

There are 19 open PRs, multiple stacked branches, and overlapping alternatives in memory-import CLI and artifact capture/read work. The default branch remains at the RAW-RAG projection commit while newer work sits in stacked branches.

Risk: it is easy to mistake a passing leaf PR for an integrated project capability, or continue extending a branch whose base has not been accepted.

Action: create a dependency map for open PRs and classify each as canonical, superseded, prerequisite, experiment, or obsolete. Do not merge or close anything during this classification.

### Finding B — Team Profile is a design and integration gap, not merely a missing PostgreSQL driver

The authentication primitives exist, but the CLI does not wire them; current job/session data has no owner boundary; and the local control server is loopback-only.

Risk: adding PostgreSQL alone would not make multi-user use safe. Identity must be propagated through task creation, storage reads, event logs, artifacts, approvals, and tool execution.

Action: review the complete identity/ownership flow before implementing the Postgres backend or exposing a remote API.

### Finding C — Raw-memory confidentiality is not solved by search redaction

The derived search projection is redacted, but raw session events and exports intentionally retain original content. File permissions are not at-rest encryption.

Risk: users may assume that search redaction protects the underlying database or exported archives.

Action: define the threat model, key ownership/lifecycle, backup/export handling, and retention requirements before choosing SQLCipher, application-level encryption, or another approach. Do not add encryption dependencies without a reproducible build/CI path.

### Finding D — Artifact work needs a necessity and lifecycle review before further expansion

Artifact APIs and archive/purge logic are substantial, but their relationship to ordinary workspace files, Git history, task recovery, and user-visible artifact retention must be justified.

Action: review the artifact model, archive semantics, purge concurrency, and read/search APIs together. Avoid adding another artifact feature until the review identifies a concrete missing invariant.

## 4. Next audit sequence

1. Build the open-PR dependency/supersession map and identify the canonical integration path.
2. Review the runtime execution lifecycle: Session, Planner, DAG, Executor, resume/replay, cancellation, and side effects.
3. Review data lifecycle end-to-end: raw events, derived projections, workspace identity, memory import/export, artifacts, purge, and encryption.
4. Review Team Profile end-to-end: identity, owner propagation, authorization, approval, job locking, storage isolation, and remote transport.
5. Reconcile README/PLAN/TODO/design docs so they distinguish implemented, CI-verified, locally accepted, designed-only, and superseded work.
6. Only then publish the revised architecture decisions and choose the next implementation slice.

## 5. Guardrails

- No pull request merge without explicit user authorization.
- No force push, destructive branch operation, or real-user database purge.
- Do not call a feature complete based solely on type declarations, design documents, or passing tests.
- Do not add distributed infrastructure, vector databases, encryption dependencies, or new UI surfaces without a demonstrated requirement and verification path.
- Prefer the smallest change that closes a verified gap.
