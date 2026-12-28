import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { mkdirSync, writeFileSync } from 'node:fs'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RequestPluginInstance } from '@/features/task-plugins/types'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  AuditRiskControlTab,
  type RiskControlRuntime,
} from '../audit-risk-control-tab'

const INSTANCE_PATH = '/api/request_plugin/instances'

function instance(): RequestPluginInstance {
  return {
    id: 'rp_filter_1',
    name: 'Blocked words',
    plugin: 'request-filter',
    enabled: true,
    global: true,
    groups: [],
    models: [],
    config: {},
  }
}

function runtime(patch: Partial<RiskControlRuntime> = {}): RiskControlRuntime {
  return {
    queue: { depth: 7, capacity: 32, workers_active: 1, workers_total: 2 },
    cpu_paused: false,
    cpu_usage: 15,
    cpu_threshold: 60,
    auto_ban: { enabled: false, threshold: 3, window_seconds: 604800 },
    prehash: { min_length: 24 },
    suspicion: { window_seconds: 604800, accounts: [] },
    banned: [],
    record_retention: {
      record_non_hits: false,
      hit_retention_days: 0,
      non_hit_retention_days: 0,
    },
    ...patch,
  }
}

const envelope = (data: unknown) => ({ data: { success: true, data } })

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <AuditRiskControlTab />
    </QueryClientProvider>
  )
  return client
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

describe('dbg', () => {
  it('dumps window out-of-range reason', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      return envelope(runtime())
    })
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    const win = await within(panel).findByRole('spinbutton', {
      name: 'Violation window',
    })
    await userEvent.clear(win)
    await userEvent.type(win, '999999')
    mkdirSync('E:/MyNewProjects/Temp', { recursive: true })
    const allText = within(panel)
      .queryAllByText(/whole number/)
      .map((e) => e.textContent)
    writeFileSync(
      'E:/MyNewProjects/Temp/dbg-window.txt',
      `MATCHES:\n${allText.join('\n---\n')}\nPANEL WINDOW SECTION:\n` +
        (win.closest('div[class*="space-y"]')?.outerHTML ?? 'NONE')
    )
    expect(true).toBe(true)
  })

  it('dumps patch-writeback put body', async () => {
    let current = runtime()
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      return envelope(current)
    })
    const calls: unknown[] = []
    vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
      calls.push(body)
      return { data: { success: true } }
    })
    const client = renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    await userEvent.click(
      await within(panel).findByRole('switch', { name: 'Enable automatic ban' })
    )
    current = runtime({
      auto_ban: { enabled: false, threshold: 5, window_seconds: 604800 },
    })
    await act(() =>
      client.invalidateQueries({ queryKey: ['security-audit-risk-control'] })
    )
    await new Promise((r) => setTimeout(r, 500))
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    await new Promise((r) => setTimeout(r, 800))
    writeFileSync(
      'E:/MyNewProjects/Temp/dbg-putbody.txt',
      `PUT BODIES:\n${JSON.stringify(calls, null, 2)}`
    )
    expect(true).toBe(true)
  })

  it('dumps 90-second badge text', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      return envelope(
        runtime({ auto_ban: { enabled: true, threshold: 3, window_seconds: 90 } })
      )
    })
    vi.spyOn(api, 'put').mockImplementation(async () => ({ data: { success: true } }))
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    await within(panel).findByText(/confirmed violations within/)
    const threshold = within(panel).getByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '2')
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    await new Promise((r) => setTimeout(r, 500))
    const confirm = screen.queryByRole('alertdialog')
    writeFileSync(
      'E:/MyNewProjects/Temp/dbg-90.txt',
      `CONFIRM PRESENT: ${confirm !== null}\nCONFIRM TEXT:\n${confirm?.textContent ?? 'NONE'}`
    )
    expect(true).toBe(true)
  })
})
