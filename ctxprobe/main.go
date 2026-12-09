//go:build windows

// ctxprobe measures, for golang/go#81238 and CL 828724, how far a Windows
// exception dispatch writes below the faulting goroutine's SP, and the CONTEXT
// size InitializeContext reports for the host. The depth measurement follows
// lEx0's stackoverrun probe: on a goroutine stack grown to 256 KB (GC off, so
// it is never shrunk), 32 KB of unused stack below the faulting frame are
// painted, a recovered nil dereference is taken, and the lowest changed byte
// is found. Nothing is written outside this process's own goroutine stack.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"syscall"
	"unsafe"
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procInitializeContext        = kernel32.NewProc("InitializeContext")
	procGetEnabledXStateFeatures = kernel32.NewProc("GetEnabledXStateFeatures")
)

const (
	errInsufficientBuffer = 122
	errInvalidParameter   = 87
	errNotSupported       = 50
)

func contextFlags() (all, xstate uint32) {
	if runtime.GOARCH == "386" {
		return 0x1003f, 0x10040
	}
	return 0x10001f, 0x100040
}

// initializeContextSize mirrors CL 828724: with a nil buffer, InitializeContext
// fails with ERROR_INSUFFICIENT_BUFFER and reports the size.
func initializeContextSize(flags uint32) (uint32, uintptr) {
	var n uint32
	var ctx uintptr
	_, _, e := procInitializeContext.Call(0, uintptr(flags), uintptr(unsafe.Pointer(&ctx)), uintptr(unsafe.Pointer(&n)))
	if errno, _ := e.(syscall.Errno); uintptr(errno) != errInsufficientBuffer {
		return 0, uintptr(errno)
	}
	return n, 0
}

func enabledXState() uint64 {
	lo, hi, _ := procGetEnabledXStateFeatures.Call()
	if runtime.GOARCH == "386" {
		return uint64(lo) | uint64(hi)<<32
	}
	return uint64(lo)
}

var (
	markSP  uintptr
	nilp    *[1 << 16]byte
	sink    uintptr
	deepest uintptr
)

func pattern(a uintptr, seed byte) byte {
	x := uint64(a) * 0x9E3779B97F4A7C15
	return byte(x>>56) ^ seed
}

//go:noinline
func grow(n int) byte {
	var big [8 << 10]byte
	big[n%len(big)] = byte(n)
	if n > 0 {
		return grow(n-1) + big[0]
	}
	deepest = uintptr(unsafe.Pointer(&big[0]))
	return big[1]
}

//go:noinline
func hard(fault bool) byte {
	var x uintptr
	markSP = uintptr(unsafe.Pointer(&x))
	if fault {
		return nilp[byte(x)]
	}
	return byte(x)
}

//go:noinline
func soft(fault bool) byte {
	var x uintptr
	markSP = uintptr(unsafe.Pointer(&x))
	if fault {
		panic("soft")
	}
	return byte(x)
}

//go:noinline
func call1(kind int, fault bool) {
	defer func() { recover() }()
	if kind == 0 {
		hard(fault)
	} else {
		soft(fault)
	}
}

//go:noinline
func hpad(n, j, kind int, fault bool) {
	if n > 0 {
		hpad(n-1, j, kind, fault)
		return
	}
	switch j {
	case 0:
		h0(kind, fault)
	case 1:
		h1(kind, fault)
	case 2:
		h2(kind, fault)
	case 3:
		h3(kind, fault)
	}
}

//go:noinline
func h0(kind int, fault bool) { call1(kind, fault) }

//go:noinline
func h1(kind int, fault bool) {
	var p [8]byte
	sink = uintptr(unsafe.Pointer(&p))
	call1(kind, fault)
	sink += uintptr(p[0])
}

//go:noinline
func h2(kind int, fault bool) {
	var p [16]byte
	sink = uintptr(unsafe.Pointer(&p))
	call1(kind, fault)
	sink += uintptr(p[0])
}

//go:noinline
func h3(kind int, fault bool) {
	var p [24]byte
	sink = uintptr(unsafe.Pointer(&p))
	call1(kind, fault)
	sink += uintptr(p[0])
}

const paint = 32 << 10

//go:noinline
func probe(kind, n, j int, seed byte) (int, uintptr, error) {
	hpad(n, j, kind, false)
	top := markSP
	bot := top - paint
	if bot < deepest {
		return 0, 0, fmt.Errorf("stack not grown enough")
	}
	for a := bot; a < top; a++ {
		*(*byte)(unsafe.Pointer(a)) = pattern(a, seed)
	}
	hpad(n, j, kind, true)
	if markSP != top {
		return 0, 0, fmt.Errorf("faulting frame moved")
	}
	for a := bot; a < top; a++ {
		if *(*byte)(unsafe.Pointer(a)) != pattern(a, seed) {
			if a == bot {
				return 0, 0, fmt.Errorf("writes reach the bottom of the painted area")
			}
			return int(top - a), top, nil
		}
	}
	return 0, top, nil
}

type result struct {
	GoVersion    string  `json:"go"`
	Arch         string  `json:"arch"`
	XStateMask   string  `json:"xstate_mask"`
	CtxXState    uint32  `json:"ictx_xstate"`
	CtxXStateErr uintptr `json:"ictx_xstate_err,omitempty"`
	CtxAll       uint32  `json:"ictx_all"`
	CLReserve    uint32  `json:"cl_reserve"`
	ByMod        [8]int  `json:"depth_by_mod64"`
	DepthHard    int     `json:"depth_hard"`
	DepthSoft    int     `json:"depth_soft"`
	Varies       bool    `json:"varies"`
	StockBelowLo int     `json:"stock_below_lo"`
	CLSpare      int     `json:"cl_spare"`
	Err          string  `json:"err,omitempty"`
}

func main() {
	debug.SetGCPercent(-1)
	r := result{GoVersion: runtime.Version(), Arch: runtime.GOARCH}
	r.XStateMask = fmt.Sprintf("%#x", enabledXState())
	all, xs := contextFlags()
	r.CtxXState, r.CtxXStateErr = initializeContextSize(all | xs)
	r.CtxAll, _ = initializeContextSize(all)
	n := r.CtxXState
	if r.CtxXStateErr == errNotSupported || r.CtxXStateErr == errInvalidParameter {
		n = r.CtxAll
	}
	r.CLReserve = max(n+2048, 4096)
	for i := range r.ByMod {
		r.ByMod[i] = -1
	}

	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		grow(32)
		for rep := 0; rep < 3; rep++ {
			for n := 0; n < 4; n++ {
				for j := 0; j < 4; j++ {
					d, m, e := probe(0, n, j, byte(0x5a+rep*16+n*4+j))
					if e != nil {
						err = e
						return
					}
					slot := (m % 64) / 8
					if r.ByMod[slot] >= 0 && (r.ByMod[slot]-d >= 8 || d-r.ByMod[slot] >= 8) {
						r.Varies = true
					}
					r.ByMod[slot] = max(r.ByMod[slot], d)
					r.DepthHard = max(r.DepthHard, d)
				}
			}
			s, _, e := probe(1, 0, 0, byte(0xa5+rep))
			if e != nil {
				err = e
				return
			}
			r.DepthSoft = max(r.DepthSoft, s)
		}
	}()
	<-done
	if err != nil {
		r.Err = err.Error()
	}
	// The lowest SP a nosplit chain can reach is stack.lo + stackSystem + 8 on
	// amd64 (lEx0's derivation); the same offset is used for 386 as an
	// approximation.
	r.StockBelowLo = r.DepthHard - (4096 + 8)
	r.CLSpare = int(r.CLReserve) + 8 - r.DepthHard
	json.NewEncoder(os.Stdout).Encode(r)
}
