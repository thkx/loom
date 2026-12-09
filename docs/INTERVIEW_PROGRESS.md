# Interview Edition Progress

## Branch baseline

- Branch: `release/interview-mvp`
- Base branch: `main`
- Base commit: `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`
- Base commit subject: `feat: separate redacted RAW-RAG search projection from raw events (#4)`
- Base CI: run `47025807626`, conclusion `success` (push event for the base commit)
- Branch created: 2026-12-09
- Draft PR: [#41 — prepare Loom interview edition](https://github.com/thkx/loom/pull/41), base `main`; not merged.
- Latest recorded branch commit: `260393c5f3805b7b875437e144f79493d2533c9b`

## Progress ledger

| Stage | Status | Evidence |
|---|---|---|
| Repository baseline inspection | Complete | README, go.mod, PLAN.md, TODO.md reviewed on main |
| Interview branch isolation | Complete | release/interview-mvp created from exact main SHA above |
| Baseline CI lookup | Complete | GitHub Actions run 47025807626 succeeded for base SHA |
| Static runnable-path audit | Complete | go.mod, cmd/loom/main.go, docs/OPERATIONS.md, docs/RELEASING.md inspected |
| Interview fixture and runbook | Drafted | Nested Go module with deliberate retry backoff defect; docs/INTERVIEW_DEMO.md documents setup, approval, verification and recovery |
| Branch-specific CI workflow | Added; execution pending | .github/workflows/interview-ci.yml covers Go vet, race tests, command build, and expected initial fixture failure |
| Runtime acceptance on interview branch | Pending | Must run on exact branch head with a real configured model |
| CI on interview branch | Pending | No workflow run is visible for connector-created commits yet; API writes did not produce an observable run |
| Architecture and reliability docs | Pending | Must match implementation and verified behavior |
| Resume-ready project summary | Pending | Generate only from completed work and recorded evidence |

## Runtime constraints discovered during audit

- Go toolchain requirement is Go 1.27.3 (from go.mod and operations guide).
- The runnable path uses one OpenAI-compatible API base/key; real-model acceptance requires user-supplied credentials and cannot be proven by credential-free CI.
- -ctl binds to loopback only, but the current personal-profile control API has no identity authentication. It must not be exposed through a reverse proxy, port forwarding, or a public interface.
- The default local executor is not isolated and runs commands with Loom's process permissions. The demo must not describe it as a sandbox.
- Docker/Podman, Linux bwrap, and macOS Seatbelt have different isolation boundaries and host prerequisites; each selected mode must pass its runtime self-check. Seatbelt has no CPU/memory/process limits and uses a deprecated macOS system interface.
- Resume requires the operator to supply the same database, workspace, and relevant sandbox/plugin/selfheal settings. The complete startup configuration is not persisted automatically.
- The repository's original .github/workflows/ci.yml runs on pushes to main, PRs targeting main, and manual dispatch. The interview branch now has its own push/PR workflow. A real workflow result is still required before claiming the branch passes CI.

## Rules

- Never describe an unverified feature as complete.
- Record exact commit SHAs for all test and CI claims.
- Do not merge any PR or change main as part of this branch without explicit approval.
- Update this ledger after each meaningful milestone.
