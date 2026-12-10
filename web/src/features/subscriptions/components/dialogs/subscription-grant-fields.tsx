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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Combobox } from '@/components/ui/combobox'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import type { PlanRecord } from '../../types'

interface Props {
  plans: PlanRecord[]
  selectedPlanId: string
  onPlanChange: (id: string) => void
  deductBalance: boolean
  onDeductBalanceChange: (deduct: boolean) => void
  disabled: boolean
  action?: ReactNode
}

export function SubscriptionGrantFields(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const selectedPlan = props.plans.find(
    (record) => String(record.plan.id) === props.selectedPlanId
  )?.plan
  const priceOptions = {
    digitsLarge: 2,
    digitsSmall: 2,
    abbreviate: false,
    locale,
  }

  return (
    <div className='space-y-3'>
      <div className='flex flex-col gap-2 sm:flex-row'>
        <Combobox
          options={props.plans.map((record) => ({
            value: String(record.plan.id),
            label: `${record.plan.title} (${formatBillingCurrencyFromUSD(record.plan.price_amount || 0, priceOptions)})`,
          }))}
          value={props.selectedPlanId}
          onValueChange={(value) => {
            if (value !== null) props.onPlanChange(value)
          }}
          disabled={props.disabled}
          className='min-w-0 flex-1'
          aria-label={t('Select subscription plan')}
          placeholder={t('Select subscription plan')}
        />
        {props.action}
      </div>
      <div className='flex flex-wrap items-center justify-between gap-2 text-sm'>
        <label className='flex items-center gap-2'>
          <Switch
            checked={props.deductBalance}
            onCheckedChange={props.onDeductBalanceChange}
            disabled={props.disabled}
          />
          <span>{t('Deduct from user balance')}</span>
        </label>
        {props.deductBalance && selectedPlan && (
          <p
            className='text-muted-foreground min-w-0 [overflow-wrap:anywhere]'
            role='status'
          >
            {t('Will charge {{amount}}', {
              amount: formatBillingCurrencyFromUSD(
                selectedPlan.price_amount || 0,
                priceOptions
              ),
            })}
          </p>
        )}
      </div>
    </div>
  )
}
