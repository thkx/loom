# RAW-RAG Artifact Capture：容量测量补充记录

> 日期：2026-12-07  
> 状态：合成基准证据；不冻结 V4 wire contract 或产品级资源上限。

本文补充记录 PR #9 分支上多 Blob SQLite 读取、写入回滚基准与 WAL/RSS 压力测试的实际结果。它扩展 `docs/RAW_ARTIFACT_CAPTURE.md` 第 33–34 节的证据盘点，不代表生产 V4 exporter/importer 已实现。

## 1. 测试环境与方法

- GitHub Actions hosted runner：Ubuntu 26.04、Linux amd64、Intel Xeon 6975P-C。
- Go：1.27.3。
- SQLite driver：仓库当前使用的 `modernc.org/sqlite v1.33.1`。
- Benchmark case 使用 `-benchtime=10x -count=5`；下文列出五次样本的中位数。
- payload 是确定性合成二进制数据，不是真实用户 artifact corpus。

新增的 `BenchmarkArtifactBlobSQLiteAggregatePayload` 覆盖两种 fixture：

1. 4 个 Blob，每个 16 MiB，总 payload 64 MiB。
2. 16 个 Blob，每个 16 MiB，总 payload 256 MiB。

每次迭代在同一个 SQLite read transaction 中依次读取所有 Blob，并把所有返回的 `[]byte` 保留到迭代结束；每个 Blob 都校验长度和 SHA-256。Fixture 生成和数据库预置在计时区外。该形状用于观察多 Blob 同时驻留时的 Go 分配压力，不模拟完整 archive importer。

## 2. 多 Blob 聚合读取结果

| Fixture | Total payload | Median time/op | Approx. throughput | Go bytes/op | Allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: |
| 4 × 16 MiB | 64 MiB | 109.18 ms | 614.67 MB/s | 134,222,972 B（约 128 MiB） | 112 |
| 16 × 16 MiB | 256 MiB | 474.69 ms | 565.50 MB/s | 536,888,123 B（约 512 MiB） | 411 |

在这两个基准形状中，Go 分配量约为 payload 总量的两倍。随着 Blob 数量从 4 增至 16，除 payload 增长外，分配次数也随之增长。这个结果强化了一个实现约束：不能只按“单 Blob 大小”评估导入内存，还必须评估多个 payload 是否会同时保留，以及是否能在生产 apply 流程中逐个处理并及时释放。

`B/op` 是 Go benchmark allocator 统计，不等于进程峰值 RSS；它不完整覆盖 SQLite/native allocations、page cache 或 Go allocator 之外的复制。此结果也不是完整 importer 的峰值内存测量。

## 3. WAL 与进程 RSS 压力测试

`TestArtifactWALSlowExportSinkAllowsConcurrentWriters` 在多次 workflow 中重复运行，全部通过。观测到：

- 被阻塞的导出快照期间，64 次写入提交（导出快照阻塞期间依次执行），每次 64 KiB，WAL 文件为 5,236,552 bytes。
- Checkpoint 结果：`busy=1`、`log_frames=1271`、`checkpointed_frames=110`。
- 释放快照后的测试断言通过，表明该测试覆盖的 checkpoint 恢复路径正常。

`/usr/bin/time -v` 包裹的是 WAL 测试进程，而不是多 Blob benchmark 进程：

| Run | Maximum RSS | Wall-clock | Swaps | Exit |
| --- | ---: | ---: | ---: | ---: |
| [47777050793](https://github.com/thkx/loom/actions/runs/47777050793) | 149,968 KiB（约 146.5 MiB） | 0.33 s | 0 | 0 |
| [47779499396](https://github.com/thkx/loom/actions/runs/47779499396) | 150,640 KiB（约 147.1 MiB） | 0.32 s | 0 | 0 |

因此不能把约 147 MiB RSS 解释为 64 MiB/256 MiB 聚合读取的峰值；它只属于这个约 4 MiB 并发写入/WAL 生命周期测试。

## 4. 结果解释与边界

1. 当前 SQLite driver 的大 BLOB 读取成本值得重点关注：单 Blob 基准已显示 Go 分配约为 payload 的两倍；多 Blob 保留场景也观察到类似比例。
2. 生产导入设计应避免在 preflight 阶段保留所有 payload。Private spool + streaming preflight + apply 重放仍是候选方向，但 apply 阶段 SQLite bind/read 的复制成本仍需单独测量。
3. WAL 测试证明的是被阻塞快照期间并发写入和 checkpoint 生命周期，不是大归档写入、回滚或取消时的 WAL 容量曲线。
4. 所有数据来自合成 fixture 和 hosted runner。不同磁盘、内存、SQLite pragma、payload 分布及并发条件都可能改变结果。

**本次结果不支持冻结任何 V4 数字上限。** 不应将 256 MiB 聚合测试规模当作安全 aggregate ceiling，也不应将 16 MiB 单 Blob fixture 当作建议 per-blob ceiling。

## 5. 多 Blob 聚合写入与 rollback

新增的 `BenchmarkArtifactBlobSQLiteAggregateWriteRollback` 在一个 SQLite transaction 中依次插入多个 Blob，随后 rollback，并检查 rollback 后表中没有残留行。payload 和 SHA-256 fixture 在计时区外生成；该基准隔离 SQLite bind/write/rollback 成本，不执行 archive decoding、private spool、preflight 或生产 importer 逻辑。

两次独立 workflow 均成功，环境均为 GitHub Actions hosted runner、Ubuntu 26.04、Linux amd64、Intel Xeon 6975P-C、Go 1.27.3、`modernc.org/sqlite v1.33.1`：

| Run | Commit under test | Fixture | Total payload | Median time/op | Approx. throughput | Go bytes/op | Allocs/op | DB after rollback |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| [47778891650](https://github.com/thkx/loom/actions/runs/47778891650) | `b5eb414` | 4 × 16 MiB | 64 MiB | 133.62 ms | 499.21 MB/s | 1,924 B | 59 | 155,648 B |
| [47778891650](https://github.com/thkx/loom/actions/runs/47778891650) | `b5eb414` | 16 × 16 MiB | 256 MiB | 520.97 ms | 515.26 MB/s | 6,133 B | 215 | 155,648 B |
| [47779499396](https://github.com/thkx/loom/actions/runs/47779499396) | `2f4718d` (PR merge checkout) | 4 × 16 MiB | 64 MiB | 136.20 ms | 492.71 MB/s | 1,909 B | 59 | 155,648 B |
| [47779499396](https://github.com/thkx/loom/actions/runs/47779499396) | `2f4718d` (PR merge checkout) | 16 × 16 MiB | 256 MiB | 556.99 ms | 481.94 MB/s | 6,133 B | 215 | 155,648 B |

两次运行的 64 MiB fixture 中位数相差约 1.9%，256 MiB fixture 相差约 6.9%。这属于当前少量 hosted-runner 样本观察到的波动，不足以建立性能 SLA 或容量预测。两次运行的五次 benchmark iteration 均通过，rollback 后行数断言为零；测量结束时 WAL 文件为 0 bytes。写入 payload 由 driver 接收为已有的 `[]byte`，所以这里的 Go `B/op` 不包含 payload fixture 的预生成成本，也不能说明 SQLite/native 内存或进程 RSS 峰值。DB 文件大小是该 benchmark 数据库在 checkpoint/truncate 后的观测值，不是归档大小或生产数据库增长预测。

与聚合读取基准合看，这组数据表明：在当前 driver/runner 上，256 MiB 多 Blob 单事务写入并回滚的时间约为半秒量级，Go 分配计数较低；但它没有测量 commit 持久化成本、事务期间 WAL 峰值、并发读快照、磁盘空间峰值、取消中断或生产 importer 的 staging 行为。不能据此推导生产 apply 的吞吐或资源上限。

## 6. 下一步测量顺序

底层 SQLite 的读取、写入回滚基准和现有 WAL 快照压力测试已具备初步数据。继续测量时应聚焦尚未覆盖的语义，而不是重复相同的 microbenchmark：

1. 增加聚合写入成功 commit 的对照测量，并记录 commit 前后的 WAL/DB 文件大小，区分 rollback 与持久化提交成本。
2. 检查 Artifact Store 现有事务边界与失败注入测试，确认 Blob 写入、Ref 发布、失败回滚和清理的真实调用顺序。
3. 如需讨论进程内存上限，单独让 RSS 采样包住 64 MiB/256 MiB 聚合 benchmark 进程；不能用 WAL 测试的 RSS 代替。
4. 等生产 spool/preflight/apply 路径存在后，再测完整流程的峰值 RSS、临时磁盘、DB/WAL、取消和失败清理。
5. 在没有真实 artifact 分布前，继续明确标注 synthetic，不从合成数据推断用户数据的 p95/p99 或产品限额。

PR #9 继续保持 Draft；本记录只补充测量证据，不批准生产格式冻结或启动生产 importer 实现。
