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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { MultiSelect } from '@/components/multi-select'

test('hinted options show the hint in the dropdown and mark their chips without changing the chip name', async () => {
  const user = userEvent.setup()
  render(
    <MultiSelect
      options={[
        { value: 'alias', label: 'alias', hint: 'Redirects to upstream' },
        { value: 'plain', label: 'plain' },
      ]}
      selected={['alias', 'plain']}
      onChange={() => undefined}
      copyChipOnClick
    />
  )

  expect(screen.getByRole('button', { name: 'alias' })).toBeVisible()
  expect(screen.getByTitle('Redirects to upstream')).toHaveAttribute(
    'aria-hidden',
    'true'
  )
  expect(screen.getAllByTitle('Redirects to upstream')).toHaveLength(1)

  await user.click(screen.getByRole('combobox'))
  expect(screen.getByRole('option', { name: /^alias/ })).toHaveTextContent(
    'Redirects to upstream'
  )
  expect(screen.getByRole('option', { name: 'plain' })).not.toHaveTextContent(
    'Redirects to upstream'
  )
})

test('a disabled mapping hint cannot be triggered by pointer or keyboard', async () => {
  const user = userEvent.setup()
  const onHintClick = vi.fn()
  render(
    <MultiSelect
      options={[
        { value: 'alias', label: 'alias', hint: 'Redirects to upstream' },
      ]}
      selected={['alias']}
      onChange={() => undefined}
      onHintClick={onHintClick}
      disabled
    />
  )

  const mappingButton = screen.getByRole('button', { name: 'Edit mapping' })
  expect(mappingButton).toBeDisabled()
  await user.click(mappingButton)
  mappingButton.focus()
  expect(mappingButton).not.toHaveFocus()
  await user.keyboard('{Enter}')
  expect(onHintClick).not.toHaveBeenCalled()
})

test('mapping hint is keyboard accessible without replacing chip copy or removal actions', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  const onHintClick = vi.fn()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  render(
    <MultiSelect
      options={[
        { value: 'alias', label: 'alias', hint: 'Redirects to upstream' },
      ]}
      selected={['alias']}
      onChange={onChange}
      onHintClick={onHintClick}
      copyChipOnClick
    />
  )

  const chip = screen
    .getByText('alias')
    .closest<HTMLElement>('[data-slot="combobox-chip"]')
  if (!chip) throw new Error('alias chip missing')
  const mappingButton = within(chip).getByRole('button', {
    name: 'Edit mapping',
  })

  await user.tab()
  expect(within(chip).getByRole('button', { name: 'alias' })).toHaveFocus()
  await user.tab()
  expect(mappingButton).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(onHintClick).toHaveBeenCalledWith('alias')
  expect(onChange).not.toHaveBeenCalled()

  await user.click(within(chip).getByRole('button', { name: 'alias' }))
  expect(copy).toHaveBeenCalledWith('alias')
  const removeButton = chip.querySelector<HTMLButtonElement>(
    '[data-slot="combobox-chip-remove"]'
  )
  if (!removeButton) throw new Error('chip remove button missing')
  await user.click(removeButton)
  expect(onChange).toHaveBeenCalledWith([])
})
