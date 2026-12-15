# Design

## Evidence boundary

`common/system_monitor.go` samples every five seconds and requires three consecutive over-threshold readings. `common/container_usage.go` uses cgroup CPU quota when available, otherwise host CPU usage. The reported number proves the admission guard fired; it does not identify which function consumed the CPU.

Investigate the long-context request call chain: parsed body ownership and copying, protocol conversion, token metadata and tokenization, billing preparation, request plugins and request-content logging. Identify one measured slice at a time. Reuse already parsed/derived values only when their lifetime and mutation rules make reuse valid; preserve retry isolation and tenant/request boundaries.

## Verification design

Keep a focused deterministic benchmark in the closest existing test file where feasible. Compare baseline and candidate using the same benchmark fixture on one hosted runner. Use realistic plain text, Unicode, code/tool history and distinct requests at short and long sizes. Record allocation counts as well as runtime so a CPU win cannot hide unbounded retained memory on a 2-GB node. Tests assert observable counts/bytes/contracts; benchmarks measure performance without flaky pass/fail timing thresholds.

No synthetic benchmark is evidence that the deployed node has already improved. A production before/after sample is a separate deliverable when access is available.
