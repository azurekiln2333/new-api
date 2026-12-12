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
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import type { UserProfile } from '@/features/profile/types'
import { api } from '@/lib/api'

import { PrivacyCard } from '../privacy-card'

const profile: UserProfile = {
  id: 1,
  username: 'alice',
  display_name: 'Alice',
  role: 1,
  group: 'default',
  quota: 1000000,
  used_quota: 0,
  request_count: 0,
  status: 1,
  aff_count: 0,
  aff_quota: 0,
  aff_history_quota: 0,
  created_time: 0,
  setting: JSON.stringify({ record_ip_log: false }),
}

afterEach(() => {
  vi.restoreAllMocks()
})

function renderPrivacy() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const onUpdate = vi.fn()
  render(
    <QueryClientProvider client={client}>
      <PrivacyCard profile={profile} onUpdate={onUpdate} />
    </QueryClientProvider>
  )
  return { onUpdate }
}

describe('privacy settings', () => {
  it('offers no personal IP switch because the policy is site-wide', () => {
    renderPrivacy()
    expect(
      screen.queryByRole('switch', { name: 'Record IP Address' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByText(
        'IP recording is a site policy set by an administrator. It cannot be changed here.'
      )
    ).toBeVisible()
    expect(screen.getByText('Managed by the administrator')).toBeVisible()
  })

  it('never writes a personal record_ip_log value', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderPrivacy()
    const user = userEvent.setup()
    // Nothing on this card is interactive, but click the card and tab through
    // it so a stray write handler would be observed.
    await user.click(screen.getByText('Managed by the administrator'))
    await user.tab()
    expect(put).not.toHaveBeenCalled()
    expect(api.put).not.toHaveBeenCalledWith(
      '/api/user/setting',
      expect.objectContaining({ record_ip_log: expect.anything() })
    )
  })
})
