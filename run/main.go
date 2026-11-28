// Command run runs the two benchmark suites of this module, each on its own,
// and prints a Markdown summary of each:
//
//   - fib:   ./fibbench, fib's taskpool benchmarks with agilePool added: the
//     taskpool/benchmark comparison suite (BenchmarkPools) and the benchmarks
//     of the taskpool package itself. One test binary run, -count times.
//   - agile: ./agilebench, agilePool's benchmark directory with fib's
//     counterparts added. Every benchmark runs in a process of its own, so
//     that its CPU time and peak memory can be read from the process; the
//     order is reversed every other round.
//
// Run it from the module root:
//
//	go run ./run                       # both suites, once
//	go run ./run -count 3              # three runs: medians and spread notes
//	go run ./run -suite fib -fib 'BenchmarkPools/Handoff'
//	go run ./run -suite agile -agile 'Sequential'
//	go run ./run -summarize results/<dir>
//
// Raw output and the summaries go to results/<os>-<arch>-<time>/.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	suite     = flag.String("suite", "all", "suites to run: all, fib or agile")
	count     = flag.Int("count", 1, "runs of each benchmark; 3 or more for medians and spread notes")
	benchtime = flag.String("benchtime", "1s", "-test.benchtime; a duration, since agilePool's 10M-task benchmarks loop b.N times")
	cpu       = flag.String("cpu", "", "-test.cpu, e.g. 4,8 (default: the machine's GOMAXPROCS)")
	timeout   = flag.String("timeout", "60m", "-test.timeout of each test binary run")
	fibBench  = flag.String("fib", ".", "-test.bench pattern for the fib suite")
	agileRe   = flag.String("agile", ".", "regexp on the names of the agile suite's benchmarks to run")
	outDir    = flag.String("o", "", "output directory (default results/<os>-<arch>-<time>)")
	summarize = flag.String("summarize", "", "only summarize the output in this directory again")
	list      = flag.Bool("list", false, "list the benchmarks of both suites")
)

func main() {
	flag.Parse()
	if *summarize != "" {
		if err := writeSummaries(*summarize); err != nil {
			fatal(err)
		}
		return
	}
	if _, err := os.Stat("fibbench"); err != nil {
		fatal(fmt.Errorf("run it from the module root (no ./fibbench here)"))
	}
	if strings.HasSuffix(*benchtime, "x") {
		fatal(fmt.Errorf("-benchtime takes a duration, not a count: %s", *benchtime))
	}
	dir := *outDir
	if dir == "" {
		dir = filepath.Join("results", runtime.GOOS+"-"+runtime.GOARCH+"-"+time.Now().Format("20060102-150405"))
	}
	bins, err := os.MkdirTemp("", "vsagilepool-")
	if err != nil {
		fatal(err)
	}
	defer os.RemoveAll(bins)

	runFib := *suite == "all" || *suite == "fib"
	runAgile := *suite == "all" || *suite == "agile"
	if !runFib && !runAgile {
		fatal(fmt.Errorf("-suite is all, fib or agile, not %q", *suite))
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	fibBin := filepath.Join(bins, "fib.test"+exe)
	agileBin := filepath.Join(bins, "agile.test"+exe)
	for _, b := range []struct {
		on       bool
		bin, pkg string
	}{{runFib || *list, fibBin, "./fibbench"}, {runAgile || *list, agileBin, "./agilebench"}} {
		if !b.on {
			continue
		}
		fmt.Fprintln(os.Stderr, "building", b.pkg)
		cmd := exec.Command("go", "test", "-c", "-o", b.bin, b.pkg)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			fatal(err)
		}
	}
	if *list {
		for _, bin := range []string{fibBin, agileBin} {
			out, err := exec.Command(bin, "-test.list", "^Benchmark").Output()
			if err != nil {
				fatal(err)
			}
			fmt.Print(string(out))
		}
		return
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		fatal(err)
	}
	common := []string{"-test.run", "^$", "-test.benchtime", *benchtime, "-test.timeout", *timeout}
	if *cpu != "" {
		common = append(common, "-test.cpu", *cpu)
	}
	if runFib {
		f, err := os.Create(filepath.Join(dir, "fib.txt"))
		if err != nil {
			fatal(err)
		}
		args := append([]string{"-test.bench", *fibBench, "-test.count", strconv.Itoa(*count)}, common...)
		fmt.Fprintln(os.Stderr, "fib suite:", strings.Join(args, " "))
		cmd := exec.Command(fibBin, args...)
		out := io.MultiWriter(f, os.Stdout)
		cmd.Stdout, cmd.Stderr = out, out
		err = cmd.Run()
		f.Close()
		if err != nil {
			fatal(fmt.Errorf("fib suite: %w", err))
		}
	}
	if runAgile {
		if err := runAgileSuite(agileBin, dir, common); err != nil {
			fatal(err)
		}
	}
	if err := writeSummaries(dir); err != nil {
		fatal(err)
	}
	fmt.Fprintln(os.Stderr, "results:", dir)
}

// runAgileSuite runs every benchmark of the agile suite in a process of its
// own, count rounds, and appends each one's output to agile.txt followed by a
// line with the process's CPU time, peak memory and wall time.
func runAgileSuite(bin, dir string, common []string) error {
	out, err := exec.Command(bin, "-test.list", "^Benchmark").Output()
	if err != nil {
		return err
	}
	filter, err := regexp.Compile(*agileRe)
	if err != nil {
		return err
	}
	var names []string
	for _, name := range strings.Fields(string(out)) {
		if strings.HasPrefix(name, "Benchmark") && filter.MatchString(name) {
			names = append(names, name)
		}
	}
	f, err := os.Create(filepath.Join(dir, "agile.txt"))
	if err != nil {
		return err
	}
	defer f.Close()
	total := *count * len(names)
	done := 0
	for round := 1; round <= *count; round++ {
		order := slices.Clone(names)
		if round%2 == 0 {
			slices.Reverse(order)
		}
		for _, name := range order {
			done++
			fmt.Fprintf(os.Stderr, "agile suite [%d/%d] round %d %s\n", done, total, round, name)
			args := append([]string{"-test.bench", "^" + name + "$", "-test.benchmem"}, common...)
			cmd := exec.Command(bin, args...)
			w := io.MultiWriter(f, os.Stdout)
			cmd.Stdout, cmd.Stderr = w, w
			start := time.Now()
			err := cmd.Run()
			wall := time.Since(start)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			ps := cmd.ProcessState
			fmt.Fprintf(f, "### process round=%d bench=%s cpu=%.3f rss=%.1f wall=%.3f\n", round, name,
				(ps.UserTime() + ps.SystemTime()).Seconds(), maxRSSMB(ps), wall.Seconds())
		}
	}
	return nil
}

// maxRSSMB reads the peak resident memory of a finished process, in MiB, or
// -1 where the OS does not report it. Reflection keeps this file free of
// build tags: SysUsage is a *syscall.Rusage on Unix.
func maxRSSMB(ps *os.ProcessState) float64 {
	v := reflect.ValueOf(ps.SysUsage())
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return -1
	}
	f := v.Elem().FieldByName("Maxrss")
	if !f.IsValid() || !f.CanInt() {
		return -1
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return float64(f.Int()) / (1 << 20) // bytes
	}
	return float64(f.Int()) / 1024 // KiB
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "run:", err)
	os.Exit(1)
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

type result struct {
	name    string // full name without the -GOMAXPROCS suffix
	metrics map[string]float64
}

var procsSuffix = regexp.MustCompile(`-\d+$`)

// parseResults reads benchmark result lines, joining a name whose figures a
// log line pushed onto a later line. Lines starting with "### process" are
// handed to proc.
func parseResults(r io.Reader, proc func(fields map[string]string)) ([]result, []string, error) {
	var results []result
	var header []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	pending := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "### process ") {
			fields := map[string]string{}
			for _, kv := range strings.Fields(line)[2:] {
				if k, v, ok := strings.Cut(kv, "="); ok {
					fields[k] = v
				}
			}
			if proc != nil {
				proc(fields)
			}
			continue
		}
		for _, h := range []string{"goos: ", "goarch: ", "cpu: "} {
			if strings.HasPrefix(line, h) && !slices.Contains(header, line) {
				header = append(header, line)
			}
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(fields[0], "Benchmark"):
			if len(fields) < 3 || !isInt(fields[1]) {
				pending = fields[0]
				continue
			}
		case pending != "" && isInt(fields[0]) && len(fields) >= 3:
			fields = append([]string{pending}, fields...)
		default:
			continue
		}
		pending = ""
		res := result{name: procsSuffix.ReplaceAllString(fields[0], ""), metrics: map[string]float64{}}
		for i := 2; i+1 < len(fields); i += 2 {
			if v, err := strconv.ParseFloat(fields[i], 64); err == nil {
				res.metrics[fields[i+1]] = v
			}
		}
		if _, ok := res.metrics["ns/op"]; ok {
			results = append(results, res)
		}
	}
	return results, header, sc.Err()
}

func isInt(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

// ---------------------------------------------------------------------------
// Tables
// ---------------------------------------------------------------------------

// grid collects values by row and column in the order they first appear.
type grid struct {
	rows, cols []string
	cells      map[[2]string][]float64
}

func newGrid() *grid { return &grid{cells: map[[2]string][]float64{}} }

func (g *grid) add(row, col string, v float64) {
	if !slices.Contains(g.rows, row) {
		g.rows = append(g.rows, row)
	}
	if !slices.Contains(g.cols, col) {
		g.cols = append(g.cols, col)
	}
	g.cells[[2]string{row, col}] = append(g.cells[[2]string{row, col}], v)
}

func (g *grid) get(row, col string) []float64 { return g.cells[[2]string{row, col}] }

// orderCols puts the columns named in order first, in that order.
func (g *grid) orderCols(order []string) {
	slices.SortStableFunc(g.cols, func(a, b string) int {
		ia, ib := slices.Index(order, a), slices.Index(order, b)
		if ia < 0 {
			ia = len(order)
		}
		if ib < 0 {
			ib = len(order)
		}
		return ia - ib
	})
}

// spreadNote is the max/min ratio over a cell's runs above which a table
// flags it.
const spreadNote = 1.3

// table prints main's medians as the cells of a Markdown table, with extra's
// medians after a slash where extra has them: the lowest main value of a row
// in bold, * after a cell whose main values spread more than spreadNote.
func table(w io.Writer, first string, main, extra *grid, format func(float64) string, formatExtra func(float64) string) {
	header := append([]string{first}, main.cols...)
	var rows [][]string
	for _, row := range main.rows {
		best := -1.0
		for _, col := range main.cols {
			if vs := main.get(row, col); len(vs) > 0 && (best < 0 || median(vs) < best) {
				best = median(vs)
			}
		}
		line := []string{row}
		for _, col := range main.cols {
			vs := main.get(row, col)
			if len(vs) == 0 {
				line = append(line, "-")
				continue
			}
			cell := format(median(vs))
			if extra != nil {
				if xs := extra.get(row, col); len(xs) > 0 {
					cell += " / " + formatExtra(median(xs))
				} else {
					cell += " / -"
				}
			}
			if median(vs) == best && len(main.cols) > 1 {
				cell = "**" + cell + "**"
			}
			if slices.Max(vs) > spreadNote*slices.Min(vs) {
				cell += " *"
			}
			line = append(line, cell)
		}
		rows = append(rows, line)
	}
	widths := make([]int, len(header))
	for _, line := range append([][]string{header}, rows...) {
		for i, c := range line {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	print := func(line []string) {
		for i, c := range line {
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c))
			if i == 0 {
				line[i] = c + pad
			} else {
				line[i] = pad + c
			}
		}
		fmt.Fprintln(w, "| "+strings.Join(line, " | ")+" |")
	}
	print(slices.Clone(header))
	rule := make([]string, len(header))
	for i := range rule {
		rule[i] = strings.Repeat("-", widths[i])
		if i > 0 {
			rule[i] = rule[i][:len(rule[i])-1] + ":"
		}
	}
	fmt.Fprintln(w, "| "+strings.Join(rule, " | ")+" |")
	for _, line := range rows {
		print(line)
	}
}

func median(values []float64) float64 {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// plain prints a number with thousands separators, one decimal below 100.
func plain(v float64) string {
	if v >= 100 {
		s := strconv.FormatFloat(v, 'f', 0, 64)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		return s
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// duration prints nanoseconds in the unit that suits them.
func duration(ns float64) string {
	switch {
	case ns >= 1e9:
		return strconv.FormatFloat(ns/1e9, 'f', 3, 64) + " s"
	case ns >= 1e6:
		return strconv.FormatFloat(ns/1e6, 'f', 2, 64) + " ms"
	case ns >= 1e4:
		return strconv.FormatFloat(ns/1e3, 'f', 1, 64) + " µs"
	}
	return plain(ns) + " ns"
}

func writeSummaries(dir string) error {
	wrote := false
	for _, s := range []struct {
		in, out string
		sum     func(io.Reader, io.Writer) error
	}{{"fib.txt", "fib.md", summarizeFib}, {"agile.txt", "agile.md", summarizeAgile}} {
		in, err := os.Open(filepath.Join(dir, s.in))
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		var b strings.Builder
		err = s.sum(in, &b)
		in.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", s.in, err)
		}
		if err := os.WriteFile(filepath.Join(dir, s.out), []byte(b.String()), 0o644); err != nil {
			return err
		}
		fmt.Println()
		fmt.Print(b.String())
		wrote = true
	}
	if !wrote {
		return fmt.Errorf("no fib.txt or agile.txt in %s", dir)
	}
	return nil
}

// ---------------------------------------------------------------------------
// fib suite
// ---------------------------------------------------------------------------

var fibPoolOrder = []string{"agilepool", "fib-adaptive", "nbio", "ants", "gopool", "fnet"}

var fibDescriptions = []string{
	"`Pools/Handoff`: one submitter, one task at a time, waiting for each: latency on a lightly loaded server",
	"`Pools/ParallelTiny`: every P submits empty tasks at once: contention on the pool itself",
	"`Pools/LoopCPUShort`, `LoopCPULong`: GOMAXPROCS/4 submitters, as event loops, feeding CPU-bound tasks of ~50 / ~2000 rounds",
	"`Pools/LoopBlocking`: the same with tasks that sleep 1ms: how fast the pool fans out",
	"`Pools/LoopMixed`: one task in ten sleeps 500µs, the rest spin 500 rounds",
	"`Pools/Bursts`: rounds of 256 short tasks with a 2ms idle gap, left out of the timing: reuse of warm workers",
	"`GoTask`: one task at a time to a pool of one worker, waiting for each",
	"`LoopBatch`: GOMAXPROCS/4 loops handing over batches of tasks (spin 50 or 1000 rounds); agilePool has no batch submit and takes them one by one",
	"`ParallelGo`: every P submits tasks of 100 spin rounds",
	"`Latency`: loops submit batches of 16 with 20µs pauses; p50/p99 of the wait between submission and start",
	"`BlockingFanOut`: rounds of 256 tasks that block until all 256 hold a worker: how fast the pool fans out",
}

func summarizeFib(r io.Reader, w io.Writer) error {
	results, header, err := parseResults(r, nil)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return fmt.Errorf("no benchmark results")
	}
	suiteNS, suiteCPU := newGrid(), newGrid()
	pkgNS, pkgCPU := newGrid(), newGrid()
	p50, p99 := newGrid(), newGrid()
	for _, res := range results {
		parts := strings.Split(strings.TrimPrefix(res.name, "Benchmark"), "/")
		pool := parts[len(parts)-1]
		row := strings.Join(parts[:len(parts)-1], "/")
		ns, cpuGrid := pkgNS, pkgCPU
		if parts[0] == "Pools" {
			ns, cpuGrid = suiteNS, suiteCPU
			row = strings.Join(parts[1:len(parts)-1], "/")
		}
		ns.add(row, pool, res.metrics["ns/op"])
		for unit, v := range res.metrics {
			if strings.HasPrefix(unit, "cpu-ns/") {
				cpuGrid.add(row, pool, v)
			}
		}
		if v, ok := res.metrics["p50-ns"]; ok {
			p50.add(row, pool, v)
			p99.add(row, pool, res.metrics["p99-ns"])
		}
	}
	for _, g := range []*grid{suiteNS, pkgNS, p50} {
		g.orderCols(fibPoolOrder)
	}
	fmt.Fprintln(w, "# fib suite: fib's taskpool benchmarks, agilePool added")
	fmt.Fprintln(w)
	for _, h := range header {
		fmt.Fprintln(w, h+"  ")
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Medians of %s; fastest in bold; * runs spread more than %.1fx.\n", runsOf(suiteNS, pkgNS), spreadNote)
	if len(suiteNS.rows) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "## taskpool/benchmark (BenchmarkPools): ns/op / cpu-ns/op")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Every pool gets 1000 workers per P; nbio, fib and agilePool hold 200,000 queued tasks (agilePool: 100,000 handoff + 100,000 overflow).")
		fmt.Fprintln(w)
		table(w, "scenario", suiteNS, suiteCPU, plain, plain)
	}
	if len(pkgNS.rows) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "## taskpool package benchmarks: ns/op / cpu-ns/task")
		fmt.Fprintln(w)
		table(w, "benchmark", pkgNS, pkgCPU, plain, plain)
	}
	if len(p50.rows) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "## Latency: p50 / p99 wait before a task starts")
		fmt.Fprintln(w)
		table(w, "benchmark", p50, p99, duration, duration)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "What they measure:")
	fmt.Fprintln(w)
	for _, d := range fibDescriptions {
		fmt.Fprintln(w, "- "+d)
	}
	return nil
}

func runsOf(grids ...*grid) string {
	n := 0
	for _, g := range grids {
		for _, vs := range g.cells {
			n = max(n, len(vs))
		}
	}
	if n == 1 {
		return "1 run"
	}
	return strconv.Itoa(n) + " runs"
}

// ---------------------------------------------------------------------------
// agile suite
// ---------------------------------------------------------------------------

var agileVariantOrder = []string{"agilepool", "agilepool-minheap", "agilepool-ringqueue", "agilepool-slice", "agilepool-treap",
	"fib-adaptive", "goroutine-sem", "goroutine"}

var (
	reAgile  = regexp.MustCompile(`^BenchmarkAgilePool(RunParallel|Sequential|Burst)?(LinkedList|MinHeap|RingQueue|Slice|Treap)$`)
	reFib    = regexp.MustCompile(`^BenchmarkFib(RunParallel|Sequential|Burst|ScalingNoop|ScalingSleep10ms|MetricsOverhead)?(AdaptiveChan|Adaptive|Elastic)$`)
	rePlain  = regexp.MustCompile(`^Benchmark(ScalingNoop|ScalingSleep10ms|MetricsOverhead)$`)
	families = map[string]string{"": "GoSubmit10M", "RunParallel": "RunParallel", "Sequential": "Sequential10M", "Burst": "Burst"}
)

// agileKey maps one of the agile suite's top-level benchmarks to the family
// it belongs to (a table row) and the pool it runs (a column).
func agileKey(top string) (family, variant string) {
	if m := reAgile.FindStringSubmatch(top); m != nil {
		variant = "agilepool"
		if m[2] != "LinkedList" {
			variant += "-" + strings.ToLower(m[2])
		}
		return families[m[1]], variant
	}
	if m := reFib.FindStringSubmatch(top); m != nil {
		family = m[1]
		if f, ok := families[family]; ok {
			family = f
		}
		variant = map[string]string{"Adaptive": "fib-adaptive", "AdaptiveChan": "fib-adaptive-chan", "Elastic": "fib-elastic"}[m[2]]
		return family, variant
	}
	if m := rePlain.FindStringSubmatch(top); m != nil {
		return m[1], "agilepool"
	}
	switch top {
	case "BenchmarkNativeGoroutine":
		return "Sequential10M", "goroutine-sem"
	case "BenchmarkNativeGoroutineNoLimit":
		return "Sequential10M", "goroutine"
	}
	return strings.TrimPrefix(top, "Benchmark"), "agilepool"
}

var agileDescriptions = []string{
	"`GoSubmit10M` (BenchmarkAgilePool<container>): 10M tasks of 10ms sleep from one loop (agilePool's original starts a goroutine per task; changed here), 50k workers, handoff queue 10,000; floor 2 s",
	"`Sequential10M` (BenchmarkAgilePoolSequential<container>, BenchmarkNativeGoroutine*): 10M tasks of 10ms sleep from one loop, 20k workers; floor 5 s",
	"`RunParallel` (BenchmarkAgilePoolRunParallel<container>): every P submits tasks of 10ms sleep, 50k workers; floor 200 ns/op",
	"`Burst` (BenchmarkAgilePoolBurst<container>): 20k submitters at 200k tasks/s with two 2s bursts of 1.5M/s, 10 s in all: wall time is fixed, compare CPU",
	"`ScalingNoop/cap=N` (BenchmarkScalingNoop): every P submits empty tasks, N workers",
	"`ScalingSleep10ms/cap=N` (BenchmarkScalingSleep10ms): every P submits tasks of 10ms sleep, N workers; floor 10ms/N",
	"`MetricsOverhead/*` (BenchmarkMetricsOverhead): every P submits to a warm pool of 128 workers: empty tasks, 16 sha256 rounds, 100µs sleep",
	"`RingQueueRemoveExpired`: agilePool's idle-container cleaner; agilePool only",
}

func summarizeAgile(r io.Reader, w io.Writer) error {
	procCPU, procRSS, procWall := newGrid(), newGrid(), newGrid()
	results, header, err := parseResults(r, func(f map[string]string) {
		family, variant := agileKey(f["bench"])
		for _, x := range []struct {
			g   *grid
			key string
		}{{procCPU, "cpu"}, {procRSS, "rss"}, {procWall, "wall"}} {
			if v, err := strconv.ParseFloat(f[x.key], 64); err == nil && v >= 0 {
				x.g.add(family, variant, v)
			}
		}
	})
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return fmt.Errorf("no benchmark results")
	}
	ns, allocs := newGrid(), newGrid()
	for _, res := range results {
		top, sub, _ := strings.Cut(res.name, "/")
		family, variant := agileKey(top)
		row := family
		if sub != "" {
			row += "/" + sub
		}
		ns.add(row, variant, res.metrics["ns/op"])
		if v, ok := res.metrics["allocs/op"]; ok {
			allocs.add(row, variant, v)
		}
	}
	for _, g := range []*grid{ns, procCPU, procWall} {
		g.orderCols(agileVariantOrder)
	}
	fmt.Fprintln(w, "# agile suite: agilePool's benchmarks, fib added")
	fmt.Fprintln(w)
	for _, h := range header {
		fmt.Fprintln(w, h+"  ")
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Medians of %s; fastest in bold; * runs spread more than %.1fx. Every pool in a row gets the same worker ceiling and holds as many queued tasks (fib's queue = agilePool's handoff queue + its 100,000-task overflow).\n", runsOf(ns), spreadNote)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## time per op / allocs per op")
	fmt.Fprintln(w)
	table(w, "benchmark", ns, allocs, duration, plain)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## process: CPU seconds / peak RSS MiB")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "One process per benchmark; for ScalingNoop, ScalingSleep10ms and MetricsOverhead it covers all their sub-benchmarks, and every b.N the framework tried.")
	fmt.Fprintln(w)
	table(w, "benchmark", procCPU, procRSS, func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) },
		func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) })
	fmt.Fprintln(w)
	fmt.Fprintln(w, "What they measure:")
	fmt.Fprintln(w)
	for _, d := range agileDescriptions {
		fmt.Fprintln(w, "- "+d)
	}
	return nil
}
