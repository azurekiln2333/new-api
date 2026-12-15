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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  digestInstanceDNSBody,
  saveCloudflareSettings,
  testCloudflareConnection,
  updateInstanceRotation,
} from '../instance-dns-api'

afterEach(() => vi.restoreAllMocks())

test('rotation digest uses the literal node name and the exact JSON UTF-8 body', async () => {
  const bodyText = '{"manual_out":true,"version":2,"revision":"rev"}'

  await expect(digestInstanceDNSBody(bodyText, 'worker-α')).resolves.toBe(
    '4cdbdb0670368e0aefd9ebab1786e6606b9e044e0ebf8ebf47c8d671a9c71ac4'
  )
  await expect(digestInstanceDNSBody(bodyText)).resolves.toBe(
    '89b261a49658df526a0d8cace19cf7797484675b819bddef68e8151991631b4d'
  )
})

test('rotation sends the exact hashed body with proof only in its header', async () => {
  const bodyText = '{"manual_out":true,"version":2,"revision":"rev"}'
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, message: '', data: { node_name: 'worker-α' } },
  })

  await updateInstanceRotation('worker-α', {
    bodyText,
    proofToken: 'one-use-proof',
  })

  expect(post).toHaveBeenCalledWith(
    '/api/system-info/instances/worker-%CE%B1/rotation',
    bodyText,
    expect.objectContaining({
      headers: {
        'Content-Type': 'application/json',
        'X-Security-Proof': 'one-use-proof',
      },
      singleUseAuthorization: true,
    })
  )
  expect(post.mock.calls[0][1]).toBe(bodyText)
  expect(post.mock.calls[0][1]).not.toContain('one-use-proof')
})

test('Cloudflare mutations preserve the verified JSON string and keep proof out of request bodies', async () => {
  const bodyText =
    '{"enabled":true,"zone_id":"zone","token":"test-only-placeholder"}'
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      message: '',
      data: { enabled: true, token_configured: true },
    },
  })
  await saveCloudflareSettings({ bodyText, proofToken: 'save-proof' })
  expect(put).toHaveBeenCalledWith(
    '/api/system-info/cloudflare',
    bodyText,
    expect.objectContaining({
      headers: {
        'Content-Type': 'application/json',
        'X-Security-Proof': 'save-proof',
      },
      singleUseAuthorization: true,
    })
  )
  expect(put.mock.calls[0][1]).toBe(bodyText)
  expect(put.mock.calls[0][1]).not.toContain('save-proof')

  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, message: '', data: true },
  })
  await testCloudflareConnection({ bodyText, proofToken: 'test-proof' })
  expect(post).toHaveBeenCalledWith(
    '/api/system-info/cloudflare/test',
    bodyText,
    expect.objectContaining({
      headers: {
        'Content-Type': 'application/json',
        'X-Security-Proof': 'test-proof',
      },
      singleUseAuthorization: true,
    })
  )
  expect(post.mock.calls[0][1]).toBe(bodyText)
  expect(post.mock.calls[0][1]).not.toContain('test-proof')
})
