package benchmark_test

// fib's counterparts of agilePool's benchmarks. The other files of this
// package are agilePool's benchmark directory as it is at v2.1.3; this one
// adds, for each benchmark there that runs a pool, the same task shape, task
// count, worker ceiling and submit pattern on fib's taskpool in its default
// mode: BenchmarkFib<Benchmark>Adaptive.
//
// agilePool buffers a submission in a handoff queue of WithTaskQueueSize and
// then in a chunked buffer of up to 100,000 tasks before Submit blocks, so
// the fib pool gets queueSize = WithTaskQueueSize + 100,000. fib has no Wait:
// tasks are counted with a WaitGroup, and each task func is built once per
// benchmark, so that submitting allocates nothing, as agilePool's TaskFunc
// literals do not.

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fiblog "github.com/lesismal/fib/log"
	fibpool "github.com/lesismal/fib/taskpool"
)

func init() {
	// fib's pools log a warning when a queue fills; on stderr it would split
	// benchmark result lines.
	fiblog.SetLogger(slog.New(slog.DiscardHandler))
}

const agileOverflow = 100_000

type fibWaitPool struct {
	tp *fibpool.TaskPool
	wg sync.WaitGroup
}

func newFib(mode fibpool.Mode, capacity, agileQueue int) *fibWaitPool {
	return &fibWaitPool{tp: fibpool.NewWithMode("bench", mode, capacity, agileQueue+agileOverflow)}
}

// counted returns f as a task that marks itself done; build it once and pass
// it to submit for every task.
func (p *fibWaitPool) counted(f func()) func() {
	return func() {
		f()
		p.wg.Done()
	}
}

func (p *fibWaitPool) submit(task func()) {
	p.wg.Add(1)
	if !p.tp.Go(task) {
		p.wg.Done()
	}
}

func (p *fibWaitPool) Wait()  { p.wg.Wait() }
func (p *fibWaitPool) Close() { p.tp.Stop() }

func sleep10ms() { time.Sleep(10 * time.Millisecond) }

// = BenchmarkAgilePool<container>: taskCount tasks from one loop, 50k
// workers. (agilePool's original submits each task from a goroutine of its
// own; this module changed it, there and here, to submit from the loop.)
func fibGoSubmit(b *testing.B, mode fibpool.Mode) {
	for i := 0; i < b.N; i++ {
		pool := newFib(mode, 50000, 10000)
		task := pool.counted(sleep10ms)
		for j := 0; j < taskCount; j++ {
			pool.submit(task)
		}
		pool.Wait()
		pool.Close()
	}
}

// = BenchmarkAgilePoolRunParallel<container>.
func fibRunParallel(b *testing.B, mode fibpool.Mode) {
	pool := newFib(mode, 50000, 10000)
	task := pool.counted(sleep10ms)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			pool.submit(task)
		}
	})
	pool.Wait()
	pool.Close()
}

// = BenchmarkAgilePoolSequential<container>.
func fibSequential(b *testing.B, mode fibpool.Mode) {
	for i := 0; i < b.N; i++ {
		pool := newFib(mode, 20000, 100000)
		task := pool.counted(sleep10ms)
		for j := 0; j < taskCount; j++ {
			pool.submit(task)
		}
		pool.Wait()
		pool.Close()
	}
}

// = BenchmarkAgilePoolBurst<container>.
func fibBurst(b *testing.B, mode fibpool.Mode) {
	const (
		submitterCount  = 20000
		baseRatePerSec  = 200000
		burstRatePerSec = 1500000
		tickInterval    = time.Millisecond
		ticksPerSec     = int(time.Second / tickInterval)
		basePerTick     = baseRatePerSec / ticksPerSec
		burstPerTick    = burstRatePerSec / ticksPerSec
		numShards       = 10
	)
	phases := []phase{
		{ticks: 2 * ticksPerSec, tokens: basePerTick / numShards},
		{ticks: 2 * ticksPerSec, tokens: burstPerTick / numShards},
		{ticks: 2 * ticksPerSec, tokens: basePerTick / numShards},
		{ticks: 2 * ticksPerSec, tokens: burstPerTick / numShards},
		{ticks: 2 * ticksPerSec, tokens: basePerTick / numShards},
	}
	for i := 0; i < b.N; i++ {
		pool := newFib(mode, 20000, 10000)
		task := pool.counted(sleep10ms)
		submittersPerShard := submitterCount / numShards
		var submittedCount int64
		var submitWG sync.WaitGroup
		for s := 0; s < numShards; s++ {
			tokenCh := make(chan struct{}, 10000)
			go dispenseTokens(b, s, tokenCh, phases, tickInterval)
			for g := 0; g < submittersPerShard; g++ {
				submitWG.Add(1)
				go func() {
					defer submitWG.Done()
					for range tokenCh {
						atomic.AddInt64(&submittedCount, 1)
						pool.submit(task)
					}
				}()
			}
		}
		submitWG.Wait()
		pool.Wait()
		b.Logf("Total submitted tasks: %d", atomic.LoadInt64(&submittedCount))
		pool.Close()
	}
}

// = BenchmarkScalingNoop (which does not wait for the tasks; this does not
// either, and Close follows as there).
func fibScalingNoop(b *testing.B, mode fibpool.Mode) {
	for _, capacity := range scalingCaps {
		b.Run(fmt.Sprintf("cap=%d", capacity), func(b *testing.B) {
			pool := newFib(mode, capacity, 100000)
			defer pool.Close()
			task := pool.counted(func() {})
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					pool.submit(task)
				}
			})
		})
	}
}

// = BenchmarkScalingSleep10ms.
func fibScalingSleep10ms(b *testing.B, mode fibpool.Mode) {
	for _, capacity := range scalingCaps {
		b.Run(fmt.Sprintf("cap=%d", capacity), func(b *testing.B) {
			pool := newFib(mode, capacity, 100000)
			defer pool.Close()
			task := pool.counted(sleep10ms)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					pool.submit(task)
				}
			})
			pool.Wait()
		})
	}
}

// = BenchmarkMetricsOverhead (without a collector).
func fibMetricsOverhead(b *testing.B, mode fibpool.Mode) {
	var input [256]byte
	for i := range input {
		input[i] = byte(i)
	}
	for _, workload := range []struct {
		name string
		task func()
	}{
		{"noop", func() {}},
		{"cpu", func() {
			var digest [32]byte
			for i := 0; i < 16; i++ {
				digest = sha256.Sum256(input[:])
			}
			runtime.KeepAlive(digest)
		}},
		{"sleep100us", func() { time.Sleep(100 * time.Microsecond) }},
	} {
		b.Run(workload.name, func(b *testing.B) {
			p := newFib(mode, 128, 4096)
			defer p.Close()
			task := p.counted(workload.task)
			for i := 0; i < 4096; i++ {
				p.submit(task)
			}
			p.Wait()
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					p.submit(task)
				}
			})
			p.Wait()
			b.StopTimer()
		})
	}
}

const adaptive = fibpool.ModeAdaptive

func BenchmarkFibAdaptive(b *testing.B) { fibGoSubmit(b, adaptive) }

func BenchmarkFibRunParallelAdaptive(b *testing.B) { fibRunParallel(b, adaptive) }

func BenchmarkFibSequentialAdaptive(b *testing.B) { fibSequential(b, adaptive) }

func BenchmarkFibBurstAdaptive(b *testing.B) { fibBurst(b, adaptive) }

func BenchmarkFibScalingNoopAdaptive(b *testing.B) { fibScalingNoop(b, adaptive) }

func BenchmarkFibScalingSleep10msAdaptive(b *testing.B) { fibScalingSleep10ms(b, adaptive) }

func BenchmarkFibMetricsOverheadAdaptive(b *testing.B) { fibMetricsOverhead(b, adaptive) }
