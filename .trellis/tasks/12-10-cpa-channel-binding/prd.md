# Bind CPA credentials to channels

Parent: `12-10-account-management` and the local research file §3.3 (credential prefix, `force-model-prefix`). Depends on child 3. Blocked on the user's decision about turning on `routing.force-model-prefix` in production CPA.

## Goal

A channel can be restricted to specific CPA credentials: CPA credential prefix plus new-api's existing model redirect (`gpt-5` → `prefix/gpt-5`), one binding group per credential.

## Requirements

- R1. Assign a prefix to selected CPA credentials through `PATCH /v0/management/auth-files/fields` (root only, with preview and confirmation); one credential belongs to at most one binding group.
- R2. The bound channel gets the matching model redirect automatically or through a guided action; unrelated mappings preserved.
- R3. Document and show that without `force-model-prefix` unprefixed requests may still use prefixed credentials; turning it on is the user's decision and is not automated.

## Acceptance

- [ ] With a mocked CPA: binding sets the prefix and the channel redirect; unbinding reverses both; conflicts (credential already bound) are rejected.
- [ ] Existing channels and model mappings unchanged (regression tests); Playwright for the binding flow.
