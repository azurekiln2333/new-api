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
import type { Row } from '@tanstack/react-table'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { Channel } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { DataTableTagRowActions } from '../data-table-tag-row-actions'

// Renders a no-dialog consumer so the provider does not require the full
// channel feature dialog tree, which pulls in unrelated network queries.

function taggedRow(tag: string): Row<Channel & { tag?: string }> {
  return {
    original: {
      id: 1,
      name: 'channel-one',
      tag,
    } as Channel & { tag?: string },
  } as Row<Channel & { tag?: string }>
}

function DialogState() {
  const { open, currentTag } = useChannels()
  return (
    <output data-testid='dialog-state'>{`${open ?? ''}:${currentTag ?? ''}`}</output>
  )
}

function renderActions(tag: string) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <DataTableTagRowActions row={taggedRow(tag)} />
        <DialogState />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('channel tag row actions', () => {
  it('keeps edit tag and batch edit inline, enable all and disable all in the menu', () => {
    renderActions('prod')

    expect(screen.getByRole('button', { name: 'Edit Tag' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Batch Edit' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Open menu' })).toBeEnabled()
    // The group-wide enable/disable pair stays together in the menu.
    expect(
      screen.queryByRole('button', { name: 'Enable All' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Disable All' })
    ).not.toBeInTheDocument()
  })

  it('keeps enable all and disable all together in the menu', async () => {
    const user = userEvent.setup()
    renderActions('prod')

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      await screen.findByRole('menuitem', { name: 'Enable All' })
    ).toBeEnabled()
    expect(screen.getByRole('menuitem', { name: 'Disable All' })).toBeEnabled()
    expect(
      screen.queryByRole('menuitem', { name: 'Edit Tag' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('menuitem', { name: 'Batch Edit' })
    ).not.toBeInTheDocument()
  })

  it('opens the edit tag dialog from the inline icon button', async () => {
    const user = userEvent.setup()
    renderActions('prod')

    await user.click(screen.getByRole('button', { name: 'Edit Tag' }))
    expect(screen.getByTestId('dialog-state')).toHaveTextContent(
      'edit-tag:prod'
    )
  })

  it('opens the batch edit dialog from the inline icon button', async () => {
    const user = userEvent.setup()
    renderActions('prod')

    await user.click(screen.getByRole('button', { name: 'Batch Edit' }))
    expect(screen.getByTestId('dialog-state')).toHaveTextContent(
      'tag-batch-edit:prod'
    )
  })
})
