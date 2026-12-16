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
import { afterEach, describe, expect, test, vi } from 'vitest'

import { cn } from '@/lib/utils'

vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: vi.fn(async () => ({
    success: true,
    data: [
      {
        plan: {
          id: 1,
          title: 'Starter Plan',
          subtitle: 'Entry tier',
          price_amount: 9.9,
          currency: 'USD',
          total_amount: 300000,
          duration_unit: 'month',
          duration_value: 1,
          quota_reset_period: 'never',
          enabled: true,
          sort_order: 0,
          max_purchase_per_user: 0,
          upgrade_group: 'vip',
        },
      },
      {
        plan: {
          id: 2,
          title: 'Pro Plan',
          subtitle: 'Higher tier',
          price_amount: 29.9,
          currency: 'USD',
          total_amount: 1500000,
          duration_unit: 'month',
          duration_value: 1,
          quota_reset_period: 'never',
          enabled: true,
          sort_order: 1,
          max_purchase_per_user: 0,
          upgrade_group: 'svip',
        },
      },
    ],
  })),
  getSelfSubscriptionFull: vi.fn(async () => ({
    success: true,
    data: {
      billing_preference: 'wallet_first',
      subscriptions: [],
      all_subscriptions: [],
    },
  })),
  updateBillingPreference: vi.fn(async (preference: string) => ({
    success: true,
    data: { billing_preference: preference },
  })),
}))

vi.mock('@/features/subscriptions/components/dialogs/subscription-purchase-dialog', () => ({
  SubscriptionPurchaseDialog: () => null,
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

import { SubscriptionPlansCard } from '@/features/wallet/components/subscription-plans-card'

const SHADOW_UTILITY = /(^|\s)(hover:)?shadow-(xs|sm|md|lg|xl|2xl)\b/

afterEach(() => cleanup())

describe('SubscriptionPlansCard recommended tier', () => {
  test('with two plans the first recommended card is outlined without a shadow', async () => {
    render(<SubscriptionPlansCard topupInfo={null} />)

    const starter = await screen.findByText('Starter Plan')
    const pro = await screen.findByText('Pro Plan')
    const starterCard = starter.closest("[data-slot='card']")
    const proCard = pro.closest("[data-slot='card']")
    expect(starterCard).not.toBeNull()
    expect(proCard).not.toBeNull()
    // Only the first of multiple plans is recommended.
    expect(
      within(starterCard as HTMLElement).getByText('Recommended')
    ).toBeVisible()
    expect(
      within(proCard as HTMLElement).queryByText('Recommended')
    ).toBeNull()

    // Both cards are flat MD3 outlines. The DOM keeps every utility the
    // component passed, so assert on the tailwind-merge result: a surviving
    // caller shadow-sm over the base shadow-none would paint elevation.
    for (const card of [starterCard as HTMLElement, proCard as HTMLElement]) {
      expect(card).toHaveClass('bg-card', 'border', 'shadow-none')
      const merged = cn(card.className)
      expect(merged).toMatch(/(^|\s)shadow-none(\s|$)/)
      expect(merged).not.toMatch(SHADOW_UTILITY)
      expect(merged).not.toMatch(/(^|\s)hover:shadow-/)
    }
    // The recommended card keeps its primary border accent; the base
    // border-border was dropped by the merge in favour of the accent.
    const starterMerged = cn(starterCard!.className)
    expect(starterMerged).toMatch(/(^|\s)border-primary\/70(\s|$)/)
    expect(starterMerged).not.toMatch(/(^|\s)border-border(\s|$)/)
    expect(cn(proCard!.className)).not.toMatch(/(^|\s)border-primary\/70(\s|$)/)
    expect(starterCard).toHaveAttribute('data-card-hover', 'false')
    expect(proCard).toHaveAttribute('data-card-hover', 'false')
  })
})
