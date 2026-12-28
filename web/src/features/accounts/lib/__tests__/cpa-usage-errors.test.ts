import { describe, expect, test } from 'vitest'

import { cpaErrorMessageKey } from '../../components/cpa-source-utils'
import type { AccountUsageBatchItem } from '../../types'
import { cpaSourceStopCode } from '../cpa-usage'
import { cpaRefreshFailure } from '../cpa-usage-errors'

describe('CPA refresh failure classification', () => {
  test.each(['CPA_AUTH_FAILED', 'CPA_OUTCOME_UNKNOWN'])(
    '%s stops the source and uses the shared source message',
    (code) => {
      const entry: AccountUsageBatchItem = {
        kind: 'cpa',
        source_id: 1,
        auth_index: 'a.json',
        success: false,
        code,
        message: 'Please try again later.',
      }
      expect(cpaSourceStopCode(code)).toBe(true)
      expect(cpaRefreshFailure(entry)).toEqual({
        sourceStopCode: code,
        messageKey: cpaErrorMessageKey(code),
      })
    }
  )

  test.each([
    [
      'CPA_CREDENTIAL_AUTH_FAILED',
      'CPA rejected the credential. Update the credential and try again.',
    ],
    [
      'credential_auth',
      'CPA rejected the credential. Update the credential and try again.',
    ],
    [
      'auth',
      'CPA rejected the credential. Update the credential and try again.',
    ],
    ['CPA_RATE_LIMITED', 'Too many requests'],
    ['rate_limit', 'Too many requests'],
    ['CPA_INVALID_RESPONSE', 'Invalid response'],
    ['response', 'Invalid response'],
    ['CPA_CREDENTIAL_NOT_FOUND', 'Content not found.'],
    ['not_found', 'Content not found.'],
    ['CPA_TIMEOUT', 'Request timed out. Try again later.'],
    ['timeout', 'Request timed out. Try again later.'],
    ['CPA_CANCELED', 'Refresh canceled'],
    ['canceled', 'Refresh canceled'],
  ])('%s is credential-level with message key %s', (code, key) => {
    const entry: AccountUsageBatchItem = {
      kind: 'cpa',
      source_id: 1,
      auth_index: 'a.json',
      success: false,
      code,
      message: 'raw upstream failure',
    }
    expect(cpaSourceStopCode(code)).toBe(false)
    expect(cpaRefreshFailure(entry)).toEqual({
      sourceStopCode: null,
      messageKey: key,
    })
    expect(cpaErrorMessageKey(code)).toBe(key)
  })
})
