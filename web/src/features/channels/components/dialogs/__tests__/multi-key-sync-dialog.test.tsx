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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, test, vi } from 'vitest'

import type {
  MultiKeyModelSelection,
  MultiKeyModelSyncResult,
} from '../../../types'
import { MultiKeySyncDialog } from '../multi-key-sync-dialog'

const REPLACE_HINT =
  'Each selected Key will use only the models you select for it.'
const APPEND_HINT =
  'Each selected Key keeps its current models and adds your selections.'

afterEach(() => {
  cleanup()
})

function preview(
  overrides: Partial<MultiKeyModelSyncResult> = {}
): MultiKeyModelSyncResult {
  return {
    results: [
      {
        key_index: 0,
        key_entry_id: '101',
        rev: 3,
        models: ['alpha-one', 'alpha-two'],
      },
      {
        key_index: 1,
        key_entry_id: '102',
        rev: 7,
        models: ['beta-one'],
      },
    ],
    revision: 10,
    preview_token: 'preview-1',
    channel_models: ['channel-only'],
    added_models: [],
    applied: false,
    ...overrides,
  }
}

type DialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  isFetching: boolean
  isApplying: boolean
  preview: MultiKeyModelSyncResult | null
  error: string | null
  onApply: (selections: MultiKeyModelSelection[]) => void
}

function dialogProps(overrides: Partial<DialogProps> = {}): DialogProps {
  return {
    open: true,
    onOpenChange: () => {},
    isFetching: false,
    isApplying: false,
    preview: preview(),
    error: null,
    onApply: () => {},
    ...overrides,
  }
}

function renderDialog(overrides: Partial<DialogProps> = {}) {
  const onApply = vi.fn()
  const view = render(
    <MultiKeySyncDialog {...dialogProps({ onApply, ...overrides })} />
  )
  return { ...view, onApply }
}

/** Selects one model on Key 101 and applies it. */
async function applyOneSelection() {
  const user = userEvent.setup()
  const first = screen.getByRole('group', { name: 'Models for Key 101' })
  await user.click(within(first).getByRole('checkbox', { name: 'alpha-one' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))
  return user
}

describe('MultiKeySyncDialog apply mode', () => {
  test('defaults to replace and stamps every submitted selection with it', async () => {
    const { onApply } = renderDialog()

    expect(screen.getByText('Apply fetched models')).toBeVisible()
    expect(screen.getByText(REPLACE_HINT)).toBeVisible()
    expect(screen.queryByText(APPEND_HINT)).not.toBeInTheDocument()

    await applyOneSelection()

    expect(onApply).toHaveBeenCalledTimes(1)
    expect(onApply).toHaveBeenCalledWith([
      {
        key_entry_id: '101',
        rev: 3,
        models: ['alpha-one'],
        mode: 'replace',
      },
    ])
  })

  test('applies append mode to every Key submitted in one Apply', async () => {
    const user = userEvent.setup()
    const { onApply } = renderDialog()

    await user.click(screen.getByRole('button', { name: 'Append to list' }))
    expect(screen.getByText(APPEND_HINT)).toBeVisible()
    expect(screen.queryByText(REPLACE_HINT)).not.toBeInTheDocument()

    const first = screen.getByRole('group', { name: 'Models for Key 101' })
    const second = screen.getByRole('group', { name: 'Models for Key 102' })
    await user.click(within(first).getByRole('checkbox', { name: 'alpha-two' }))
    await user.click(within(second).getByRole('checkbox', { name: 'beta-one' }))
    await user.click(screen.getByRole('button', { name: 'Apply' }))

    expect(onApply).toHaveBeenCalledWith([
      {
        key_entry_id: '101',
        rev: 3,
        models: ['alpha-two'],
        mode: 'append',
      },
      { key_entry_id: '102', rev: 7, models: ['beta-one'], mode: 'append' },
    ])
  })

  test('switching back to replace writes replace for that Apply', async () => {
    const user = userEvent.setup()
    const { onApply } = renderDialog()

    await user.click(screen.getByRole('button', { name: 'Append to list' }))
    await user.click(screen.getByRole('button', { name: 'Replace all' }))
    expect(screen.getByText(REPLACE_HINT)).toBeVisible()

    await applyOneSelection()

    expect(onApply).toHaveBeenCalledWith([
      {
        key_entry_id: '101',
        rev: 3,
        models: ['alpha-one'],
        mode: 'replace',
      },
    ])
  })

  test('reopening the dialog resets a previously chosen append back to replace', async () => {
    const user = userEvent.setup()
    const onApply = vi.fn()
    const { rerender } = render(
      <MultiKeySyncDialog {...dialogProps({ onApply })} />
    )

    await user.click(screen.getByRole('button', { name: 'Append to list' }))
    expect(screen.getByText(APPEND_HINT)).toBeVisible()

    rerender(<MultiKeySyncDialog {...dialogProps({ onApply, open: false })} />)
    rerender(
      <MultiKeySyncDialog
        {...dialogProps({
          onApply,
          preview: preview({ preview_token: 'preview-2' }),
        })}
      />
    )

    expect(screen.getByText(REPLACE_HINT)).toBeVisible()
    expect(screen.queryByText(APPEND_HINT)).not.toBeInTheDocument()
    await applyOneSelection()
    expect(onApply).toHaveBeenCalledWith([
      {
        key_entry_id: '101',
        rev: 3,
        models: ['alpha-one'],
        mode: 'replace',
      },
    ])
  })

  test('locks the mode switch once Apply is in flight', () => {
    renderDialog({ isApplying: true })

    expect(screen.getByRole('button', { name: 'Replace all' })).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Append to list' })
    ).toBeDisabled()
  })

  test('locks the mode switch after the preview is applied', () => {
    renderDialog({
      preview: preview({ applied: true, added_models: ['alpha-one'] }),
    })

    expect(screen.getByText('Models synced')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Replace all' })).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Append to list' })
    ).toBeDisabled()
  })

  test('keeps the visible-model selection controls working in append mode', async () => {
    const user = userEvent.setup()
    const { onApply } = renderDialog()

    await user.click(screen.getByRole('button', { name: 'Append to list' }))
    const toolbar = screen.getByRole('group', { name: 'All Keys' })
    await user.click(
      within(toolbar).getByRole('button', { name: 'Select all' })
    )
    await user.click(screen.getByRole('button', { name: 'Apply' }))

    expect(onApply).toHaveBeenCalledWith([
      {
        key_entry_id: '101',
        rev: 3,
        models: ['alpha-one', 'alpha-two'],
        mode: 'append',
      },
      { key_entry_id: '102', rev: 7, models: ['beta-one'], mode: 'append' },
    ])
  })
})
