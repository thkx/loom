# Interview Edition Progress

## Branch baseline

- Branch: `release/interview-mvp`
- Base branch: `main`
- Base commit: `e3239da99c1c945ff3bfe64a32d4057bb9f6106f`
- Base commit subject: `feat: separate redacted RAW-RAG search projection from raw events (#4)`
- Base CI: run [47025807626](https://github.com/thkx/loom/actions/runs/47025807626), conclusion `success`
- Branch created: 2026-12-09
- Draft PR: [#41 — prepare Loom interview edition](https://github.com/thkx/loom/pull/41), base `main`; not merged.
- Interview branch is isolated; no merge or retarget of other Draft PRs is part of this work.

## Progress ledger

| Stage | Status | Evidence |
|---|---|---|
| Repository baseline inspection | Complete | README, go.mod, PLAN.md, TODO.md reviewed on main |
| Interview branch isolation | Complete | `release/interview-mvp` created from exact main SHA above |
| Static runnable-path and safety audit | Complete | `cmd/loom/main.go`, `docs/OPERATIONS.md`, `docs/RELEASING.md`, README inspected |
| Interview task fixture and runbook | Added | Nested Go module with deliberate retry backoff off-by-one defect; `docs/INTERVIEW_DEMO.md` covers setup, approvals, verification, and controlled recovery |
| Branch-specific CI workflow | Added and verified | `go vet ./...`, `go test -race ./...`, command build, and expected fixture-failure assertion |
| CI on code checkpoint | Passed | Code checkpoint `4500700a4e675f0e91b894fb9974d60bcdb215aa`: push Interview CI [48279573191](https://github.com/thkx/loom/actions/runs/48279573191), PR Interview CI [48279583860](https://github.com/thkx/loom/actions/runs/48279583860), repository CI [48279583864](https://github.com/thkx/loom/actions/runs/48279583864); all successful |
| Architecture overview | Added | `docs/INTERVIEW_ARCHITECTURE.md`; maps actual component boundaries, task lifecycle, security/recovery limits, and non-goals |
| Engineering story bank | Added | `docs/INTERVIEW_STORY_BANK.md`; records implementation-backed stories on Plan Mode, persistence failure, replay boundaries, RAW-RAG, and self-heal |
| Current head CI before preflight addition | Passed | Head `54eecf1fb54e16c7401f232b94cb154e99b978f8`: Interview push [48282109635](https://github.com/thkx/loom/actions/runs/48282109635), Interview PR [48282116220](https://github.com/thkx/loom/actions/runs/48282116220), repository CI [48282116209](https://github.com/thkx/loom/actions/runs/48282116209); all successful |
| Local preflight script | Added | `scripts/interview-preflight.sh` checks ignored config/key presence without printing secrets, Go 1.27.3, vet, race tests, command builds, and the deliberate fixture failure |
| Preflight runbook integration | Added | `docs/INTERVIEW_DEMO.md` documents `bash scripts/interview-preflight.sh` and its limits |
| Preflight shell syntax in CI | Added | Interview workflow now runs `bash -n scripts/interview-preflight.sh` |
| Current preflight-enabled head CI | Running | Head `acc348250d1737b720c27cdcf60c50e5466c2c31`: Interview push [48286608160](https://github.com/thkx/loom/actions/runs/48286608160), Interview PR [48286614460](https://github.com/thkx/loom/actions/runs/48286614460), repository CI [48286614549](https://github.com/thkx/loom/actions/runs/48286614549); results not yet confirmed |
| Real-model end-to-end task | Pending | Requires a configured OpenAI-compatible endpoint/key and a disposable local workspace |
| Approval behavior in a real run | Pending | Runbook exists; must retain actual approval requests and decisions |
| Actual interruption/resume demonstration | Pending | Runbook exists; must retain job/event/step evidence |
| Resume-ready project summary | Pending | Produce after runtime acceptance; distinguish verified behavior from planned capability |

## Runtime constraints discovered during audit

- Go toolchain requirement is Go 1.27.3 (from `go.mod` and operations guide).
- The runnable path currently configures one OpenAI-compatible API base/key; model aliases distinguish ordinary, planning, and review calls.
- `-ctl` binds to loopback only, but the current personal-profile control API has no identity authentication. Do not expose it through a reverse proxy, port forwarding, or a public interface.
- The default `local` executor is not isolated and runs commands with Loom's process permissions. Approval is not OS-level isolation.
- Docker/Podman, Linux bwrap, and macOS Seatbelt have different isolation boundaries and host prerequisites; each selected mode must pass its runtime self-check. Seatbelt has no CPU/memory/process limits and uses a deprecated macOS system interface.
- Resume requires the operator to supply the same database, workspace, and relevant sandbox/plugin/self-heal settings. The complete startup configuration is not persisted automatically.
- CI cross-compilation does not establish runtime acceptance on every target operating system.
- The real-model acceptance cannot be proven by credential-free CI. Secrets must remain local/untracked and must not be committed to GitHub.

## Exact code-checkpoint CI details

At `4500700a4e675f0e91b894fb9974d60bcdb215aa`:

- Interview push run [48279573191](https://github.com/thkx/loom/actions/runs/48279573191): Go checks, vet, race tests, command build, and deliberate-fixture failure assertion all succeeded.
- Interview pull-request run [48279583860](https://github.com/thkx/loom/actions/runs/48279583860): same Go checks all succeeded.
- Repository PR CI [48279583864](https://github.com/thkx/loom/actions/runs/48279583864): formatting, vet, race tests, command build, and six OS/architecture cross-build jobs all succeeded.

These results apply only to the exact code checkpoint above. Documentation-only commits were added afterwards and require their own exact-head CI result.

## Rules

- Never describe an unverified feature as complete.
- Record exact commit SHAs for all test and CI claims.
- Do not merge this PR, merge other Draft PRs, or change `main` without explicit user approval.
- Update this ledger after each meaningful milestone.
