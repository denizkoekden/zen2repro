# numabench

Throughput of an allocating, pointer-heavy Go program on a multi-node machine, for
[golang/go#78044](https://github.com/golang/go/issues/78044) and
[#65694](https://github.com/golang/go/issues/65694).

Each worker builds binary trees (14 levels, 32767 nodes each) until the live heap reaches `-live`
GB, then walks random root-to-leaf paths. In `-swap` percent of the operations it replaces a
255-node subtree with a new one of the same size, so the live heap stays flat and the GC keeps
running. Output is one JSON line with `ops_per_s`, `gc_cpu_frac`, `gc_cycles` and `heap_live_gb`.

```
GOOS=windows GOARCH=amd64 go build -o numabench.exe .
```

Flags:

- `-live` live heap in GB, `-secs` measurement time, `-swap` replace percentage (0 = no allocation
  after the build), `-gogc` GC percent, `-tag` label copied into the output.
- `-local` each worker only uses the trees it built itself.
- `-pinthreads` (Windows, Linux) locks each worker to its OS thread and binds it to node `w % n`, with
  `n` from `-pinnodes` (0 = all nodes) and `-pinrel` as a CPU subset mask within the node.

Layouts used in #78044 (Windows, 2 nodes with 28 logical CPUs each):

```
rem 1 process on node 0
start /NODE 0 /AFFINITY 0xFFFFFFF /B /WAIT numabench.exe -live 8
rem 2 processes, one per node, 4 GB each
start /NODE 0 /AFFINITY 0xFFFFFFF numabench.exe -live 4
start /NODE 1 /AFFINITY 0xFFFFFFF numabench.exe -live 4
rem 1 process over both nodes, workers pinned per node
numabench.exe -live 8 -pinthreads -local
```
