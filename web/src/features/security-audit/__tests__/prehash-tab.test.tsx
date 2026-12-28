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
import { createHash } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AuditPrehashTab } from '../components/audit-prehash-tab'

const LIST_PATH = '/api/security-audit/prehash'
const CLEAR_PATH = '/api/security-audit/prehash/clear'
const ADMIT_PATH = '/api/security-audit/prehash/admit'

const HASH_A =
  'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
const HASH_B =
  'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'
const ADMIT_HASH =
  'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc'

type PrehashRow = {
  hash: string
  user_id: number
  category: string
  source: string
  rune_len: number
  preview: string
  created_at: number
}

const rows: PrehashRow[] = [
  {
    hash: HASH_A,
    user_id: 7,
    category: 'malware',
    source: 'auto',
    rune_len: 30,
    preview: 'first flagged message',
    created_at: 1788600000,
  },
  {
    hash: HASH_B,
    user_id: 1,
    category: 'other',
    source: 'root',
    rune_len: 12,
    preview: 'second flagged message',
    created_at: 1788500000,
  },
]

const envelope = (data: unknown) => ({ data: { success: true, data } })

function page(items: PrehashRow[] = rows) {
  return {
    items,
    total: items.length,
    page: 1,
    page_size: 20,
  }
}

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <AuditPrehashTab />
    </QueryClientProvider>
  )
}

function mockGet(items: PrehashRow[] = rows) {
  return vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === LIST_PATH) return envelope(page(items))
    if (url === '/api/verify/methods') {
      return envelope({
        scope: (config?.params as { scope?: string } | undefined)?.scope,
        methods: [{ method: 'password', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      })
    }
    throw new Error(`Unexpected GET ${url}`)
  })
}

function mockPost(scopeForProof: string) {
  return vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return envelope({
        proof_token: 'single-use-prehash-proof',
        scope: scopeForProof,
        method: 'password',
        expires_at: Math.floor(Date.now() / 1000) + 60,
      })
    }
    if (url === ADMIT_PATH) {
      return envelope({ hash: ADMIT_HASH, admitted: true })
    }
    if (url === CLEAR_PATH) {
      return envelope({ removed: 2 })
    }
    throw new Error(`Unexpected POST ${url}`)
  })
}

beforeEach(async () => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  await act(() => i18next.changeLanguage('en'))
})

afterEach(async () => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  await act(() => i18next.changeLanguage('en'))
})

describe('flagged prehash list', () => {
  it('renders the server rows with source, category and preview', async () => {
    const get = mockGet()
    renderTab()
    expect(await screen.findByText('first flagged message')).toBeVisible()
    expect(screen.getByText('second flagged message')).toBeVisible()
    expect(get).toHaveBeenCalledWith(
      LIST_PATH,
      expect.objectContaining({ params: expect.objectContaining({ p: 1 }) })
    )
    expect(screen.getByText('automatic')).toBeVisible()
    expect(screen.getByText('root')).toBeVisible()
    expect(screen.getByText('malware')).toBeVisible()
  })

  it('shows an empty state only after a successful list read', async () => {
    mockGet([])
    renderTab()
    expect(
      await screen.findByText(
        'No flagged message has been added to the global list yet.'
      )
    ).toBeVisible()
    expect(screen.queryByText('first flagged message')).not.toBeInTheDocument()
  })

  it('retries a failed list read', async () => {
    let failed = true
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url !== LIST_PATH) throw new Error(`Unexpected GET ${url}`)
      if (failed) throw new Error('List failed')
      return envelope(page())
    })
    renderTab()
    expect(
      await screen.findByText('Failed to load flagged messages')
    ).toBeVisible()
    failed = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('first flagged message')).toBeVisible()
  })

  it('deletes one digest only after the proof bound to that digest', async () => {
    const get = mockGet()
    const post = mockPost('audit.prehash.delete')
    const del = vi.spyOn(api, 'delete').mockResolvedValue({
      data: { success: true, data: { hash: HASH_A, deleted: true } },
    })
    renderTab()
    const rowA = (await screen.findByText('first flagged message')).closest(
      'li'
    ) as HTMLElement
    await userEvent.click(
      within(rowA).getByRole('button', { name: 'Remove from list' })
    )
    const confirm = await screen.findByRole('alertdialog')
    await userEvent.click(
      within(confirm).getByRole('button', { name: 'Remove from list' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Remove flagged message',
    })
    expect(post).not.toHaveBeenCalled()
    expect(get).toHaveBeenCalledWith(
      '/api/verify/methods',
      expect.objectContaining({
        params: { scope: 'audit.prehash.delete' },
      })
    )
    const passwordPanel = within(dialog).getByRole('tabpanel', {
      name: 'Password',
    })
    await userEvent.type(
      within(passwordPanel).getByLabelText('Password', { selector: 'input' }),
      'root-password'
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: 'Verify' })
    )
    await waitFor(() =>
      expect(del).toHaveBeenCalledWith(
        `${LIST_PATH}/${HASH_A}`,
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'single-use-prehash-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        method: 'password',
        scope: 'audit.prehash.delete',
        context: { hash: HASH_A },
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  })

  it('clears the whole list only after confirmation and step-up proof', async () => {
    const get = mockGet()
    const post = mockPost('audit.prehash.clear')
    renderTab()
    await userEvent.click(
      await screen.findByRole('button', { name: 'Clear flagged messages' })
    )
    const confirm = await screen.findByRole('alertdialog')
    await userEvent.click(
      within(confirm).getByRole('button', { name: 'Clear flagged messages' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Clear flagged messages',
    })
    expect(post).not.toHaveBeenCalled()
    expect(get).toHaveBeenCalledWith(
      '/api/verify/methods',
      expect.objectContaining({
        params: { scope: 'audit.prehash.clear' },
      })
    )
    const passwordPanel = within(dialog).getByRole('tabpanel', {
      name: 'Password',
    })
    await userEvent.type(
      within(passwordPanel).getByLabelText('Password', { selector: 'input' }),
      'root-password'
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: 'Verify' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        CLEAR_PATH,
        {},
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'single-use-prehash-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        method: 'password',
        scope: 'audit.prehash.clear',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  })

  it('gives each field of a new message its own line on a phone', async () => {
    mockGet()
    renderTab()
    const text = await screen.findByLabelText('Message text')
    // A minimum width on the input let it run over the next field.
    expect(text).not.toHaveClass('min-w-40')
    expect(text.closest('label')).toHaveClass('w-full', 'sm:flex-1')
    expect(screen.getByLabelText('Category').closest('label')).toHaveClass(
      'w-full',
      'sm:w-32'
    )
  })

  it('admits a confirmed message only after the proof bound to its digest', async () => {
    mockGet()
    const post = mockPost('audit.prehash.admit')
    renderTab()
    const textbox = await screen.findByLabelText('Message text')
    await userEvent.type(textbox, '\u0085 a confirmed  short violation\u3000')
    await userEvent.click(
      screen.getByRole('button', { name: 'Add to flagged list' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Add to flagged list',
    })
    expect(post).not.toHaveBeenCalled()
    const passwordPanel = within(dialog).getByRole('tabpanel', {
      name: 'Password',
    })
    await userEvent.type(
      within(passwordPanel).getByLabelText('Password', { selector: 'input' }),
      'root-password'
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: 'Verify' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        ADMIT_PATH,
        {
          text: '\u0085 a confirmed  short violation\u3000',
          category: '',
        },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'single-use-prehash-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        method: 'password',
        scope: 'audit.prehash.admit',
        context: { hash: expect.any(String) },
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
    const verifyCall = post.mock.calls.find(([url]) => url === '/api/verify')
    const digest = (
      verifyCall?.[1] as { context?: { hash?: string } } | undefined
    )?.context?.hash
    expect(digest).toBe(
      createHash('sha256')
        .update('prehash:v1\0a confirmed short violation', 'utf8')
        .digest('hex')
    )
  })

  it('hides the write actions from an operator without root', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
    mockGet()
    renderTab()
    expect(await screen.findByText('first flagged message')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Remove from list' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Clear flagged messages' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Add to flagged list' })
    ).not.toBeInTheDocument()
  })
})
