# Loom PR and Branch Dependency Audit

> Snapshot: 2026-12-15  
> Repository: `thkx/loom`  
> Scope: all open pull requests and repository branches returned by GitHub REST API.

## Executive summary

- **92 open PRs** were returned by the complete open-PR listing (one page of 100; no second page of PRs).
- **120 branches** were returned across two branch-list pages (100 + 20).
- The open PRs are not 92 independent changes. They form several long stacked chains, side branches, and standalone proposals.
- The largest runtime chain is rooted at PR **#54** and extends through many layers to #106, with side branches for tests and fixes.
- A separate memory/archive chain is rooted at PR **#10**, with downstream import and artifact work.
- There are two integration candidates based directly on `main`: #44 (reliability) and #54 (multi-agent runtime). #54 contains #44's commit history and is 147 commits ahead of it.
- The trace/EventLog branch chain leading to #106 is **not a clean fast-forward continuation** of the current #54 integration head: comparing #54 to #106 reports 900 commits ahead and 21 behind, with merge base `0d3a7dc74cae36f22169865cf7f809123284f276`. This must be explained before selecting an integration path.

## Repository anchors

| Ref | SHA | Meaning |
|---|---|---|
| `main` | `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` | Default branch |
| `integration/reliability-mainline-20261210` | `e611f645ac0cd33046d83de2dfd80afdf597de5b` | PR #44 head |
| `integration/multi-agent-runtime-20261210` | `158c74cd2254358f90f14c7b26f0dd72aef8ec6b` | PR #54 head |
| `feat/eventlog-trace-correlation` | `74d05b71c234452317ae533423a0d18894caba72` | PR #106 head |

## Integration comparisons

| Comparison | Ahead | Behind | Files changed | Merge base | Interpretation |
|---|---:|---:|---:|---|---|
| main → PR #44 | 30 | 0 | 23 | main | Reliability integration candidate |
| main → PR #54 | 177 | 0 | 55 | main | Multi-Agent integration candidate |
| PR #44 → PR #54 | 147 | 0 | 44 | PR #44 head | #54 contains #44 history and adds further work |
| main → PR #106 head | 1056 | 0 | 143 | main | Very large stacked integration history |
| PR #54 → PR #106 head | 900 | 21 | 127 | `0d3a7dc...` | Diverged histories; do not assume clean stacking |

The commit counts are Git compare results, not estimates of unique feature size. They must not be interpreted as 900 independent product changes.

## Main runtime / execution chain

The central ancestry inferred from each PR's base/head refs is:

`#54 → #56 → #59 → #60 → #63 → #65 → #70 → #71 → #72 → #73 → #74 → #75 → #76 → #77 → #78 → #79 → #80 → #81 → #82 → #83 → #84 → #87 → #89 → #90 → #91 → #92 → #93 → #94 → #95 → #96 → #97 → #98 → #99 → #100 → #101 → #103 → #104 → #106`

Not every PR in this area is on the single line. Side branches include:
- Capability/tool work: #55, #56, #58.
- Execution view variants: #61/#62, #64, #66/#67.
- Usage accounting and read model: #68/#69.
- Worker/recovery variants: #85, #86, #88.
- Diagnostics: #102.
- Trace privacy variant: #105.
- EventLog/SQLite/trace follow-ups: #107, #108, #109, #110, #111.
- This documentation plan: #112.

Some PRs share a base branch rather than depending on one another. The graph above is ancestry by PR base/head branch names; it is not a claim that every adjacent PR has been reviewed or accepted.

## Memory / archive / artifact chain

The main ancestry is:

`#10 → #12 → #13 → #14`

Related branches:
- Archive retention: #11.
- Memory import CLI variants: #23, #27.
- Artifact capture/read work: #28, #29, #30, #31.
- RAW artifact capture design: #9.
- Related standalone memory work: #24, #39, #40.
- Encryption research: #5, #6, #7.

These PRs require their own overlap and current-head review. In particular, multiple CLI/artifact branches based on the same historical memory-import point may contain duplicated or superseded changes.

## Other standalone or independent candidates

The open-PR snapshot also contains independent branches or integration candidates including:
- Integration candidates: #44 and #54.
- Baseline/progress documentation: #42.
- Independent validation: #26.
- CI stacked-PR handling: #25.
- Runtime/agent contracts and invocation tools: #46, #47, #51, #52, #53.
- Recovery and persistence fixes/tests: #32, #34, #35, #36, #38, #43.
- Interview edition: #41.

“Independent” here means the PR's base is not another currently open PR head in this snapshot. It does not mean the change is semantically independent or safe to merge without checking overlap.

## Preliminary classification

| Group | Preliminary assessment | Next action |
|---|---|---|
| #44 | Smaller reliability integration candidate | Compare its exact tree and tests with #54; do not merge yet |
| #54 and #56–#106 | Large stacked runtime/UI/observability line with side branches | Trace commit ancestry and identify the 21 commits absent from #106 |
| #10–#14 and #23/#27–#31 | Memory/archive/artifact stack with parallel variants | Compare patches and identify canonical heads |
| #5–#7 | Encryption research/POCs | Keep separate from product integration until security/operational need is proven |
| #9 | RAW artifact design | Compare against implemented artifact work |
| #25/#26 | CI and independent validation infrastructure | Review usefulness and overlap with current workflows |
| #41 | Interview edition | Keep isolated from product mainline |
| #42 | Existing baseline/progress docs | Reconcile with this master plan; avoid competing ledgers |
| #112 | Master plan documentation | Documentation-only; no code integration performed |

## Risks and decisions still open

1. **Integration baseline is unresolved.** Do not treat #106 as the integration baseline simply because it is the newest large branch.
2. **The #54/#106 divergence needs explanation.** Identify the 21 commits present in #54 but absent from #106, and determine whether they are intentionally omitted, duplicated, or lost.
3. **The 900-commit compare count needs normalization.** Use merge-base-aware patch/file comparison and PR-by-PR content review rather than counting commits as features.
4. **Stacked PR status is not acceptance.** Each PR must be checked at its current head SHA; CI success on an older head is stale evidence.
5. **No PR is merged or closed by this audit.** Preserve all work until its content is accounted for.
6. **Potential duplicate branches must be compared before consolidation.** This particularly applies to execution-view variants and memory import/artifact variants.

## Next audit steps

- [ ] Fetch full commit lists and identify the 21 commits in #54 not contained in #106.
- [ ] Compare the #44 and #54 trees by changed paths and semantic overlap.
- [ ] Review the full PR chain in dependency order, not just the latest PRs.
- [ ] Compare sibling PR patches for duplicated/superseded work.
- [ ] Refresh CI for current heads of candidate PRs.
- [ ] Produce a canonical integration sequence with explicit keep/fold/close recommendations (no action until content is preserved).
