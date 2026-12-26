# P7-C / P7-D exact-head verification follow-up — 2026-12-25

## Scope

This note supersedes the earlier pending-validation status for the PR #126 code head below. It records the timestamp-equivalence correction found during the final claim-provenance boundary review and its exact-head validation.

## Code correction

The consolidation claim validator previously compared source `ObservedAt` values with Go struct equality. Two `time.Time` values representing the same instant can have different location or monotonic-clock representations, so direct equality could reject valid provenance.

The comparison now uses `time.Time.Equal`. A regression test constructs equivalent instants with different fixed-zone representations and confirms that a valid source-backed claim is accepted.

- Code head: `22e2a94648fb9295ba76f60e68cdb43d11ada22e`
- Changed files: `plugins/pack/memory/consolidation_proposal.go`, `plugins/pack/memory/consolidation_proposal_test.go`

## Exact-head verification

- PR Standard CI run [51693426318](https://github.com/thkx/loom/actions/runs/51693426318): **SUCCESS**.
  - Includes Go formatting, Vet, full race-enabled test suite, command builds, Chromium browser E2E, merge-tree audit, and six Linux/macOS/Windows amd64/arm64 cross-builds.
- PR Executor Host Runtime run [51693426330](https://github.com/thkx/loom/actions/runs/51693426330): **SUCCESS** after retrying the cancelled macOS job.
  - Real Linux Bubblewrap: SUCCESS.
  - Real macOS Seatbelt: SUCCESS.

The initial macOS job was cancelled before executing its host acceptance step. It was rerun as an individual job; the actual Seatbelt isolation/cancellation test and job completed successfully. The initial cancellation is not treated as a code failure.

## P7-C / P7-D disposition

- The provider-independent proposal validator remains the acceptance boundary. Proposal generation is caller-supplied; there is no production model-generation adapter and no automatic model invocation in this slice.
- This is intentional: no paid Provider call is required for governance, validation, or transactional Apply, and no such call was made.
- Transactional SQLite Apply remains authoritative and revalidates current heads, governance state, and source availability inside the write transaction.
- Claims provide source traceability and content coverage, not semantic entailment proof.
- Actor remains a local attribution label, not an authenticated identity or authorization principal.
- The full-history lineage reconstruction cost remains a measurement follow-up; no speculative optimization is introduced.
- Portable DerivedMemory archive and trusted governance-history import remain explicitly deferred under a separately versioned portability contract.

P7-B remains CLOSED. P7-C and P7-D implementation and exact-head automated validation are complete, with the limitations above retained. P7-E is now ACTIVE under `docs/P7_E_RETRIEVAL_EVALUATION_PLAN.md`. Its E1 evaluator implementation is in PR #126 at code head `2bd82fd49855121e35bf82981f5143e6d0d214fe`; exact-head CI and Host Runtime validation are pending. No labelled private-corpus baseline or production ranking change is claimed.

PR #126 and PR #112 remain Draft/Open/unmerged. No PR was merged, no paid Provider call was made, and `main` was not modified.
