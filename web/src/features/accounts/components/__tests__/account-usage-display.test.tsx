import { act, cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import {
  summarizeAccountUsage,
  usageWindowTone,
  type AccountQuotaBucket,
} from '../../lib/usage-summary'
import type { AccountQuotaWireBucket } from '../../quota-types'
import { AccountUsageDisplay } from '../account-usage-display'
import { AccountUsageMeter } from '../account-usage-meter'

afterEach(cleanup)

test('Claude and Codex keep a known zero while absent provider windows stay absent', () => {
  const view = render(
    <AccountUsageDisplay
      provider='anthropic'
      snapshot={{ fetched_at: 1, five_hour: { utilization: 0 } }}
    />
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '0'
  )
  expect(screen.getByText('0%')).toBeVisible()
  expect(
    screen.queryByRole('progressbar', { name: '7d' })
  ).not.toBeInTheDocument()
  view.rerender(
    <AccountUsageDisplay
      provider='openai'
      snapshot={{
        fetched_at: 2,
        rate_limit: {
          primary_window: {
            used_percent: 0,
            reset_at: 0,
            limit_window_seconds: 18000,
          },
        },
      }}
    />
  )
  expect(
    screen.getByRole('progressbar', { name: 'Primary window' })
  ).toHaveAttribute('aria-valuenow', '0')
  expect(
    screen.queryByRole('progressbar', { name: 'Secondary window' })
  ).not.toBeInTheDocument()
})

test('CNB credits and core-hours retain their native totals, remaining and frozen quantities', () => {
  const buckets: AccountQuotaBucket[] = [
    {
      id: 'cnb-credits',
      label: 'CNB credits',
      unit: 'credits',
      total: 125.5,
      used: 20.25,
      remaining: 100.25,
      frozen: 5,
      status: 'ready',
    },
    {
      id: 'cnb-hours',
      label: 'CNB compute',
      unit: 'core_hours',
      total: 12,
      used: 2.5,
      remaining: 9.5,
      status: 'ready',
    },
  ]
  render(<AccountUsageDisplay provider='cnb' buckets={buckets} />)
  const credits = screen.getByRole('group', { name: 'CNB credits' })
  expect(within(credits).getByText('100.25 credits')).toBeVisible()
  expect(within(credits).getByText('125.5 credits')).toBeVisible()
  expect(within(credits).getByText('5 credits')).toBeVisible()
  expect(within(credits).queryByRole('progressbar')).not.toBeInTheDocument()
  expect(within(credits).queryByText(/%/)).not.toBeInTheDocument()
  const hours = screen.getByRole('group', { name: 'CNB compute' })
  expect(within(hours).getByText('9.5 core hours')).toBeVisible()
  expect(screen.queryByText(/\$/)).not.toBeInTheDocument()
})

test('WorkBuddy balances distinguish unfetched, failed and exhausted zero without adding incompatible units', () => {
  render(
    <AccountUsageDisplay
      provider='workbuddy'
      buckets={[
        {
          id: 'unfetched',
          label: 'WorkBuddy cycle',
          unit: 'credits',
          status: 'unfetched',
        },
        {
          id: 'failed',
          label: 'WorkBuddy bonus',
          unit: 'credits',
          status: 'error',
        },
        {
          id: 'zero',
          label: 'WorkBuddy slice',
          unit: 'credits',
          remaining: 0,
          total: 100,
          used: 100,
          status: 'ready',
        },
      ]}
    />
  )
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy cycle' })).getByText(
      'Quota has not been fetched'
    )
  ).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy cycle' })).queryByRole(
      'progressbar'
    )
  ).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy bonus' })).getByRole(
      'alert'
    )
  ).toHaveTextContent('Failed to fetch quota')
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy bonus' })).queryByText(
      '0 credits'
    )
  ).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy slice' })).getByText(
      '0 credits'
    )
  ).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy slice' })).queryByRole(
      'progressbar'
    )
  ).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'WorkBuddy slice' })).queryByText(
      /%/
    )
  ).not.toBeInTheDocument()
})

test('a native-unit remaining-only bucket and a zero-total bucket never become fabricated percent bars', () => {
  render(
    <AccountUsageDisplay
      buckets={[
        {
          id: 'balance',
          label: 'WorkBuddy balance',
          unit: 'credits',
          remaining: 3,
          status: 'ready',
        },
        {
          id: 'empty',
          label: 'CNB empty plan',
          unit: 'credits',
          remaining: 0,
          total: 0,
          status: 'ready',
        },
        {
          id: 'unknown',
          label: 'CNB unknown',
          unit: 'credits',
          total: 100,
          remaining: null,
          status: 'ready',
        },
      ]}
    />
  )
  expect(screen.getByText('3 credits')).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'CNB unknown' })).queryByText(
      '0 credits'
    )
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
})

test('wire bucket states retain known zero, suppress unknown guesses and mark partial and unlimited independently', () => {
  const quota_buckets: AccountQuotaWireBucket[] = [
    {
      id: 'zero',
      kind: 'credits',
      label: 'Known credits',
      unit: 'credits',
      state: 'known',
      remaining: 0,
      used: 100,
      total: 100,
    },
    {
      id: 'unknown',
      kind: 'credits',
      label: 'Unknown credits',
      unit: 'credits',
      state: 'unknown',
      remaining: 0,
      used: 0,
      total: 100,
    },
    {
      id: 'partial',
      kind: 'credits',
      label: 'Partial credits',
      unit: 'credits',
      state: 'partial',
      remaining: 12.5,
    },
    {
      id: 'unlimited',
      kind: 'credits',
      label: 'Enterprise credit balance',
      unit: 'credits',
      state: 'unlimited',
    },
    {
      id: 'tool',
      kind: 'tool_usage',
      label: 'Tool requests',
      unit: 'requests',
      state: 'known',
      remaining: 0,
    },
  ]
  render(
    <AccountUsageDisplay
      provider='workbuddy'
      snapshot={{ fetched_at: 1900000000, quota_buckets }}
    />
  )
  expect(
    within(screen.getByRole('group', { name: 'Known credits' })).getByText(
      '0 credits'
    )
  ).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'Unknown credits' })).queryByText(
      '0 credits'
    )
  ).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'Unknown credits' })).getByText(
      'Quota is unknown'
    )
  ).toBeVisible()
  const partial = screen.getByRole('group', { name: 'Partial credits' })
  expect(within(partial).getByText('12.5 credits')).toBeVisible()
  expect(within(partial).getByText('Partial quota data')).toBeVisible()
  const unlimited = screen.getByRole('group', {
    name: 'Enterprise credit balance',
  })
  expect(within(unlimited).getByText('Unlimited')).toBeVisible()
  expect(within(unlimited).queryByRole('progressbar')).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'Tool requests' })).getByText(
      '0 Requests'
    )
  ).toBeVisible()
})

test('wire percentages coexist with legacy windows without duplicate rendering and errors remain failures, not zero', () => {
  const view = render(
    <AccountUsageDisplay
      provider='anthropic'
      snapshot={{
        fetched_at: 1900000000,
        five_hour: { utilization: 0 },
        quota_buckets: [
          {
            id: 'model',
            kind: 'rolling_percent',
            label: 'Model window',
            unit: 'percent',
            state: 'known',
            utilization: 77,
            reset_at: 1900000000,
          },
        ],
      }}
    />
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '0'
  )
  expect(
    screen.getByRole('progressbar', { name: 'Model window' })
  ).toHaveAttribute('aria-valuenow', '77')
  view.rerender(
    <AccountUsageDisplay
      provider='workbuddy'
      snapshot={{
        fetched_at: 1900000001,
        error_class: 'auth',
        message: 'Access token expired',
      }}
    />
  )
  expect(screen.getByRole('alert')).toHaveTextContent('Access token expired')
  expect(screen.queryByText('0 credits')).not.toBeInTheDocument()
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
})

test('a window appearing after a long idle mount uses the current clock for its reset countdown', () => {
  vi.useFakeTimers()
  try {
    vi.setSystemTime(new Date('2026-12-22T00:00:00Z'))
    const view = render(<AccountUsageMeter snapshot={null} />)
    act(() => {
      vi.advanceTimersByTime(30 * 60_000)
    })
    const resetAt = Math.floor(Date.now() / 1000) + 1800
    view.rerender(
      <AccountUsageMeter
        snapshot={{
          fetched_at: Math.floor(Date.now() / 1000),
          five_hour: {
            utilization: 12,
            resets_at: new Date(resetAt * 1000).toISOString(),
          },
        }}
      />
    )
    expect(screen.getByRole('group', { name: '5h' })).toHaveTextContent(
      /in 30 ?m/
    )
  } finally {
    vi.useRealTimers()
  }
})

test('reset countdown advances on the minute interval when a window has a reset time', () => {
  vi.useFakeTimers()
  try {
    vi.setSystemTime(new Date('2026-12-22T00:00:00Z'))
    const resetAt = Math.floor(Date.now() / 1000) + 1800
    render(
      <AccountUsageMeter
        snapshot={{
          fetched_at: 1,
          five_hour: {
            utilization: 12,
            resets_at: new Date(resetAt * 1000).toISOString(),
          },
        }}
      />
    )
    const group = screen.getByRole('group', { name: '5h' })
    expect(group).toHaveTextContent(/in 30 ?m/)
    act(() => {
      vi.advanceTimersByTime(60_000)
    })
    expect(group).toHaveTextContent(/in 29 ?m/)
  } finally {
    vi.useRealTimers()
  }
})

test('percentage buckets become one bar each and never a raw amount line', () => {
  const summary = summarizeAccountUsage({
    fetched_at: 1,
    rate_limit: {
      primary_window: { used_percent: 21, limit_window_seconds: 18000 },
      secondary_window: { used_percent: 48, limit_window_seconds: 604800 },
    },
    quota_buckets: [
      {
        id: 'kimi-weekly',
        label: '',
        kind: 'rolling_percent',
        unit: 'percent',
        state: 'known',
        total: 200,
        remaining: 150,
        utilization: 25,
      },
    ],
  } as never)
  expect(summary.windows.map((row) => [row.label, row.percent])).toEqual([
    ['5h', 21],
    ['7d', 48],
    ['7d', 25],
  ])
  expect(summary.buckets).toEqual([])
})

test('the details name windows without a label and leave out what was not reported', () => {
  const view = render(
    <AccountUsageDisplay
      provider='kimi'
      snapshot={{
        fetched_at: 1900000000,
        quota_buckets: [
          {
            id: 'kimi-5h',
            kind: 'rolling_percent',
            label: '',
            unit: 'percent',
            state: 'known',
            utilization: 60,
          },
          {
            id: 'balance',
            kind: 'credits',
            label: 'Credit balance',
            unit: 'credits',
            state: 'known',
            remaining: 3,
          },
          {
            id: 'silent',
            kind: 'credits',
            label: 'CNB credits',
            unit: 'credits',
            state: 'known',
          },
        ],
      }}
    />
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '60'
  )
  const balance = within(screen.getByRole('group', { name: 'Credit balance' }))
  expect(balance.getByText('3 credits')).toBeVisible()
  expect(balance.queryByText('Used')).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'CNB credits' })).getByText(
      'Quota is unknown'
    )
  ).toBeVisible()
  expect(screen.queryByText('-')).not.toBeInTheDocument()
  expect(view.container).not.toHaveTextContent('Reset at')
})

test('a row keeps two limits in view, warns below a fifth left and opens the others', async () => {
  const user = userEvent.setup()
  render(
    <AccountUsageMeter
      snapshot={{
        fetched_at: Math.floor(Date.now() / 1000),
        five_hour: { utilization: 80 },
        seven_day: { utilization: 81 },
        seven_day_opus: { utilization: 100 },
      }}
      errorMessage='Too many requests'
    />
  )
  expect(
    screen.getAllByRole('progressbar').map((bar) => bar.ariaLabel)
  ).toEqual(['5h', '7d'])
  expect(screen.getByText('Updated just now')).toBeVisible()
  // The last good numbers stay next to why they were not replaced.
  expect(
    screen.getByRole('button', { name: 'Too many requests' })
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: '+1 more windows' }))
  expect(
    await screen.findByRole('progressbar', { name: '7d Opus' })
  ).toHaveAttribute('aria-valuenow', '100')
  const tone = (percent: number) =>
    usageWindowTone({ id: '', label: '', percent, resetAt: null })
  expect([80, 81, 99, 100].map(tone)).toEqual([
    'primary',
    'amber',
    'amber',
    'danger',
  ])
})
