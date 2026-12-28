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
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  InstanceRotationAction,
  InstanceRotationStatus,
} from '../components/instance-rotation-controls'
import type { InstanceRotation } from '../types'

function rotation(overrides: Partial<InstanceRotation> = {}): InstanceRotation {
  return {
    node_name: 'node-a',
    managed_ip: '203.0.113.19',
    health: 'healthy',
    dns: 'active',
    last_check: 1730650000,
    manual_out: false,
    version: 1,
    enabled: true,
    probe_mode: 'origin_ca',
    port: 443,
    revision: 'rev',
    ...overrides,
  }
}

beforeEach(() => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

function renderWithClient(node: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>{node}</QueryClientProvider>
  )
}

test('the status cell shows one badge and a relative check line when health and DNS agree', () => {
  renderWithClient(<InstanceRotationStatus rotation={rotation()} />)
  const cell = screen.getByTestId('instance-rotation-status')
  // Exactly one badge (healthy) and one relative-time line.
  expect(within(cell).getByText('healthy')).toBeVisible()
  expect(within(cell).queryByText('active')).toBeNull()
  expect(cell.textContent).toContain('ago')
  // No probe line, no button, no "last checked" wall-clock text.
  expect(cell).not.toHaveTextContent('Probe:')
  expect(cell).not.toHaveTextContent('Remove from DNS rotation')
})

test('the status cell shows both badges only when health and DNS disagree', () => {
  renderWithClient(
    <InstanceRotationStatus
      rotation={rotation({ health: 'unhealthy', dns: 'last_healthy' })}
    />
  )
  const cell = screen.getByTestId('instance-rotation-status')
  expect(within(cell).getByText('unhealthy')).toBeVisible()
  expect(within(cell).getByText('last_healthy')).toBeVisible()
})

test('an instance never probed reads "Not checked yet"', () => {
  renderWithClient(
    <InstanceRotationStatus rotation={rotation({ last_check: 0 })} />
  )
  const cell = screen.getByTestId('instance-rotation-status')
  expect(cell).toHaveTextContent('healthy')
  expect(cell).toHaveTextContent('Not checked yet')
  expect(cell).not.toHaveTextContent('Last checked')
})

test('hovering the check line reveals the exact time and probe mode', async () => {
  const user = userEvent.setup()
  renderWithClient(<InstanceRotationStatus rotation={rotation()} />)
  await user.hover(screen.getByTestId('instance-rotation-status'))
  const tooltip = await waitFor(() => {
    const content = document.querySelector('[data-slot="tooltip-content"]')
    expect(content).not.toBeNull()
    return content as HTMLElement
  })
  expect(tooltip).toHaveTextContent('Probe: Cloudflare Origin CA')
  expect(tooltip).toHaveTextContent(
    /Last checked: \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}/
  )
})

test('a disabled or missing rotation renders only a dash', () => {
  const { container } = renderWithClient(
    <div>
      <InstanceRotationStatus rotation={undefined} />
      <InstanceRotationStatus
        rotation={rotation({ enabled: true, dns: 'disabled' })}
      />
      <InstanceRotationStatus rotation={rotation({ enabled: false })} />
    </div>
  )
  expect(container.textContent).toBe('---')
  expect(container.querySelectorAll('[data-testid]')).toHaveLength(0)
})

test('the action icon opens the existing confirm dialog without inline text', async () => {
  const user = userEvent.setup()
  renderWithClient(
    <InstanceRotationAction nodeName='node-a' rotation={rotation()} />
  )
  const button = screen.getByRole('button', {
    name: 'Remove from DNS rotation',
  })
  // Icon-only: no visible text inside the button.
  expect(button).toHaveTextContent('')
  await user.click(button)
  const dialog = await screen.findByRole('alertdialog')
  expect(
    within(dialog).getByText('Remove instance from DNS rotation')
  ).toBeVisible()
})

test('the restore icon is disabled with the reason in its tooltip while unhealthy', async () => {
  const user = userEvent.setup()
  renderWithClient(
    <InstanceRotationAction
      nodeName='node-a'
      rotation={rotation({
        manual_out: true,
        health: 'unhealthy',
        dns: 'removed',
      })}
    />
  )
  const button = screen.getByRole('button', { name: 'Restore DNS rotation' })
  expect(button).toBeDisabled()
  await user.hover(button)
  const tooltip = await waitFor(() => {
    const content = document.querySelector('[data-slot="tooltip-content"]')
    expect(content).not.toBeNull()
    return content as HTMLElement
  })
  expect(tooltip).toHaveTextContent(
    'Restore is available after a healthy probe.'
  )
})

test('the action renders nothing without write permission or a live rotation', () => {
  useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
  const { container, rerender } = renderWithClient(
    <InstanceRotationAction nodeName='node-a' rotation={rotation()} />
  )
  expect(container).toBeEmptyDOMElement()

  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  rerender(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <InstanceRotationAction
        nodeName='node-a'
        rotation={rotation({ enabled: false })}
      />
    </QueryClientProvider>
  )
  expect(container).toBeEmptyDOMElement()
})

test('confirming removal still asks for secure verification before posting', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, message: '', data: rotation({ manual_out: true }) },
  })
  renderWithClient(
    <InstanceRotationAction nodeName='node-a' rotation={rotation()} />
  )
  await user.click(
    screen.getByRole('button', { name: 'Remove from DNS rotation' })
  )
  const dialog = await screen.findByRole('alertdialog')
  await user.click(
    within(dialog).getByRole('button', { name: 'Remove instance' })
  )
  // Secure verification gate opens; the relay call has not fired yet.
  await screen.findByRole('dialog')
  expect(post).not.toHaveBeenCalledWith(
    expect.stringContaining('/rotation'),
    expect.anything(),
    expect.anything()
  )
})
