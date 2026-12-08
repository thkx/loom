# RAW-RAG Artifact Capture：容量测量补充记录

> 日期：2026-12-07  
> 状态：合成基准证据；不冻结 V4 wire contract 或产品级资源上限。

本文记录 PR #9 分支的 SQLite BLOB、聚合读写、进程 RSS 与 WAL 生命周期测量。所有大 payload 均为确定性合成数据，不是真实用户 artifact corpus，也不代表生产 V4 exporter/importer 已实现。

## 1. 测试环境与解释规则

- 最近一次完整基准：GitHub Actions run [47789674815](https://github.com/thkx/loom/actions/runs/47789674815)，成功。
- PR head：`9d874a4ff313823a3f24201598c01bda85928185`；PR benchmark checkout 的 merge SHA：`c106b8e609d4c882a4e68546d04fb6758fe45c86`。
- Runner：GitHub-hosted Ubuntu 26.04、Linux amd64；CPU AMD EPYC 9V45 96-Core Processor（该 runner 实际分配 4 个 CPU）。
- Go：1.27.3；SQLite driver：`modernc.org/sqlite v1.33.1`。
- 常规基准使用 `-benchtime=10x -count=5`，下文报告五次样本中位数。
- 独立 RSS 测量对每个 benchmark group 分别启动一次 `go test`，使用 `-benchtime=1x -count=1`，外层由 `/usr/bin/time -v` 测量。每个进程中的 benchmark group 都依次运行 64 MiB 与 256 MiB 两种 fixture，因此 RSS 是该 group 进程的整体峰值，不能分摊为某一个 fixture 的 RSS。
- Go `B/op` 是 benchmark allocator 统计，不等于 RSS；RSS 也包括测试进程和 fixture 构建开销。两者均不能替代生产导入路径的端到端峰值内存测量。

## 2. 单个 SQLite BLOB driver microbenchmark

此组早期测量覆盖单个 4 MiB、16 MiB、64 MiB BLOB，fixture 在计时区外生成。每个 case 运行 10 次操作、五个样本。环境为 GitHub Actions hosted Linux amd64、Go 1.27.3、`modernc.org/sqlite v1.33.1`。

| Payload | Operation | Median time/op | Approx. throughput | Go bytes/op | Allocs/op |
| --- | --- | ---: | ---: | ---: | ---: |
| 4 MiB | Write | 8.60 ms | 488 MB/s | 306 B | 10 |
| 4 MiB | Read | 6.78 ms | 619 MB/s | 8.39 MiB | 17 |
| 16 MiB | Write | 38.40 ms | 437 MB/s | 306 B | 10 |
| 16 MiB | Read | 25.57 ms | 656 MB/s | 33.55 MiB | 17 |
| 64 MiB | Write | 155.40 ms | 432 MB/s | 306 B | 10 |
| 64 MiB | Read | 98.58 ms | 679 MB/s | 134.22 MiB | 17 |

该 driver/benchmark shape 的 BLOB 读取 Go 分配约为 payload 的两倍。写入 benchmark 的 Go 分配数很小，但不包括 SQLite/native allocations、非 Go allocator 管理的复制、page cache 或进程 RSS。此处是 driver microbenchmark，不覆盖 archive decode、private spool、事务 apply、并发导入或端到端失败清理。

## 3. 多 Blob 聚合读取

`BenchmarkArtifactBlobSQLiteAggregatePayload` 覆盖两个 fixture：4 × 16 MiB（总计 64 MiB）和 16 × 16 MiB（总计 256 MiB）。每次迭代在同一个 SQLite read transaction 中读取全部 BLOB，并将返回的 `[]byte` 保留到该次迭代结束；每个 BLOB 校验长度和 SHA-256。Fixture 生成和数据库预置在计时区外。

最近一次 run [47789674815](https://github.com/thkx/loom/actions/runs/47789674815) 的五次样本中位数：

| Fixture | Total payload | Median time/op | Approx. throughput | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| 4 × 16 MiB | 64 MiB | 86.37 ms | 776.97 MB/s | 134,223,003 B（约 128 MiB） | 112 |
| 16 × 16 MiB | 256 MiB | 370.19 ms | 725.12 MB/s | 536,888,352 B（约 512 MiB） | 414 |

此结果表明该保留策略的 Go 分配约为 payload 总量的两倍。它是刻意构造的多 Blob 同时驻留压力形状，不是推荐的生产导入实现；生产 preflight 不应保留所有 payload。

## 4. 多 Blob 聚合写入 Commit 与 Rollback

Commit benchmark 在一个 SQLite transaction 中依次写入多个 16 MiB BLOB 并成功 commit；Rollback benchmark 执行相同规模的事务写入后 rollback，并验证没有残留行。Payload 和 SHA-256 fixture 在计时区外生成。它们隔离 SQLite bind/write/commit/rollback 成本，不执行 archive decode、private spool、preflight 或生产 importer。

最近一次 run [47789674815](https://github.com/thkx/loom/actions/runs/47789674815) 的五次样本中位数：

| Operation | Fixture | Total payload | Median time/op | Approx. throughput | Go bytes/op | Allocs/op |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Commit | 4 × 16 MiB | 64 MiB | 152.78 ms | 439.24 MB/s | 2,364 B | 63 |
| Commit | 16 × 16 MiB | 256 MiB | 640.91 ms | 418.83 MB/s | 6,583 B | 219 |
| Rollback | 4 × 16 MiB | 64 MiB | 117.28 ms | 572.19 MB/s | 1,909 B | 59 |
| Rollback | 16 × 16 MiB | 256 MiB | 491.67 ms | 545.96 MB/s | 6,149 B | 216 |

Commit benchmark 结束时观测到的 DB 文件分别为 67,330,048 B 和 268,861,440 B；每次 commit 后采样到的最大 WAL 文件分别为 67,897,632 B 和 270,609,872 B。Rollback benchmark 结束后 DB 文件为 155,648 B，WAL 文件为 0 B。WAL 是 commit 后采样，不是事务写入过程中的连续峰值采样；这些数字不能证明磁盘峰值或配额上界。

此前 run [47788641941](https://github.com/thkx/loom/actions/runs/47788641941)（CPU 为 AMD EPYC 9V74）也测得 64/256 MiB commit 中位数 164.07/707.06 ms、rollback 中位数 185.41/752.07 ms。Runner CPU 与当前 run 不同，不应把两次结果当作严格性能回归。当前 run 的数据是最新同一 runner 下的对照结果。

## 5. 独立进程 RSS 测量

run [47789674815](https://github.com/thkx/loom/actions/runs/47789674815) 使用独立 `/usr/bin/time -v go test` 进程测量三个 benchmark group。每个 group 进程都执行 64 MiB 和 256 MiB 两种 fixture；下表的 RSS 是该组整个进程的 maximum resident set size，不是某个单独 payload 尺度的 RSS。

| Benchmark group | Fixture cases in process | Maximum RSS | Approx. MiB | Exit |
| --- | --- | ---: | ---: | ---: |
| AggregatePayload | 64 MiB + 256 MiB | 378,020 KiB | 369.2 MiB | 0 |
| AggregateWriteCommit | 64 MiB + 256 MiB | 312,052 KiB | 304.7 MiB | 0 |
| AggregateWriteRollback | 64 MiB + 256 MiB | 312,156 KiB | 304.8 MiB | 0 |

这些进程 RSS 包含 Go test 进程、benchmark fixture 构建及测试运行的内存，不是只对 SQLite 调用采样。读取进程保留多个 BLOB，因而它与逐个读取、逐个 apply 并释放 payload 的生产策略不同。不能据此推导生产 importer 的峰值 RSS，也不能将 RSS 数值转换成 V4 单 Blob 或 aggregate payload 上限。

## 6. WAL 快照压力测试

`TestArtifactWALSlowExportSinkAllowsConcurrentWriters` 在同一 run 中连续执行五次，全部通过。每次测试都观察到：

- 被阻塞的导出快照期间，64 次写入提交，每次 64 KiB；WAL 文件为 5,236,552 bytes。
- Checkpoint：`busy=1`、`log_frames=1271`、`checkpointed_frames=110`。
- 释放快照后的 checkpoint 恢复断言通过。

独立 WAL 测试进程的 maximum RSS 为 150,108 KiB（约 146.6 MiB），wall-clock 0.44 s，swaps 0，exit 0。该 RSS 属于约 4 MiB 并发写入/WAL 生命周期测试，不是聚合读取/Commit/Rollback 进程 RSS。

## 7. 结果解释与决策边界

1. 当前 SQLite driver 的 BLOB 读取会产生显著 Go 分配；多个 payload 同时保留时，分配随 aggregate payload 增长。
2. 生产导入应采用 private disk spool、无 payload 保留的 streaming preflight、同一 spool 重放和单个 SQLite transaction；apply 阶段也应避免把全部 payload 累积在内存。
3. 若 SQLite bind 必须接收完整 `[]byte`，生产路径仍至少需要容纳当前单个 BLOB 的完整字节及 driver/SQLite 复制；单 Blob 上限必须基于完整流程测量，而不是只看 archive reader buffer。
4. WAL 测试只证明特定被阻塞快照期间并发写入和 checkpoint 生命周期，不是大归档导入/导出的 WAL 容量曲线。
5. 当前所有规模数据来自 synthetic fixtures。没有真实 artifact corpus，因此没有 p50/p95/p99/max 用户数据分布。
6. 单 Blob、event payload、aggregate payload、metadata、record count、total archive bytes 必须独立限制；total archive ceiling 包含 framing、metadata、payload 和 trailer，aggregate payload ceiling 只统计原始 payload。
7. 本文所有 B/op、RSS、DB/WAL 文件大小与吞吐观察都不构成 V4 容量承诺。

**当前决策：不冻结 V4 产品级数值上限，不启动生产 codec/importer 实现。** 在生产 spool/preflight/apply 流程存在后，仍需端到端测量峰值 RSS、临时磁盘、DB/WAL、commit/rollback、取消和失败清理；没有真实 corpus 时，所有结论继续明确标注为合成测试范围内的观察。

PR #9 继续保持 Draft。


## 8. Full-record archive spool → preflight → SQLite replay probe

Head `61554fa2f923ed0f7e28301e71af5b8de079d560` adds a test-only integration path over the full-record LOOMAR4 fixture. It writes the fixture to a private temporary spool, syncs and rewinds it, performs a payload-discarding preflight, then replays the same spool into one SQLite transaction while materializing only the current record payload. The fixture contains an approximately 8 MiB synthetic Blob plus small event payload and metadata. This is not a production V4 importer and does not establish production resource limits.

Validation for this head:

- CI [47842381968](https://github.com/thkx/loom/actions/runs/47842381968) passed all 7 jobs, including formatting, vet, `go test -race ./...`, archive-reader fuzzing, command builds, and darwin/windows/linux amd64/arm64 cross-builds.
- Artifact benchmark [47842381981](https://github.com/thkx/loom/actions/runs/47842381981) completed successfully, including the full benchmark matrix, independent RSS measurement, WAL pressure test, and artifact upload.
- The spool integration tests cover successful commit and cleanup, a checksum mutation after preflight that must fail late and roll back all inserted rows, and cancellation during replay followed by explicit rollback with no remaining rows.

Environment: GitHub-hosted Ubuntu 26.04, Linux amd64, AMD EPYC 9V45 96-Core Processor (4 allocated CPUs), Go 1.27.3, `modernc.org/sqlite v1.33.1`. The five-sample benchmark uses `-benchtime=10x -count=5`:

| Fixture | Spool bytes | Median time/op | Approx. throughput | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| ~8 MiB Blob + metadata/event | 8,111,152 B | 126.52 ms | 64.11 MB/s | 8,567,575 B (representative median sample) | 1,312 (representative median sample) |

The five observed times were 126.92, 123.89, 126.52, 128.02, and 129.66 ms/op. The table's allocation values are the sample nearest the time median, not an independently calculated median of allocations. A separate `-benchtime=1x -count=1` process measured 124.36 ms/op, 8,570,064 B/op, 1,349 allocs/op, and maximum RSS 152,704 KiB; wall-clock time for the entire `go test` process was 0.39 s. RSS includes process startup and fixture construction as well as the benchmark path.

The benchmark runner differed from the earlier run that reported roughly 76.8 ms/op and 156,724 KiB RSS; those numbers are not pooled or treated as a regression pair. Runner scheduling and CPU availability can materially affect this small synthetic end-to-end probe. This measurement is a first integrated test-path baseline only. It does not measure a production exporter, full destination import lifecycle, cancellation cleanup under OS interruption, disk quota exhaustion, concurrent imports, or real artifact distributions. No V4 limits are inferred from it.

The cancellation test deliberately begins its SQLite transaction with a context independent from the replay context. This prevents `database/sql` from automatically rolling the transaction back at the instant the replay context is canceled, allowing the test to verify the explicit rollback path. The production implementation must still define its transaction/context ownership and guarantee rollback on every cancellation path.


## 9. Completed benchmark run on 2026-12-07 (PR #9 head `b020459`)

Workflow run [47865226744](https://github.com/thkx/loom/actions/runs/47865226744) completed successfully. Its uploaded artifact contains the full benchmark output plus separate process-level RSS captures for aggregate BLOB operations, archive spool/preflight/replay, and the blocked-export WAL test. This run supersedes the earlier incomplete/cancelled attempts for current status.

Environment reported by the benchmark: Linux amd64, Intel Xeon Platinum 8370C @ 2.80 GHz. The repeated benchmark matrix used five samples with `-benchtime=10x -count=5`; the separate RSS commands used one benchmark iteration. The measurements are synthetic and specific to this runner and `modernc.org/sqlite` driver.

### Aggregate BLOB read allocation and RSS

| Fixture | Median time/op | Go bytes/op | Approx. payload |
| --- | ---: | ---: | ---: |
| 4 × 16 MiB | 125.18 ms | 134,223,280 B (~128 MiB) | 64 MiB |
| 16 × 16 MiB | 510.85 ms | 536,887,756 B (~512 MiB) | 256 MiB |

The independent 1-iteration aggregate-read process ran both fixture sizes in one command and reported maximum RSS **361,420 KiB (~353 MiB)**. This is a combined process peak, not RSS attributable to either fixture individually; it is process RSS, not Go heap, and includes runtime, SQLite/native allocations, fixture construction, and process overhead. The Go allocation result is approximately twice the payload size in these read fixtures; this is a strong reason not to treat BLOB retrieval as zero-copy or constant-memory.

### Aggregate BLOB write / transaction behavior

| Operation | Fixture | Median time/op | DB file after operation | Maximum observed WAL file |
| --- | --- | ---: | ---: | ---: |
| Commit | 4 × 16 MiB | 134.72 ms | 67,330,048 B (~64.2 MiB) | 67,897,632 B (~64.7 MiB) |
| Commit | 16 × 16 MiB | 599.79 ms | 268,861,440 B (~256.4 MiB) | 270,609,872 B (~258.1 MiB) |
| Rollback | 4 × 16 MiB | 134.81 ms | 155,648 B | 0 B |
| Rollback | 16 × 16 MiB | 544.15 ms | 155,648 B | 0 B |

The independent process RSS captures each ran both fixture sizes in one command and reported **312,124 KiB (~304.8 MiB)** for aggregate commit and **312,804 KiB (~305.5 MiB)** for aggregate rollback. These are combined process-level maxima, not per-fixture or incremental memory attributable only to the payload. The commit benchmark's maximum WAL sample is observed during the benchmark's commit/checkpoint lifecycle; it is not a guaranteed peak for every workload. After the measured commit/checkpoint path, the WAL file was zero bytes. Rollback left the small empty database and no WAL file.

The write benchmarks report low Go bytes/op relative to payload size because SQLite/driver/native memory and filesystem activity are not represented by Go allocation counters. The RSS and DB/WAL measurements are therefore necessary complements, not interchangeable metrics.

### Full archive spool / preflight / replay

| Fixture | Spool bytes | Median time/op | Go bytes/op |
| --- | ---: | ---: | ---: |
| Synthetic full archive | 8,111,152 B (~7.74 MiB) | 75.81 ms | 8,566,732 B (~8.17 MiB) |

A separate one-iteration process measured 64.81 ms/op, 8,571,336 B/op, and maximum RSS **150,428 KiB (~146.9 MiB)**. The five repeated times were 75.81, 76.32, 75.84, 75.19, and 75.05 ms/op (median 75.81 ms/op). This remains a test-only walker and spool/replay fixture, not a production V4 importer. RSS includes process startup, SQLite setup, fixture construction, and the test path.

### Blocked-export WAL pressure

The slow-export test passed five consecutive runs. In each run, 64 concurrent 64 KiB commits completed while an export snapshot remained blocked. The observed WAL size was **5,236,552 B (~5.0 MiB)**. A checkpoint attempted while the snapshot was held reported `busy=1`, `log_frames=1271`, and `checkpointed_frames=110`. Releasing the snapshot allowed checkpoint recovery. The separate five-run test process reported maximum RSS **150,484 KiB (~147.0 MiB)**; this is the whole test process, not a WAL-only memory measurement.

### What this evidence does and does not establish

- It establishes that the current test fixtures and measurement workflow complete successfully on this Linux runner, and gives useful scale evidence for SQLite BLOB reads, writes, rollback, WAL pressure, and the test-only archive stream path.
- It demonstrates that aggregate BLOB reads can allocate substantially more Go memory than the raw payload size, while write-side Go allocation counters alone understate total process/resource cost.
- It does **not** establish production V4 limits, safe concurrent-import counts, disk quota requirements, worst-case WAL growth, real-corpus distributions, or production end-to-end memory use.
- The aggregate read/write RSS captures are separate processes and must not be added together or interpreted as per-fixture memory deltas.
- The 8 MiB archive fixture is too small and too synthetic to justify a production maximum archive size or spool quota.
- No V4 per-Blob, aggregate Blob, aggregate event, archive-byte, metadata, identity-map, spool-disk, or concurrency limit is frozen by these results.

The next design step is to define a resource-budget contract with independently enforceable dimensions and an explicit relationship between those dimensions. The production importer should stream archive framing and payloads into a private spool, validate before applying, replay the same spool inside a single transaction, and ensure cancellation/failure removes the spool and rolls back the transaction. Its memory profile must be measured after that production path exists; this test-only benchmark is a baseline, not a substitute.


## 10. Completed benchmark run on 2026-12-07 (PR #9 head `8ec1807`)

Workflow run [47941335251](https://github.com/thkx/loom/actions/runs/47941335251) completed successfully for exact head `8ec1807690475f9cc1d6abafb826b90f6535df5c`. CI run [47941335235](https://github.com/thkx/loom/actions/runs/47941335235) also passed all 7 jobs, including race-detector tests, archive-reader fuzzing, full-record walker fuzzing, command builds, and Linux/macOS/Windows amd64/arm64 cross-builds. The benchmark artifact was downloaded and inspected; it contains the full benchmark output and independent RSS/WAL process captures.

Environment: GitHub-hosted Linux amd64, AMD EPYC 9V45 96-Core Processor (4 allocated CPUs), Go 1.27.3, `modernc.org/sqlite v1.33.1`. Repeated benchmarks used five samples with `-benchtime=10x -count=5`; independent RSS commands ran both fixture sizes in one process using one iteration. All values below are synthetic fixture measurements, not production importer measurements.

### Aggregate BLOB read

| Fixture | Total payload | Median time/op | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: |
| 4 × 16 MiB | 64 MiB | 87.74 ms | 134,223,267 B (~128 MiB) | 113 |
| 16 × 16 MiB | 256 MiB | 374.01 ms | 536,887,815 B (~512 MiB) | 410 |

The independent aggregate-read process ran both fixtures and reported maximum RSS **361,824 KiB (~353.3 MiB)**. This is a combined process peak, not a per-fixture RSS or payload-only measurement.

### Aggregate BLOB write / transaction behavior

| Operation | Fixture | Median time/op | DB file after operation | Maximum observed WAL file |
| --- | --- | ---: | ---: | ---: |
| Commit | 4 × 16 MiB | 151.75 ms | 67,330,048 B | 67,897,632 B |
| Commit | 16 × 16 MiB | 628.85 ms | 268,861,440 B | 270,609,872 B |
| Rollback | 4 × 16 MiB | 121.09 ms | 155,648 B | 0 B |
| Rollback | 16 × 16 MiB | 492.43 ms | 155,648 B | 0 B |

The separate commit process ran both fixtures and reported maximum RSS **312,148 KiB (~304.8 MiB)**. The separate rollback process reported **312,220 KiB (~304.9 MiB)**. These are process-level maxima across both fixture sizes, not per-fixture memory deltas. As in earlier runs, Go bytes/op for writes is small because it does not account for SQLite/native allocations and filesystem/page-cache costs.

### Full-record archive spool / preflight / replay probe

| Fixture | Spool bytes | Median time/op | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Synthetic full archive (~8 MiB payload) | 8,111,152 B | 120.41 ms | 8,567,498 B | 1,312 |

The separate one-iteration process reported maximum RSS **152,852 KiB (~149.3 MiB)**. The five repeated times were 118.27, 120.43, 118.35, 120.41, and 122.11 ms/op; the table reports the median. This remains a test-only spool/preflight/replay probe, not a production V4 importer.

### Blocked-export WAL pressure

The WAL pressure test passed five consecutive runs. Each run completed 64 concurrent 64 KiB commits while an export snapshot remained blocked; the observed WAL size was **5,236,552 B (~5.0 MiB)**. The blocked checkpoint reported `busy=1`, `log_frames=1271`, and `checkpointed_frames=110`; releasing the snapshot allowed checkpoint recovery. The separate test process reported maximum RSS **150,816 KiB (~147.3 MiB)**.

### Interpretation

This run confirms that the current synthetic benchmark suite and test-only archive probe complete on this runner. The aggregate read still allocates roughly twice the raw payload size in Go, and independent process RSS is materially larger than Go heap allocation counters. Results differ from the previous Intel Xeon runner and should not be pooled as a strict regression series. The test-only archive probe's median is also runner-sensitive.

No production V4 resource limits are inferred. In particular, these measurements do not establish real-corpus distributions, production end-to-end peak RSS, spool quota, concurrent-import safety, or worst-case WAL growth. The V4 production codec/importer remains gated on a coherent wire contract and separately enforceable resource dimensions.

## 11. Completed benchmark run on 2026-12-08 (PR #9 head `43cec2e`)

Workflow run [47942432596](https://github.com/thkx/loom/actions/runs/47942432596) completed successfully for exact head `43cec2e02c99d4f4d9bd0de923f6a3f66cfa9aa1`. CI run [47942432601](https://github.com/thkx/loom/actions/runs/47942432601) also passed. The benchmark artifact (ID `16113639686`) was downloaded and inspected, including repeated microbenchmarks and independent process RSS/WAL captures.

Environment: GitHub-hosted Linux amd64, AMD EPYC 9V45 96-Core Processor, Go 1.27.3, `modernc.org/sqlite v1.33.1`. Five benchmark samples used `-benchtime=10x -count=5`; separate RSS commands exercised both aggregate fixture sizes in one process. Values remain synthetic fixture measurements.

### Aggregate BLOB read

| Fixture | Total payload | Median time/op | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: |
| 4 × 16 MiB | 64 MiB | 91.31 ms | ~134,223,000 B (~128 MiB) | ~113 |
| 16 × 16 MiB | 256 MiB | 393.39 ms | ~536,888,000 B (~512 MiB) | ~410 |

The independent process ran both fixture sizes and reported maximum RSS **361,760 KiB (~353.3 MiB)**. This is a combined process peak, not a per-fixture or payload-only measurement.

### Aggregate BLOB write / transaction behavior

| Operation | Fixture | Median time/op | DB file after operation | Maximum observed WAL file |
| --- | --- | ---: | ---: | ---: |
| Commit | 4 × 16 MiB | 155.36 ms | 67,330,048 B | 67,897,632 B |
| Commit | 16 × 16 MiB | 642.30 ms | 268,861,440 B | 270,609,872 B |
| Rollback | 4 × 16 MiB | 131.68 ms | 155,648 B | 0 B |
| Rollback | 16 × 16 MiB | 504.51 ms | 155,648 B | 0 B |

Independent process RSS was **311,936 KiB (~304.6 MiB)** for commit and **312,332 KiB (~304.9 MiB)** for rollback. Each process exercised both fixture sizes; these are not per-fixture memory deltas. As before, low Go bytes/op for writes does not include SQLite/native allocations or filesystem/page-cache costs.

### Full-record archive spool / preflight / replay probe

| Fixture | Spool bytes | Median time/op | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Synthetic full archive | 8,111,152 B (~7.74 MiB) | 126.15 ms | ~8.57 MB | ~1,312 |

The separate one-iteration process reported 149.50 ms/op and maximum RSS **151,676 KiB (~148.1 MiB)**. This is still a test-only probe, not a production V4 importer.

### Blocked-export WAL pressure

The test passed five consecutive runs. Each run completed 64 concurrent 64 KiB commits while an export snapshot remained blocked. WAL size was **5,236,552 B (~5.0 MiB)**; the blocked checkpoint reported `busy=1`, `log_frames=1271`, and `checkpointed_frames=110`. Releasing the snapshot allowed checkpoint recovery. The whole test process reported maximum RSS **152,048 KiB (~148.5 MiB)**.

### Interpretation

This is another successful run on the same EPYC runner family as the preceding run, but sample medians vary: aggregate reads were somewhat slower than run 10, and write/rollback results remain in the same broad range. The 8 MiB test-only archive probe also varies by runner load. Do not interpret these synthetic microbenchmarks as a production capacity guarantee or combine process RSS values across runs. No V4 production limits are frozen by this run.
