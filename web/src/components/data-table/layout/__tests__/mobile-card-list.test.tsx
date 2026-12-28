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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it } from 'vitest'

import { MobileCardList } from '../mobile-card-list'

const nodes = [
  { name: 'Usable node', usable: true },
  { name: 'Unsupported node', usable: false },
]
const columns = [{ accessorKey: 'name', header: 'Name' }]

function Fixture() {
  const table = useReactTable({
    data: nodes,
    columns,
    getCoreRowModel: getCoreRowModel(),
    enableRowSelection: (row) => row.original.usable,
  })
  return <MobileCardList table={table} enableRowSelection />
}

it('shows a row that cannot be selected with a disabled box and leaves it out of Select all', async () => {
  const user = userEvent.setup()
  render(<Fixture />)
  const usable = screen.getByRole('checkbox', { name: 'Select row 1' })
  const unsupported = screen.getByRole('checkbox', { name: 'Select row 2' })
  expect(unsupported).toHaveAttribute('aria-disabled', 'true')
  expect(usable).not.toHaveAttribute('aria-disabled', 'true')

  await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
  expect(usable).toBeChecked()
  expect(unsupported).not.toBeChecked()
  expect(screen.getByRole('checkbox', { name: 'Select all' })).toBeChecked()
})
