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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, test, vi } from 'vitest'

import type { KeyConcurrencyGroup, KeyStatus } from '../../../types'
import {
  MultiKeyBatchEditor,
  type BatchKeyEdit,
} from '../multi-key-batch-editor'

const GROUPS: KeyConcurrencyGroup[] = [
  {
    id: 'g1',
    name: 'Pool A',
    max_concurrent_requests: 10,
    assigned_keys: 1,
    current: 0,
    scope: 'instance',
    sample_time: 0,
  },
  {
    id: 'g2',
    name: 'Pool B',
    max_concurrent_requests: 5,
    assigned_keys: 0,
    current: 0,
    scope: 'instance',
    sample_time: 0,
  },
]

const KEYS: KeyStatus[] = [
  {
    index: 0,
    id: 'k1',
    rev: 3,
    status: 1,
    key_preview: 'sk-aaaa',
    name: 'Alpha',
    remark: 'first',
    concurrency_group_id: 'g1',
  },
  {
    index: 1,
    id: 'k2',
    rev: 4,
    status: 1,
    key_preview: 'sk-bbbb',
    name: 'Beta',
    remark: 'second',
  },
]

type Props = React.ComponentProps<typeof MultiKeyBatchEditor>

function renderEditor(overrides: Partial<Props> = {}) {
  const onOpenChange = vi.fn()
  const onSave = vi.fn(async (_changes: BatchKeyEdit[]) => true)
  const props: Props = {
    keys: KEYS,
    groups: GROUPS,
    open: true,
    busy: false,
    channelType: 1,
    canReplaceSecret: true,
    onOpenChange,
    onSave,
    ...overrides,
  }
  const result = render(<MultiKeyBatchEditor {...props} />)
  return { ...result, onOpenChange, onSave, props }
}

/** Reads the field at `index`, failing the test instead of throwing. */
function fieldAt(label: string, index: number) {
  const fields = screen.getAllByLabelText(label)
  const field = fields[index]
  if (!field) throw new Error(`No ${label} field at index ${index}`)
  return field
}

describe('MultiKeyBatchEditor', () => {
  test('renders one row per Key with four columns and no model field', () => {
    renderEditor()
    expect(screen.getByTestId('batch-key-row-k1')).toBeInTheDocument()
    expect(screen.getByTestId('batch-key-row-k2')).toBeInTheDocument()
    expect(screen.getAllByLabelText('Name')).toHaveLength(2)
    expect(screen.getAllByLabelText('Remark')).toHaveLength(2)
    expect(screen.getAllByLabelText('Replace secret')).toHaveLength(2)
    expect(screen.getAllByLabelText('Concurrency group')).toHaveLength(2)
    expect(screen.queryByLabelText('Models')).not.toBeInTheDocument()
  })

  test('a Vertex JSON secret must be an object before saving', async () => {
    renderEditor({ channelType: 41, vertexKeyType: 'json' })
    const user = userEvent.setup()
    const secret = fieldAt('Replace secret', 0)
    await user.type(secret, 'invalid')
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    await user.clear(secret)
    await user.click(secret)
    await user.paste('{"type":"service_account"}')
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
  })

  test('save is disabled until a field changes', () => {
    renderEditor()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  test('submits only changed rows and fields, with the revision', async () => {
    const { onSave, onOpenChange } = renderEditor()
    const user = userEvent.setup()
    const name = fieldAt('Name', 0)
    await user.clear(name)
    await user.type(name, 'Alpha 2')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onSave.mock.calls[0]?.[0]).toEqual([
      { id: 'k1', rev: 3, name: 'Alpha 2' },
    ])
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  test('leaving a concurrency group sends an empty string', async () => {
    const { onSave } = renderEditor()
    const user = userEvent.setup()
    await user.selectOptions(fieldAt('Concurrency group', 0), '')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onSave.mock.calls[0]?.[0]).toEqual([
      { id: 'k1', rev: 3, concurrencyGroupId: '' },
    ])
  })

  test('a blank secret keeps the saved secret and a typed one is submitted trimmed', async () => {
    const { onSave } = renderEditor()
    const user = userEvent.setup()
    await user.type(fieldAt('Replace secret', 1), '  sk-new  ')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onSave.mock.calls[0]?.[0]).toEqual([
      { id: 'k2', rev: 4, secret: 'sk-new' },
    ])
  })

  test('a changed name on a row keeps the saved secret out of the payload', async () => {
    const { onSave } = renderEditor()
    const user = userEvent.setup()
    const remark = fieldAt('Remark', 0)
    await user.clear(remark)
    await user.type(remark, 'updated')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const changes = onSave.mock.calls[0]?.[0] ?? []
    expect(changes).toEqual([{ id: 'k1', rev: 3, remark: 'updated' }])
    expect(changes[0]).not.toHaveProperty('secret')
  })

  test('a failed save keeps the dialog open with the drafts intact', async () => {
    const onSave = vi.fn(async () => false)
    const onOpenChange = vi.fn()
    renderEditor({ onSave, onOpenChange })
    const user = userEvent.setup()
    const name = fieldAt('Name', 0)
    await user.clear(name)
    await user.type(name, 'Alpha 3')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(onOpenChange).not.toHaveBeenCalled()
    expect(fieldAt('Name', 0)).toHaveValue('Alpha 3')
  })

  test('cancel closes the dialog without saving', async () => {
    const { onSave, onOpenChange } = renderEditor()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(onSave).not.toHaveBeenCalled()
  })

  test('the replacement secret is masked and never leaves the dialog on cancel', async () => {
    const { onOpenChange } = renderEditor()
    const user = userEvent.setup()
    const secret = fieldAt('Replace secret', 0)
    expect(secret).toHaveAttribute('type', 'password')
    await user.type(secret, 'sk-hidden')
    expect(secret).toHaveValue('sk-hidden')
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  test('secret replacement is disabled when the operator may not replace it', () => {
    renderEditor({ canReplaceSecret: false })
    for (const field of screen.getAllByLabelText('Replace secret')) {
      expect(field).toBeDisabled()
    }
  })

  test('an over-long name marks the row invalid and blocks saving', async () => {
    renderEditor()
    const user = userEvent.setup()
    const name = fieldAt('Name', 0)
    await user.clear(name)
    await user.type(name, 'x'.repeat(256))
    expect(screen.getByRole('alert')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  test('a busy parent disables every control and blocks saving', async () => {
    renderEditor({ busy: true })
    const user = userEvent.setup()
    const name = fieldAt('Name', 0)
    expect(name).toBeDisabled()
    await user.type(name, 'ignored')
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  test('only rows with a stable id and revision can be edited', () => {
    const first = KEYS[0]
    if (!first) throw new Error('Missing fixture Key')
    renderEditor({
      keys: [
        first,
        { index: 2, status: 1, key_preview: 'sk-cccc', name: 'NoID' },
        {
          index: 3,
          id: 'k4',
          status: 1,
          key_preview: 'sk-dddd',
          name: 'NoRev',
        },
      ],
    })
    expect(screen.getAllByTestId(/^batch-key-row-/)).toHaveLength(1)
  })

  test('a saved group missing from the channel list stays the current value', () => {
    renderEditor({ groups: [] })
    expect(screen.getAllByLabelText('Concurrency group')[0]).toHaveValue('g1')
  })
})
