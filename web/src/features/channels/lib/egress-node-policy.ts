/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// Channel egress node policy (design-proxy-mihomo-egress.md §4).
// Values live in ChannelSettings; refs are member:<endpoint_id> | group:<id>.
import type { TFunction } from 'i18next'

export type EgressNodeMode = 'direct' | 'include' | 'exclude'

export const EGRESS_NODE_MODES: readonly EgressNodeMode[] = [
  'direct',
  'include',
  'exclude',
]

export const MAX_EGRESS_NODE_REFS = 128
export const MAX_EGRESS_NODE_REF_BYTES = 32

const EGRESS_REF_PATTERN = /^(member|group):([1-9]\d*)$/

/**
 * Validates one reference without trimming: saved refs must already be
 * canonical so a stray space cannot be normalized into a wider policy.
 * IDs are validated as decimal strings, so IDs above 2^53 stay valid.
 */
export function normalizeEgressNodeRef(value: string): string | null {
  if (!value || value.length > MAX_EGRESS_NODE_REF_BYTES) return null
  const match = EGRESS_REF_PATTERN.exec(value)
  if (!match) return null
  const digits = match[2]
  if (
    digits.length > 19 ||
    (digits.length === 19 && digits > '9223372036854775807')
  ) {
    return null
  }
  return `${match[1]}:${digits}`
}

/** Validates every raw ref; returns invalid entries instead of dropping them. */
export function normalizeEgressNodeRefs(values: readonly string[]): {
  refs: string[]
  invalid: string[]
} {
  const invalid: string[] = []
  if (values.length > MAX_EGRESS_NODE_REFS) {
    return { refs: [], invalid: [...values] }
  }
  const seen = new Set<string>()
  for (const value of values) {
    const ref = normalizeEgressNodeRef(value)
    if (!ref) {
      invalid.push(value)
      continue
    }
    seen.add(ref)
  }
  return { refs: [...seen], invalid }
}

/** Plain representation used by the channel form. */
export interface EgressPolicyValue {
  mode: EgressNodeMode
  refs: string[]
}

export type EgressPolicyIssueCode =
  | 'mode'
  | 'direct-refs'
  | 'empty'
  | 'invalid-refs'
  | 'too-many'

export interface EgressPolicyIssue {
  code: EgressPolicyIssueCode
  key: string
  detail?: string
  value?: string
}

/** Validation error for the channel form; never coerces invalid input. */
export function egressPolicyIssue(
  value: EgressPolicyValue
): EgressPolicyIssue | null {
  if (!EGRESS_NODE_MODES.includes(value.mode)) {
    return {
      code: 'mode',
      key: 'Invalid egress mode',
      value: String(value.mode),
    }
  }
  if (value.mode === 'direct') {
    return value.refs.length > 0
      ? {
          code: 'direct-refs',
          key: 'Direct mode cannot carry egress refs',
        }
      : null
  }
  if (value.refs.length > MAX_EGRESS_NODE_REFS) {
    return {
      code: 'too-many',
      key: 'Too many egress node or group references',
    }
  }
  const { invalid, refs } = normalizeEgressNodeRefs(value.refs)
  if (invalid.length > 0) {
    return {
      code: 'invalid-refs',
      key: 'Invalid egress node or group reference',
      detail: invalid[0],
    }
  }
  if (refs.length === 0) {
    return {
      code: 'empty',
      key: 'Select at least one egress node or group',
    }
  }
  return null
}

export type EgressSettingBuildResult =
  | {
      ok: true
      /** Fragment merged into the channel setting JSON. */
      settings: {
        egress_node_mode?: EgressNodeMode
        egress_node_refs?: string[]
      }
    }
  | { ok: false; issue: EgressPolicyIssue }

/**
 * Builds the settings fragment for a channel save.
 * Legacy channels stay omitted; only an explicit switch back to direct writes
 * direct + []. An invalid selection is rejected and never saved as direct.
 */
export function buildEgressPolicySettings(input: {
  mode: EgressNodeMode
  refs: readonly string[]
  legacyUntouched: boolean
}): EgressSettingBuildResult {
  if (input.legacyUntouched && input.mode === 'direct') {
    return { ok: true, settings: {} }
  }
  const issue = egressPolicyIssue({ mode: input.mode, refs: [...input.refs] })
  if (issue) return { ok: false, issue }
  if (input.mode === 'direct') {
    return {
      ok: true,
      settings: { egress_node_mode: 'direct', egress_node_refs: [] },
    }
  }
  return {
    ok: true,
    settings: {
      egress_node_mode: input.mode,
      egress_node_refs: normalizeEgressNodeRefs(input.refs).refs,
    },
  }
}

/** Reads the saved policy; unknown modes/refs are flagged, not downgraded. */
export function readEgressPolicyFromSetting(setting: unknown): {
  mode: EgressNodeMode
  refs: string[]
  explicit: boolean
  issue: EgressPolicyIssue | null
} {
  const parsed = parseSettingObject(setting)
  const rawMode = parsed?.egress_node_mode
  const rawRefs = parsed?.egress_node_refs
  const explicit = rawMode !== undefined || rawRefs !== undefined
  if (!explicit) {
    return { mode: 'direct', refs: [], explicit: false, issue: null }
  }
  if (!EGRESS_NODE_MODES.includes(rawMode as EgressNodeMode)) {
    return {
      mode: 'direct',
      refs: [],
      explicit: true,
      issue: {
        code: 'mode',
        key: 'Invalid egress mode',
        value: String(rawMode),
      },
    }
  }
  const mode = rawMode as EgressNodeMode
  if (rawRefs !== undefined && !Array.isArray(rawRefs)) {
    return {
      mode,
      refs: [],
      explicit: true,
      issue: {
        code: 'invalid-refs',
        key: 'Invalid egress node or group reference',
        detail: String(rawRefs),
      },
    }
  }
  const refs = (rawRefs as unknown[] | undefined) ?? []
  const nonStrings = refs.filter((item) => typeof item !== 'string')
  if (nonStrings.length > 0) {
    return {
      mode,
      refs: [],
      explicit: true,
      issue: {
        code: 'invalid-refs',
        key: 'Invalid egress node or group reference',
        detail: String(nonStrings[0]),
      },
    }
  }
  const strings = refs as string[]
  const issue = egressPolicyIssue({ mode, refs: strings })
  return { mode, refs: strings, explicit: true, issue }
}

/**
 * Raw stored egress policy: the untouched JSON values plus a validation issue.
 * Invalid legacy records (null mode, mixed-type refs, non-canonical refs,
 * empty include, unknown mode) must be surfaced and explicitly corrected by
 * the administrator; they are never silently downgraded to direct.
 */
export interface RawEgressPolicy {
  present: boolean
  issue: EgressPolicyIssue | null
  mode: EgressNodeMode | null
  refs: string[]
}

/**
 * Form defaults for the egress policy of a saved channel. Only a setting that
 * omits both egress fields is an unconfigured direct channel; an explicit
 * null / unknown mode or non-array / mixed-type refs stay visible as invalid
 * values and are rejected on save until corrected.
 */
export interface ChannelSettingPolicy {
  mode: string
  refs: string[]
  issue: EgressPolicyIssue | null
}

export function parseChannelSettingPolicy(
  storedSettingRaw: string | null | undefined
): ChannelSettingPolicy {
  const parsed = parseSettingObject(storedSettingRaw)
  const hasMode = parsed !== null && 'egress_node_mode' in parsed
  const hasRefs = parsed !== null && 'egress_node_refs' in parsed
  if (!hasMode && !hasRefs) {
    return { mode: 'direct', refs: [], issue: null }
  }
  const rawMode = parsed?.egress_node_mode
  const rawRefs = parsed?.egress_node_refs
  if (!hasMode || !EGRESS_NODE_MODES.includes(rawMode as EgressNodeMode)) {
    return {
      mode: typeof rawMode === 'string' ? rawMode : 'invalid',
      refs: Array.isArray(rawRefs)
        ? rawRefs.filter((item): item is string => typeof item === 'string')
        : [],
      issue: {
        code: 'mode',
        key: 'Invalid egress mode',
        value: hasMode ? String(rawMode) : 'undefined',
      },
    }
  }
  const mode = rawMode as EgressNodeMode
  if (rawRefs !== undefined && !Array.isArray(rawRefs)) {
    return {
      mode,
      refs: [],
      issue: {
        code: 'invalid-refs',
        key: 'Invalid egress node or group reference',
        detail: String(rawRefs),
      },
    }
  }
  const rawList = (rawRefs as unknown[] | undefined) ?? []
  const nonStrings = rawList.filter((item) => typeof item !== 'string')
  const refs = rawList.filter(
    (item): item is string => typeof item === 'string'
  )
  if (nonStrings.length > 0) {
    return {
      mode,
      refs,
      issue: {
        code: 'invalid-refs',
        key: 'Invalid egress node or group reference',
        detail: String(nonStrings[0]),
      },
    }
  }
  return { mode, refs, issue: egressPolicyIssue({ mode, refs }) }
}

/** Reads the untouched stored policy from a channel setting JSON string. */
export function parseStoredEgressPolicy(
  storedSettingRaw: string | undefined
): RawEgressPolicy {
  const policy = parseChannelSettingPolicy(storedSettingRaw)
  const parsed = parseSettingObject(storedSettingRaw)
  const present =
    parsed !== null &&
    ('egress_node_mode' in parsed || 'egress_node_refs' in parsed)
  return {
    present,
    issue: policy.issue,
    mode: policy.mode === 'invalid' ? null : (policy.mode as EgressNodeMode),
    refs: policy.refs,
  }
}

/** Maps an egress validation issue to translated text with its offending value. */
export function egressPolicyIssueText(
  issue: EgressPolicyIssue,
  t: TFunction
): string {
  const label = t(issue.key)
  const detail = issue.detail ?? issue.value
  return detail ? `${label}: ${detail}` : label
}

/** Structured channel setting value: either a valid fragment or an error. */
export function buildEgressSettingJSONField(
  formMode: EgressNodeMode,
  formRefs: readonly string[],
  storedSettingRaw: string | undefined,
  formTouched: boolean
): EgressSettingBuildResult {
  if (!formTouched) {
    // Untouched forms never rewrite egress: the server keeps its stored
    // policy (legacy values included), including when the form value was
    // filtered on load. A stored policy that is present but unparsable is
    // rejected instead of being silently dropped from the save payload.
    const stored = parseStoredEgressPolicy(storedSettingRaw)
    if (stored.present) {
      return stored.issue
        ? { ok: false, issue: stored.issue }
        : { ok: true, settings: {} }
    }
    if (formMode === 'direct' && formRefs.length === 0) {
      return { ok: true, settings: {} }
    }
  }
  return buildEgressPolicySettings({
    mode: formMode,
    refs: formRefs,
    legacyUntouched: false,
  })
}

function parseSettingObject(setting: unknown): Record<string, unknown> | null {
  if (typeof setting === 'string') {
    if (!setting.trim()) return null
    try {
      const parsed: unknown = JSON.parse(setting)
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : null
    } catch {
      return null
    }
  }
  if (setting && typeof setting === 'object' && !Array.isArray(setting)) {
    return setting as Record<string, unknown>
  }
  return null
}

export interface EgressOptionLike {
  id: string
  name: string
}

/**
 * Human-readable ref label. Unknown refs keep their raw text so the
 * administrator can see and remove them instead of silently binding a
 * same-numbered entity (design §4 cross-site import rule).
 */
export function egressRefLabel(
  ref: string,
  groups: readonly EgressOptionLike[],
  endpoints: readonly EgressOptionLike[],
  t: (key: string) => string
): string {
  const normalized = normalizeEgressNodeRef(ref) ?? ref
  const match = EGRESS_REF_PATTERN.exec(normalized)
  if (!match) return `${ref} (${t('Unknown reference')})`
  const collection = match[1] === 'group' ? groups : endpoints
  const found = collection.find((item) => item.id === match[2])
  if (found) return found.name
  return `${normalized} (${t('Reference not found')})`
}
