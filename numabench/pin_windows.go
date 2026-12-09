package main

import (
	"runtime"
	"syscall"
	"unsafe"
)

var (
	k32             = syscall.NewLazyDLL("kernel32.dll")
	procHighestNode = k32.NewProc("GetNumaHighestNodeNumber")
	procNodeMask    = k32.NewProc("GetNumaNodeProcessorMask")
	procCurThread   = k32.NewProc("GetCurrentThread")
	procSetAffinity = k32.NewProc("SetThreadAffinityMask")
)

func numaNodes() int {
	var hi uint32
	procHighestNode.Call(uintptr(unsafe.Pointer(&hi)))
	return int(hi) + 1
}

// pinToNode locks the goroutine to its OS thread and binds that thread to the CPUs of the node;
// with rel != 0 only the CPUs whose index within the node is set in rel are used.
func pinToNode(node int, rel uint64) bool {
	runtime.LockOSThread()
	var mask uint64
	if r, _, _ := procNodeMask.Call(uintptr(node), uintptr(unsafe.Pointer(&mask))); r == 0 || mask == 0 {
		return false
	}
	if rel != 0 {
		var sub uint64
		k := 0
		for b := 0; b < 64; b++ {
			if mask&(1<<b) != 0 {
				if rel&(1<<k) != 0 {
					sub |= 1 << b
				}
				k++
			}
		}
		mask = sub
	}
	t, _, _ := procCurThread.Call()
	r, _, _ := procSetAffinity.Call(t, uintptr(mask))
	return r != 0
}
