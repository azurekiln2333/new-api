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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import type { ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, describe, expect, test } from 'vitest'

import type { ChannelConcurrencyEntry } from '../../types'
import {
  ChannelConcurrencyCell,
  ChannelConcurrencyContext,
  type ChannelConcurrencyContextValue,
  type ChannelConcurrencyLastKnown,
} from '../channel-concurrency-context'

/**
 * R60 card reading, exercised through the shared cell.
 *
 * The hook test owns retention (which number survives which refresh); this file
 * owns the presentation contract the card depends on: the interface language
 * reaches the number formatter, a stale sample keeps its own cap instead of the
 * retained one, an unlimited channel never invents a cap, and the scope stays
 * in the tooltip.
 */

function entry(
  overrides: Partial<ChannelConcurrencyEntry>
): ChannelConcurrencyEntry {
  return {
    id: 1,
    current: 0,
    limit: null,
    scope: 'instance',
    sample_time: 1_700_000_000_000,
    ...overrides,
  }
}

const instances = new Map<string, ReturnType<typeof createInstance>>()

async function i18nFor(language: string) {
  const cached = instances.get(language)
  if (cached) return cached
  const instance = createInstance()
  await instance.init({
    lng: language,
    resources: { [language]: { translation: {} } },
    initAsync: false,
  })
  instances.set(language, instance)
  return instance
}

async function renderReading(
  value: Partial<ChannelConcurrencyContextValue>,
  props: { channelId?: number | null; language?: string } = {}
) {
  const i18n = await i18nFor(props.language ?? 'en')
  const context: ChannelConcurrencyContextValue = {
    entriesById: {},
    isPending: false,
    stale: false,
    refreshFailed: false,
    ...value,
  }
  const view: ReactNode = (
    <I18nextProvider i18n={i18n}>
      <ChannelConcurrencyContext.Provider value={context}>
        <ChannelConcurrencyCell
          channelId={props.channelId === undefined ? 1 : props.channelId}
          numericOnly
        />
      </ChannelConcurrencyContext.Provider>
    </I18nextProvider>
  )
  render(view)
  return view
}

afterEach(() => {
  cleanup()
})

describe('the card reading formats through the interface language', () => {
  test('a German interface groups digits the German way, so the locale really reaches the formatter', async () => {
    await renderReading(
      {
        entriesById: { 1: entry({ current: 1234, limit: 2000 }) },
      },
      { language: 'de' }
    )

    const reading = screen.getByText('1.234/2.000')
    expect(reading).toBeVisible()
    // The card paints a fresh reading in the normal foreground colour; the
    // status-badge surfaces paint it in a variant colour instead.
    expect(reading).toHaveClass('text-foreground')
  })

  test('an interface language code renders instead of throwing inside Intl', async () => {
    // `zhCN` is an interface language, not an Intl tag; `new Intl.NumberFormat`
    // rejects it. The cell must pass it through `toIntlLocale` first.
    await renderReading(
      {
        entriesById: { 1: entry({ current: 1234, limit: 2000 }) },
      },
      { language: 'zhCN' }
    )

    const reading = screen.getByText('1,234/2,000')
    expect(reading).toBeVisible()
    expect(reading).toHaveClass('text-foreground')
  })
})

describe('the card reading prefers the live sample it actually received', () => {
  test('a stale live sample shows its own count and cap, not the retained pair', async () => {
    const lastKnownById: Record<number, ChannelConcurrencyLastKnown> = {
      1: { current: 4, limit: 10, scope: 'instance', sampleTime: 1_000 },
    }
    await renderReading({
      entriesById: { 1: entry({ current: 3, limit: 20 }) },
      lastKnownById,
      stale: true,
      refreshFailed: false,
    })

    const reading = screen.getByText('3/20')
    expect(reading).toHaveClass('text-concurrency-muted')
    expect(screen.queryByText('4/10')).not.toBeInTheDocument()
    expect(reading).toHaveAttribute('aria-label', '3/20: Stale')
  })

  test('a fresh sample carries no stale marker or reason', async () => {
    await renderReading({
      entriesById: { 1: entry({ current: 3, limit: 10 }) },
      lastKnownById: {
        1: { current: 9, limit: 10, scope: 'instance', sampleTime: 1_000 },
      },
    })

    const reading = screen.getByText('3/10')
    expect(reading).toHaveClass('text-foreground')
    expect(reading).not.toHaveAttribute('data-concurrency-stale')
    expect(reading).not.toHaveAttribute('aria-label')
  })
})

describe('the card reading never invents a cap', () => {
  test('a retained reading of an unlimited channel keeps the infinite cap', async () => {
    await renderReading({
      entriesById: { 1: entry({ current: null, limit: null }) },
      lastKnownById: {
        1: { current: 4, limit: null, scope: 'instance', sampleTime: 1_000 },
      },
      stale: true,
    })

    const reading = screen.getByText('4 / ∞')
    expect(reading).toHaveClass('text-concurrency-muted')
    expect(screen.queryByText(/4\/0$/)).not.toBeInTheDocument()
  })

  test('a retained zero count stays a zero, never a dash', async () => {
    await renderReading({
      entriesById: { 1: entry({ current: null, limit: 10 }) },
      lastKnownById: {
        1: { current: 0, limit: 10, scope: 'instance', sampleTime: 1_000 },
      },
      stale: true,
    })

    const reading = screen.getByText('0/10')
    expect(reading).toHaveClass('text-concurrency-muted')
    expect(screen.queryByText('-')).not.toBeInTheDocument()
  })
})

describe('the card reading keeps the scope in the tooltip', () => {
  test.each([
    { scope: 'cluster' as const, line: 'Scope: Cluster' },
    { scope: 'instance' as const, line: 'Scope: Instance' },
  ])(
    'a $scope sample names its scope only on hover',
    async ({ scope, line }) => {
      await renderReading({
        entriesById: { 1: entry({ current: 2, limit: 5, scope }) },
      })

      const reading = screen.getByText('2/5')
      expect(reading).toHaveClass('text-foreground')
      expect(document.body.textContent).not.toContain(line)
      await userEvent.setup().hover(reading)
      await waitFor(() => {
        const tooltip = document.querySelector('[data-slot="tooltip-content"]')
        expect(tooltip).toBeVisible()
        expect(tooltip).toHaveTextContent(line)
      })
    }
  )
})
