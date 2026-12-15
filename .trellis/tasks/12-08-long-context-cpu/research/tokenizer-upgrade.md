# Tokenizer BPE candidate — source evidence

## Owned boundary

Implementation owner: `fix_code_details` native implement agent. Worktree:
`E:/MyNewProjects/Temp/new-api-long-context-perf-20261208`. Ownership is limited
to `tokenkit/**`; root owns root-module dependency synchronization and the hosted
workflow. No local product test, build, benchmark, dependency installation or
formatter was run.

The first slice adds `tokenkit/tokenizer_benchmark_test.go` only. The second slice
changes the module's pinned tokenizer dependency and checksums; it does not change
tokenkit's segmentation, returned values, estimation weights or billing policy.

## Current cost and exact compatibility boundary

`tokenkit/tokenizer.go:37-54` scans every rune and invokes the codec on the original
string except at its established 1024-byte same-class-run cuts. Changes in rune
class alone do not split ordinary source/tool history. A parallel-only change
was rejected because it does not reduce total CPU work on the saturated two-core
node and gives ordinary mixed requests no benefit.

Tokenizer v0.8.1's `codec/codec.go:47-73` pre-tokenizes with regexp2, allocates a
string for each match, checks the vocabulary and merges misses. Its
`mergePairs:97-147` scans the remaining boundaries to find each minimum-rank pair
and shifts the slice after each merge, making a long piece quadratic. This is a
source-level cost; production CPU share has not been profiled.

## Pinned upstream comparison

- v0.8.1: `ca39f5c7bff9edfc9d70012c5dfdf23b44f7971e`
- v0.10.0: `ff13c9398c8cb8606553f923b49e66fe9d51ca2e`
- GitHub comparison: `tiktoken-go/tokenizer`, `v0.8.1...v0.10.0`

The complete comparison lists four changed files only:
`codec/codec.go`, `codec/vocab.go`, `tokenizer.go`, `tokenizer_test.go`.
Both vocabulary tables, pre-tokenizer regex files/generated engine and upstream
`go.mod`/`go.sum` are unchanged.

The Count/Encode loop is unchanged apart from a switch whose zero/default
`ErrorModeNone` branch does not alter input bytes. The public Codec interface
adds `ErrorMode`/`SetErrorMode`; tokenkit uses returned concrete codecs and has no
custom Codec implementation. New Decode changes are outside tokenkit Count's
execution path.

The v0.10 BPE routine keeps the previous scan for pieces below 96 bytes; longer
pieces use a typed min-heap and linked boundaries, ordered by rank then original
offset to preserve leftmost equal-rank merges. It is O(n log n), with O(n)
transient state. No shared cache or retained request text is introduced.

## Verification corpus

`TestCountCompatibilityCorpus` exercises 17 deterministic fixtures for o200k
(`gpt-6.1-sol`) and cl100k (`gpt-4`). Cases cover ordinary text, contractions,
multilingual text, code/tool histories, legacy invalid UTF-8, symbols, repeated
merge ties, 95/96/97-byte heap boundaries, 1023/1024/1025-byte existing run cuts,
multibyte cut positions, whitespace and cut-followed-by-history.

Each test checks Count against the codec's exact Encode length and checks the
codec's own Count/Encode equality. Explicit expected cut pieces protect tokenkit's
existing segmentation. It emits `COUNT_COMPAT` records containing count and SHA256
of the complete emitted token ID sequence; baseline and candidate records must
match byte-for-byte in the hosted job. These records support the version-change
gate; they do not replace the assertions or prove all possible inputs equivalent.

`BenchmarkCount` compares the same immutable initialized codecs on short input,
long plain ASCII, CJK, code/tool history, four distinct Unicode histories and a
pathological unbroken run. It records ns/op, B/op, allocs/op, MB/s and tokens/op.
No token result cache exists; distinct variants change values throughout. Hosted
measurements must retain short/ordinary results even when only the long-piece case
improves. `GOMAXPROCS=2` and the exact same benchmark file apply to both revisions.

## Dependency checksums and integration

Official `sum.golang.org/lookup/github.com/tiktoken-go/tokenizer@v0.10.0` supplied:

```text
github.com/tiktoken-go/tokenizer v0.10.0 h1:xcMbdR1D/rTF2/yEj1GQg3/jl5D9n5aQ546mr32di/w=
github.com/tiktoken-go/tokenizer v0.10.0/go.mod h1:eLA0t6nGvn9mDc7gt90qt7pMat+gE9ViqwQ6l9B+tA4=
```

Root must synchronize its indirect dependency and sums. Hosted checks include
`GOWORK=off go build ./...` and full tokenkit tests, baseline/candidate exact
corpus comparison, affected root tests and final-head CI. Product improvement and
production CPU percentages remain unmeasured until the hosted runs and deployed
sampling supply actual results.
