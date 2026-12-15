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
import { memo, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  getCardExamplePrice,
  getDynamicDisplayGroupRatio,
  getDynamicPriceUnitLabelKey,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { isTokenBasedModel } from '../lib/model-helpers'
import { withBasePricing } from '../lib/plugin-pricing'
import { formatPrice, formatRequestPrice } from '../lib/price'
import { taskPriceLabel, taskUsageUnitLabel } from '../lib/task-price-display'
import type {
  ModelFingerprintItem,
  PricingModel,
  PriceType,
  TokenUnit,
} from '../types'
import { ModelFingerprintIndicator } from './model-fingerprint-indicator'
import { ModelPerfBadge, type ModelPerfBadgeData } from './model-perf-badge'

const MODEL_CARD_INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, label, summary, [role=button], [role=link], [role=checkbox], [role=switch], [role=combobox], [role=menuitem], [role=option], [contenteditable]:not([contenteditable=false]), [tabindex]:not([tabindex="-1"]), [data-slot$="-trigger"]'

export interface ModelCardProps {
  model: PricingModel
  onClick: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  fingerprint?: ModelFingerprintItem
  perf?: ModelPerfBadgeData
}

export const ModelCard = memo(function ModelCard(props: ModelCardProps) {
  const { t, i18n } = useTranslation()
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const priceRate = props.priceRate ?? 1
  const usdExchangeRate = props.usdExchangeRate ?? 1
  const showRechargePrice = props.showRechargePrice ?? false
  // Prices summarise the model-level price when ordinary requests pay it.
  const model = useMemo(() => withBasePricing(props.model), [props.model])
  const isTokenBased = isTokenBasedModel(model)
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const modelIconKey = props.model.icon || props.model.vendor_icon
  const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 28) : null
  const initial = props.model.model_name?.charAt(0).toUpperCase() || '?'
  const isUnconfiguredTaskUsage = isUnconfiguredTaskUsageModel(model)
  const billingTime = useBillingTime(model.billing_expr)
  const currency = useSystemConfigStore((state) => state.config.currency)
  const dynamicPriceOptions = useMemo(
    () => ({
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      groupRatioMultiplier: getDynamicDisplayGroupRatio(
        model,
        props.selectedGroup
      ),
    }),
    [
      model,
      props.selectedGroup,
      billingTime,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
    ]
  )
  const dynamicSummary = useMemo(
    () => getDynamicPricingSummary(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  const cardExamplePrice = useMemo(
    () => getCardExamplePrice(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  let priceSummary: ReactNode
  if (dynamicSummary) {
    const cacheReadEntries = dynamicSummary.secondaryEntries.filter(
      (entry) => entry.field === 'cacheReadPrice' && entry.unit === 'token'
    )
    if (dynamicSummary.isSpecialExpression) {
      priceSummary = (
        <div className='min-w-0 basis-full'>
          <span className='text-warning'>
            {t('Special billing expression')}
          </span>
          <code className='text-muted-foreground mt-1 line-clamp-2 block font-mono text-xs break-all'>
            {dynamicSummary.rawExpression}
          </code>
        </div>
      )
    } else if (
      dynamicSummary.primaryEntries.length > 0 ||
      cacheReadEntries.length > 0
    ) {
      priceSummary = (
        <>
          {[
            dynamicSummary.primaryEntries.slice(
              0,
              dynamicSummary.providerCount ? 2 : undefined
            ),
            cacheReadEntries,
          ]
            .flat()
            .map((entry) => {
              const unitLabelKey = getDynamicPriceUnitLabelKey(entry)
              const unitLabel = taskUsageUnitLabel(
                entry,
                i18n.language,
                unitLabelKey ? t(unitLabelKey) : tokenUnitLabel
              )
              let label: ReactNode = null
              if (entry.labelKind !== 'schema') {
                label = t(entry.shortLabel)
              } else {
                label = taskPriceLabel(
                  entry.description,
                  entry.shortLabel,
                  i18n.language
                )
              }
              return (
                <div
                  key={entry.key}
                  className={cn(
                    'flex min-w-0 flex-wrap items-baseline gap-x-1',
                    dynamicSummary.isTaskUsage && 'basis-full'
                  )}
                >
                  {label && (
                    <span className='text-muted-foreground text-sm break-words whitespace-normal'>
                      {label}
                    </span>
                  )}
                  <span className='flex flex-wrap items-baseline gap-x-1 font-mono text-sm font-semibold tabular-nums'>
                    <span>{entry.formattedRange ?? entry.formatted}</span>
                    <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
                      {' '}
                      / {unitLabel}
                    </span>
                  </span>
                </div>
              )
            })}
          {dynamicSummary.isTimePricing && (
            <span className='text-muted-foreground basis-full text-xs'>
              {t('Current period price')}
            </span>
          )}
          {dynamicSummary.isMixedBilling && (
            <span className='text-muted-foreground basis-full text-xs'>
              {t('Token or per-call pricing')}
            </span>
          )}
          {cardExamplePrice && (
            <span className='text-muted-foreground basis-full text-xs break-words'>
              {cardExamplePrice.label} ≈ {cardExamplePrice.formatted}
            </span>
          )}
          {dynamicSummary.isTaskUsage &&
            dynamicSummary.tierCount > 1 &&
            dynamicSummary.tier?.label &&
            !dynamicSummary.primaryEntries.some(
              (entry) => entry.formattedRange
            ) && (
              <span className='text-muted-foreground basis-full text-xs break-words'>
                ({dynamicSummary.tier.label})
              </span>
            )}
        </>
      )
    } else {
      priceSummary = (
        <span className='text-muted-foreground basis-full'>
          {dynamicSummary.hasUnconfiguredProviders
            ? t('Usage-based billing · price not configured')
            : t('Dynamic Pricing')}
        </span>
      )
    }
  } else if (isUnconfiguredTaskUsage) {
    priceSummary = (
      <span className='text-muted-foreground basis-full'>
        {t('Usage-based billing · price not configured')}
      </span>
    )
  } else if (isTokenBased) {
    const prices: { type: PriceType; label: string }[] = [
      { type: 'input', label: t('Input') },
      { type: 'output', label: t('Output') },
      ...(model.cache_ratio != null
        ? [{ type: 'cache' as const, label: t('Cached') }]
        : []),
    ]
    priceSummary = prices.map((price) => (
      <div
        key={price.type}
        className='flex min-w-0 flex-wrap items-baseline gap-x-1'
      >
        <span className='text-muted-foreground text-sm'>{price.label}</span>
        <span className='font-mono text-sm font-semibold tabular-nums'>
          {formatPrice(
            model,
            price.type,
            tokenUnit,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {tokenUnitLabel}
          </span>
        </span>
      </div>
    ))
  } else {
    priceSummary = (
      <div className='flex min-w-0 flex-wrap items-baseline gap-x-1'>
        <span className='font-mono text-sm font-semibold tabular-nums'>
          {formatRequestPrice(
            model,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {t('request')}
          </span>
        </span>
      </div>
    )
  }

  return (
    <Card
      role='button'
      tabIndex={0}
      aria-label={`${t('Model details')}: ${props.model.model_name}`}
      aria-haspopup='dialog'
      onClick={(event) => {
        if (
          event.defaultPrevented ||
          event.button !== 0 ||
          event.altKey ||
          event.ctrlKey ||
          event.metaKey ||
          event.shiftKey ||
          window.getSelection()?.toString()
        ) {
          return
        }
        const target = event.target
        if (
          !(target instanceof Element) ||
          !event.currentTarget.contains(target)
        ) {
          return
        }
        const control = target.closest(MODEL_CARD_INTERACTIVE_SELECTOR)
        if (control && control !== event.currentTarget) return
        event.currentTarget.focus({ preventScroll: true })
        props.onClick(props.model.model_name)
      }}
      onKeyDown={(event) => {
        if (
          event.target !== event.currentTarget ||
          event.defaultPrevented ||
          event.repeat ||
          event.nativeEvent.isComposing ||
          event.altKey ||
          event.ctrlKey ||
          event.metaKey ||
          event.shiftKey ||
          (event.key !== 'Enter' && event.key !== ' ')
        ) {
          return
        }
        event.preventDefault()
        props.onClick(props.model.model_name)
      }}
      className='hover:border-primary/30 focus-visible:ring-ring @container/model-card flex h-36 min-w-0 transform-none! cursor-pointer flex-col gap-0 overflow-hidden border px-3 py-2.5 ring-0 transition-colors focus-visible:ring-2 focus-visible:outline-none sm:h-40 sm:px-4 sm:py-3'
    >
      <CardHeader className='grid shrink-0 grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-2.5 gap-y-0.5 px-0 sm:gap-x-3'>
        <div
          aria-hidden
          className='bg-muted/40 flex size-9 shrink-0 items-center justify-center rounded-lg sm:size-10 sm:rounded-xl @min-[360px]/model-card:row-span-2'
        >
          {modelIcon || (
            <span className='text-muted-foreground text-sm font-bold'>
              {initial}
            </span>
          )}
        </div>
        <h3
          className='text-foreground min-w-0 truncate font-mono text-[15px] leading-tight font-bold'
          title={props.model.model_name}
        >
          {props.model.model_name}
        </h3>
        <div className='flex shrink-0 items-center gap-1.5'>
          {props.selectedGroup &&
            props.selectedGroup !== 'all' &&
            props.selectedGroup !== 'auto' &&
            props.model.enable_groups.includes(props.selectedGroup) &&
            props.fingerprint && (
              <ModelFingerprintIndicator
                item={props.fingerprint}
                modelName={props.model.model_name}
              />
            )}
          <CopyButton
            value={props.model.model_name}
            tooltip={t('Copy model name')}
            variant='outline'
            className='text-muted-foreground size-7 rounded-md p-1.5'
            iconClassName='size-3.5'
          />
        </div>
        {/* The price block keeps a fixed height so a model with more price
            lines or a long billing expression can never grow the card; the
            complete prices stay in the details drawer. */}
        <div
          role='group'
          aria-label={t('Pricing')}
          className='col-span-full flex h-10 min-w-0 flex-wrap content-start items-baseline gap-x-2 gap-y-0.5 overflow-hidden text-sm sm:gap-x-3 @min-[360px]/model-card:col-span-2 @min-[360px]/model-card:col-start-2'
        >
          {priceSummary}
          {dynamicSummary?.providerCount && (
            <span className='text-muted-foreground basis-full text-xs break-words'>
              {t('{{count}} providers', {
                count: dynamicSummary.providerCount,
              })}
              {dynamicSummary.hasUnconfiguredProviders &&
                ` · ${t('Not configured for some providers')}`}
            </span>
          )}
        </div>
      </CardHeader>
      <CardContent className='mt-1.5 flex h-8 shrink-0 items-start gap-x-2 px-0'>
        {/* Always two reserved lines, so a short, long or missing description
            cannot change the card height. */}
        <p className='text-muted-foreground line-clamp-2 h-8 min-w-0 flex-1 overflow-hidden text-[13px] leading-4 break-words'>
          {props.model.description || t('No description available.')}
        </p>
        <ModelPerfBadge
          perf={props.perf}
          onDetails={() => props.onClick(props.model.model_name)}
        />
      </CardContent>
    </Card>
  )
})
