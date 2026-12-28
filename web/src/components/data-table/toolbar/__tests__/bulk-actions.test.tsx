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
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { expect, it } from 'vitest'

import { Button } from '@/components/ui/button'

import { DataTableBulkActions } from '../bulk-actions'

const rows = [{ name: 'First' }, { name: 'Second' }]
const columns = [{ accessorKey: 'name' }]

function Fixture(props: { placement?: 'floating' | 'inline' | 'toolbar' }) {
  const [rowSelection, setRowSelection] = useState<Record<string, boolean>>({
    0: true,
    1: true,
  })
  const table = useReactTable({
    data: rows,
    columns,
    getCoreRowModel: getCoreRowModel(),
    state: { rowSelection },
    onRowSelectionChange: setRowSelection,
  })
  return (
    <DataTableBulkActions
      table={table}
      entityName='proxy'
      placement={props.placement}
    >
      <Button>Test selected</Button>
    </DataTableBulkActions>
  )
}

it('takes the place of the filters inside their card without a frame of its own', async () => {
  const user = userEvent.setup()
  render(<Fixture placement='toolbar' />)
  const bar = screen.getByRole('toolbar')
  expect(bar).not.toHaveClass('fixed')
  expect(bar.firstElementChild).not.toHaveClass('border')
  expect(within(bar).getByLabelText('2 selected')).toBeVisible()
  expect(within(bar).getByText('proxies')).toBeVisible()
  expect(
    within(bar).getByRole('button', { name: 'Test selected' })
  ).toBeVisible()

  await user.click(within(bar).getByRole('button', { name: 'Clear selection' }))
  expect(screen.queryByRole('toolbar')).not.toBeInTheDocument()
})

it('floats over the page in a framed bar unless a placement is given', () => {
  render(<Fixture />)
  const bar = screen.getByRole('toolbar')
  expect(bar).toHaveClass('fixed')
  expect(bar.firstElementChild).toHaveClass('border')
})
