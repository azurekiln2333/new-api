# Design

Use existing card containers with responsive wrapping/flexible children or equivalent grid spans. Last-row one/two cards fill available width; do not alter pagination or insert placeholders. Preserve stable channel drag targets and existing shared card components.

ModelPerfBadge currently renders up to 24 samples with flex:1, causing a single sample to stretch. Use five fixed equal slots filled by the latest valid chronological observations and gray placeholders for the rest. Existing color thresholds and time semantics remain.

Success sorting uses the performance summary for all filtered models, not merely the current page. Inspect the existing summary response first; its models list is distinct from requested recent series. Reuse existing metrics queries, cancellation and errors. Sort before pagination, unknown last in both directions, stable model-name tie break. Keep the current 24-hour summary unless an existing explicit window is selected.

New text is submitted to G's existing seven-language generator ownership. Model-priority routing files remain owned by A.
