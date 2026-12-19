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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { PerformanceSection } from '../performance-section'

function Fixture() {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <>
      <div ref={setActions} />
      <SettingsPageProvider actionsContainer={actions}>
        <PerformanceSection
          defaultValues={{
            'performance_setting.disk_cache_enabled': false,
            'performance_setting.disk_cache_threshold_mb': 10,
            'performance_setting.disk_cache_max_size_mb': 1024,
            'performance_setting.disk_cache_path': '',
            'performance_setting.monitor_enabled': true,
            'performance_setting.cpu_queue_enabled': true,
            'performance_setting.cpu_queue_max_length': 64,
            'performance_setting.cpu_queue_max_wait_seconds': 30,
            'performance_setting.monitor_cpu_threshold': 90,
            'performance_setting.monitor_memory_threshold': 90,
            'performance_setting.monitor_disk_threshold': 95,
          }}
        />
      </SettingsPageProvider>
    </>
  )
}

afterEach(() => vi.restoreAllMocks())

test('performance monitor shows the current oldest queued wait from admission stats', async () => {
  const request = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        admission: {
          depth: 2,
          limit: 3,
          oldest_wait_ms: 1723,
          last_wait_ms: 481,
          rejections: {},
        },
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })

  render(
    <QueryClientProvider client={client}>
      <Fixture />
    </QueryClientProvider>
  )

  const lastWait = await screen.findByText('Last queue wait (ms)')
  expect(lastWait.nextElementSibling).toHaveTextContent(formatNumber(481))
  const queueLimit = screen.getByText('Maximum queue length', {
    selector: 'dt',
  })
  expect(queueLimit.nextElementSibling).toHaveTextContent(formatNumber(3))
  const oldestWait = screen.getByText('Oldest queued wait (ms)')
  expect(oldestWait.nextElementSibling).toHaveTextContent(formatNumber(1723))
  expect(request).toHaveBeenCalledWith('/api/performance/stats')
  client.clear()
})
