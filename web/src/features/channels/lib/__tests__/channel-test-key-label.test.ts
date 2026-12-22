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
import { describe, expect, test } from 'vitest'

import {
  formatTestKeyFailureReason,
  formatTestKeyFailureSummary,
  formatTestKeyLabel,
} from '../channel-test-key-label'

/** Stand-in for i18next: echoes the key so the assertions read as source text. */
function echo(key: string, options?: Record<string, unknown>): string {
  if (!options) return key
  return key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
    String(options[name] ?? '')
  )
}

describe('formatTestKeyLabel', () => {
  test('names the key by number when the server sends no operator name', () => {
    expect(formatTestKeyLabel({ keyIndex: 1 }, echo)).toBe('Key #2')
  })

  test('names both the number and the operator name when both exist', () => {
    expect(formatTestKeyLabel({ keyIndex: 0, keyName: 'team-b' }, echo)).toBe(
      'Key #1 (team-b)'
    )
  })

  test('shows nothing for a single-key channel without a key number', () => {
    expect(formatTestKeyLabel({ keyIndex: null }, echo)).toBe('')
    expect(formatTestKeyLabel({}, echo)).toBe('')
  })
})

describe('formatTestKeyFailureSummary', () => {
  test('translates each reason class and the keys in it', () => {
    expect(
      formatTestKeyFailureSummary(
        [
          { code: 'disabled_by_administrator', keys: [2] },
          { code: 'budget_exhausted', keys: [1, 3] },
        ],
        echo
      )
    ).toBe(
      'Disabled by an administrator: Key #2; Budget exhausted: Key #1, Key #3'
    )
  })

  test('keeps the model name of a key that does not allow it', () => {
    expect(
      formatTestKeyFailureReason(
        { code: 'key_does_not_allow_model', keys: [1], model: 'gpt-4.1' },
        echo
      )
    ).toBe('These keys do not allow model "gpt-4.1": Key #1')
  })

  test('reports a channel without keys', () => {
    expect(
      formatTestKeyFailureSummary([{ code: 'channel_has_no_keys' }], echo)
    ).toBe('The channel has no keys')
  })

  test('reports a failed budget read for its own keys', () => {
    expect(
      formatTestKeyFailureSummary(
        [{ code: 'budget_status_read_failed', keys: [1, 2] }],
        echo
      )
    ).toBe('Budget status read failed: Key #1, Key #2')
  })

  test('falls back to the server message for an unknown reason code', () => {
    expect(
      formatTestKeyFailureSummary(
        [{ code: 'future_reason' as never, keys: [1] }],
        echo
      )
    ).toBe('')
  })
})
