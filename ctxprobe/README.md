# ctxprobe

Measures, for [golang/go#81238](https://github.com/golang/go/issues/81238) and
[CL 828724](https://go.dev/cl/828724), how far a Windows exception dispatch writes below the
faulting goroutine's SP, and the CONTEXT size `InitializeContext` reports on the host.

The depth measurement follows lEx0's
[stackoverrun](https://gist.github.com/lEx0/c229367248a5ccb2de967b1457579347) step 3: on a
goroutine stack grown to 256 KB with GC off, 32 KB of unused stack below the faulting frame are
painted, a recovered nil dereference is taken, and the lowest changed byte is found. Nothing is
written outside the process's own goroutine stack.

```
GOOS=windows GOARCH=amd64 go build -o ctxprobe.exe .
ctxprobe.exe
```

Output is one JSON line: `ictx_xstate` (what CL 828724 adds 2048 to), `cl_reserve`,
`depth_hard` (maximum over the eight 8-byte positions mod 64, also in `depth_by_mod64`),
`depth_soft` (Go's own panic path), `stock_below_lo` and `cl_spare` (lEx0's arithmetic for the
lowest SP a nosplit chain can reach, `stack.lo + stackSystem + 8`).

For the tests at the real stack bottom, stackoverrun was built with one change in `initConsts`,
so its `stackSystem` can be set to the reserve a patched runtime computes:

```go
if v := os.Getenv("SO_STACKSYSTEM"); v != "" {
	fmt.Sscan(v, &stackSystem)
}
```
