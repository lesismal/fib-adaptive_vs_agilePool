# fib vs agilePool

[English](README.md) | [简体中文](README.zh-CN.md)

Results of a full run on a 16-thread Ryzen: [REPORT.md](REPORT.md) (in Chinese).

The benchmarks of both projects, each run against both pools, as two suites
that run and are summarized on their own:

| directory | what it is |
|---|---|
| `fibbench/` | fib's taskpool benchmarks with agilePool added: `pools_test.go` is fib's `taskpool/benchmark` comparison suite (`BenchmarkPools`, pools nbio, ants, gopool, fnet, fib-adaptive (fib's default mode; its other modes are left out), and now agilepool); `taskpool_test.go` the benchmarks of the `taskpool` package itself (`GoTask`, `LoopBatch`, `ParallelGo`, `Latency`, `BlockingFanOut`), run against fib-adaptive and agilepool |
| `agilebench/` | agilePool's `benchmark` directory as it is at v2.1.3 (MIT, see `agilebench/LICENSE.agilePool`), with one change: `BenchmarkAgilePool<container>` submits its 10M tasks from its loop rather than starting a goroutine per task, which mostly measured goroutine creation and piled up blocked submitters; plus `fib_benchmark_test.go`: for each of its benchmarks that runs a pool, the same on fib-adaptive (`BenchmarkFib<Benchmark>Adaptive`) |
| `run/` | the runner: builds both, runs them, writes and prints a summary of each |

Both are local copies, taken from fib d9616c3 and agilePool v2.1.3. The libraries they run are fib a9696d4 (d9616c3 plus the ModeAdaptive fix for submitters waiting on a full queue) and agilePool v2.1.3. The
module needs no checkout of either: fib, agilePool and the other pools come
from the module proxy at the versions [go.mod](go.mod) pins.

## Running

Needs Go 1.27.3 or later. From this directory, on any OS:

```bash
go run ./run                    # both suites, once
go run ./run -count 3           # three runs: medians and spread notes
go run ./run -suite fib         # only the fib suite
go run ./run -suite agile       # only the agile suite
go run ./run -suite fib -fib 'BenchmarkPools/^(Handoff|Bursts)$'
go run ./run -suite agile -agile 'Sequential|Native'
go run ./run -list              # every benchmark of both suites
go run ./run -summarize results/<dir>
```

Other flags: `-benchtime` (default 1s; a duration, since agilePool's 10M-task
benchmarks loop b.N times), `-cpu`, `-timeout` (per test binary run, default
60m), `-o` (output directory). Raw output and the summaries go to
`results/<os>-<arch>-<time>/`: `fib.txt` / `fib.md`, `agile.txt` / `agile.md`.

The fib suite runs as one test binary, `-count` times. The agile suite runs
each benchmark in a process of its own, reversing the order every other
round, and records the process's CPU time and peak memory, which agilePool's
benchmarks do not report themselves. `-count 3` took 43 minutes on a 16-thread
Ryzen 7800X3D (fib suite 33, agile suite 10), so one pass takes about 15.
Keep the machine otherwise idle.

## Summaries

`fib.md`:

- `BenchmarkPools`: `ns/op / cpu-ns/op` per scenario and pool.
- taskpool package benchmarks: `ns/op / cpu-ns/task`, and the p50 / p99 wait
  of `Latency`.

`agile.md`:

- time per op / allocs per op for each benchmark and pool. A row holds one
  benchmark of agilePool's (`GoSubmit10M` = `BenchmarkAgilePool<container>`,
  `Sequential10M` = `BenchmarkAgilePoolSequential<container>` and
  `BenchmarkNativeGoroutine*`, `RunParallel`, `Burst`, `ScalingNoop/cap=N`,
  `ScalingSleep10ms/cap=N`, `MetricsOverhead/*`), a column one pool: the five
  idle containers of agilePool, fib-adaptive, and agilePool's two
  goroutine-per-task baselines.
- process CPU seconds / peak RSS MiB for each benchmark and pool.

The fastest pool of a row is in bold; `*` marks a cell whose runs spread more
than 1.3x. Each summary ends with what its benchmarks measure.

## Parameters

- Worker ceiling: the same for every pool of a benchmark (1000 per P in fib's
  benchmarks; 50,000, 20,000, 128..20,000 or 128 in agilePool's, as they set
  them).
- Queued tasks: agilePool buffers up to 100,000 tasks behind its handoff
  queue (`WithTaskQueueSize`) before Submit blocks, so a fib pool gets the
  handoff queue + 100,000 as its queue size. In the fib suite this raises
  the queue of fib's own benchmarks from 100,000 to 200,000 (agilePool:
  100,000 + 100,000). `GoTask` (a pool of one worker, queue 1) cannot be
  aligned: agilePool's overflow buffer is always there.
- Resident floor: none on either side (fib `MinWorkers` 0; agilePool has no
  such option).
- Idle workers: cannot be aligned, as neither library offers the other's
  policy. agilePool's worker goroutine exits as soon as the queues are empty,
  and new ones come from a scaler every 10ms or from a submission that finds
  none running; fib-adaptive parks idle workers and retires half of those not
  needed each second. `Handoff`, `Bursts`,
  `GoTask` and `BlockingFanOut` show this most.
- Submission: agilePool's Submit takes its own Task, so in the fib suite a
  func or a fib Task is wrapped in an `agilepool.TaskFunc` (one small
  allocation per task), and agilePool has no batch submit, so `LoopBatch`
  and `Latency` hand it a batch one task at a time. In the agile suite fib's
  tasks are built once per benchmark and counted with a WaitGroup, as fib has
  no Wait.
