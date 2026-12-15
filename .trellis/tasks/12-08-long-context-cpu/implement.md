# Execution

1. Read full billing rules and affected module specs. Research actual long-context call paths and recent history to avoid undoing existing optimizations.
2. Select the smallest justified optimization and record before/after semantic invariants. Publish ownership before code edits.
3. Add deterministic correctness regressions and hosted baseline/candidate benchmark comparison. Keep product builds/tests/formatting in Actions.
4. Implement the accepted slice in the dedicated worktree; independently review, commit and push through a PR.
5. Inspect actual measurement artifacts and failed logs, fix failures, and verify all final-head checks. Report exact gains and remaining production evidence.

Execution was requested explicitly with “光速给我优化性能”; no further planning approval is pending for the scoped behavior-preserving optimization.
