import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'

import { AccountUsageDisplay } from '../account-usage-display'

import type { AccountQuotaBucket } from '../account-usage-display'

afterEach(cleanup)

test('Claude and Codex keep a known zero while absent provider windows stay absent', () => {
  const view = render(<AccountUsageDisplay provider='anthropic' snapshot={{ fetched_at: 1, five_hour: { utilization: 0 } }} />)
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute('aria-valuenow', '0')
  expect(screen.getByText('0%')).toBeVisible()
  expect(screen.queryByRole('progressbar', { name: '7d' })).not.toBeInTheDocument()
  view.rerender(<AccountUsageDisplay provider='openai' snapshot={{ fetched_at: 2, rate_limit: { primary_window: { used_percent: 0, reset_at: 0, limit_window_seconds: 18000 } } }} />)
  expect(screen.getByRole('progressbar', { name: 'Primary window' })).toHaveAttribute('aria-valuenow', '0')
  expect(screen.queryByRole('progressbar', { name: 'Secondary window' })).not.toBeInTheDocument()
})

test('CNB credits and core-hours retain their native totals, remaining and frozen quantities', () => {
  const buckets: AccountQuotaBucket[] = [
    { id: 'cnb-credits', label: 'CNB credits', unit: 'credits', total: 125.5, used: 20.25, remaining: 100.25, frozen: 5, status: 'ready' },
    { id: 'cnb-hours', label: 'CNB compute', unit: 'core_hours', total: 12, used: 2.5, remaining: 9.5, status: 'ready' },
  ]
  render(<AccountUsageDisplay provider='cnb' buckets={buckets} />)
  const credits = screen.getByRole('group', { name: 'CNB credits' })
  expect(within(credits).getByText('100.25 credits')).toBeVisible()
  expect(within(credits).getByText('125.5 credits')).toBeVisible()
  expect(within(credits).getByText('5 credits')).toBeVisible()
  expect(within(credits).getByRole('progressbar', { name: 'CNB credits' })).toHaveAttribute('aria-valuenow', '16.13545816733068')
  const hours = screen.getByRole('group', { name: 'CNB compute' })
  expect(within(hours).getByText('9.5 core hours')).toBeVisible()
  expect(screen.queryByText(/\$/)).not.toBeInTheDocument()
})

test('WorkBuddy balances distinguish unfetched, failed and exhausted zero without adding incompatible units', () => {
  render(<AccountUsageDisplay provider='workbuddy' buckets={[
    { id: 'unfetched', label: 'WorkBuddy cycle', unit: 'credits', status: 'unfetched' },
    { id: 'failed', label: 'WorkBuddy bonus', unit: 'credits', status: 'error' },
    { id: 'zero', label: 'WorkBuddy slice', unit: 'credits', remaining: 0, total: 100, used: 100, status: 'ready' },
  ]} />)
  expect(within(screen.getByRole('group', { name: 'WorkBuddy cycle' })).getByText('Quota has not been fetched')).toBeVisible()
  expect(within(screen.getByRole('group', { name: 'WorkBuddy cycle' })).queryByRole('progressbar')).not.toBeInTheDocument()
  expect(within(screen.getByRole('group', { name: 'WorkBuddy bonus' })).getByRole('alert')).toHaveTextContent('Failed to fetch quota')
  expect(within(screen.getByRole('group', { name: 'WorkBuddy bonus' })).queryByText('0 credits')).not.toBeInTheDocument()
  expect(within(screen.getByRole('group', { name: 'WorkBuddy slice' })).getByText('0 credits')).toBeVisible()
  expect(screen.getByRole('progressbar', { name: 'WorkBuddy slice' })).toHaveAttribute('aria-valuenow', '100')
})

test('a native-unit remaining-only bucket and a zero-total bucket never become fabricated percent bars', () => {
  render(<AccountUsageDisplay buckets={[
    { id: 'balance', label: 'WorkBuddy balance', unit: 'credits', remaining: 3, status: 'ready' },
    { id: 'empty', label: 'CNB empty plan', unit: 'credits', remaining: 0, total: 0, status: 'ready' },
    { id: 'unknown', label: 'CNB unknown', unit: 'credits', total: 100, remaining: null, status: 'ready' },
  ]} />)
  expect(screen.getByText('3 credits')).toBeVisible()
  expect(within(screen.getByRole('group', { name: 'CNB unknown' })).queryByText('0 credits')).not.toBeInTheDocument()
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
})
