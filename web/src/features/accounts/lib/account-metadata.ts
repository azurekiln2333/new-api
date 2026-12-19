import type { AccountCredentialIdentity, UnifiedAccountRow } from '../types'

export const TAG_MAX_LENGTH = 64
export const TAGS_MAX_COUNT = 20
export const GROUP_NAME_MAX_LENGTH = 100

// Stable identity for metadata writes: local rows use the positive account id;
// CPA rows use the (source_id, auth_index) pair, never the visible name.
export function metadataIdentity(
  row: UnifiedAccountRow
): AccountCredentialIdentity {
  if (row.kind === 'native') {
    return { kind: 'local', account_id: row.account.id }
  }
  return {
    kind: 'cpa',
    source_id: row.sourceId,
    auth_index: row.credential.auth_index,
  }
}

export function identityKey(identity: AccountCredentialIdentity): string {
  return identity.kind === 'local'
    ? `local:${identity.account_id}`
    : `cpa:${identity.source_id}:${identity.auth_index}`
}

export function rowIdentityKey(row: UnifiedAccountRow): string {
  return identityKey(metadataIdentity(row))
}

// Validate a list of tag items as entered (one item per record, no
// delimiter splitting), so a tag containing commas or newlines round-trips
// unchanged. Empties are dropped; the first problem is reported without
// silently truncating or rewriting any tag.
export function validateTagItems(
  items: string[]
):
  | { ok: true; tags: string[] }
  | { ok: false; reason: 'too_many' | 'too_long' | 'duplicate' } {
  const values = items.map((value) => value.trim()).filter(Boolean)
  const seen = new Set<string>()
  for (const value of values) {
    if ([...value].length > TAG_MAX_LENGTH) {
      return { ok: false, reason: 'too_long' }
    }
    if (seen.has(value)) return { ok: false, reason: 'duplicate' }
    seen.add(value)
  }
  if (values.length > TAGS_MAX_COUNT) return { ok: false, reason: 'too_many' }
  return { ok: true, tags: values }
}

export function normalizeGroupName(raw: string): string | null {
  const value = raw.trim()
  if ([...value].length > GROUP_NAME_MAX_LENGTH) return null
  return value
}
