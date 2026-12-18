# Execution

1. Backend owner: controller/channel.go and existing controller/channel_multi_key_test.go only; publish testable_models contract before frontend consumption.
2. Existing F retains test dialog, channels/api.ts and types.ts. Fix scope reset and server candidates; add bounded page selection. Existing channel-test-key-selection.test.tsx gets explicit ownership.
3. Popup owner: shared ui/combobox-input.tsx and existing combobox/mapping suites. No dialog overflow workaround.
4. Management owner: multi-key-manage-dialog.tsx and multi-key-models-editor.tsx plus existing key-scope/layout suites. Preserve model/mapping drafts and frozen peer behavior.
5. G exclusively owns add-missing-keys.mjs. Hosted generator and sync yield reviewed seven-locale artifact.
6. Independent source review, precise root commits/PR and hosted frontend/controller checks; merge only green. Pi do not write Git. No local validation, generators, installs, DB operations, copies, worktrees, backup or deletion.
