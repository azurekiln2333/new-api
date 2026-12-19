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
import { describe, expect, it } from 'vitest'

import { resolveChainStatus } from '../lib/chain'
import type { AuditChainStatus } from '../types'

const chain = (patch: Partial<AuditChainStatus> = {}): AuditChainStatus => ({
  supported: true,
  verifiable: true,
  partial: false,
  verified_rows: 10,
  total_rows: 10,
  generation: 1,
  ...patch,
})

describe('resolveChainStatus', () => {
  it('reports unsupported stores without claiming verification', () => {
    expect(resolveChainStatus(null)).toEqual({
      state: 'unsupported',
      reason: undefined,
    })
    expect(resolveChainStatus(chain({ supported: false }))).toEqual({
      state: 'unsupported',
      reason: undefined,
    })
  })

  it('reports a broken chain from the first broken sequence', () => {
    expect(
      resolveChainStatus(chain({ verifiable: false, first_broken_seq: 7 }))
    ).toEqual({
      state: 'broken',
      reason: 'broken',
      firstBrokenSeq: 7,
      missingToSeq: 0,
    })
  })

  it('reports a broken chain from a missing tail', () => {
    expect(
      resolveChainStatus(
        chain({
          verifiable: false,
          missing_to_seq: 12,
          broken_at_event_id: 'evt-1',
        })
      )
    ).toMatchObject({ state: 'broken', missingToSeq: 12 })
  })

  it.each(['unstable_secret', 'secret_changed'])(
    'never reports %s as verified even though every row scanned',
    (reason) => {
      expect(resolveChainStatus(chain({ verifiable: false, reason }))).toEqual({
        state: 'unverified',
        reason,
      })
    }
  )

  it.each(['unstable_secret', 'secret_changed'])(
    'does not hide %s behind a contradictory verifiable flag',
    (reason) => {
      expect(resolveChainStatus(chain({ reason })).state).not.toBe('verified')
    }
  )

  it.each([
    'anchor_behind',
    'checkpoint_invalid',
    'hash_mismatch',
    'link_mismatch',
    'missing_anchor',
    'missing_row',
    'missing_tail',
    'sequence_gap',
  ])('preserves the concrete damage reason %s', (reason) => {
    expect(resolveChainStatus(chain({ verifiable: false, reason }))).toEqual({
      state: 'broken',
      reason,
      firstBrokenSeq: 0,
      missingToSeq: 0,
    })
  })

  it('keeps detected damage ahead of a signing-key change reason', () => {
    expect(
      resolveChainStatus(
        chain({
          reason: 'secret_changed',
          verifiable: false,
          first_broken_seq: 3,
        })
      )
    ).toEqual({
      state: 'broken',
      reason: 'broken',
      firstBrokenSeq: 3,
      missingToSeq: 0,
    })
  })

  it('reports a capped scan as partial, not verified', () => {
    expect(resolveChainStatus(chain({ partial: true }))).toEqual({
      state: 'partial',
      reason: undefined,
    })
  })

  it('reports a store that cannot verify as unverified', () => {
    expect(
      resolveChainStatus(
        chain({ verifiable: false, verified_rows: 0, total_rows: 4 })
      )
    ).toEqual({ state: 'unverified', reason: undefined })
  })

  it('only reports verified when the verifier says so', () => {
    expect(resolveChainStatus(chain())).toEqual({ state: 'verified' })
  })

  it('ignores row counts when the verifier withheld its verdict', () => {
    // verified_rows === total_rows is not proof; a reason still blocks it.
    expect(
      resolveChainStatus(
        chain({ verifiable: false, partial: false, reason: 'unstable_secret' })
      ).state
    ).toBe('unverified')
  })
})
