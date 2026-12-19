# Loom branch ledger — 2026-12-15

> Snapshot of GitHub branch refs and pull-request head relationships. This is a provenance ledger, not a deletion or merge authorization list.

## Snapshot

- Repository: `thkx/loom`
- Branch refs enumerated: **136** (REST pages 1–2, 100 + 36).
- Pull requests enumerated: **126** (REST pages 1–2).
- PR state: **104 open**, **22 closed** (including **4 merged**), **4 merged total**, and **18 closed-unmerged** in this snapshot.
- Branches with a matching PR head: **126**.
- Branches without a direct PR head: **9**, plus `main`.
- PR #126 is the current cumulative code candidate; PR #112 carries this ledger documentation.
- PR #126 current head: `183601a6d0005e288f4af9ce38bd11ca7e482545` (151 commits / 68 changed paths), base `test/executor-host-runtime-acceptance`, Draft/Open/unmerged.
- PR #112: `36442d0a6fb4d39d60742cb43a80c202663386b6`, base `feat/eventlog-trace-correlation`, Draft/Open/unmerged.

## Interpretation rules

1. `OPEN` / `CLOSED` describe the PR state only. **Closed does not mean merged**; the merged flag was checked separately.
2. `NO DIRECT HEAD PR` means no PR in the enumerated set uses that branch as its head. It does not prove the branch is obsolete; it may be a base, test fixture, provenance anchor, or an unsubmitted candidate.
3. Base-branch relationships are recorded so stacked PRs are not mistaken for independent mainline candidates.
4. Do not delete branches or merge/close PRs based on this snapshot alone. Before any cleanup, compare the branch's tree/commits against the selected cumulative candidate and preserve source provenance.
5. This snapshot records branch-head SHAs, not a claim that every branch's full history has been semantically reviewed.

## Branch inventory

| Branch | Head SHA | PR | PR state | Review state | Base |
|---|---|---:|---|---|---|
| `agent/r1-fts-delete-consistency` | `70321b5417822fa027d14d64930cb970bf4bb3ad` | [#3](https://github.com/thkx/loom/pull/3) | CLOSED | Ready | `main` |
| `agent/r1-memory-export-integrity` | `e914fcc175bc0295b4ee7444c9adc62f0ba6456e` | [#1](https://github.com/thkx/loom/pull/1) | CLOSED | Ready | `main` |
| `agent/r1-redacted-search-projection` | `43ebc7d18b2d6c6a5ad3767252e1ae45369945b2` | [#4](https://github.com/thkx/loom/pull/4) | CLOSED | Ready | `main` |
| `agent/r1-session-event-security-audit` | `e292155d210cb1ef52f54d5b2c47f95d598d2c07` | [#2](https://github.com/thkx/loom/pull/2) | CLOSED | Ready | `main` |
| `design/raw-artifact-capture` | `b56837f1f720809aae112715fdd90b4a9d4168c2` | [#9](https://github.com/thkx/loom/pull/9) | OPEN | Draft | `main` |
| `docs/agent-observability-foundation-v1` | `2c6ad5f0dbd743dd4f349029a13909e202722c6f` | [#99](https://github.com/thkx/loom/pull/99) | OPEN | Draft | `test/browser-dynamic-delegation-v1` |
| `docs/loom-baseline-audit-20261209` | `c9ed5f296bc5d875e8e79281dd5579e7926402aa` | [#42](https://github.com/thkx/loom/pull/42) | OPEN | Draft | `main` |
| `docs/loom-master-plan` | `36442d0a6fb4d39d60742cb43a80c202663386b6` | [#112](https://github.com/thkx/loom/pull/112) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `docs/loom-progress-ledger-20261209` | `33c674f3b515e5421b7d6376dd94e104d825241d` | — | NO DIRECT HEAD PR | — | `—` |
| `feat/eventlog-trace-correlation` | `74d05b71c234452317ae533423a0d18894caba72` | [#106](https://github.com/thkx/loom/pull/106) | OPEN | Draft | `feat/persist-job-trace-identity` |
| `feat/persist-job-trace-identity` | `27994ba8d263c18cd896294ec669a223ff47dfa9` | [#104](https://github.com/thkx/loom/pull/104) | OPEN | Draft | `fix/trace-jsonl-rotation` |
| `feature/archive-aware-event-retention` | `d391d146732066d39cca72d68481929c5b755e73` | [#11](https://github.com/thkx/loom/pull/11) | OPEN | Draft | `feature/archive-job-execution-mode` |
| `feature/archive-job-execution-mode` | `e20aaeda74cd15b1150d3cbba24b01f27153626d` | [#10](https://github.com/thkx/loom/pull/10) | OPEN | Draft | `main` |
| `feature/artifact-read-api` | `6502d54ee77dfeb384a288e8546793d73c989717` | [#30](https://github.com/thkx/loom/pull/30) | OPEN | Draft | `feature/raw-artifact-store-v1` |
| `feature/artifact-read-api-v2` | `1c25ad8fcb22d0a560cded742a0949f8ccf1ae4f` | [#31](https://github.com/thkx/loom/pull/31) | OPEN | Draft | `feature/raw-artifact-store-v1` |
| `feature/artifact-store-capture-20261208` | `0846b905de0398a5f440dc24e867bdb63361bb1e` | [#28](https://github.com/thkx/loom/pull/28) | OPEN | Draft | `feature/memory-import-apply` |
| `feature/bounded-queue-worker-v1` | `2c594ac9ae0a8b04245afecbfad356dba85fc9c2` | [#74](https://github.com/thkx/loom/pull/74) | OPEN | Draft | `feature/reserved-job-execution-v1` |
| `feature/bounded-tool-concurrency-v1` | `c2dc8ec3b8b816d848ed1b32cb611e8657b882b4` | [#59](https://github.com/thkx/loom/pull/59) | OPEN | Draft | `feature/tool-input-contract-v1` |
| `feature/cli-execution-inspect-v1` | `fbdf4837a139bfce55ae987531e78598a406464b` | [#62](https://github.com/thkx/loom/pull/62) | OPEN | Draft | `feature/dynamic-execution-view-v1` |
| `feature/delegation-contract-v1` | `75f922f9852bd8a1e4d403ae2c8ab81551657040` | [#48](https://github.com/thkx/loom/pull/48) | CLOSED | Draft | `integration/reliability-mainline-20261210` |
| `feature/delegation-persistence-v1` | `8bc078bdcbf917b645ce666934e81e97be54cb66` | [#47](https://github.com/thkx/loom/pull/47) | OPEN | Draft | `main` |
| `feature/delegation-tool-context-acceptance` | `b20fd54d9bdf5291322a73a6749b5a71259dfade` | [#50](https://github.com/thkx/loom/pull/50) | CLOSED | Draft | `main` |
| `feature/delegation-tool-context-v1` | `cff4d8d51e7c24b3ef9e64e96b84175c929f787c` | [#49](https://github.com/thkx/loom/pull/49) | CLOSED | Draft | `feature/multi-agent-contract-v1-main` |
| `feature/durable-job-queue-store-v1` | `e239cfc87e250d4fc951457a9829f73ffbee6f46` | [#72](https://github.com/thkx/loom/pull/72) | OPEN | Draft | `feature/durable-task-entry-v1` |
| `feature/durable-task-entry-v1` | `e9f1894e28dee44a5018e0b192d13b6797e53675` | [#71](https://github.com/thkx/loom/pull/71) | OPEN | Draft | `feature/execution-view-privacy-boundary` |
| `feature/dynamic-execution-view-v1` | `3cf754a0e43d3014bcf3e41d0e9dc85b0f48a4b2` | [#61](https://github.com/thkx/loom/pull/61) | OPEN | Draft | `feature/dynamic-orchestration-design-v1` |
| `feature/dynamic-orchestration-design-v1` | `3cb58d5c353c6050b2fb9f34675640ea45531ec2` | [#60](https://github.com/thkx/loom/pull/60) | OPEN | Draft | `feature/bounded-tool-concurrency-v1` |
| `feature/execution-console-d3-a-v1` | `518e9ce8bec922bbb79632f269c732a92c679889` | [#67](https://github.com/thkx/loom/pull/67) | OPEN | Draft | `feature/execution-view-d2-http-v1` |
| `feature/execution-console-d3-v1` | `c526ff0da2b71d3ad9d61c7dba2a74791fe71ed9` | [#66](https://github.com/thkx/loom/pull/66) | OPEN | Draft | `feature/execution-view-d2-http-v1` |
| `feature/execution-final-report-v1` | `bbf1ad2e67f7ec348a006fb1327cd64894c723fd` | [#96](https://github.com/thkx/loom/pull/96) | OPEN | Draft | `test/playwright-first-run-onboarding-v1` |
| `feature/execution-read-model-v1` | `aab20f7fee2124817680cb8d1937e12b5c65c6f2` | [#69](https://github.com/thkx/loom/pull/69) | OPEN | Draft | `feature/usage-accounting-v1` |
| `feature/execution-view-cli-v1` | `6c9172bc485ed269ba0bffd758ab518c920f44e9` | [#64](https://github.com/thkx/loom/pull/64) | OPEN | Draft | `feature/execution-view-d1-v1` |
| `feature/execution-view-d1-v1` | `8eb6b6bf3e30be9c40b83c00e09a3d6bde4dbe59` | [#63](https://github.com/thkx/loom/pull/63) | OPEN | Draft | `feature/dynamic-orchestration-design-v1` |
| `feature/execution-view-d2-http-v1` | `6e4e76895472cb788f36c4a72baf1f8ee7094e39` | [#65](https://github.com/thkx/loom/pull/65) | OPEN | Draft | `feature/execution-view-d1-v1` |
| `feature/execution-view-privacy-boundary` | `255145989a0fab23e82118e13b19610927e0cb14` | [#70](https://github.com/thkx/loom/pull/70) | OPEN | Draft | `feature/execution-view-d2-http-v1` |
| `feature/home-task-entry-v1` | `5ba809ef8ea428d6466ed589ca0b1255ab73b024` | [#92](https://github.com/thkx/loom/pull/92) | OPEN | Draft | `feature/worker-job-timeout-v1` |
| `feature/job-history-api-v1` | `c4d4ee47143154edd6d04f46423855a0a2cf0303` | [#77](https://github.com/thkx/loom/pull/77) | OPEN | Draft | `feature/queued-job-submission-api-v1` |
| `feature/job-history-ui-v1` | `bbc22e05d2d692c1a555e992974d75b6b74beace` | [#78](https://github.com/thkx/loom/pull/78) | OPEN | Draft | `feature/job-history-api-v1` |
| `feature/job-lifecycle-e2e-v1` | `791baab6f55fd1e51bcd11a091bdab6764ad9e4f` | [#79](https://github.com/thkx/loom/pull/79) | OPEN | Draft | `feature/job-history-ui-v1` |
| `feature/memory-export-v3-execution-mode` | `91b0dc62c68d501cb6e5d25b82ab69c40beb908f` | [#12](https://github.com/thkx/loom/pull/12) | OPEN | Draft | `feature/archive-job-execution-mode` |
| `feature/memory-import-apply` | `596820b041fc2aeec3c3f0c6f03f51436779f064` | [#14](https://github.com/thkx/loom/pull/14) | OPEN | Ready | `feature/memory-import-validation` |
| `feature/memory-import-cli` | `ab0140a58161c353403e8a85d86ba29b8e33bc22` | [#15](https://github.com/thkx/loom/pull/15) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-final` | `5a95991f72fb74099f0cb6c967249e83dc0cf1f0` | [#17](https://github.com/thkx/loom/pull/17) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-final-stack` | `c07975f6bcaee534e0af105b33bd80ad50097921` | [#20](https://github.com/thkx/loom/pull/20) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-final-stack-v2` | `946116661c825740390c488edf7951d155d291aa` | [#21](https://github.com/thkx/loom/pull/21) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-final-stack-v3` | `6d282f47b299968a62504637142be02a682badd7` | [#22](https://github.com/thkx/loom/pull/22) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-final-stack-v4` | `e9f2ccef982d99db95d76fcc049adbab779d3add` | [#23](https://github.com/thkx/loom/pull/23) | OPEN | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-pr14-sync-20261206` | `b850ccd7fb1a2ffd651e239551ededa05c075800` | [#27](https://github.com/thkx/loom/pull/27) | OPEN | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-rebased` | `a5bffbba910d38be72c9fd53165f4c8963bc0eb4` | [#18](https://github.com/thkx/loom/pull/18) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-rebased-v2` | `b84221699e6750bfdcc786af6317d7a1011c54ea` | [#19](https://github.com/thkx/loom/pull/19) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-cli-synced` | `ebed68d901e26351f71a401a033fec394640de86` | [#16](https://github.com/thkx/loom/pull/16) | CLOSED | Draft | `feature/memory-import-apply` |
| `feature/memory-import-validation` | `3b0048618350eb4cfb21a111e29fa058e3c99249` | [#13](https://github.com/thkx/loom/pull/13) | OPEN | Draft | `feature/memory-export-v3-execution-mode` |
| `feature/multi-agent-contract-v1-main` | `8ea50c79404edb480f95dcaf7c0f6fbc35910bae` | [#46](https://github.com/thkx/loom/pull/46) | OPEN | Draft | `main` |
| `feature/multi-agent-contract-v1` | `549840dc71eae6f7d9d0f07df60f40e9d362113d` | [#45](https://github.com/thkx/loom/pull/45) | CLOSED | Draft | `integration/reliability-mainline-20261210` |
| `feature/provider-settings-runtime-ui-v1` | `62f234e5f7ad079cbaaee9f9f43fab842aaf1a5a` | [#94](https://github.com/thkx/loom/pull/94) | OPEN | Draft | `feature/provider-settings-v1` |
| `feature/provider-settings-v1` | `5782db7da2df9232fb77893b235dd353c7cdcbf7` | [#93](https://github.com/thkx/loom/pull/93) | OPEN | Draft | `feature/home-task-entry-v1` |
| `feature/queued-job-submission-api-v1` | `63a0ecd4a3fa9b6405afe92a29b1ca3c74f8ee44` | [#76](https://github.com/thkx/loom/pull/76) | OPEN | Draft | `feature/worker-service-integration-v1` |
| `feature/raw-artifact-store-v1` | `2da24671b818fb6233dd7136aa3a950c5065b9fe` | [#29](https://github.com/thkx/loom/pull/29) | OPEN | Draft | `feature/memory-import-apply` |
| `feature/raw-memory-event-retention` | `0c767ad06d893aca2411d4e9aa48e94be2c31585` | [#8](https://github.com/thkx/loom/pull/8) | CLOSED | Draft | `main` |
| `feature/reserved-job-execution-v1` | `cae5110dd9e31010218c52c6b2bf292c0bc4b850` | [#73](https://github.com/thkx/loom/pull/73) | OPEN | Draft | `feature/durable-job-queue-store-v1` |
| `feature/runtime-agent-tool-injection` | `79e8f4d609bef329e646dfc35d385b944be936a1` | — | NO DIRECT HEAD PR | — | `—` |
| `feature/runtime-agent-tool-injection-main` | `af61e5d3e90b9b7cd6f723520627093a1ff6e6be` | [#53](https://github.com/thkx/loom/pull/53) | OPEN | Draft | `main` |
| `feature/sqlite-job-result-snapshot` | `9eeb7d808b4b7832f5e4dba9c1a10b638a880f72` | [#52](https://github.com/thkx/loom/pull/52) | OPEN | Draft | `main` |
| `feature/tool-call-context-main` | `a1f1f85ace14fb3ee0ef5c6c5a2845cf530a4017` | [#51](https://github.com/thkx/loom/pull/51) | OPEN | Draft | `main` |
| `feature/tool-capability-discovery-v1` | `bb2236832463ecd3972d65ec3a66e14c940cd693` | [#55](https://github.com/thkx/loom/pull/55) | OPEN | Draft | `integration/multi-agent-runtime-20261210` |
| `feature/tool-input-contract-v1` | `01edfc2528b7663470eb3408c1e6382122a949ae` | [#56](https://github.com/thkx/loom/pull/56) | OPEN | Draft | `integration/multi-agent-runtime-20261210` |
| `feature/usage-accounting-v1` | `80064d0988e085b94d0087060a5b2e2b0ff512cd` | [#68](https://github.com/thkx/loom/pull/68) | OPEN | Draft | `integration/multi-agent-runtime-20261210` |
| `feature/worker-job-timeout-v1` | `d5d5dedb20ae2754974e07e5097c3ece0b67b77f` | [#91](https://github.com/thkx/loom/pull/91) | OPEN | Draft | `fix/resume-cross-process-ownership-v1` |
| `feature/worker-lifecycle-tests-v1` | `10e73a0d4bbce55f84cd88dc0127cee26f240ae9` | [#80](https://github.com/thkx/loom/pull/80) | OPEN | Draft | `feature/job-lifecycle-e2e-v1` |
| `feature/worker-service-integration-v1` | `a405b96e706649e41afea895275387ad39bd6427` | [#75](https://github.com/thkx/loom/pull/75) | OPEN | Draft | `feature/bounded-queue-worker-v1` |
| `fix/atomic-memory-export-publication` | `287cd458bc810b5a0bf20fda654049ccd6e83167` | [#24](https://github.com/thkx/loom/pull/24) | OPEN | Draft | `main` |
| `fix/atomic-workspace-job-claims-v1` | `5a8da8c17bc8c2bf7e70e5bef1d35ca3bea65aee` | [#87](https://github.com/thkx/loom/pull/87) | OPEN | Draft | `fix/workspace-scoped-queue-claims-v1` |
| `fix/ci-run-stacked-pull-requests` | `155f312fa2feae31c620bc5cb3147645b1e8d8aa` | [#25](https://github.com/thkx/loom/pull/25) | OPEN | Ready | `main` |
| `fix/dag-atomic-plan-persistence` | `c3384a411164bba6fd04ced2256a4e6f52db9757` | [#36](https://github.com/thkx/loom/pull/36) | OPEN | Draft | `main` |
| `fix/dag-replay-save-failure` | `2c4a3a36d08b0d176203facd8e1bd825d82ee11a` | [#32](https://github.com/thkx/loom/pull/32) | OPEN | Draft | `main` |
| `fix/eventlog-replay-duplicate-attempt-guard` | `b48391fce7a43193e7a1ecd5aeadd9acea7f144e` | [#109](https://github.com/thkx/loom/pull/109) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `fix/eventlog-replay-tool-call-id-integrity` | `b3fd5c27e7ffb317e15c7093dbed9e39d470f4d8` | [#111](https://github.com/thkx/loom/pull/111) | OPEN | Draft | `fix/eventlog-replay-duplicate-attempt-guard` |
| `fix/execution-view-privacy-boundary` | `a0804749f5fade8101deefc42e2fc200500ecf72` | — | NO DIRECT HEAD PR | — | `—` |
| `fix/executor-process-tree-cancellation` | `fffaae3e1fa18fb969cc5529b90f97ad62e4f9a3` | [#120](https://github.com/thkx/loom/pull/120) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `fix/index-session-event-job-ownership` | `a5fb24bc2e754f73b16ac26564f24612f6225bbd` | — | NO DIRECT HEAD PR | — | `—` |
| `fix/job-end-persistence` | `829bf9ebfa2482a3cc2d8a1cf72ed0093c4d5560` | [#33](https://github.com/thkx/loom/pull/33) | CLOSED | Draft | `fix/dag-replay-save-failure` |
| `fix/job-end-persistence-main` | `409ddaa66add1ba236e1778f9686e2cf617c2a8b` | [#34](https://github.com/thkx/loom/pull/34) | OPEN | Draft | `main` |
| `fix/local-exec-bounded-output` | `ac23ab34c62f1982e5900e2d86d77266708ffc32` | [#101](https://github.com/thkx/loom/pull/101) | OPEN | Draft | `fix/trace-file-permissions` |
| `fix/mcp-manager-duplicate-connect` | `92cc393dfc86addc94d8600726071c6ba1106539` | [#119](https://github.com/thkx/loom/pull/119) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `fix/memory-query-relaxed-fallback` | `7d495ca281876a95d5152c03d6a43bb67a716136` | [#40](https://github.com/thkx/loom/pull/40) | OPEN | Draft | `main` |
| `fix/queue-claim-execution-handoff-v1` | `138ac953c4a6cc2d014eb595037c0618b15e81fc` | [#89](https://github.com/thkx/loom/pull/89) | OPEN | Draft | `fix/atomic-workspace-job-claims-v1` |
| `fix/reconcile-terminal-job-guard-v1` | `8b069aacf973ffd8a54422064f9d514311e72339` | [#82](https://github.com/thkx/loom/pull/82) | OPEN | Draft | `fix/worker-cancellation-status-v1` |
| `fix/resume-cross-process-ownership-v1` | `6564eb78b70c90a9c018a0d0dc4816acf1b4c43d` | [#90](https://github.com/thkx/loom/pull/90) | OPEN | Draft | `fix/queue-claim-execution-handoff-v1` |
| `fix/resume-lock-release-error` | `7c9c93ab4a6761b2cf97bb895a2bd8ed8e46619f` | [#43](https://github.com/thkx/loom/pull/43) | OPEN | Draft | `main` |
| `fix/resume-workspace-auth-before-recovery-v2` | `195e2da32a27466a20e37bae3fb533c3225df44f` | [#88](https://github.com/thkx/loom/pull/88) | OPEN | Draft | `fix/atomic-workspace-job-claims-v1` |
| `fix/resume-workspace-before-recovery-v1` | `fb4827d4079b1e6bf9b8ef9dc29dcabc1eb14098` | [#86](https://github.com/thkx/loom/pull/86) | OPEN | Draft | `fix/workspace-scoped-job-history-v1` |
| `fix/stale-steer-failure-fencing` | `edafa640e05d6be20e03c6f81a9f6d54cc04e195` | [#113](https://github.com/thkx/loom/pull/113) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `fix/tool-attempt-unknown-recovery` | `66c5ccf4e3bdbd24fa8f790ae3c10d624fe893cc` | [#37](https://github.com/thkx/loom/pull/37) | CLOSED | Draft | `main` |
| `fix/tool-attempt-unknown-recovery-clean` | `85b2d48075dc7d59cc4f683ecf072df06d86d776` | [#38](https://github.com/thkx/loom/pull/38) | OPEN | Draft | `main` |
| `fix/tool-attempt-unknown-recovery-final` | `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` | — | NO DIRECT HEAD PR | — | `—` |
| `fix/tool-error-diagnostic-output` | `a68631b5d2e03b2b51df9aac661cc9824fb65f40` | [#102](https://github.com/thkx/loom/pull/102) | OPEN | Draft | `fix/local-exec-bounded-output` |
| `fix/tool-round-side-effect-serialization` | `1560ddc909e2a6001569954e014b951d1defdb27` | [#57](https://github.com/thkx/loom/pull/57) | CLOSED | Draft | `feature/tool-capability-discovery-v1` |
| `fix/tool-round-side-effect-serialization-v2` | `4bf45280737d222908a5325fe0824f69dedc6402` | [#58](https://github.com/thkx/loom/pull/58) | OPEN | Draft | `integration/multi-agent-runtime-20261210` |
| `fix/trace-export-privacy` | `af56fff2223b1b1b91cfa7847edcd8c7c06a232e` | — | NO DIRECT HEAD PR | — | `—` |
| `fix/trace-export-privacy-v2` | `460c14a3179d4369a73c7773a119ebf23a9b0662` | [#105](https://github.com/thkx/loom/pull/105) | OPEN | Draft | `feat/persist-job-trace-identity` |
| `fix/trace-file-permissions` | `c88f5692d1d53df4350ae6ef213d45e77b41fe18` | [#100](https://github.com/thkx/loom/pull/100) | OPEN | Draft | `docs/agent-observability-foundation-v1` |
| `fix/trace-jsonl-rotation` | `de80789170af66beaa7da1cd76e3247b788165f5` | [#103](https://github.com/thkx/loom/pull/103) | OPEN | Draft | `fix/local-exec-bounded-output` |
| `fix/trace-privacy-boundary` | `3e433c384abae95106f248d1815c580f40d7f1ee` | [#108](https://github.com/thkx/loom/pull/108) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `fix/worker-cancellation-status-v1` | `7fed77f4c5c1a72c0662f43b409251a0145289f3` | [#81](https://github.com/thkx/loom/pull/81) | OPEN | Draft | `feature/worker-lifecycle-tests-v1` |
| `fix/worker-graceful-shutdown-v1` | `a01987a8eecab1badfc51382c1e6b9223ea1a694` | [#85](https://github.com/thkx/loom/pull/85) | OPEN | Draft | `fix/workspace-scoped-job-history-v1` |
| `fix/workspace-scoped-job-history-v1` | `b35b796ff7c7e921e5aba9960d57a22692a80d6b` | [#83](https://github.com/thkx/loom/pull/83) | OPEN | Draft | `fix/reconcile-terminal-job-guard-v1` |
| `fix/workspace-scoped-queue-claims-v1` | `3640415dd4f428d39f0181547b24bcec2cb9aa2c` | [#84](https://github.com/thkx/loom/pull/84) | OPEN | Draft | `fix/workspace-scoped-job-history-v1` |
| `integration/artifact-read-search-on-pr29` | `7e78000b48281e024f99e83a89a9a0cfd2a64bd1` | [#123](https://github.com/thkx/loom/pull/123) | OPEN | Draft | `feature/raw-artifact-store-v1` |
| `integration/multi-agent-runtime-20261210` | `158c74cd2254358f90f14c7b26f0dd72aef8ec6b` | [#54](https://github.com/thkx/loom/pull/54) | OPEN | Draft | `main` |
| `integration/multi-agent-runtime-p0-verified` | `a77629644ed4eca5273c67d6b02a62012ea19471` | — | NO DIRECT HEAD PR | — | `—` |
| `integration/p1-diagnostics-verified-candidate` | `a83b322202c55e9ea53143e819474881f09a8a77` | [#118](https://github.com/thkx/loom/pull/118) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `integration/p1-tool-diagnostics-on-pr116` | `a83b322202c55e9ea53143e819474881f09a8a77` | [#117](https://github.com/thkx/loom/pull/117) | CLOSED | Draft | `feat/eventlog-trace-correlation` |
| `integration/pr54-pr106-review-candidate-31` | `f705b02b3346451e7438e40b4bded2127df2c8ab` | [#115](https://github.com/thkx/loom/pull/115) | CLOSED | Draft | `feat/eventlog-trace-correlation` |
| `integration/pr54-pr106-review-candidate-32` | `a77629644ed4eca5273c67d6b02a62012ea19471` | [#116](https://github.com/thkx/loom/pull/116) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `integration/reliability-mainline-20261210` | `e611f645ac0cd33046d83de2dfd80afdf597de5b` | [#44](https://github.com/thkx/loom/pull/44) | OPEN | Draft | `main` |
| `integration/runtime-artifact-v1-stack` | `183601a6d0005e288f4af9ce38bd11ca7e482545` | [#126](https://github.com/thkx/loom/pull/126) | OPEN | Draft | `test/executor-host-runtime-acceptance` |
| `integration/runtime-artifact-v1` | `8c5a5a3e5199af09e41d3eb9eb8b3d90b2bb4eaf` | [#125](https://github.com/thkx/loom/pull/125) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `integration/runtime-memory-index-convergence` | `2bf172e00e4ac21cced6e7a94bc4bb5250dc9174` | [#124](https://github.com/thkx/loom/pull/124) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `integration/validate-pr54-into-pr106` | `8f143e07175ccdbf5a049d454ba7dddb16696cf9` | — | NO DIRECT HEAD PR | — | `—` |
| `main` | `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` | — | MAIN | — | `—` |
| `ops/independent-validation` | `c7d1cfcb36fe08a85130892c63fa4ccc2f8c87b5` | [#26](https://github.com/thkx/loom/pull/26) | OPEN | Draft | `main` |
| `release/interview-mvp` | `5d3c5ee29e90c628b564f77a6853d14098f15302` | [#41](https://github.com/thkx/loom/pull/41) | OPEN | Draft | `main` |
| `research/raw-memory-encryption-design` | `9658e44e04b68d5e78fc53e26dd7b753f266c890` | [#5](https://github.com/thkx/loom/pull/5) | OPEN | Draft | `main` |
| `research/sqlcipher-poc` | `6ca5098c9dd3e88082648e1173c7341f060554b1` | [#7](https://github.com/thkx/loom/pull/7) | OPEN | Draft | `main` |
| `research/vault-encryption-poc` | `cd62244f3cf2dcc9a8240b649b419d0dc3386d21` | [#6](https://github.com/thkx/loom/pull/6) | OPEN | Draft | `main` |
| `test/browser-dynamic-delegation-v1` | `db2b3bcbf86101c53946f91545e97cbb6b642a16` | [#98](https://github.com/thkx/loom/pull/98) | OPEN | Draft | `test/browser-single-agent-execution-v1` |
| `test/browser-single-agent-execution-v1` | `2db1325d9d6b7ae4bafdffc7f1b9a143facdaf6e` | [#97](https://github.com/thkx/loom/pull/97) | OPEN | Draft | `feature/execution-final-report-v1` |
| `test/dag-plan-partial-write` | `865b749f1d13224c010e194f789e2112760a626b` | [#35](https://github.com/thkx/loom/pull/35) | OPEN | Draft | `main` |
| `test/executor-host-runtime-acceptance` | `215a6a81b756ef2eee27f81589f26ef141c21499` | [#122](https://github.com/thkx/loom/pull/122) | OPEN | Draft | `fix/executor-process-tree-cancellation` |
| `test/memory-retrieval-evaluation` | `e4ee96bc10c1c9078c3d2425ea0e0ff25d6a84d1` | [#39](https://github.com/thkx/loom/pull/39) | OPEN | Draft | `main` |
| `test/p0-terminal-execution-view` | `f8156d87127a12e1151c099a4e87520921a64bbc` | [#114](https://github.com/thkx/loom/pull/114) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `test/playwright-first-run-onboarding-v1` | `805c39529d33dd892a288cb94b6f5a330fdfa287` | [#95](https://github.com/thkx/loom/pull/95) | OPEN | Draft | `feature/provider-settings-runtime-ui-v1` |
| `test/queue-worker-app-acceptance` | `292f5216e8c9b2c36f828c29f342c803eb361460` | [#121](https://github.com/thkx/loom/pull/121) | OPEN | Draft | `fix/executor-process-tree-cancellation` |
| `test/resume-cross-process-ownership-v1` | `41f668288d0c8dc678a9c2bde6675c6f485be761` | — | NO DIRECT HEAD PR | — | `—` |
| `test/sqlite-job-end-concurrency` | `181b8fce0f1d663878bc766507deda2448ef4025` | [#110](https://github.com/thkx/loom/pull/110) | OPEN | Draft | `feat/eventlog-trace-correlation` |
| `test/sqlite-legacy-session-event-migrations` | `0c61bfa4f87e93b995c550630073d46dec66b588` | [#107](https://github.com/thkx/loom/pull/107) | OPEN | Draft | `feat/eventlog-trace-correlation` |

## Current disposition

- Main remains at `e3239da99c1c945ff3bfe64a32d4057bb9f6106f` in this snapshot.
- No PR was merged or closed as part of creating this ledger.
- The 9 non-main branches without a matching PR head need ancestry/tree classification before any retirement decision.
- The 18 closed-unmerged PRs remain retained as historical provenance until their changes are confirmed present or explicitly rejected. The 4 merged PRs must be treated as merged history, not pending work.


## Focused classification of the nine non-main branches without direct PR heads

Compared branch tips against the cumulative Runtime/Artifact candidate and inspected source/test files where the diff showed distinct work. This is a content disposition, not branch deletion authorization.

| Branch | Evidence | Disposition |
|---|---|---|
| `docs/loom-progress-ledger-20261209` | 37 commits ahead of old main, 1 unique file: `docs/PROJECT_PROGRESS.md`; diverges from current candidate history | Historical progress documentation. Preserve; reconcile its useful facts into the current master plan if still current. Not product code. |
| `feature/runtime-agent-tool-injection` | 2 unique commits; adds `buildAgentWithExtraTools` and two focused tests. Current candidate contains that method and both original tests plus additional delegation/resume coverage. | Semantically represented by current candidate; retain branch as provenance until PR #126 final acceptance. |
| `fix/execution-view-privacy-boundary` | Branch tip is an ancestor of the cumulative candidate. | Already included through ancestry; no separate port needed. |
| `fix/index-session-event-job-ownership` | Distinct historical implementation of indexed session-event ownership and import validation; candidate has newer bounded/indexable ownership predicates, prepared append + trace fields, and expanded archive/import checks. | Superseded by candidate implementation, not byte-for-byte merged. Audit found its standalone `TestExportWorkspacePreservesArchiveExecutionMode` was absent; restored that regression test to PR #126 in commit `54ef768623e7f34f4995550d4708e3d6d8b2b49c` (then formatted in `183601a6d0005e288f4af9ce38bd11ca7e482545`). |
| `fix/tool-attempt-unknown-recovery-final` | Exact same SHA as the main baseline recorded in this snapshot. | Ref alias of baseline; no unique work to port. |
| `fix/trace-export-privacy` | Two unique commits changing trace sanitization/export. Candidate trace implementation has trace/span IDs, bounded scalar attributes, direct-map sanitization, exporter panic isolation, and broader privacy tests. | Superseded by the stronger candidate implementation/tests; retain as provenance. |
| `integration/multi-agent-runtime-p0-verified` | Exact same SHA as PR #116 head. | Duplicate ref to a PR-owned candidate; track PR #116 and cumulative integration, not a second independent branch. |
| `integration/validate-pr54-into-pr106` | Adds only `.github/scripts/restore_steer_guard.py` and a dedicated integration workflow; based on PR #106 head. | Validation/provenance tooling, not product runtime code. Preserve as audit evidence; do not merge its workflow into product CI without a separate decision. |
| `test/resume-cross-process-ownership-v1` | Branch tip is an ancestor of the cumulative candidate. | Already included through ancestry; no separate port needed. |

### Open verification notes

- The archive execution-mode export regression test was restored to PR #126. Its first CI attempt correctly failed the formatting gate; the formatting correction is commit `183601a6d0005e288f4af9ce38bd11ca7e482545`. Wait for the exact-head rerun before considering this restored test validated.
- This closes the content-classification pass for the nine no-direct-PR refs at the branch/test level. It does not mean all 126 PR branches have undergone semantic review.


## Latest candidate verification addendum (2026-12-15 15:42 UTC)

- PR #126 head: `183601a6d0005e288f4af9ce38bd11ca7e482545`.
- Host Runtime run `49579023289`: both Linux Bubblewrap and macOS Seatbelt SUCCESS on this exact head.
- Standard CI run `49579023178`: still in progress at this snapshot; merge-tree audit job SUCCESS; formatting correction is included. Do not mark full CI complete until Go checks, race tests, Chromium E2E, and remaining cross-builds finish.
- Previous SHA `54ef768623e7f34f4995550d4708e3d6d8b2b49c` failed the gofmt gate only; the Host Runtime run on that SHA passed. That SHA is superseded by the formatted head above.


## Closed-PR semantic audit follow-up (2026-12-15)

The following closed-unmerged PRs received a source/test-level comparison against PR #126. Their branches remain preserved; ported means relevant behavior and regression coverage are present in the candidate, not that the historical PR was merged.

| Historical PR | Source finding | Candidate disposition |
|---|---|---|
| #57 tool-round side-effect serialization | Historical patch requires explicit ReadOnly for parallel execution; unknown and non-read-only tools serialize even when policy says Allow. Candidate had retained only Confirm/Irreversible checks. | Missing behavior restored in PR #126 kernel/session/loop.go; regression tests cover serial side-effecting tools and concurrent explicitly read-only tools. |
| #117 incomplete-tool diagnostics | Candidate already retains diagnostic output when a tool returns an error, logs it with completed=false, and includes TestExecToolPreservesDiagnosticsWhenOutcomeIsUnknown. | Already semantically represented; no additional port needed. |
| #8 workspace session-event retention | Candidate already had transactional workspace-scoped retention storage, including active/resumable-job protection and projection cleanup, but CLI dispatch and operator-facing documentation were absent. | Added loom memory prune-events with dry-run default and explicit -apply, a CLI regression test for dry-run/workspace scope/projection cleanup, and documented the scope boundary in docs/MEMORY_RAW_RAG.md. |

### Latest candidate work and verification

- PR #126 added the #57 serialization fix in commit 30f6cfaea1234cedd27f64e7d36872cdbe9091d4; concurrency regression coverage was added and then gofmt-corrected. Latest head at this ledger update: 8fa1ce03f9738732c0b211c51de11e9fe302b694.
- PR #126 also ports the #8 retention CLI/docs/tests in commits b4ed5af2385ccffcb3d3ec84455a27fbdab4c9b4, 619d836acb01ca9bcb57e8dd3df5fd1e0dbc7f78, 1084d899b05b83d3cda323babf7e3a61642d4c89, and follow-up formatting/line-break corrections 554962c65ebe70fe04b5e1689e5d5c18c323fb11 and 18f93026f4a88b9f80578b4a770d69c3878dd764.
- CI run 49581536131 on intermediate head 18f93026f4a88b9f80578b4a770d69c3878dd764 caught gofmt differences in the new tool-concurrency test. That intermediate head is superseded.
- Current exact-head CI run 49581737364 and Host Runtime run 49581737323 are in progress for 8fa1ce03f9738732c0b211c51de11e9fe302b694. The merge-tree audit job in CI has passed; other checks have not yet completed.
- This is a focused audit of three more closed PRs, not completion of the 18 closed-unmerged PR review or the 126-PR semantic audit. No PRs were merged/closed and no branches were deleted.


### Verification refresh after formatting corrections

- The intermediate CI run 49581737364 was on exact head 8fa1ce03f9738732c0b211c51de11e9fe302b694 and failed the changed-Go-file gofmt gate for spacing/blank-line differences in the three newly changed Go files. Host Runtime run 49581737323 passed both Linux Bubblewrap and macOS Seatbelt on that intermediate head.
- Formatting and CLI usage-line corrections were committed sequentially; current PR #126 head is 4ba53311d516344e74350367d20a361dcb63c782.
- Exact-head Standard CI run 49582391132 is queued; exact-head Host Runtime run 49582391284 has Linux Bubblewrap in progress and macOS Seatbelt queued. No exact-head pass is claimed yet.


### Delegation contract lineage check (closed PRs #45, #48, #49, #50)

- The historical PR family introduces a versioned parent/child delegation contract, durable child execution records, validated terminal reports, and model-issued tool-call identity propagation.
- The current PR #126 candidate contains the delegation contract package, SQLite delegation persistence, API context accessors, API context tests, and session tool-context propagation tests. The inspected candidate files include plugins/orchestrate/delegation/contract.go, plugins/store/sqlite/delegations.go, kernel/api/context_test.go, and kernel/session/tool_context_test.go.
- This is a first-pass family-level presence check. It does not yet establish that every historical edge-case assertion across all four PR diffs is preserved; detailed assertion-by-assertion review remains open.

### Current exact-head CI progress

- PR #126 exact head: 4ba53311d516344e74350367d20a361dcb63c782.
- Standard CI run 49582391132: formatting SUCCESS, Vet SUCCESS, merge-tree audit SUCCESS, five platform cross-builds completed successfully; race tests, Chromium E2E, and linux-arm64 were still running at the last poll.
- Host Runtime run 49582391284: Linux Bubblewrap SUCCESS; macOS Seatbelt still queued at the last poll.


### Unknown tool outcome recovery lineage check (closed PR #37)

- The historical #37 behavior is present in the current PR #126 candidate: durable tool-attempt-start events, replay reporting of unknown tool attempts, fail-closed handling for malformed/unreadable history, and regression tests for unknown outcomes and no automatic retry. Inspected candidate files include kernel/eventlog/replay.go, kernel/session/tool_attempt_test.go, plugins/orchestrate/dag/unknown_tool_recovery_test.go, and the executor replay path.
- Disposition: semantically represented in the candidate; no separate port required in this pass. Detailed assertion-level comparison of every historical #37 test remains part of the broader audit.

### Latest verification poll

- Exact-head PR #126 SHA remains 4ba53311d516344e74350367d20a361dcb63c782.
- Standard CI run 49582391132: formatting, Vet, merge-tree audit, Chromium browser E2E, and all six cross-builds SUCCESS; race detector still in progress and command builds pending.
- Host Runtime run 49582391284: Linux Bubblewrap SUCCESS; macOS Seatbelt still queued.


## Additional closed-unmerged PR semantic audit (2026-12-15)

### PR #115 — PR54/PR106 integration candidate

- Compared the full patch's added regression-test names against PR #126. All 14 added tests are present in the candidate, covering atomic Steer rejection for running affected steps, dependency revalidation before claim, generation transitions, fresh generation-specific replay sessions, completed/cancelled Resume behavior, workspace ownership, persistence rollback, in-flight agent-call protection, and SQLite reset atomicity.
- The candidate's relevant DAG, Resume, Steer, reconciliation, and SQLite files contain the matching test coverage. Disposition: semantically represented; no new port identified in this pass.

### PR #33 — terminal Job persistence errors

- The candidate contains the shared `finishJob` path and uses it for single-agent execution, DAG planning/execution, and Resume terminal outcomes.
- All three historical regression tests are present: terminal persistence failure reaches the caller; simultaneous execution and persistence errors remain discoverable via `errors.Is`; execution failure is still returned when persistence succeeds.
- Disposition: semantically represented; no additional port needed.

### PRs #15–#22 — Memory Import CLI lineage

- The eight closed PRs are iterative/stacked variants of the same workspace-scoped Memory Import CLI change, not eight independent features. Their repeated CLI dispatch and end-to-end import test are present in PR #126.
- Candidate also includes subsequent bounded-import protections: 512 MiB archive spool cap, 8 MiB per-record cap, one-million-record cap, and regression coverage for size-limit rejection. These protections are beyond the initial repeated CLI patch.
- Disposition: lineage consolidated as one feature family; do not count these duplicate PRs as eight separate missing capabilities.

### Current exact-head CI status (last poll)

- PR #126 exact code head remains `4ba53311d516344e74350367d20a361dcb63c782`.
- Standard CI run `49582391132`: format, Vet, Chromium E2E, merge-tree audit, and six cross-builds passed; Race Detector still in progress, Build Commands pending.
- Host Runtime run `49582391284`: Linux Bubblewrap passed; macOS Seatbelt queued.
- This audit covers PR #115, #33, and the #15–#22 Memory Import family in addition to the earlier focused checks. The full repository-wide 126-PR semantic audit is not complete.


## Delegation contract family — superseding-PR lineage and assertion-level review (2026-12-16)

The earlier family-level note is now refined using the actual supersession chain:

- PR #45 was explicitly superseded by #46 (same contract implementation on a main-based branch).
- PR #48 was explicitly superseded by #46; its richer temporary-Agent/task-budget contract was not the final selected contract. PR #46's bounded Plan/Task/Report contract is the authoritative continuation, so the eight PR #48-only `Task.Validate` tests are not missing candidate tests; they belong to the superseded alternate contract shape.
- PR #49 was explicitly superseded by #50, and #50 explicitly superseded by #51 (clean main-based ToolCallID propagation).
- PR #46 adds graph validation, atomic durable delegation plan persistence, stable child Job identity/materialization, workspace inheritance and fail-closed recovery. Its 15 added regression tests (4 contract, 3 graph, 8 SQLite lifecycle/recovery) are all present by exact test-name match in PR #126 at `4ba53311d516344e74350367d20a361dcb63c782`.
- PR #51's API context-isolation and session-level JobID/ToolCallID propagation tests are present in the candidate.
- PR #50's reintroduced contract implementation and SQLite persistence tests are also represented; the later #46 main-based branch is the stronger authoritative lineage and includes the additional graph/recovery assertions.

Disposition: delegation contract provenance and historical regression-test inventory are now reconciled against the superseding PRs, not just the initially closed PRs. No confirmed missing test from the selected #46/#51 lineage was found. This is source/test equivalence, not live multi-Agent execution acceptance. PRs #46 and #51 remain open source PRs and are not closed or merged by this review.

Exact-head CI remains unchanged: Standard run `49582391132` Go checks still in progress (race detector had not completed at last poll); Chromium E2E, merge-tree audit, six cross-builds passed. Host run `49582391284`: Linux Bubblewrap passed; macOS Seatbelt queued. PR #126 and main remain unmodified by this documentation-only audit.


## Open PR event-log, trace privacy, and SQLite reliability audit (2026-12-16)

Compared source patches and added regression-test names for open PRs #105, #107–#111 against PR #126 code head `4ba53311d516344e74350367d20a361dcb63c782`:

- #109 duplicate tool attempt-start/result and start-after-result rejection: all three added replay tests are present. The candidate retains orphan starts as unknown outcomes/fail-closed recovery.
- #111 empty/duplicate model tool-call ID rejection: both added replay tests are present; the candidate rejects ambiguous IDs before replay's ID-keyed correlation state is built.
- #110 concurrent JobEnd terminal-write single-winner test: present in candidate SQLite lifecycle tests.
- #107 legacy session-event migration idempotency and operator-repair retry tests: both present.
- #105 trace privacy baseline is explicitly incorporated by #108; #108's own PR description says it contains the #105 filtering/safe-error behavior plus exporter panic isolation and fallback-ID behavior. Candidate has the privacy tests, API/finalization sanitization, bounded scalar values, stable error classes, exporter panic recovery, active SpanID and unique fallback-ID behavior.

Disposition: no missing regression test was found in these six PRs. #108 is the consolidated privacy lineage; do not port #105 and #108 as separate implementations. These are source/test-level checks; exact runtime behavior still depends on current-head CI and real operational acceptance.


## Open PRs #119–#121 acceptance/reliability reconciliation (2026-12-16)

Compared the selected open-PR patches with PR #126 current code head `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #119 MCP duplicate server registration: both `TestManagerRejectsDuplicateServerNameAndClosesNewConnection` and `TestManagerConcurrentDuplicateRegistrationHasSingleWinner` are present; duplicate registration preserves the original live connection and closes the rejected new client.
- #120 sandbox process-tree cancellation: `TestExecutorCancellationKillsDescendantProcesses` is present in both Bubblewrap and Seatbelt test suites; the implementation kills the process group on cancellation.
- #121 queued Worker through App: `TestQueueWorkerRunsReservedJobThroughAppAndPersistsModelResult` is present. It covers SQLite reservation, Worker claim/lease, `App.RunReservedTaskWithLease`, deterministic model invocation, durable result/session events, and clean Worker shutdown.

A formatting gate on intermediate code head `43cb315e2399d0448b1f9687914e5b44bf685988` correctly caught literal patch `+` prefixes in the newly ported #121 test. Those 133 prefixes were removed in commit `de752c303de83eef3652fd58c06ea3f90a207fd9`; direct raw-file verification confirms no leading patch markers remain. The new exact-head CI `49585136510` now passes formatting and has Vet/race/browser/cross-build jobs running; Host Runtime `49585136488` has Linux Bubblewrap running and macOS Seatbelt queued. No final pass claimed yet.


## Open PRs #113, #114, #118 follow-up regression reconciliation (2026-12-16)

Compared selected PR patches to current PR #126 code head `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #113 stale Steer failure fencing: `TestLateGenericErrorBlocksSteeredGeneration` is present. It protects against a late generic provider error after an earlier external side effect, not only explicit unknown-tool errors.
- #114 execution terminal view privacy/bounds: all three tests are present (`TestHandleExecutionPageKeepsFailureDetailsPrivate`, `TestHandleExecutionPageRendersBoundedFinalReport`, `TestExecutionPageShowsBlockedChildStatusWithoutPrivateReport`).
- #118 bounded tool diagnostics: `TestExecToolPreservesDiagnosticsWhenOutcomeIsUnknown` and its implementation are present; this is the same diagnostic lineage already checked via #117/#102, not a second independent port.

No missing test was found in this subset. This remains source/test comparison; the current-head CI is still running.


## Open PRs #100–#104 observability and local execution lineage (2026-12-16)

Compared patches and added regression-test names against PR #126 code head `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #100 trace file privacy: all 4 setup/close/permission tests present; setup disables stale exporters on failure and trace files are mode 0600.
- #101 bounded local command output/cancellation: bounded-buffer, stdout/stderr, prompt cancellation and descendant-process tests present; implementation retains bounded output while draining streams and terminates Unix process groups.
- #102 diagnostic output after unknown tool outcome: test and implementation present; same lineage as #117/#118.
- #103 bounded JSONL rotation: all 5 rotation tests plus large-span exporter bound test present; CI uses `playwright install chromium` without the redundant `--with-deps` install path.
- #104 durable Job TraceID: all 5 trace identity/resume tests present; workflow includes `feat/**` branch trigger.

No missing regression test or behavior from these selected patches was found in this pass. This is source/test equivalence, not a claim that every OS runtime or real Provider scenario has passed. Exact-head CI `49585136510` currently has format/Vet and six cross-builds passed, race and browser E2E running, command build pending; Host Runtime `49585136488` Linux Bubblewrap passed and macOS Seatbelt queued.


## Open PRs #92–#99 Workspace UI, provider settings, browser E2E, and observability plan (2026-12-16)

Compared patches and candidate source at `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #92 Home goal entry and durable browser submission: all 7 handler/loopback lifecycle tests are present, including form validation, redirect, queue-to-Worker execution, and history.
- #93 protected local provider configuration: all 4 config persistence/validation/secrecy tests are present.
- #94 runtime provider settings UI: all 8 modelconfig/manager and 5 settings-page security/behavior tests are present; candidate supports local runtime updates, environment override protection, secret non-echo, and candidate connection testing.
- #95 first-run browser onboarding: Playwright config/dependencies and browser flow are present in candidate CI.
- #96 durable final execution report: all 3 report/refresh/UTF-8-bounds tests are present; report is sourced from durable parent Job result and excluded from public JSON projection.
- #97 single-Agent browser lifecycle and #98 dynamic delegation browser lifecycle: both corresponding browser scenarios are present in `tests/browser/first-run.spec.js`.
- #99 observability architecture baseline: `docs/AGENT_OBSERVABILITY.md` and the related execution console documentation are present.

No missing core behavior/test was found in this UI/onboarding subset. These are browser-test definitions and CI evidence, not manual user acceptance of the product UI. Current exact-head CI `49585136510`: formatting/Vet, merge-tree, six cross-builds, and Chromium browser E2E passed; race test still running, command build pending. Host Runtime `49585136488`: Bubblewrap passed, Seatbelt queued.


## Open PRs #85–#91 Worker, queue, workspace recovery, and cross-process ownership (2026-12-16)

Compared selected patches against PR #126 candidate `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #85 graceful shutdown: `TestWorkerShutdownDrainsRunningJobWithoutCancellingIt` present; shutdown drains claimed work without cancelling the active execution.
- #86/#88/#89 workspace-safe recovery: #86's narrower workspace-before-recovery case is superseded by the broader #88/#89 coverage. All #89 recovery authorization tests are present: foreign workspace, unscoped workspace Job, lookup failure, authorization-before-recovery, legacy unscoped Job, mismatch, and queued Job rejection. Candidate additionally has explicit `TestResumeRejectsForeignWorkspaceBeforeRecoveryMutation`.
- #87 workspace-scoped queue claims and worker concurrency: all seven added tests present, including atomic single-winner claim and different-workspace isolation.
- #89 claim-to-execution ownership handoff: the lock-before-start test `TestRunReservedTaskAcquiresLockBeforeStartingClaimedJob` is present in `app_task_id_test.go`; candidate also has Worker lease-before-claim and finalization rollback tests.
- #90 cross-process Resume/Worker ownership: all six subprocess/lease recovery tests are present across the two cross-process test files.
- #91 bounded Worker timeout: all three timeout/cancelled-context tests are present.

No confirmed missing regression test in this lineage. The #86 test is not treated as missing because the later #88/#89 tests assert the same authorization-before-recovery invariant with broader failure cases. Exact-head CI `49585136510`: format/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.


## Open PRs #78–#84 queue lifecycle and workspace boundary reconciliation (2026-12-16)

Compared selected patches against PR #126 candidate `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #78 jobs/execution pages: all 3 jobs-page and execution refresh tests present.
- #79 browser-submitted Job through Worker/history: end-to-end integration test present.
- #80 Worker error and cancellation behavior: runner-error and pre-cancelled-queue tests present. The historical `TestWorkerCancellationDrainsRunningJobAndDoesNotRetry` is intentionally superseded: the old test expected Worker shutdown to cancel active execution and mark it failed, while the selected lifecycle contract detaches claimed work from service cancellation and drains it; current tests `TestWorkerBoundsConcurrencyAndDrainsOnCancel` and `TestWorkerStopsIntakeAndDrainsClaimedJobOnShutdown` cover the replacement semantics. No automatic retry is introduced.
- #81 distinct cancelled terminal status test present.
- #82 terminal single-Agent tool reconciliation rejection test present.
- #83 unscoped App and job-history workspace isolation tests present.
- #84 configured-workspace queue filtering and worker claim tests present.

Disposition: no confirmed missing current-contract behavior in this subset; one old cancellation assertion is explicitly superseded by the later graceful-drain contract, not silently dropped. Exact-head CI `49585136510`: formatting/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.


## Open PRs #70–#77 usage/privacy, durable queue submission, and job history (2026-12-16)

Compared patches with PR #126 candidate `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #70 execution observability/privacy baseline: all added test assertions are represented. `TestExecutionPageRefreshesOnlyRunningJobs` evolved to `TestExecutionPageRefreshesOnlyActiveJobs` as queued/claimed states were introduced; workspace isolation and classifier usage tests are present in the App execution-view suite. Provider usage parsing, safe summaries, public projection privacy, loopback request guards, and verifier usage persistence are present.
- #71 caller-reserved Job ID validation and durable direct Job lifecycle tests present.
- #72 durable queue reservation/atomic claim/FIFO listing/recovery availability tests present.
- #73 reserved Job completion without reinserting duplicate row test present.
- #74 Worker concurrency/drain, panic handling, Agent selection persistence, and failed-running lifecycle tests present.
- #75 worker startup/listener integration is represented in current `cmd/loom/main.go` and operations flow; no independent regression test in the patch.
- #76 submission handler durability, method/payload validation, and queue-failure non-acknowledgement tests present.
- #77 bounded job history and metadata-only list tests present.

No missing behavior/test found in this subset. One test name change is an intentional lifecycle expansion from running-only to all active states, not lost coverage. Exact-head CI `49585136510`: format/Vet, browser E2E, merge-tree, six cross-builds passed; race running, command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued.


## Open PRs #62–#69 execution view, CLI inspection, and usage accounting (2026-12-16)

Compared patches with PR #126 candidate `de752c303de83eef3652fd58c06ea3f90a207fd9`:

- #63 D1 read-only execution projection: all 6 core Builder/App/SQLite regression tests are present; candidate has additional trace correlation and privacy coverage.
- #64 `loom status` offline CLI: not present in candidate (`cmd/loom/main.go` has neither `status` nor `inspect`, and no `cmd/loom/status.go`). The newer authenticated `/ui/execution` and `/ui/jobs` views cover interactive use, but they are not an offline CLI substitute. Record as a deliberate unresolved capability gap; do not claim it is ported.
- #65 authenticated `GET /execution?job=` endpoint: route and all 4 tests are present in the newer `executionview` implementation; response uses an explicit sanitized projection.
- #66 D3 execution-console design: `docs/EXECUTION_CONSOLE_UI.md` exists and the execution page/jobs history are implemented; current UI exceeds the design-only scope.
- #67 model usage event logging and privacy: all relevant tests are present, including final summary usage, provider usage parsing, aggregate parent/child accounting, unavailable-metric handling, and private content omission.
- #68 per-call SQLite usage accounting/callback: not fully ported. Candidate still has the legacy `RecordUsage` signature and legacy usage columns, and Router `OnUsage` remains the old `(route, model, in, out, cost)` callback; there is no durable cache-availability/provenance migration or estimated flag callback. However, the current execution UI derives token/cache/reasoning totals from durable Session Event Log usage records and correctly treats missing provider metrics as unavailable. Therefore the user-visible token/cache requirement is covered by the newer EventLog path, while per-call SQL cost/estimated provenance is not. Do not reintroduce a second usage ledger solely to duplicate existing event facts; retain per-call cost/provenance as a separately justified future requirement.
- #69 bounded `/executions` JSON list and legacy SQL execution view: the exact JSON list endpoint is not present. Browser job history provides a bounded workspace-scoped list, and `/execution?job=` provides the newer richer read-only view. Treat browser behavior as superseding the UI need, but preserve the JSON list endpoint as an API capability gap if external API consumers become a requirement.
- #62 read-only `loom inspect` CLI is likewise absent; the later #64 `status` CLI lineage is also absent. `OpenReadOnly` is not present. This is grouped with the offline inspection gap above.

Important distinction: the current execution page's cache totals are sourced from persisted Session Event Log `Usage` fields, not from the legacy `usage` SQL table. The SQL table exists but its old write API is not wired to Router. No source-level claim is made that per-call SQL aggregates are live.

Exact-head CI `49585136510` remains in progress: format/Vet, browser E2E, merge-tree, six cross-builds passed; race detector running and command build pending. Host `49585136488`: Bubblewrap passed, Seatbelt queued. No PR/main merge.


## Open PRs #55–#61 capability discovery, tool contracts/concurrency, and D1 view (2026-12-16)

Compared selected patches against PR #126 current code head `25d7005844da1e18b88063a8c6beee868f705777`:

- #55 parent Agent `list_agents` capability catalog: NOT present. Candidate's delegation runtime validates that an Agent is registered, but parent has no invocation-scoped tool to discover registered Agent names/descriptions and per-Agent allowlisted tools. This is a real outstanding Multi-Agent usability gap, not considered superseded. Keep #55 as a high-priority integration candidate after this audit slice; do not silently omit it.
- #56 JSON Schema tool-input contract: all 9 added validator/session regression tests are present, including local `$ref`, remote/invalid schema rejection, cache concurrency, validation before approval/execution, and model correction path.
- #58 explicit read-only concurrency contract: both serializes-non-read-only and concurrent-read-only tests are present; the current production rule remains conservative.
- #59 bounded parallel tool execution: bounded batch/order test and App concurrency-budget test are present. The shared final-summary usage test is present as well.
- #60 dynamic orchestration design: current `docs/DYNAMIC_ORCHESTRATION.md` and the newer master plan retain the same no-second-writable-workflow-state direction; the execution view has since been implemented.
- #61 early D1 execution-view branch: superseded by the newer `plugins/orchestrate/executionview` + App/SQLite implementation from #63. Current view tests cover parent-event ordering, malformed payload/order, missing child without fabricated success, reserved child, workspace isolation, and privacy. The older #61 implementation's exact test names are not carried verbatim; semantic parity for its remaining edge assertions remains part of the later focused view audit.

## Race test correction (2026-12-16)

Exact-head CI on intermediate SHA `de752c303de83eef3652fd58c06ea3f90a207fd9` failed only because `TestExecAllStopsQueuedCallsAfterUnknownOutcomeAndWaitsForSiblings` waited for a sibling tool that could never start: all three synthetic tools were not marked `ReadOnly`, so the production safety rule correctly serialized them. Fixed the test fixtures (not production code) to explicitly declare the three synthetic tools read-only in commit `25d7005844da1e18b88063a8c6beee868f705777`. New exact-head Standard CI `49587952160` and Host Runtime `49587952059` are running; no result claimed yet.


## Open PRs #51–#53 invocation-scoped tools, Job snapshots, and trusted tool context (2026-12-16)

Compared patches with PR #126 candidate `16278cb9ff9844e4a7c8c4446f3bc2b145ea8397`:

- #51 trusted ToolCallID context propagation: both tests are present (`TestToolCallIDContext`, `TestExecToolPropagatesJobAndToolCallIdentity`).
- #52 durable Job result snapshots: all five added tests are present; candidate also has later terminal-state immutability and resumed-failure completion coverage.
- #53 invocation-scoped Agent tools: both tests are present; later #55 collision protection is not present, and #55's `list_agents` capability catalog remains an open integration gap.

No missing behavior from #51–#53 identified in this pass.

Current code head is `16278cb9ff9844e4a7c8c4446f3bc2b145ea8397`. Exact-head Standard CI `49588494054`: merge-tree and six cross-builds passed; Chromium E2E and race test running; command build pending. Host Runtime `49588494091`: Linux Bubblewrap passed; macOS Seatbelt queued.


## Delegation contract family #45–#50 assertion-level reconciliation (2026-12-16)

Compared the historical patches and test assertions with PR #126 candidate `16278cb9ff9844e4a7c8c4446f3bc2b145ea8397`:

- #45 contract basics: all 4 base Plan/Report tests are present.
- #46 durable delegation implementation: all 4 graph tests and all 13 SQLite persistence/recovery assertions are present. Candidate also adds `TestIsDelegatedChildJob` and later terminal-state/rollback coverage.
- #47 persistence lineage: reopen durability and duplicate task identity are represented by `TestDelegationExecutionsSurviveStoreReopen`, plan duplicate-ID validation, and idempotent/different-plan same-tool-call tests.
- #49 ToolCallID propagation: `TestToolCallIDContext` present.
- #50 combined contract/context/persistence stack: all 14 added tests are present across contract, SQLite, and session context suites.
- #48 temporary-Agent contract is NOT implemented as a feature. Its seven tests for reusable-vs-temporary selection, temporary tool allowlist, mandatory task budget/deadline, context references, and expanded report schema are absent. Current V1 contract deliberately retains `Task.Agent` as a registered Agent name and explicitly rejects non-zero `BudgetUSD` and `ContextRefs` because runtime enforcement/resolution is not implemented. This is an intentional V1 scope boundary, not an accidental regression; do not port the old contract wholesale without first designing enforcement for temporary Agent construction, tool isolation, budget/deadline, and context resolution.

The only currently actionable missing feature in this adjacent Multi-Agent set remains #55's safe `list_agents` capability catalog. It is a separate small additive capability; the #48 temporary-Agent contract remains deferred.
