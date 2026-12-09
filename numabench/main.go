// numabench: allocation and GC load on a pointer-heavy heap, for golang/go#78044.
// Builds a live heap of binary trees that the workers walk and partly replace,
// and reports throughput and GC cost as one JSON line.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type node struct {
	l, r atomic.Pointer[node]
	v    [4]uint64
}

func build(d int, rng *rand.Rand) *node {
	n := &node{}
	n.v[0] = rng.Uint64()
	if d > 0 {
		n.l.Store(build(d-1, rng))
		n.r.Store(build(d-1, rng))
	}
	return n
}

const (
	treeDepth  = 14 // 32767 nodes per tree, about 1.5 MB
	swapDepth  = 7  // replaced subtree: 255 nodes, same size as the old one
	sampleMask = 63
)

func main() {
	liveGB := flag.Float64("live", 4, "live heap in GB")
	secs := flag.Int("secs", 60, "measurement time in seconds")
	swapPct := flag.Int("swap", 10, "percentage of operations that replace a subtree")
	tag := flag.String("tag", "", "run label")
	gogc := flag.Int("gogc", 100, "GC percent")
	pinRel := flag.Uint64("pinrel", 0, "subset mask of CPUs within the node (0 = all)")
	pinNodes := flag.Int("pinnodes", 0, "pin worker w to node w % n (0 = all nodes)")
	pin := flag.Bool("pinthreads", false, "pin each worker thread to a NUMA node (Windows, Linux)")
	local := flag.Bool("local", false, "each worker only uses the trees it built itself")
	flag.Parse()

	debug.SetGCPercent(*gogc)
	W := runtime.GOMAXPROCS(0)
	nodes := numaNodes()
	pn := nodes
	if *pinNodes > 0 {
		pn = *pinNodes
	}
	var pinned atomic.Int32
	nodeBytes := 48.0
	perTree := float64(int(1)<<(treeDepth+1)-1) * nodeBytes
	R := int(*liveGB * (1 << 30) / perTree)
	roots := make([]atomic.Pointer[node], R)

	t0 := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < W; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			if *pin && pinToNode(w%pn, *pinRel) {
				pinned.Add(1)
			}
			rng := rand.New(rand.NewPCG(uint64(w), 1))
			for i := w; i < R; i += W {
				roots[i].Store(build(treeDepth, rng))
			}
		}(w)
	}
	wg.Wait()
	runtime.GC()
	buildSecs := time.Since(t0).Seconds()

	m0 := readMetrics()
	var stop atomic.Bool
	ops := make([]uint64, W)
	lat := make([][]float64, W)
	start := time.Now()
	for w := 0; w < W; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			if *pin && pinToNode(w%pn, *pinRel) {
				pinned.Add(1)
			}
			rng := rand.New(rand.NewPCG(uint64(w), 2))
			var sum uint64
			var n uint64
			for !stop.Load() {
				var ts time.Time
				if n&sampleMask == 0 {
					ts = time.Now()
				}
				idx := rng.IntN(R)
				if *local {
					idx = w + rng.IntN((R-w+W-1)/W)*W
				}
				cur := roots[idx].Load()
				var swapAt *node
				for d := 0; d < treeDepth && cur != nil; d++ {
					if d == treeDepth-swapDepth-1 {
						swapAt = cur
					}
					sum += cur.v[0]
					if rng.Uint32()&1 == 0 {
						cur = cur.l.Load()
					} else {
						cur = cur.r.Load()
					}
				}
				if swapAt != nil && rng.IntN(100) < *swapPct {
					if rng.Uint32()&1 == 0 {
						swapAt.l.Store(build(swapDepth, rng))
					} else {
						swapAt.r.Store(build(swapDepth, rng))
					}
				}
				if n&sampleMask == 0 {
					lat[w] = append(lat[w], float64(time.Since(ts).Nanoseconds()))
				}
				n++
			}
			ops[w] = n
			if sum == 42 {
				fmt.Fprintln(os.Stderr, "")
			}
		}(w)
	}
	time.Sleep(time.Duration(*secs) * time.Second)
	stop.Store(true)
	wg.Wait()
	elapsed := time.Since(start).Seconds()
	m1 := readMetrics()

	var total uint64
	var all []float64
	for w := 0; w < W; w++ {
		total += ops[w]
		all = append(all, lat[w]...)
	}
	sort.Float64s(all)
	pct := func(p float64) float64 {
		if len(all) == 0 {
			return 0
		}
		return all[int(p*float64(len(all)-1))]
	}
	gcCPU := m1["/cpu/classes/gc/total:cpu-seconds"] - m0["/cpu/classes/gc/total:cpu-seconds"]
	allCPU := m1["/cpu/classes/total:cpu-seconds"] - m0["/cpu/classes/total:cpu-seconds"]
	out := map[string]any{
		"tag":          *tag,
		"local":        *local,
		"gogc":         *gogc,
		"pinned":       pinned.Load(),
		"nodes":        nodes,
		"go":           runtime.Version(),
		"gomaxprocs":   W,
		"numcpu":       runtime.NumCPU(),
		"live_gb":      *liveGB,
		"trees":        R,
		"build_s":      round(buildSecs),
		"secs":         round(elapsed),
		"ops":          total,
		"ops_per_s":    round(float64(total) / elapsed),
		"ops_per_s_p":  round(float64(total) / elapsed / float64(W)),
		"p50_us":       round(pct(0.50) / 1e3),
		"p99_us":       round(pct(0.99) / 1e3),
		"gc_cycles":    m1["/gc/cycles/total:gc-cycles"] - m0["/gc/cycles/total:gc-cycles"],
		"gc_cpu_frac":  round(gcCPU / allCPU),
		"heap_live_gb": round(m1["/gc/heap/live:bytes"] / (1 << 30)),
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

func round(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }

func readMetrics() map[string]float64 {
	names := []string{"/cpu/classes/gc/total:cpu-seconds", "/cpu/classes/total:cpu-seconds",
		"/gc/cycles/total:gc-cycles", "/gc/heap/live:bytes"}
	s := make([]metrics.Sample, len(names))
	for i, n := range names {
		s[i].Name = n
	}
	metrics.Read(s)
	r := map[string]float64{}
	for _, x := range s {
		switch x.Value.Kind() {
		case metrics.KindUint64:
			r[x.Name] = float64(x.Value.Uint64())
		case metrics.KindFloat64:
			r[x.Name] = x.Value.Float64()
		}
	}
	return r
}
