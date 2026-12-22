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
import type { ChannelTestKeyFailureReason } from '../types'

type Translator = (key: string, options?: Record<string, unknown>) => string

/**
 * English source text of every server reason code. The server sends the
 * structured code plus one-based key numbers; the console owns the wording so
 * each language reads naturally, and the server's English sentence stays a
 * fallback for other API callers.
 */
const TEST_KEY_FAILURE_REASON_KEYS: Record<string, string> = {
  channel_has_no_keys: 'The channel has no keys',
  key_does_not_allow_model: 'These keys do not allow model "{{model}}"',
  disabled_by_administrator: 'Disabled by an administrator',
  bound_to_another_user: 'Bound to another user',
  budget_exhausted: 'Budget exhausted',
  budget_status_read_failed: 'Budget status read failed',
  invalid_model_mapping: 'Invalid model mapping',
}

/** The key that served a manual test: its number and operator name. */
export function formatTestKeyLabel(
  key: { keyIndex?: number | null; keyName?: string | null },
  t: Translator
): string {
  if (key.keyName) {
    return typeof key.keyIndex === 'number'
      ? t('Key #{{index}} ({{name}})', {
          index: key.keyIndex + 1,
          name: key.keyName,
        })
      : key.keyName
  }
  return typeof key.keyIndex === 'number'
    ? t('Key #{{index}}', { index: key.keyIndex + 1 })
    : ''
}

/** One translated sentence for a single reason class and the keys in it. */
export function formatTestKeyFailureReason(
  reason: ChannelTestKeyFailureReason,
  t: Translator
): string {
  const labelKey = reason.code
    ? TEST_KEY_FAILURE_REASON_KEYS[reason.code]
    : undefined
  if (!labelKey) return ''
  const label = t(labelKey, { model: reason.model ?? '' })
  const keys = (reason.keys ?? []).map((index) =>
    t('Key #{{index}}', { index })
  )
  return keys.length > 0 ? `${label}: ${keys.join(', ')}` : label
}

/**
 * One line explaining every class of key a manual test could not use. An empty
 * string means the server sent no structured reason, so the caller keeps the
 * server message.
 */
export function formatTestKeyFailureSummary(
  reasons: ChannelTestKeyFailureReason[] | undefined,
  t: Translator
): string {
  return (reasons ?? [])
    .map((reason) => formatTestKeyFailureReason(reason, t))
    .filter(Boolean)
    .join('; ')
}
