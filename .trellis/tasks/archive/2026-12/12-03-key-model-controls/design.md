# Design

Add optional `testable_models` to the existing Key status DTO, computed only for returned page rows using channel public model names and existing `KeyServesModel(index, name)`. Known empty scopes serialize `[]`. Frontend prefers this field and retains the old response fallback; do not copy the full mapping resolver into TypeScript.

Keep get_key_status page size capped at 100. Diagnostics request additional pages on demand with AbortSignal and retain selected stable allocation independently of list position. Do not fan out every Key or treat page one as a complete catalog.

ComboboxInput currently portals viewport-positioned content into a transformed clipping Dialog. Reuse existing combobox Portal/Positioner and available-height handling; preserve free text, focus and disabled behavior. Do not remove the Dialog scrolling boundary.

Model-editor shortcut reuses the existing mapping editor and retains draft models/scope under the same stable ID/revision. Existing mapping-source/target helpers drive target removal. Explicit removal from all scope materializes channel names into an allowlist, excludes only effective upstream targets, and preserves names that are also request sources.

Table model summary opens shared Dialog/ScrollArea and copy components. Key name waits for the separate identity task and is never synthesized from remark.
