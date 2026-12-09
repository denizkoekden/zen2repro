package main

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

func numaNodes() int {
	n := 0
	for {
		if _, err := os.Stat("/sys/devices/system/node/node" + strconv.Itoa(n)); err != nil {
			break
		}
		n++
	}
	if n == 0 {
		return 1
	}
	return n
}

// nodeCPUs returns the CPUs of a node in ascending order, from its sysfs cpulist ("0-3,16-19").
func nodeCPUs(node int) []int {
	b, err := os.ReadFile("/sys/devices/system/node/node" + strconv.Itoa(node) + "/cpulist")
	if err != nil {
		return nil
	}
	var cpus []int
	for _, part := range strings.Split(strings.TrimSpace(string(b)), ",") {
		lo, hi, ok := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil
		}
		z := a
		if ok {
			if z, err = strconv.Atoi(hi); err != nil {
				return nil
			}
		}
		for c := a; c <= z; c++ {
			cpus = append(cpus, c)
		}
	}
	return cpus
}

// pinToNode locks the goroutine to its OS thread and binds that thread to the CPUs of the node;
// with rel != 0 only the CPUs whose index within the node is set in rel are used.
func pinToNode(node int, rel uint64) bool {
	runtime.LockOSThread()
	var set [16]uint64
	found := false
	for k, c := range nodeCPUs(node) {
		if (rel == 0 || (k < 64 && rel&(1<<k) != 0)) && c < 1024 {
			set[c/64] |= 1 << (c % 64)
			found = true
		}
	}
	if !found {
		return false
	}
	_, _, e := syscall.RawSyscall(syscall.SYS_SCHED_SETAFFINITY, 0, unsafe.Sizeof(set), uintptr(unsafe.Pointer(&set)))
	return e == 0
}
