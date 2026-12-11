# Design — bind CPA credentials to channels

Parent: `12-10-account-management/prd.md`. Depends on child 3 (CPA client and settings). CPA facts: prefix via `PATCH /v0/management/auth-files/fields` with body `{"name": "<auth file name>", "prefix": "<p>"}` (`auth_files_fields.go:282-330,692-694`). Prefixed credentials serve model names `prefix/model` (`config.example.yaml:691`). `routing.force-model-prefix: true` makes unprefixed requests use only unprefixed credentials (`config.example.yaml:260`).

## 1. Binding model

- New table `cpa_bindings` (`model/cpa_binding.go`): `id`, `channel_id` (index), `prefix` (varchar 64, unique), `credential_names` (JSON list of CPA auth-file names), created/updated time. A credential name may appear in at most one binding, which a check in the same transaction enforces with a clear conflict error.
- The prefix is generated as `na-<channel_id>` and can be edited. It is validated as `^[a-z0-9][a-z0-9-]{1,62}$`.

## 2. Bind flow (root only, `/api/cpa/bindings`)

1. Preview: choose a channel and CPA credentials. The response shows the prefix, the credentials it will set, the models the channel will redirect, and conflicts.
2. Confirm: PATCH each credential's prefix on CPA, then save the binding, then write the channel model mapping additions `model → prefix/model` for each of the channel's models. Existing mapping entries are preserved: only missing keys are added, and conflicting keys are reported, not overwritten.
3. Unbind reverses the steps: clear the CPA prefix (PATCH `prefix: ""`), remove only the mapping entries this binding added (recorded in the binding row), and delete the row.
4. Partial failure: if a CPA PATCH fails, already-patched credentials are reverted, no binding is saved and the channel is unchanged. Each step is logged without the key.

## 3. force-model-prefix

new-api never changes CPA's `config.yaml`. The binding page shows CPA's current `routing.force-model-prefix` value (read through `GET /v0/management/config` when available) and the warning: "Without force-model-prefix, unbound channels can still use bound credentials." Turning it on is the user's decision on production CPA. Implementation can proceed without it, because binding works and only the exclusivity guarantee depends on it.

## 4. Frontend

A "CPA binding" card in the channel details/edit drawer for channels whose base URL is the configured CPA base URL. It contains the preview dialog, the bound credentials list with Unbind, and the force-model-prefix status line. The CPA source table on Accounts shows each credential's prefix/binding.

## 5. Compatibility

Additive table. Channels without a binding are unchanged. Mapping edits only add or remove the entries the binding owns, which a regression test with pre-existing mappings asserts.
