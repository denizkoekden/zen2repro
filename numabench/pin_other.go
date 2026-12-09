//go:build !windows

package main

func numaNodes() int                      { return 1 }
func pinToNode(node int, rel uint64) bool { return false }
