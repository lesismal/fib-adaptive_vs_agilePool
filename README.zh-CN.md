# fib vs agilePool

[English](README.md) | [简体中文](README.zh-CN.md)

在 16 线程 Ryzen 上完整运行一次的结果见 [REPORT.md](REPORT.md)。

两个项目各自的 benchmark，都同时跑两个池，分成两套测试，各自单独运行、单独统计：

| 目录 | 内容 |
|---|---|
| `fibbench/` | fib 的 taskpool benchmark，加入 agilePool：`pools_test.go` 是 fib `taskpool/benchmark` 对比套件（`BenchmarkPools`，池有 nbio、ants、gopool、fnet、fib-adaptive（fib 默认模式，其他模式不测），新加 agilepool）；`taskpool_test.go` 是 `taskpool` 包自己的 benchmark（`GoTask`、`LoopBatch`、`ParallelGo`、`Latency`、`BlockingFanOut`），对 fib-adaptive 和 agilepool 各跑一遍 |
| `agilebench/` | agilePool v2.1.3 的 `benchmark` 目录复制过来（MIT 许可，见 `agilebench/LICENSE.agilePool`），只改了一处：`BenchmarkAgilePool<container>` 改为在循环里直接提交 1000 万个任务，不再每个任务起一个 goroutine（原写法主要在测 goroutine 创建，还会堆积大量阻塞的提交方）；另外加上 `fib_benchmark_test.go`：它每个跑池的 benchmark，用 fib-adaptive 按同样方式再写一份（`BenchmarkFib<Benchmark>Adaptive`） |
| `run/` | 运行器：编译两套测试、分别运行，各自写出并打印汇总表 |

两套都是本地副本，取自 fib d9616c3 和 agilePool v2.1.3。实际测试的库是 fib a9696d4（d9616c3 加上 ModeAdaptive 队列满时提交方等待的修复）和 agilePool v2.1.3。不需要任何一方的本地仓库：fib、agilePool 以及其他
池都按 [go.mod](go.mod) 固定的版本从 module proxy 下载。

## 运行

需要 Go 1.27.3 或更新版本。在本目录下，任何系统都一样：

```bash
go run ./run                    # 两套都跑一次
go run ./run -count 3           # 跑三次：取中位数并标出波动
go run ./run -suite fib         # 只跑 fib 那套
go run ./run -suite agile       # 只跑 agilePool 那套
go run ./run -suite fib -fib 'BenchmarkPools/^(Handoff|Bursts)$'
go run ./run -suite agile -agile 'Sequential|Native'
go run ./run -list              # 列出两套的全部 benchmark
go run ./run -summarize results/<目录>
```

其他参数：`-benchtime`（默认 1s；只能是时长，因为 agilePool 的 1000 万任务 benchmark 会按 b.N 循环）、`-cpu`、
`-timeout`（每次运行测试二进制的时限，默认 60m）、`-o`（输出目录）。原始输出和汇总写到
`results/<os>-<arch>-<time>/`：`fib.txt` / `fib.md`，`agile.txt` / `agile.md`。

fib 那套用一个测试二进制跑 `-count` 次。agilePool 那套每个 benchmark 单独一个进程，每隔一轮顺序反过来，
并记录进程的 CPU 时间和峰值内存（agilePool 的 benchmark 自己不报这些）。在 16 线程的 Ryzen 7800X3D 上
`-count 3` 实测 43 分钟（fib 那套 33 分钟，agilePool 那套 10 分钟），跑一遍约 15 分钟。跑的时候让机器保持空闲。

## 汇总表

`fib.md`：

- `BenchmarkPools`：每个场景、每个池的 `ns/op / cpu-ns/op`。
- taskpool 包的 benchmark：`ns/op / cpu-ns/task`，以及 `Latency` 的 p50 / p99 等待时间。

`agile.md`：

- 每个 benchmark、每个池的单次 op 耗时 / 单次 op 分配次数。每行是 agilePool 的一个 benchmark（`GoSubmit10M` =
  `BenchmarkAgilePool<container>`，`Sequential10M` = `BenchmarkAgilePoolSequential<container>` 和
  `BenchmarkNativeGoroutine*`，`RunParallel`、`Burst`、`ScalingNoop/cap=N`、`ScalingSleep10ms/cap=N`、
  `MetricsOverhead/*`），每列是一个池：agilePool 的五种空闲容器、fib-adaptive、agilePool 的两种
  「每任务一个 goroutine」基准。
- 每个 benchmark、每个池的进程 CPU 秒数 / 峰值 RSS（MiB）。

每行最快的池加粗；`*` 表示该格各次结果相差超过 1.3 倍。每份汇总最后列出各 benchmark 测的是什么。

## 参数

- Worker 上限：同一 benchmark 里所有池相同（fib 的 benchmark 是每个 P 1000 个；agilePool 的按它自己设的
  50,000、20,000、128..20,000 或 128）。
- 可排队的任务数：agilePool 在 handoff 队列（`WithTaskQueueSize`）之外还能缓冲 100,000 个任务，之后 Submit
  才阻塞，所以 fib 的池队列大小 = handoff 队列 + 100,000。为此 fib 那套里 fib 自己 benchmark 的队列从 100,000
  提到 200,000（agilePool 为 100,000 + 100,000）。`GoTask`（单 worker、队列 1）无法对齐：agilePool 的溢出
  缓冲始终存在。
- 常驻下限：两边都没有（fib `MinWorkers` 为 0；agilePool 没有这个参数）。
- 空闲 worker：无法对齐，两个库都没有提供对方的策略。agilePool 队列一空 worker goroutine 就退出，由每 10ms
  一次的 scaler 或发现没有 worker 在跑的提交重新拉起；fib-adaptive 让空闲 worker 挂起，每秒退掉没用上的一半。`Handoff`、`Bursts`、`GoTask`、`BlockingFanOut` 最能体现这个差别。
- 提交方式：agilePool 的 Submit 只接受它自己的 Task，所以 fib 那套里 func 或 fib Task 要包成
  `agilepool.TaskFunc`（每个任务一次小分配）；agilePool 没有批量提交，`LoopBatch` 和 `Latency` 里一批任务
  逐个交给它。agilePool 那套里 fib 的任务在每个 benchmark 开始时构造一次，用 WaitGroup 计数，因为 fib 没有 Wait。
