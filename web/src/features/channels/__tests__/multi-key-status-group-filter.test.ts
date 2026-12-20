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
import { afterEach, describe, expect, test, vi } from 'vitest'

import { getMultiKeyStatus } from '../api'

const post = vi.fn()

vi.mock('@/lib/api', () => ({
  api: { post: (...args: unknown[]) => post(...args) },
}))

afterEach(() => {
  post.mockReset()
})

// requestParams returns the params object that getMultiKeyStatus posts.
async function requestParams(call: () => Promise<unknown>) {
  post.mockResolvedValueOnce({ data: { success: true, data: {} } })
  await call()
  expect(post).toHaveBeenCalledTimes(1)
  return post.mock.calls[0][1] as Record<string, unknown>
}

describe('getMultiKeyStatus concurrency group filter', () => {
  test('omits the filter when no group is requested', async () => {
    const params = await requestParams(() => getMultiKeyStatus(12, 2, 25, 1))

    expect(params).toMatchObject({
      channel_id: 12,
      action: 'get_key_status',
      page: 2,
      page_size: 25,
      status: 1,
    })
    expect(params.concurrency_group_filter).toBeUndefined()
  })

  test('appends the filter after the existing parameters', async () => {
    const signal = new AbortController().signal
    const params = await requestParams(() =>
      getMultiKeyStatus(12, 2, 25, 1, signal, 'none')
    )

    expect(params.concurrency_group_filter).toBe('none')
    expect(post.mock.calls[0][2]).toMatchObject({ signal })
  })

  test('passes a group id through unchanged', async () => {
    const params = await requestParams(() =>
      getMultiKeyStatus(12, 1, 50, undefined, undefined, '7')
    )

    expect(params.concurrency_group_filter).toBe('7')
  })

  test('keeps every earlier call site working positionally', async () => {
    // Five-argument callers predate the filter and must still send page,
    // page size and status exactly as before.
    const params = await requestParams(() =>
      getMultiKeyStatus(3, 4, 5, 2, undefined)
    )

    expect(params).toMatchObject({
      channel_id: 3,
      page: 4,
      page_size: 5,
      status: 2,
    })
    expect(params.concurrency_group_filter).toBeUndefined()
  })
})
