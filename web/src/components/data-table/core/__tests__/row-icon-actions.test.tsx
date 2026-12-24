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
import { Pencil, Trash2 } from 'lucide-react'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'

import {
  RowIconActions,
  type RowIconAction,
} from '../row-icon-actions'
import { StaticRowActions } from '../../static/static-row-actions'

function RowIconFixture(props: { actions: RowIconAction[] }) {
  return (
    <TooltipProvider>
      <RowIconActions menuLabel='Open menu' actions={props.actions} />
    </TooltipProvider>
  )
}

describe('RowIconActions', () => {
  it('does not lock the page when the overflow menu is open', async () => {
    const user = userEvent.setup()
    const icon = <Pencil className='size-4' aria-hidden='true' />
    render(
      <RowIconFixture
        actions={[
          { id: 'a', label: 'A', icon, onSelect: vi.fn() },
          { id: 'b', label: 'B', icon, onSelect: vi.fn() },
          { id: 'c', label: 'C', icon, onSelect: vi.fn() },
          {
            id: 'delete',
            label: 'Delete',
            icon: <Trash2 className='size-4' aria-hidden='true' />,
            destructive: true,
            onSelect: vi.fn(),
          },
        ]}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(await screen.findByRole('menu')).toBeVisible()
    expect(document.body.style.pointerEvents).not.toBe('none')
  })

  it('shows the disabled reason on a greyed icon instead of staying silent', async () => {
    const user = userEvent.setup()
    render(
      <RowIconFixture
        actions={[
          {
            id: 'test',
            label: 'Test proxy',
            icon: <Pencil className='size-4' aria-hidden='true' />,
            disabled: true,
            disabledHint: 'Proxy is not selectable',
            onSelect: vi.fn(),
          },
        ]}
      />
    )

    const button = screen.getByRole('button', { name: 'Test proxy' })
    expect(button).toHaveAttribute('aria-disabled', 'true')
    await user.hover(button)
    expect(await screen.findByText('Proxy is not selectable')).toBeVisible()
  })

  it('keeps the disabled reason visible on a greyed overflow item', async () => {
    const user = userEvent.setup()
    const icon = <Pencil className='size-4' aria-hidden='true' />
    render(
      <RowIconFixture
        actions={[
          { id: 'a', label: 'A', icon, onSelect: vi.fn() },
          { id: 'b', label: 'B', icon, onSelect: vi.fn() },
          { id: 'c', label: 'C', icon, onSelect: vi.fn() },
          {
            id: 'delete',
            label: 'Delete',
            icon: <Trash2 className='size-4' aria-hidden='true' />,
            disabled: true,
            disabledHint: 'No permission',
            destructive: true,
            onSelect: vi.fn(),
          },
        ]}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu).getByRole('menuitem', { name: 'Delete' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(within(menu).getByText('No permission')).toBeVisible()
  })
})

describe('StaticRowActions', () => {
  it('puts edit and delete side by side as two icons with no overflow menu', () => {
    render(
      <TooltipProvider>
        <StaticRowActions
          editLabel='Edit'
          deleteLabel='Delete'
          menuLabel='Open menu'
          onEdit={vi.fn()}
          onDelete={vi.fn()}
        />
      </TooltipProvider>
    )

    expect(screen.getByRole('button', { name: 'Edit' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Delete' })).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Open menu' })
    ).not.toBeInTheDocument()
  })

  it('shows the disabled reason on a greyed edit icon', async () => {
    const user = userEvent.setup()
    render(
      <TooltipProvider>
        <StaticRowActions
          editLabel='Edit'
          deleteLabel='Delete'
          menuLabel='Open menu'
          onEdit={vi.fn()}
          editDisabled
          editDisabledHint='A request is still saving'
        />
      </TooltipProvider>
    )

    const button = screen.getByRole('button', { name: 'Edit' })
    expect(button).toHaveAttribute('aria-disabled', 'true')
    await user.hover(button)
    expect(await screen.findByText('A request is still saving')).toBeVisible()
  })
})
