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
import type { AuditChainStatus } from '../types'

export type ChainState =
  | 'unsupported'
  | 'broken'
  | 'partial'
  | 'unverified'
  | 'verified'

export interface ResolvedChain {
  state: ChainState
  reason?: string
  firstBrokenSeq?: number
  missingToSeq?: number
}

/**
 * Reasons that mean the verifier could not check the chain at all. They
 * outrank every other field: a store reporting `unstable_secret` or
 * `secret_changed` must never render as verified, even if it also says it is
 * verifiable.
 */
const UNVERIFIABLE_REASONS: ReadonlySet<string> = new Set([
  'unstable_secret',
  'secret_changed',
])

const DAMAGED_REASONS: ReadonlySet<string> = new Set([
  'anchor_behind',
  'broken',
  'checkpoint_invalid',
  'hash_mismatch',
  'link_mismatch',
  'missing_anchor',
  'missing_row',
  'missing_tail',
  'sequence_gap',
])

/**
 * Derive the display state from the verifier report. `supported` never implies
 * `verified`: only `verifiable` without a break and without a capped scan does.
 * A non-verifiable report keeps its server reason so the UI shows why.
 */
export function resolveChainStatus(
  chain?: AuditChainStatus | null
): ResolvedChain {
  if (!chain || !chain.supported) {
    return { state: 'unsupported', reason: chain?.reason }
  }
  const firstBrokenSeq = chain.first_broken_seq ?? 0
  const missingToSeq = chain.missing_to_seq ?? 0
  if (
    chain.broken_at_event_id ||
    firstBrokenSeq > 0 ||
    missingToSeq > 0 ||
    (chain.reason !== undefined && DAMAGED_REASONS.has(chain.reason))
  ) {
    return {
      state: 'broken',
      reason:
        chain.reason && !UNVERIFIABLE_REASONS.has(chain.reason)
          ? chain.reason
          : 'broken',
      firstBrokenSeq,
      missingToSeq,
    }
  }
  if (chain.partial) {
    return { state: 'partial', reason: chain.reason }
  }
  if (chain.reason && UNVERIFIABLE_REASONS.has(chain.reason)) {
    return { state: 'unverified', reason: chain.reason }
  }
  if (!chain.verifiable) {
    return { state: 'unverified', reason: chain.reason }
  }
  return { state: 'verified' }
}
