# fib-adaptive vs agilePool：测试报告

本仓库测试代码在 192.168.100.51 上的一次完整运行结果。

- 机器：AMD Ryzen 7 7800X3D（8 核 16 线程），Linux amd64，GOMAXPROCS=16，独占机器（其他基准与测试任务暂停，桌面远程与 LLM 服务停止）
- 时间：2026-11-28。agilePool 那套（`agilebench`）04:10–04:18；fib 那套（`fibbench`）02:46–03:18，代码与本仓库相同
- 版本：fib 为 d9616c3 加上 ModeAdaptive 队列满等待的修复，taskpool 代码与 a9696d4 相同（本仓库 `go.mod` 固定的版本）；agilePool v2.1.3
- fib 只测默认模式 fib-adaptive（`taskpool.ModeAdaptive`）
- 每个 benchmark 跑 3 遍，表中为中位数，每行最快的加粗；`*` 表示 3 遍相差超过 1.3 倍
- 运行方式：`go run ./run -count 3`（见 README）

## 结论

1. **凡是能测出池本身开销的项目，fib-adaptive 都领先 agilePool**：

   | 项目 | fib-adaptive | agilePool | fib 快 |
   |---|---:|---:|---:|
   | 提交空任务（ScalingNoop、MetricsOverhead noop） | 35–37 ns | 138–146 ns | 约 3.8 倍 |
   | 单任务往返 Handoff | 239 ns | 783 ns | 3.3 倍 |
   | 单 worker 单任务往返 GoTask | 228 ns | 599 ns | 2.6 倍 |
   | 各 P 同时提交空任务 ParallelTiny | 13.9 ns | 157 ns | 11 倍 |
   | 间歇负载 LoopMixed | 41.7 ns | 320 ns | 7.7 倍 |
   | 事件循环式批量提交 LoopBatch，短任务 work=50 | 20–22 ns | 166–171 ns | 约 8 倍 |
   | 事件循环式批量提交 LoopBatch，长任务 work=1000 | 60–61 ns | 117–136 ns | 约 2 倍 |
   | 各 P 提交 100 轮计算的任务 ParallelGo | 29.6 ns | 174 ns | 5.9 倍 |
   | 256 个任务同时要 worker 的 BlockingFanOut（每轮） | 49 µs | 39.6 ms | 约 800 倍 |
   | Latency 任务等待时间 p50 / p99 | 2.25 / 5.36 µs | 9.3 / 23.3 µs | 4 倍以上 |

   BlockingFanOut 的 agilePool 波动大（其他运行中见过 23.5 ms），需要 256 个 worker 同时就位，而它的扩容器每 10ms 才评估一次。

2. **agilePool 自带的测试大多被 sleep 10ms 卡在理论下限**，两边耗时相差 5% 以内，fib-adaptive 用的 CPU 明显更少：RunParallel 少 29%（10.0 对 14.1 秒），Burst 少 33%（11.6 对 17.4 秒），ScalingSleep10ms 少 35%（4.9 对 7.6 秒），GoSubmit10M 少 18%（8.6 对 10.6 秒）；Sequential10M 持平（9.3 对 9.1 秒）。

3. **fib-adaptive 不是第一的项目**：Handoff ants 最快（220 对 239 ns）；Bursts 和 LoopBlocking fnet 略快（124 对 130、69.9 对 71.4 ns，LoopBlocking 三家基本持平）；Burst 墙钟 agilePool Treap 容器最快（10.71 对 10.96 秒，速率固定，应看 CPU）；ScalingSleep10ms cap=128 与 MetricsOverhead sleep100us agilePool 略快（0.1%、1%）；Latency 的 ns/op 一栏 agilePool 好看，但那是 Go 在 Linux 上定时器精度的副作用（见 1.2 的注）。

4. **内存**：GoSubmit10M 峰值内存 fib-adaptive 180 MB，agilePool 各容器 156–163 MB，fib 多 10–15%；其余各项两边相近。

## 一、fib 的测试（`fibbench`：fib 自己的 taskpool benchmark，加入 agilePool）

### 1.1 对比套件 BenchmarkPools（ns/op / cpu-ns/op）

每个池上限都是每 P 1000 个 worker；nbio、fib、agilePool 都能缓存 20 万个任务（agilePool 为 10 万 handoff + 10 万溢出）。

| 场景 | agilepool | fib-adaptive | nbio | ants | gopool | fnet |
|---|---:|---:|---:|---:|---:|---:|
| Handoff | 783 / 1,305 | 239 / 272 | 244 / 293 | **220 / 244** | 239 / 271 | 262 / 291 |
| ParallelTiny | 157 / 572 | **13.9 / 214** | 104 / 485 | 228 / 3,319 | 316 / 1,831 | 24.4 / 375 |
| LoopCPUShort | 156 / 428 | **20.6 / 320** | 65.9 / 815 | 232 / 2,375 | 331 / 1,741 | 26.3 / 420 |
| LoopCPULong | 133 / 2,062 | **111 / 1,713** | 163 / 2,298 | 260 / 3,991 | 384 / 3,123 | 114 / 1,815 |
| LoopBlocking | 71.0 / 1,068 | 71.4 / 966 | 122 / 1,600 | 241 / 2,949 | 308 / 2,206 | **69.9 / 1,075** |
| LoopMixed | 320 / 1,052 | **41.7 / 599** | 77.8 / 1,126 | 265 / 3,359 | 356 / 2,172 | 45.6 / 719 |
| Bursts | 372 / 611 | 130 / 587 | 182 / 949 | 281 / 1,104 | 305 / 1,506 | **124 / 807** |

### 1.2 taskpool 包自己的 benchmark（ns/op / cpu-ns/task）

| benchmark | agilepool | fib-adaptive |
|---|---:|---:|
| GoTask（7 轮，见注） | 599 | **228** |
| LoopBatch batch=8 work=50 | 166 / 499 | **20.2 / 304** |
| LoopBatch batch=64 work=50 | 171 / 532 | **22.0 / 333** |
| LoopBatch batch=512 work=50 | 168 / 552 | **22.2 / 326** |
| LoopBatch batch=8 work=1000 | 136 / 1,723 | **60.1 / 918** |
| LoopBatch batch=64 work=1000 | 117 / 1,589 | **60.8 / 928** |
| LoopBatch batch=512 work=1000 | 124 / 1,644 | **60.5 / 926** |
| ParallelGo | 174 / 719 | **29.6 / 470** |
| Latency（ns/op，见注） | **635** / 702 | 11,877 / 697 |
| BlockingFanOut（每轮） | 39.6 ms / 5,209 | **49.1 µs / 1,420** |

**Latency 任务从提交到开始执行的等待时间（p50 / p99）**

| agilepool | fib-adaptive |
|---:|---:|
| 9,300 ns / 23.3 µs | **2,250 ns / 5,360 ns** |

注：

- GoTask 取自 04:18 单独运行的 7 轮（agilePool 与 fib 交替），中位数 599.1 与 228.1 ns，比 3 遍的完整运行更稳定。
- Latency 的提交方每交 16 个任务就 `time.Sleep(20µs)`。Go 在 Linux 上进程空闲时定时器精度是 1ms（不用任何池时这个 sleep 实测 1,019µs），agilePool 不停起退 goroutine 让 CPU 一直忙，sleep 反而准。所以这一项的 ns/op 主要反映定时器精度，要看 p50/p99。

## 二、agilePool 的测试（`agilebench`：agilePool 自带 benchmark，加入 fib）

`BenchmarkAgilePool<容器>`（下表 GoSubmit10M）改为在循环里直接提交，不再像 agilePool 原测试那样每个任务起一个 goroutine（原写法有一半 CPU 花在 1000 万次 goroutine 创建上，并会堆积阻塞的提交方）；其余文件与 agilePool v2.1.3 相同。

### 2.1 每 op 耗时 / 每 op 分配次数

括号内为理论下限。agilepool 一列是默认的 LinkedList 空闲容器，-minheap 等四列是其他空闲容器；goroutine-sem、goroutine 是 agilePool 自带的「每任务一个 goroutine」基准（有上限 / 无上限）。

| benchmark | agilepool | -minheap | -ringqueue | -slice | -treap | fib-adaptive | goroutine-sem | goroutine |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| GoSubmit10M（2 s） | 2.245 s / 630k | 2.248 s / 366k | 2.234 s / 419k | - | 2.236 s / 295k | **2.197 s / 556k** | - | - |
| RunParallel（200 ns） | 229 ns | 230 ns | 229 ns | 230 ns | 230 ns | **217 ns** | - | - |
| Sequential10M（5 s） | 5.363 s | 5.361 s | 5.381 s | 5.353 s | 5.351 s | 5.357 s | 6.106 s | **2.039 s** |
| Burst（10 s，固定速率） | 10.939 s | 10.879 s | 10.892 s | - | **10.711 s** | 10.963 s | - | - |
| ScalingNoop cap=128 | 138 ns | - | - | - | - | **36.7 ns** | - | - |
| ScalingNoop cap=1024 | 138 ns | - | - | - | - | **35.6 ns** | - | - |
| ScalingNoop cap=8192 | 139 ns | - | - | - | - | **34.6 ns** | - | - |
| ScalingNoop cap=20000 | 138 ns | - | - | - | - | **37.1 ns** | - | - |
| ScalingSleep10ms cap=128（78.1 µs） | **85.0 µs** | - | - | - | - | 85.1 µs | - | - |
| ScalingSleep10ms cap=1024（9.77 µs） | 11.1 µs | - | - | - | - | **10.4 µs** | - | - |
| ScalingSleep10ms cap=8192（1,221 ns） | 1,374 ns | - | - | - | - | **1,308 ns** | - | - |
| ScalingSleep10ms cap=20000（500 ns） | 561 ns | - | - | - | - | **537 ns** | - | - |
| MetricsOverhead noop | 146 ns | - | - | - | - | **37.4 ns** | - | - |
| MetricsOverhead cpu | 207 ns | - | - | - | - | **185 ns** | - | - |
| MetricsOverhead sleep100us | **8,324 ns** | - | - | - | - | 8,409 ns | - | - |
| RingQueueRemoveExpired（仅 agilePool） | 1.051 s | - | - | - | - | - | - | - |

GoSubmit10M 3 遍：fib-adaptive 2.196 / 2.197 / 2.201 秒，agilePool（LinkedList）2.225 / 2.245 / 2.245 秒。Sequential10M 里不限数量的 goroutine 最快只是因为它不受 2 万 worker 上限约束。除 GoSubmit10M、Sequential10M、Burst 外，各项两边都是 0 次分配/op。

### 2.2 进程 CPU 秒数 / 峰值内存（MiB）

每个 benchmark 单独一个进程。ScalingNoop、MetricsOverhead 一个进程包含所有子项和 Go 试探 b.N 的各轮，fib-adaptive 每 op 快约 3.8 倍、同样时间完成的任务也多，所以进程 CPU 高。

| benchmark | agilepool | -minheap | -ringqueue | -slice | -treap | fib-adaptive | goroutine-sem | goroutine |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| GoSubmit10M | 10.56 / 163 | 10.47 / 159 | 10.58 / 156 | - | 10.50 / 156 | **8.64** / 180 | - | - |
| RunParallel | 14.14 / 163 | 13.95 / 160 | 14.30 / 159 | 13.16 / 164 | 13.97 / 166 | **10.03** / 168 | - | - |
| Sequential10M | 9.09 / 69 | 9.21 / 66 | **9.06** / 67 | 9.23 / 68 | 9.30 / 69 | 9.27 / 98 | 23.74 / 80 | 17.60 / 358 |
| Burst | 17.44 / 143 | 16.51 / 144 | 16.80 / 147 | - | 19.43 / 131 | **11.61** / 122 | - | - |
| ScalingNoop | **24.57** / 17 | - | - | - | - | 125.34 / 31 | - | - |
| ScalingSleep10ms | 7.56 / 72 | - | - | - | - | **4.91** / 89 | - | - |
| MetricsOverhead | **24.78** / 12 | - | - | - | - | 41.30 / 21 | - | - |
| RingQueueRemoveExpired | 0.02 / 6 | - | - | - | - | - | - | - |

## 三、参数说明

- **worker 上限**：同一 benchmark 里所有池相同（fib 的 benchmark 为每 P 1000 个；agilePool 的按它自己设的 50,000、20,000、128..20,000 或 128）。
- **可排队的任务数**：agilePool 在 handoff 队列（`WithTaskQueueSize`）之外还会再缓冲最多 10 万个任务才让 Submit 阻塞，fib 的队列大小设为两者之和。
- **常驻下限**：两边都没有（fib `MinWorkers` 为 0；agilePool 无此参数）。
- **空闲 worker**：无法对齐。agilePool 队列一空 worker goroutine 就退出，由每 10ms 一次的扩容器或冷启动的提交重新拉起；fib-adaptive 让空闲 worker 挂起，每秒退掉没用上的一半。Handoff、Bursts、GoTask、BlockingFanOut 最能体现这个差别。
- **提交方式**：agilePool 的 Submit 只接受它自己的 Task，fib 那套里 func 或 fib Task 要包成 `agilepool.TaskFunc`（每任务一次小分配）；agilePool 没有批量提交，LoopBatch、Latency 里一批任务逐个交给它。agilePool 那套里 fib 的任务在每个 benchmark 开始时构造一次，用 WaitGroup 计数。
